import { type ChildProcess, execFile, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

const VERSIONS: Record<string, { controller: string; proxy: string }> = {
  "1.8.0": {
    controller: "sha256:6253ccd8d8cd6f5aa3eef119b801fa183137d0e434e77520c28fcb18d6673e99",
    proxy: "sha256:705a90611fced7546c14a15fcfbf36b705cf04fb37d1d2f0020c2b14896ceeb7",
  },
  "1.8.1": {
    controller: "sha256:3020537a8a54041b7fdfe011e1510d24956056ca82788beb72e9e2643f465813",
    proxy: "sha256:d6298255637ec9712b02287d7eb097dc419dd2093b0946567714b51838b9b695",
  },
};
const NEWEST = "1.8.1";
const CHARTS = "oci://cr.agentgateway.dev/charts";
const GATEWAY_API = {
  url: "https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.7.0/standard-install.yaml",
  sha256: "4e2602c4cbe1afbc394d86f4ac6522e1a5263b01133bba1e40a6d1a549e753a1",
};
const NODE_MEMORY = "6g";
const DATABASE_URL = "postgres://postgres@postgres.agp-fixtures.svc.cluster.local:5432/postgres?sslmode=disable";
const PRICED = { input: "0.005", output: "0.002", cacheRead: "0.0003", cacheWrite: "0.0025", total: "0.0098" };
const TOKENS = { input: 1000, output: 100, cacheRead: 300, cacheWrite: 200 };
const BUDGET = "0.02";

const HELP = `Usage: bun run hack/test-kind.ts [--agentgateway-version <version>] [--cluster <name>] [--keep] [--logs <dir>]

Runs the portal end to end against a real agentgateway on a kind cluster of its own. Creates the
cluster <name> (default agp-e2e) with a kubeconfig file of its own under the system's temporary
folder, or reuses it when it exists, and never reads or changes any other kubeconfig or cluster.
Installs the Gateway API CRDs, agentgateway's CRDs and controller at the given version (default
${NEWEST}; supported: ${Object.keys(VERSIONS).join(", ")}), Postgres, Valkey with Envoy's rate limit
service, a price catalog, the stub model upstream and OpenID provider of test/kind, and the portal from
charts/agentgateway-portal with its gateway policy, built from the working tree and loaded into kind.
Then checks through the gateway, with a key issued through the portal's API, that a call succeeds, a
model the key does not name is refused, an expired generation is refused, the budget answers 429, a
model without a price works, does not count on the budget and is journalled at 0 marked unpriced, a
free one works, a revoked key gets 401 within seconds, and that the access log reaches the journal
with the cost per direction and the FOCUS 1.5 export. Prints
PASS or FAIL per check on stdout, writes the cluster's state and logs to <dir> (default under the
system's temporary folder) when a check fails, and deletes the cluster at the end unless --keep.
Needs Docker; kind, kubectl and helm come from mise.`;

type RunResult = { code: number; output: string };

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    "agentgateway-version": { type: "string", default: NEWEST },
    cluster: { type: "string", default: "agp-e2e" },
    keep: { type: "boolean", default: false },
    logs: { type: "string" },
    help: { type: "boolean", short: "h", default: false },
  },
  strict: true,
});

const root = resolve(import.meta.dir, "..");
const version = values["agentgateway-version"];
const cluster = values.cluster;
const work = join(tmpdir(), `agp-kind-${cluster}`);
const kubeconfig = join(work, "kubeconfig");
const logs = values.logs ?? join(tmpdir(), `agp-kind-${cluster}-logs`);
const env = { ...process.env, KUBECONFIG: kubeconfig };
const forwards: ChildProcess[] = [];

function run(cmd: string, args: string[]): Promise<RunResult> {
  return new Promise((done) => {
    execFile(cmd, args, { env, cwd: root, maxBuffer: 256 * 1024 * 1024 }, (error, stdout, stderr) => {
      const code = (error as NodeJS.ErrnoException | null)?.code;
      if (code === "ENOENT") return done({ code: 127, output: `${cmd}: not found on PATH` });
      const exit = error ? (typeof code === "number" ? code : ((error as { status?: number }).status ?? 1)) : 0;
      done({ code: exit, output: error ? `${stdout}${stderr}` : stdout });
    });
  });
}

