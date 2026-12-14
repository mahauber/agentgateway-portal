import { mkdir, readdir, readFile, writeFile } from "node:fs/promises";
import { dirname, join, relative, resolve } from "node:path";
import { parseArgs } from "node:util";

const root = resolve(import.meta.dir, "..");
const ASSETS = join(root, "superset/assets");
const BUNDLE_ROOT = "agentgateway_portal_focus";
const PASSWORD_MASK = "XXXXXXXXXX";

const HELP = `Usage: bun run hack/superset-pack.ts [--database-uri <uri>] [--output <file>]

Packs the Superset assets of superset/assets into a ZIP for Superset's asset import
(POST /api/v1/assets/import/): the database connection, the datasets on focus_v1_5 and
usage_monthly, the charts and the dashboard. Parses every YAML file and checks that each reference
(dataset to database, chart to dataset, dashboard to chart and dataset) names an asset of the bundle.

--database-uri  SQLAlchemy URI of the portal's database for the role focus_reader, without a password,
                such as postgresql+psycopg2://focus_reader@postgres.example.org:5432/portal; the
                bundle carries it with the password masked, and the import asks for the password.
                Default: the placeholder in superset/assets/databases.
--output        the ZIP to write, default bin/superset-focus-assets.zip.`;

type Asset = { path: string; text: string; data: Record<string, unknown> };

async function files(dir: string): Promise<string[]> {
  const entries = await readdir(dir, { withFileTypes: true, recursive: true });
  return entries
    .filter((e) => e.isFile() && e.name.endsWith(".yaml"))
    .map((e) => relative(ASSETS, join(e.parentPath, e.name)))
    .sort();
}

function databaseURI(raw: string): string {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new Error(`--database-uri: not a URI: ${raw}`);
  }
  if (!url.username) throw new Error("--database-uri: the URI names no user");
  if (url.password && url.password !== PASSWORD_MASK) {
    throw new Error("--database-uri: leave the password out; the import asks for it");
  }
  url.password = PASSWORD_MASK;
  return url.toString();
}

function check(assets: Asset[]) {
  const uuids = (prefix: string) =>
    new Set(assets.filter((a) => a.path.startsWith(prefix)).map((a) => String(a.data.uuid)));
  const databases = uuids("databases/");
  const datasets = uuids("datasets/");
  const charts = uuids("charts/");
  const problems: string[] = [];
  const need = (set: Set<string>, value: unknown, where: string) => {
    if (!set.has(String(value))) problems.push(`${where}: ${value} is not an asset of the bundle`);
  };
  for (const a of assets) {
    if (a.path === "metadata.yaml") continue;
    if (!a.data.uuid) problems.push(`${a.path}: no uuid`);
    if (a.path.startsWith("datasets/")) need(databases, a.data.database_uuid, `${a.path} database_uuid`);
    if (a.path.startsWith("charts/")) {
      need(datasets, a.data.dataset_uuid, `${a.path} dataset_uuid`);
      if (typeof a.data.query_context === "string") {
        try {
          JSON.parse(a.data.query_context);
        } catch (error) {
          problems.push(`${a.path}: query_context is not JSON: ${(error as Error).message}`);
        }
      }
    }
    if (a.path.startsWith("dashboards/")) {
      const position = (a.data.position ?? {}) as Record<string, { type?: string; meta?: { uuid?: string } }>;
      for (const [id, item] of Object.entries(position)) {
        if (item?.type === "CHART") need(charts, item.meta?.uuid, `${a.path} position ${id}`);
      }
      const metadata = (a.data.metadata ?? {}) as { native_filter_configuration?: { targets?: object[] }[] };
      for (const filter of metadata.native_filter_configuration ?? []) {
        for (const target of filter.targets ?? []) {
          const uuid = (target as { datasetUuid?: string }).datasetUuid;
          if (uuid) need(datasets, uuid, `${a.path} native filter`);
        }
      }
    }
  }
  if (!assets.some((a) => a.path === "metadata.yaml")) problems.push("metadata.yaml is missing");
  if (problems.length > 0) throw new Error(problems.join("\n"));
}