async function must(args: string[]): Promise<string> {
  const result = await run(args[0], args.slice(1));
  if (result.code !== 0) throw new Error(`${args.join(" ")} failed:\n${result.output.trim()}`);
  return result.output;
}

const kubectl = (...args: string[]) => must(["kubectl", "--kubeconfig", kubeconfig, ...args]);
const helm = (...args: string[]) => must(["helm", "--kubeconfig", kubeconfig, ...args]);
const say = (line: string) => console.error(`[test-kind] ${line}`);
const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

function render(text: string, vars: Record<string, string>): string {
  return text.replace(/\$\{([A-Z_]+)\}/g, (_, name: string) => {
    if (!(name in vars)) throw new Error(`no value for \${${name}}`);
    return vars[name];
  });
}

function freePort(): Promise<number> {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once("error", fail);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      server.close(() => done(typeof address === "object" && address ? address.port : 0));
    });
  });
}

async function clusterUp() {
  await mkdir(work, { recursive: true });
  const clusters = (await must(["kind", "get", "clusters"])).split("\n").map((line) => line.trim());
  if (clusters.includes(cluster)) {
    say(`reusing the kind cluster ${cluster}`);
    await must(["kind", "export", "kubeconfig", "--name", cluster, "--kubeconfig", kubeconfig]);
    return;
  }
  say(`creating the kind cluster ${cluster}`);
  await must([
    "kind",
    "create",
    "cluster",
    "--name",
    cluster,
    "--config",
    join(root, "test/kind/cluster.yaml"),
    "--kubeconfig",
    kubeconfig,
    "--wait",
    "180s",
  ]);
  await must(["docker", "update", "--memory", NODE_MEMORY, "--memory-swap", NODE_MEMORY, `${cluster}-control-plane`]);
}

async function buildImage(name: string, dockerfile: string): Promise<string> {
  const id = (await must(["docker", "build", "--quiet", "--file", dockerfile, "--tag", `${name}:kind`, "."])).trim();
  const tag = `kind-${id.replace(/^sha256:/, "").slice(0, 12)}`;
  await must(["docker", "tag", id, `${name}:${tag}`]);
  return tag;
}

async function loadImage(image: string) {
  await must(["kind", "load", "docker-image", image, "--name", cluster]);
}

async function gatewayAPI() {
  const response = await fetch(GATEWAY_API.url);
  if (!response.ok) throw new Error(`${GATEWAY_API.url}: ${response.status}`);
  const body = Buffer.from(await response.arrayBuffer());
  const sum = createHash("sha256").update(body).digest("hex");
  if (sum !== GATEWAY_API.sha256) throw new Error(`${GATEWAY_API.url}: sha256 ${sum}, expected ${GATEWAY_API.sha256}`);
  const file = join(work, "gateway-api.yaml");
  await writeFile(file, body);
  await kubectl("apply", "--server-side", "--force-conflicts", "-f", file);
}

async function install(fixturesTag: string, portalTag: string, portalPort: number) {
  const digests = VERSIONS[version];
  say("installing the Gateway API CRDs and agentgateway's CRDs");
  await gatewayAPI();
  await helm(
    "upgrade",
    "--install",
    "agentgateway-crds",
    `${CHARTS}/agentgateway-crds`,
    "--version",
    `v${version}`,
    "--namespace",
    "agentgateway-system",
    "--create-namespace",
    "--wait",
  );

  say("applying the namespaces, Postgres, Valkey, the rate limit service, the fixtures and the Gateway");
  const stack = render(await readFile(join(root, "test/kind/stack.yaml"), "utf8"), {
    FIXTURES_IMAGE: `agentgateway-portal-kind-fixtures:${fixturesTag}`,
    PROXY_TAG: `v${version}`,
    PROXY_DIGEST: digests.proxy,
  });
  await writeFile(join(work, "stack.yaml"), stack);
  await kubectl("apply", "--server-side", "--force-conflicts", "-f", join(work, "stack.yaml"));

  say(`installing the agentgateway controller ${version}`);
  await helm(
    "upgrade",
    "--install",
    "agentgateway",
    `${CHARTS}/agentgateway`,
    "--version",
    `v${version}`,
    "--namespace",
    "agentgateway-system",
    "--set-string",
    `controller.image.tag=v${version}@${digests.controller}`,
    "--set-string",
    "podSecurityContext.seccompProfile.type=RuntimeDefault",
    "--set-string",
    "resources.limits.memory=512Mi",
    "--wait",
    "--timeout",
    "5m",
  );

  for (const [namespace, name] of [
    ["agp-fixtures", "postgres"],
    ["agp-fixtures", "fixtures"],
    ["ai-gateway", "valkey"],
    ["ai-gateway", "ratelimit"],
  ]) {
    await kubectl("rollout", "status", "--namespace", namespace, `deployment/${name}`, "--timeout", "300s");
  }
  await kubectl(
    "wait",
    "--namespace",
    "ai-gateway",
    "--for=condition=Programmed",
    "gateway/agentgateway",
    "--timeout",
    "300s",
  );
  await kubectl("rollout", "status", "--namespace", "ai-gateway", "deployment/agentgateway", "--timeout", "300s");

  say("installing the portal");
  await writeFile(join(work, "database-url"), DATABASE_URL);
  await writeFile(join(work, "client-secret"), await clientSecret());
  for (const [name, key, file] of [
    ["portal-database", "url", "database-url"],
    ["portal-oidc", "client-secret", "client-secret"],
  ]) {
    const manifest = await kubectl(
      "create",
      "secret",
      "generic",
      name,
      "--namespace",
      "agentgateway-portal",
      `--from-file=${key}=${join(work, file)}`,
      "--dry-run=client",
      "--output=yaml",
    );
    await writeFile(join(work, `${name}.yaml`), manifest);
    await kubectl("apply", "--server-side", "--force-conflicts", "-f", join(work, `${name}.yaml`));
  }

  const slices = JSON.parse(
    await kubectl(
      "get",
      "endpointslices",
      "--namespace",
      "default",
      "--selector",
      "kubernetes.io/service-name=kubernetes",
      "--output",
      "json",
    ),
  ) as { items: { endpoints: { addresses: string[] }[] }[] };
  const cidrs = slices.items.flatMap((s) => s.endpoints.flatMap((e) => e.addresses.map((a) => `${a}/32`)));
  const portalValues = render(await readFile(join(root, "test/kind/portal-values.yaml"), "utf8"), {
    PORTAL_TAG: portalTag,
    PORTAL_PORT: String(portalPort),
    API_SERVER_CIDRS: JSON.stringify(cidrs),
  });
  await writeFile(join(work, "portal-values.yaml"), portalValues);
  await helm(
    "upgrade",
    "--install",
    "agentgateway-portal",
    join(root, "charts/agentgateway-portal"),
    "--namespace",
    "agentgateway-portal",
    "--values",
    join(work, "portal-values.yaml"),
    "--wait",
    "--timeout",
    "5m",
  );
}

async function clientSecret(): Promise<string> {
  const source = await readFile(join(root, "internal/oidctest/oidctest.go"), "utf8");
  const value = source.match(/ClientSecret\s*=\s*"([^"]+)"/)?.[1];
  if (!value) throw new Error("internal/oidctest/oidctest.go: no ClientSecret");
  return value;
}

async function forward(namespace: string, service: string, port: number, local: number): Promise<string> {
  const child = spawn(
    "kubectl",
    [
      "--kubeconfig",
      kubeconfig,
      "port-forward",
      "--namespace",
      namespace,
      "--address",
      "127.0.0.1",
      `service/${service}`,
      `${local}:${port}`,
    ],
    { env, stdio: "ignore" },
  );
  forwards.push(child);
  const base = `http://127.0.0.1:${local}`;
  for (let i = 0; i < 60; i++) {
    try {
      await fetch(base, { signal: AbortSignal.timeout(1000) });
      return base;
    } catch {
      await sleep(500);
    }
  }
  throw new Error(`port-forward to ${namespace}/${service}:${port} did not answer on ${base}`);
}