function zip(entries: { name: string; body: Uint8Array }[]): Uint8Array {
  const parts: Uint8Array[] = [];
  const central: Uint8Array[] = [];
  let offset = 0;
  const dosDate = (1 << 5) | 1;
  for (const { name, body } of entries) {
    const nameBytes = new TextEncoder().encode(name);
    const crc = Bun.hash.crc32(body);
    const local = new DataView(new ArrayBuffer(30));
    local.setUint32(0, 0x04034b50, true);
    local.setUint16(4, 20, true);
    local.setUint16(6, 0x0800, true);
    local.setUint16(8, 0, true);
    local.setUint16(10, 0, true);
    local.setUint16(12, dosDate, true);
    local.setUint32(14, crc, true);
    local.setUint32(18, body.length, true);
    local.setUint32(22, body.length, true);
    local.setUint16(26, nameBytes.length, true);
    local.setUint16(28, 0, true);
    parts.push(new Uint8Array(local.buffer), nameBytes, body);

    const dir = new DataView(new ArrayBuffer(46));
    dir.setUint32(0, 0x02014b50, true);
    dir.setUint16(4, 20, true);
    dir.setUint16(6, 20, true);
    dir.setUint16(8, 0x0800, true);
    dir.setUint16(10, 0, true);
    dir.setUint16(12, 0, true);
    dir.setUint16(14, dosDate, true);
    dir.setUint32(16, crc, true);
    dir.setUint32(20, body.length, true);
    dir.setUint32(24, body.length, true);
    dir.setUint16(28, nameBytes.length, true);
    dir.setUint32(42, offset, true);
    central.push(new Uint8Array(dir.buffer), nameBytes);
    offset += 30 + nameBytes.length + body.length;
  }
  const size = central.reduce((n, p) => n + p.length, 0);
  const end = new DataView(new ArrayBuffer(22));
  end.setUint32(0, 0x06054b50, true);
  end.setUint16(8, entries.length, true);
  end.setUint16(10, entries.length, true);
  end.setUint32(12, size, true);
  end.setUint32(16, offset, true);
  return Buffer.concat([...parts, ...central, new Uint8Array(end.buffer)]);
}

async function main() {
  const { values } = parseArgs({
    args: Bun.argv.slice(2),
    options: {
      "database-uri": { type: "string" },
      output: { type: "string", default: join(root, "bin/superset-focus-assets.zip") },
      help: { type: "boolean", short: "h", default: false },
    },
    strict: true,
  });
  if (values.help) {
    console.log(HELP);
    return;
  }
  const uri = values["database-uri"] === undefined ? undefined : databaseURI(values["database-uri"]);
  const assets: Asset[] = [];
  for (const path of await files(ASSETS)) {
    let text = await readFile(join(ASSETS, path), "utf8");
    if (uri && path.startsWith("databases/")) {
      text = text.replace(/^sqlalchemy_uri: .*$/m, `sqlalchemy_uri: ${JSON.stringify(uri)}`);
    }
    let data: Record<string, unknown>;
    try {
      data = Bun.YAML.parse(text) as Record<string, unknown>;
    } catch (error) {
      throw new Error(`${path}: ${(error as Error).message}`);
    }
    assets.push({ path, text, data });
  }
  check(assets);
  const output = resolve(values.output);
  await mkdir(dirname(output), { recursive: true });
  await writeFile(
    output,
    zip(assets.map((a) => ({ name: `${BUNDLE_ROOT}/${a.path}`, body: new TextEncoder().encode(a.text) }))),
  );
  console.error(`wrote ${assets.length} assets to ${output}`);
}

try {
  await main();
} catch (error) {
  console.error((error as Error).message);
  process.exitCode = 1;
}