class Portal {
  cookies = new Map<string, string>();
  constructor(
    readonly base: string,
    readonly issuer: string,
  ) {}

  private keep(response: Response) {
    for (const line of response.headers.getSetCookie()) {
      const [pair] = line.split(";");
      const at = pair.indexOf("=");
      this.cookies.set(pair.slice(0, at), pair.slice(at + 1));
    }
  }

  private cookie(): string {
    return [...this.cookies].map(([k, v]) => `${k}=${v}`).join("; ");
  }

  async signIn(user: string) {
    const login = await fetch(`${this.base}/auth/login`, { redirect: "manual" });
    this.keep(login);
    const authorize = new URL(login.headers.get("location") ?? "");
    const local = new URL(`${this.issuer}${authorize.pathname}${authorize.search}`);
    local.searchParams.set("login_hint", user);
    const granted = await fetch(local, { redirect: "manual" });
    const callback = granted.headers.get("location");
    if (granted.status !== 302 || !callback) throw new Error(`issuer answered ${granted.status}`);
    const done = await fetch(callback, { redirect: "manual", headers: { cookie: this.cookie() } });
    this.keep(done);
    if (done.status !== 302 || !this.cookies.get("agp_session")) {
      throw new Error(`callback answered ${done.status}: ${await done.text()}`);
    }
  }

  async call(method: string, path: string, body?: unknown): Promise<{ status: number; text: string }> {
    const response = await fetch(`${this.base}/api/v1${path}`, {
      method,
      headers: {
        cookie: this.cookie(),
        origin: this.base,
        "x-portal-request": "1",
        "content-type": "application/json",
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    return { status: response.status, text: await response.text() };
  }

  async createKey(name: string, models: string[], budget: string): Promise<string> {
    const expires = new Date(Date.now() + 30 * 86400_000).toISOString().slice(0, 10);
    const res = await this.call("POST", "/keys", {
      name,
      purpose: "kind end-to-end test",
      cost_center: "CC-E2E",
      models,
      monthly_budget: budget,
      expires,
    });
    if (res.status !== 201) throw new Error(`POST /keys ${name}: ${res.status} ${res.text}`);
    return (JSON.parse(res.text) as { secret: string }).secret;
  }
}

async function chat(
  gateway: string,
  key: string,
  model: string,
  prefix = "",
): Promise<{ status: number; text: string }> {
  const response = await fetch(`${gateway}${prefix}/v1/chat/completions`, {
    method: "POST",
    headers: { authorization: `Bearer ${key}`, "content-type": "application/json", "user-agent": "kind-e2e/1" },
    body: JSON.stringify({ model, messages: [{ role: "user", content: "hello" }] }),
  });
  return { status: response.status, text: await response.text() };
}

async function until(
  call: () => Promise<{ status: number; text: string }>,
  done: (status: number) => boolean,
  seconds: number,
): Promise<{ status: number; text: string; ms: number }> {
  const start = Date.now();
  let last = { status: 0, text: "" };
  while (Date.now() - start < seconds * 1000) {
    last = await call();
    if (done(last.status)) return { ...last, ms: Date.now() - start };
    await sleep(250);
  }
  return { ...last, ms: Date.now() - start };
}

function units(decimal: string): bigint {
  const [whole, fraction = ""] = decimal.trim().split(".");
  return BigInt(whole + fraction.padEnd(18, "0").slice(0, 18));
}

function times(decimal: string, n: number): bigint {
  return units(decimal) * BigInt(n);
}

function parseCSV(text: string): Record<string, string>[] {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') {
        field += '"';
        i++;
      } else if (c === '"') quoted = false;
      else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ",") {
      row.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = "";
    } else field += c;
  }
  if (field !== "" || row.length > 0) rows.push([...row, field]);
  const [header, ...body] = rows;
  return body.map((r) => Object.fromEntries(header.map((h, i) => [h, r[i] ?? ""])));
}

async function psql(sql: string): Promise<string[][]> {
  const out = await kubectl(
    "exec",
    "--namespace",
    "agp-fixtures",
    "deployment/postgres",
    "--",
    "psql",
    "--username",
    "postgres",
    "--no-align",
    "--tuples-only",
    "--field-separator",
    "|",
    "--command",
    sql,
  );
  return out
    .trim()
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => line.split("|"));
}

type Check = { name: string; ok: boolean; detail: string };
const results: Check[] = [];

function record(name: string, ok: boolean, detail: string) {
  results.push({ name, ok, detail });
  console.log(`${ok ? "PASS" : "FAIL"} ${name}: ${detail}`);
}

async function check(name: string, body: () => Promise<[boolean, string]>) {
  try {
    const [ok, detail] = await body();
    record(name, ok, detail);
  } catch (error) {
    record(name, false, (error as Error).message);
  }
}

async function journalRows(caller: string, model: string): Promise<string[][]> {
  return psql(
    `SELECT cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, real_model FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${caller}' AND model = '${model}'`,
  );
}

async function waitJournal(caller: string, model: string, count: number): Promise<string[][]> {
  let rows: string[][] = [];
  for (let i = 0; i < 90; i++) {
    rows = await journalRows(caller, model);
    if (rows.length >= count) return rows;
    await sleep(1000);
  }
  return rows;
}

async function checks(portal: Portal, gateway: string) {
  const run = Date.now().toString(36);
  const main = `e2e-${run}-main`;
  const expiry = `e2e-${run}-expiry`;
  const budget = `e2e-${run}-budget`;
  const price = `e2e-${run}-price`;
  let mainCalls = 0;
  let expiredKey = "";
  let budgetKey = "";

  await portal.signIn("admin1");
  const mainKey = await portal.createKey(main, ["stub-priced"], "1");

  await check("key from the portal calls a model through the gateway", async () => {
    const r = await until(
      () => chat(gateway, mainKey, "stub-priced"),
      (s) => s === 200,
      60,
    );
    if (r.status === 200) mainCalls++;
    return [r.status === 200, `HTTP ${r.status} after ${r.ms} ms`];
  });

  await check("model the key does not name is refused", async () => {
    const r = await chat(gateway, mainKey, "stub-other");
    return [r.status === 403, `HTTP ${r.status} for stub-other: ${r.text.slice(0, 200)}`];
  });

  await check("expired key generation is refused", async () => {
    const oldKey = await portal.createKey(expiry, ["stub-priced"], "1");
    expiredKey = oldKey;
    const first = await until(
      () => chat(gateway, oldKey, "stub-priced"),
      (s) => s === 200,
      30,
    );
    if (first.status !== 200) return [false, `the new key never worked: HTTP ${first.status}`];
    const rotated = await portal.call("POST", `/keys/${expiry}/rotate`, { overlap_days: 0, reason: "e2e expiry" });
    if (rotated.status !== 200) return [false, `rotate: HTTP ${rotated.status} ${rotated.text}`];
    const newKey = (JSON.parse(rotated.text) as { secret: string }).secret;
    const refused = await until(
      () => chat(gateway, oldKey, "stub-priced"),
      (s) => s !== 200,
      30,
    );
    const fresh = await until(
      () => chat(gateway, newKey, "stub-priced"),
      (s) => s === 200,
      30,
    );
    return [
      (refused.status === 401 || refused.status === 403) && fresh.status === 200,
      `old generation HTTP ${refused.status} ${refused.ms} ms after the rotation (${refused.text.slice(0, 120)}); new generation HTTP ${fresh.status}`,
    ];
  });

  await check("budget limitOverride answers 429 after the limit", async () => {
    const key = await portal.createKey(budget, ["stub-priced"], BUDGET);
    budgetKey = key;
    const allowed = Number((units(BUDGET) + units(PRICED.total) - 1n) / units(PRICED.total));
    const first = await until(
      () => chat(gateway, key, "stub-priced"),
      (s) => s === 200,
      30,
    );
    if (first.status !== 200) return [false, `the key never worked: HTTP ${first.status}`];
    const statuses = [first.status];
    while (statuses.length < allowed + 4 && statuses.at(-1) === 200) {
      await sleep(500);
      statuses.push((await chat(gateway, key, "stub-priced")).status);
    }
    const passed = statuses.filter((s) => s === 200).length;
    const ok = statuses.at(-1) === 429 && passed >= allowed && passed <= allowed + 1;
    return [
      ok,
      `budget €${BUDGET} at €${PRICED.total} per call: ${passed} calls with 200, then HTTP ${statuses.at(-1)} (statuses ${statuses.join(",")})`,
    ];
  });

  await check("route policy that allows everything cannot widen the key policy", async () => {
    const control = await until(
      () => chat(gateway, mainKey, "stub-priced", "/widening"),
      (s) => s === 200,
      60,
    );
    if (control.status === 200) mainCalls++;
    const expired = await chat(gateway, expiredKey, "stub-priced", "/widening");
    const other = await chat(gateway, mainKey, "stub-other", "/widening");
    const over = await chat(gateway, budgetKey, "stub-priced", "/widening");
    return [
      control.status === 200 && expired.status === 403 && other.status === 403 && over.status === 429,
      `through the HTTPRoute with an Allow-all rule and a rate limit of its own: allowed model HTTP ${control.status}, expired generation HTTP ${expired.status}, model the key does not name HTTP ${other.status}, key over budget HTTP ${over.status}`,
    ];
  });

  const priceKey = await portal.createKey(price, ["stub-free", "stub-unpriced"], "1");
  const unpricedBudget = `e2e-${run}-unpriced`;
  let freeCalls = 0;
  let unpricedCalls = 0;

  await check("model with price 0 is accepted", async () => {
    const r = await until(
      () => chat(gateway, priceKey, "stub-free"),
      (s) => s === 200,
      30,
    );
    if (r.status === 200) freeCalls++;
    return [r.status === 200, `HTTP ${r.status}`];
  });

  await check("model without a price works and does not count on the budget", async () => {
    const key = await portal.createKey(unpricedBudget, ["stub-unpriced", "stub-priced"], "0.00001");
    const first = await until(
      () => chat(gateway, key, "stub-unpriced"),
      (s) => s === 200,
      30,
    );
    const statuses = [first.status];
    for (let i = 0; i < 3 && statuses.at(-1) === 200; i++) {
      await sleep(500);
      statuses.push((await chat(gateway, key, "stub-unpriced")).status);
    }
    unpricedCalls = statuses.filter((s) => s === 200).length;
    const priced = await chat(gateway, key, "stub-priced");
    await sleep(500);
    const over = await chat(gateway, key, "stub-priced");
    return [
      statuses.every((s) => s === 200) && priced.status === 200 && over.status === 429,
      `budget €0.00001: unpriced calls ${statuses.join(",")}, then priced calls ${priced.status}, ${over.status}`,
    ];
  });

  await check("access log reaches the journal with the cost per direction", async () => {
    const rows = await waitJournal(main, "stub-priced", mainCalls);
    if (rows.length !== mainCalls) return [false, `${rows.length} journal rows for ${main}, expected ${mainCalls}`];
    const expected = [
      PRICED.total,
      PRICED.input,
      PRICED.output,
      PRICED.cacheRead,
      PRICED.cacheWrite,
      String(TOKENS.input),
      String(TOKENS.output),
      String(TOKENS.cacheRead),
      String(TOKENS.cacheWrite),
    ];
    for (const row of rows) {
      const bad = expected.findIndex((value, i) => units(row[i]) !== units(value));
      if (bad >= 0) return [false, `row ${row.join("|")} differs from ${expected.join("|")} at column ${bad + 1}`];
    }
    return [
      true,
      `${rows.length} row(s): cost ${rows[0][0]} = input ${rows[0][1]} + output ${rows[0][2]} + cache read ${rows[0][3]} + cache write ${rows[0][4]}; tokens ${rows[0].slice(5, 9).join("/")}`,
    ];
  });

  await check("free model is recorded with 0 € in the journal", async () => {
    const rows = await waitJournal(price, "stub-free", freeCalls);
    const zero = rows.every((row) => row.slice(0, 5).every((v) => units(v) === 0n));
    const marked = await psql(
      `SELECT count(*) FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${price}' AND unpriced`,
    );
    return [
      rows.length === freeCalls && freeCalls > 0 && zero && marked[0]?.[0] === "0",
      `${rows.length} row(s) for stub-free with cost ${rows.map((r) => r[0]).join(",")}; ${marked[0]?.[0]} marked unpriced`,
    ];
  });

  await check("unpriced model is recorded with 0 € marked unpriced", async () => {
    const rows = await waitJournal(unpricedBudget, "stub-unpriced", unpricedCalls);
    const zero = rows.every((row) => row.slice(0, 5).every((v) => units(v) === 0n));
    const marked = await psql(
      `SELECT count(*) FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${unpricedBudget}' AND model = 'stub-unpriced' AND unpriced`,
    );
    return [
      rows.length === unpricedCalls && unpricedCalls > 0 && zero && marked[0]?.[0] === String(unpricedCalls),
      `${rows.length} row(s) for stub-unpriced with cost ${rows.map((r) => r[0]).join(",")}; ${marked[0]?.[0]} marked unpriced`,
    ];
  });

  await check("journal row reaches the FOCUS 1.5 export", async () => {
    const day = (offset: number) => new Date(Date.now() + offset * 86400_000).toISOString().slice(0, 10);
    const res = await portal.call("GET", `/focus?from=${day(-1)}&to=${day(1)}&format=csv&version=1.5`);
    if (res.status !== 200) return [false, `GET /focus: HTTP ${res.status} ${res.text.slice(0, 200)}`];
    const rows = parseCSV(res.text).filter(
      (r) => r.PrincipalId === `virtual_key:${main}` && r.SkuId.startsWith("stub-priced/"),
    );
    const want: Record<string, [string, number, string, string | undefined]> = {
      "stub-priced/input": [PRICED.input, TOKENS.input - TOKENS.cacheRead - TOKENS.cacheWrite, "Input", "Uncached"],
      "stub-priced/output": [PRICED.output, TOKENS.output, "Output", undefined],
      "stub-priced/input-cache-read": [PRICED.cacheRead, TOKENS.cacheRead, "Input", "Read"],
      "stub-priced/input-cache-write": [PRICED.cacheWrite, TOKENS.cacheWrite, "Input", "Write"],
    };
    const problems: string[] = [];
    for (const [sku, [cost, tokens, direction, cache]] of Object.entries(want)) {
      const row = rows.find((r) => r.SkuId === sku);
      if (!row) {
        problems.push(`no row ${sku}`);
        continue;
      }
      const details = JSON.parse(row.SkuPriceDetails) as Record<string, string>;
      if (units(row.BilledCost) !== times(cost, mainCalls)) problems.push(`${sku} BilledCost ${row.BilledCost}`);
      if (Number(row.ConsumedQuantity) !== tokens * mainCalls) problems.push(`${sku} quantity ${row.ConsumedQuantity}`);
      if (details.TokenDirection !== direction || details.TokenCacheAction !== cache) {
        problems.push(`${sku} SkuPriceDetails ${row.SkuPriceDetails}`);
      }
    }
    return [
      problems.length === 0 && rows.length === 4,
      problems.length > 0
        ? problems.join("; ")
        : `${rows.length} rows for ${main}: ${rows.map((r) => `${r.SkuId} ${r.BilledCost}`).join(", ")}`,
    ];
  });

  await check("revoked key gets 401 within seconds", async () => {
    const res = await portal.call("POST", `/keys/${main}/revoke`, { reason: "e2e revoke", confirm_name: main });
    if (res.status !== 200) return [false, `revoke: HTTP ${res.status} ${res.text}`];
    const r = await until(
      () => chat(gateway, mainKey, "stub-priced"),
      (s) => s === 401,
      10,
    );
    return [r.status === 401, `HTTP ${r.status} ${r.ms} ms after the revoke`];
  });
}

async function collectLogs() {
  await rm(logs, { recursive: true, force: true });
  await mkdir(logs, { recursive: true });
  const dumps: [string, string[]][] = [
    ["pods.txt", ["get", "pods", "--all-namespaces", "--output", "wide"]],
    ["events.txt", ["get", "events", "--all-namespaces", "--sort-by", ".lastTimestamp"]],
    [
      "agentgateway.yaml",
      ["get", "gateways,agentgatewaypolicies,agentgatewaymodels", "--all-namespaces", "--output", "yaml"],
    ],
    ["secrets.txt", ["get", "secrets,configmaps", "--namespace", "ai-gateway", "--show-labels"]],
  ];
  const selectors: [string, string, string][] = [
    ["portal", "agentgateway-portal", "app.kubernetes.io/name=agentgateway-portal"],
    ["proxy", "ai-gateway", "gateway.networking.k8s.io/gateway-name=agentgateway"],
    ["ratelimit", "ai-gateway", "app.kubernetes.io/name=ratelimit"],
    ["fixtures", "agp-fixtures", "app.kubernetes.io/name=fixtures"],
    ["postgres", "agp-fixtures", "app.kubernetes.io/name=postgres"],
    ["controller", "agentgateway-system", "app.kubernetes.io/name=agentgateway"],
  ];
  for (const [file, namespace, selector] of selectors) {
    dumps.push([
      `${file}.log`,
      ["logs", "--namespace", namespace, "--selector", selector, "--all-containers", "--prefix", "--tail", "-1"],
    ]);
  }
  for (const [file, args] of dumps) {
    const result = await run("kubectl", ["--kubeconfig", kubeconfig, ...args]);
    await writeFile(join(logs, file), result.output);
  }
  say(`wrote the cluster's state and logs to ${logs}`);
}

async function cleanup() {
  for (const child of forwards) child.kill();
  if (values.keep) {
    say(`kept the cluster ${cluster}; kubeconfig ${kubeconfig}`);
    return;
  }
  say(`deleting the kind cluster ${cluster}`);
  await run("kind", ["delete", "cluster", "--name", cluster, "--kubeconfig", kubeconfig]);
  await rm(work, { recursive: true, force: true });
}

async function main(): Promise<number> {
  const started = Date.now();
  let failed = false;
  try {
    const [, fixturesTag, portalTag] = await Promise.all([
      clusterUp(),
      buildImage("agentgateway-portal-kind-fixtures", "test/kind/Dockerfile"),
      buildImage("agentgateway-portal", "Dockerfile"),
    ]);
    say("loading the images into kind");
    await loadImage(`agentgateway-portal-kind-fixtures:${fixturesTag}`);
    await loadImage(`agentgateway-portal:${portalTag}`);
    const portalPort = await freePort();
    await install(fixturesTag, portalTag, portalPort);
    const portalURL = await forward("agentgateway-portal", "agentgateway-portal", 8080, portalPort);
    const gateway = await forward("ai-gateway", "agentgateway", 8080, await freePort());
    const issuer = await forward("agp-fixtures", "fixtures", 8080, await freePort());
    say(`running the checks against agentgateway ${version}`);
    await checks(new Portal(portalURL, issuer), gateway);
    failed = results.some((r) => !r.ok);
  } catch (error) {
    console.log(`FAIL setup: ${(error as Error).message}`);
    failed = true;
  }
  try {
    if (failed) await collectLogs();
  } finally {
    await cleanup();
  }
  const passed = results.filter((r) => r.ok).length;
  console.log(
    `${failed ? "FAILED" : "PASSED"}: agentgateway ${version}, ${passed} of ${results.length} checks passed in ${Math.round((Date.now() - started) / 1000)} s`,
  );
  return failed ? 1 : 0;
}

if (values.help) {
  console.log(HELP);
} else if (!(version in VERSIONS)) {
  console.error(`unsupported agentgateway version ${version}\n\n${HELP}`);
  process.exitCode = 2;
} else {
  process.on("SIGINT", () => {
    cleanup().finally(() => process.exit(130));
  });
  process.exitCode = await main();
}
