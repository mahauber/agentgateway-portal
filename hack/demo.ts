import { randomBytes } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { chat, freePort, Kind, NEWEST, Portal, portalClient, root, settle, sleep, until, VERSIONS } from "./kind.ts";
import {
  createReader,
  importAssets,
  installSuperset,
  SUPERSET,
  SUPERSET_DUMPS,
  Superset,
  supersetRedirectURI,
} from "./superset-kind.ts";

const CLUSTER = "agp-demo";
const PORTAL_PORT = 31080;
const ISSUER_PORT = 31081;
const GATEWAY_PORT = 31082;
const SUPERSET_PORT = 31083;
const ISSUER_HOST = "issuer.localtest.me";
const PORTAL_URL = `http://localhost:${PORTAL_PORT}`;
const ISSUER_URL = `http://${ISSUER_HOST}:${ISSUER_PORT}`;
const GATEWAY_URL = `http://localhost:${GATEWAY_PORT}`;
const SUPERSET_URL = `http://localhost:${SUPERSET_PORT}`;
const CLIENT_ID = "agentgateway-portal";

const ALERT_CHANNELS = ["search-team", "service-desk"];
const ALERT_URL = "http://alert-receiver.agp-fixtures.svc.cluster.local/hook";
const ROTATION_DUE_KEY = "team-search";

type DemoKey = {
  name: string;
  purpose: string;
  cost_center: string;
  models: string[];
  monthly_budget: string;
  owner?: { kind: "person" | "group"; email?: string; group?: string; name?: string };
  metadata: Record<string, string>;
  alerts?: { channel: string };
  rotation_interval_days?: number;
  client: string;
  calls: [string, number][];
};

const KEYS: DemoKey[] = [
  {
    name: "team-search",
    purpose: "Re-ranking of intranet search results",
    cost_center: "CC-4100",
    models: ["chat-large", "chat-small"],
    monthly_budget: "25",
    owner: { kind: "group", group: "employee", email: "search-team@example.org", name: "Search team" },
    metadata: { project: "intranet-search", environment: "production" },
    alerts: { channel: "search-team" },
    rotation_interval_days: 30,
    client: "search-reranker/2.4",
    calls: [
      ["chat-small", 30],
      ["chat-large", 8],
    ],
  },
  {
    name: "ci-nightly",
    purpose: "Nightly code review of the main branch",
    cost_center: "CC-4200",
    models: ["code-medium"],
    monthly_budget: "10",
    metadata: { project: "platform-ci", environment: "ci" },
    rotation_interval_days: 90,
    client: "ci-runner/1.12",
    calls: [["code-medium", 12]],
  },
  {
    name: "support-triage",
    purpose: "Ticket triage in the service desk",
    cost_center: "CC-4300",
    models: ["chat-large"],
    monthly_budget: "1",
    owner: { kind: "person", email: "employee1@example.org", name: "employee1" },
    metadata: { project: "service-desk", environment: "production" },
    alerts: { channel: "service-desk" },
    client: "triage-bot/0.9",
    calls: [["chat-large", 50]],
  },
  {
    name: "catalog-labelling",
    purpose: "One-off labelling of the product catalogue",
    cost_center: "CC-4100",
    models: ["chat-small", "chat-large"],
    monthly_budget: "5",
    metadata: { project: "catalogue", environment: "staging" },
    client: "labeller/1.0",
    calls: [
      ["chat-small", 20],
      ["chat-large", 4],
    ],
  },
  {
    name: "bi-notebooks",
    purpose: "SQL drafts in the BI team's notebooks",
    cost_center: "CC-4500",
    models: ["chat-small", "code-medium", "chat-preview"],
    monthly_budget: "15",
    metadata: { project: "bi-notebooks", environment: "development" },
    client: "notebook/3.1",
    calls: [
      ["code-medium", 8],
      ["chat-small", 6],
      ["chat-preview", 5],
    ],
  },
];

type DemoCaller = {
  kind: "person" | "machine";
  subject: string;
  name: string;
  cost_center?: string;
  client: string;
  calls: [string, number][];
};

const CALLERS: DemoCaller[] = [
  {
    kind: "person",
    subject: "0b6f3c1e-admin1",
    name: "admin1",
    cost_center: "CC-4100",
    client: "chat-ui/2.1",
    calls: [
      ["chat-small", 10],
      ["chat-large", 6],
    ],
  },
  {
    kind: "person",
    subject: "9c4e1f20-employee1",
    name: "employee1",
    cost_center: "CC-4300",
    client: "chat-ui/2.1",
    calls: [
      ["chat-small", 14],
      ["code-medium", 4],
    ],
  },
  {
    kind: "person",
    subject: "5d2a9e47-admin2",
    name: "admin2",
    client: "ide-plugin/1.4",
    calls: [["code-medium", 9]],
  },
  {
    kind: "person",
    subject: "3e8b5a12-employee2",
    name: "employee2",
    cost_center: "CC-4200",
    client: "ide-plugin/1.4",
    calls: [
      ["code-medium", 16],
      ["chat-large", 3],
    ],
  },
  {
    kind: "person",
    subject: "7f1d6c34-employee3",
    name: "employee3",
    cost_center: "CC-4500",
    client: "chat-ui/2.1",
    calls: [["chat-small", 8]],
  },
  {
    kind: "machine",
    subject: "a2c94e6b-report-builder",
    name: "service-account-report-builder",
    cost_center: "CC-4500",
    client: "report-builder/2.0",
    calls: [["chat-large", 12]],
  },
  {
    kind: "machine",
    subject: "c5f07b18-invoice-reader",
    name: "service-account-invoice-reader",
    cost_center: "CC-4300",
    client: "invoice-reader/1.3",
    calls: [["chat-small", 20]],
  },
];

const HELP = `Usage: bun run hack/demo.ts [--release <version>] [--agentgateway-version <version>] [--superset]
       bun run hack/demo.ts --down

Brings up the demo on the kind cluster ${CLUSTER}, with a kubeconfig file of its own under the system's
temporary folder; never reads or changes any other kubeconfig or cluster. Creates the cluster with the
host ports ${PORTAL_PORT}, ${ISSUER_PORT}, ${GATEWAY_PORT} and ${SUPERSET_PORT} on 127.0.0.1, or reuses it when it exists, and
keeps it. Installs the same stack as hack/test-kind.ts (agentgateway at the given version, default ${NEWEST};
supported: ${Object.keys(VERSIONS).join(", ")}), three demo models with prices and one without, and the portal: by
default from the working tree; with --release, the published chart and image of that release (such as
0.1.0), verified with cosign first. Makes pods resolve ${ISSUER_HOST} to the test OpenID provider,
so that one issuer URL works in the browser and in the portal. Defines two alert channels that point at
an address that does not exist. On a new cluster, signs in as admin1 and seeds keys with owners,
metadata and alert channels, an edit, a rotation, a revocation, a due rotation and model calls through
the gateway, and calls of people and applications straight to the journal, then prints the URLs.
With --superset it also installs Superset as hack/test-kind.ts --superset does, with the role focus_reader
and the dashboard of superset/assets, publishes it on port ${SUPERSET_PORT} and checks that every chart has rows.
--down deletes the cluster ${CLUSTER} and nothing else.
Needs Docker and public DNS for localtest.me; kind, kubectl, helm and cosign come from mise.`;

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    "agentgateway-version": { type: "string", default: NEWEST },
    release: { type: "string" },
    superset: { type: "boolean", default: false },
    down: { type: "boolean", default: false },
    help: { type: "boolean", short: "h", default: false },
  },
  strict: true,
});

const version = values["agentgateway-version"];
const kind = new Kind(CLUSTER, "demo");
const ports = [PORTAL_PORT, ISSUER_PORT, GATEWAY_PORT, SUPERSET_PORT];
const needed = values.superset ? ports : ports.filter((port) => port !== SUPERSET_PORT);

async function clusterConfig(): Promise<string> {
  const base = (await readFile(join(root, "test/kind/cluster.yaml"), "utf8")).trimEnd();
  const mappings = ports.flatMap((port) => [
    `      - containerPort: ${port}`,
    `        hostPort: ${port}`,
    "        listenAddress: 127.0.0.1",
  ]);
  return `${base}\n    extraPortMappings:\n${mappings.join("\n")}\n`;
}

async function hostPortsFree() {
  for (const port of ports) {
    try {
      await freePort(port);
    } catch {
      throw new Error(`port ${port} on 127.0.0.1 is in use; the demo needs ${ports.join(", ")}`);
    }
  }
}

async function hostPortsMapped() {
  const mapped = await kind.must(["docker", "port", `${CLUSTER}-control-plane`]);
  for (const port of needed) {
    if (!mapped.includes(`${port}/tcp -> 127.0.0.1:${port}`)) {
      throw new Error(`the cluster ${CLUSTER} does not map port ${port}; remove it with mise run demo:down`);
    }
  }
}

async function issuerDNS() {
  const rule = `    rewrite name exact ${ISSUER_HOST} issuer.agp-fixtures.svc.cluster.local`;
  const corefile = await kind.kubectl(
    "get",
    "configmap",
    "coredns",
    "--namespace",
    "kube-system",
    "--output",
    "jsonpath={.data.Corefile}",
  );
  if (corefile.includes(rule)) return;
  if (!corefile.includes(".:53 {")) throw new Error("no '.:53 {' block in the Corefile of kube-system/coredns");
  kind.say(`making pods resolve ${ISSUER_HOST} to the test OpenID provider`);
  const file = join(kind.work, "Corefile");
  await writeFile(file, corefile.replace(".:53 {", `.:53 {\n${rule}`));
  const manifest = await kind.kubectl(
    "create",
    "configmap",
    "coredns",
    "--namespace",
    "kube-system",
    `--from-file=Corefile=${file}`,
    "--dry-run=client",
    "--output=yaml",
  );
  await writeFile(join(kind.work, "coredns.yaml"), manifest);
  await kind.kubectl("apply", "--server-side", "--force-conflicts", "-f", join(kind.work, "coredns.yaml"));
  await kind.kubectl("rollout", "restart", "--namespace", "kube-system", "deployment/coredns");
  await kind.kubectl("rollout", "status", "--namespace", "kube-system", "deployment/coredns", "--timeout", "120s");
}

async function calls(key: string, model: string, count: number, client: string) {
  const first = await until(
    () => chat(GATEWAY_URL, key, model, { userAgent: client }),
    (s) => s === 200,
    60,
  );
  if (first.status !== 200) throw new Error(`${model}: HTTP ${first.status} ${first.text.slice(0, 200)}`);
  for (let i = 1; i < count; i++) {
    const r = await chat(GATEWAY_URL, key, model, { userAgent: client });
    if (r.status !== 200) throw new Error(`${model}: HTTP ${r.status} ${r.text.slice(0, 200)}`);
  }
}

async function seed(portal: Portal): Promise<number> {
  let total = 0;
  for (const key of KEYS) {
    kind.say(`issuing ${key.name} and calling ${key.calls.map(([m, n]) => `${m} ${n}x`).join(", ")}`);
    const { client, calls: planned, ...body } = key;
    const secret = await portal.createKey({ ...body, days: 90 });
    for (const [model, count] of planned) {
      await calls(secret, model, count, client);
      total += count;
    }
  }

  kind.say("raising the budget of team-search");
  const current = await portal.call("GET", "/keys/team-search");
  if (current.status !== 200) throw new Error(`GET /keys/team-search: ${current.status} ${current.text}`);
  const { resource_version } = (JSON.parse(current.text) as { key: { resource_version: string } }).key;
  const edited = await portal.call(
    "PATCH",
    "/keys/team-search",
    { monthly_budget: "40", reason: "More traffic since the intranet relaunch" },
    { "if-match": `"${resource_version}"` },
  );
  if (edited.status !== 200) throw new Error(`PATCH /keys/team-search: ${edited.status} ${edited.text}`);

  kind.say("rotating ci-nightly with seven days of overlap");
  const rotated = await portal.call("POST", "/keys/ci-nightly/rotate", {
    overlap_days: 7,
    reason: "Scheduled quarterly rotation",
  });
  if (rotated.status !== 200) throw new Error(`rotate ci-nightly: ${rotated.status} ${rotated.text}`);
  await calls((JSON.parse(rotated.text) as { secret: string }).secret, "code-medium", 8, "ci-runner/1.12");
  total += 8;

  kind.say("revoking catalog-labelling");
  const revoked = await portal.call("POST", "/keys/catalog-labelling/revoke", {
    reason: "Labelling project finished",
    confirm_name: "catalog-labelling",
  });
  if (revoked.status !== 200) throw new Error(`revoke catalog-labelling: ${revoked.status} ${revoked.text}`);

  await backdate(ROTATION_DUE_KEY, 35);
  return total;
}

async function backdate(name: string, days: number) {
  kind.say(`moving the issue time of ${name} ${days} days back, so that its rotation is due`);
  const list = JSON.parse(
    await kind.kubectl(
      "get",
      "secrets",
      "--namespace",
      "ai-gateway",
      "--selector",
      `agentgateway-portal.dev/name=${name}`,
      "--output",
      "json",
    ),
  ) as { items: { metadata: { name: string; labels: Record<string, string> }; data: Record<string, string> }[] };
  const newest = list.items.sort(
    (a, b) =>
      Number(b.metadata.labels["agentgateway-portal.dev/generation"]) -
      Number(a.metadata.labels["agentgateway-portal.dev/generation"]),
  )[0];
  if (!newest) throw new Error(`no Secret of the key ${name}`);
  const entry = JSON.parse(Buffer.from(newest.data[name], "base64").toString()) as { metadata: { issued: string } };
  entry.metadata.issued = new Date(Date.now() - days * 86400_000).toISOString().replace(/\.\d+Z$/, "Z");
  const patch = { data: { [name]: Buffer.from(JSON.stringify(entry)).toString("base64") } };
  await kind.kubectl(
    "patch",
    "secret",
    newest.metadata.name,
    "--namespace",
    "ai-gateway",
    "--type",
    "merge",
    "--patch",
    JSON.stringify(patch),
  );
}

async function alertChannels() {
  const secret = {
    apiVersion: "v1",
    kind: "Secret",
    metadata: { name: "demo-alerts", namespace: "agentgateway-portal" },
    stringData: { url: ALERT_URL, "signing-key": randomBytes(32).toString("hex") },
  };
  await kind.must(
    ["kubectl", "--kubeconfig", kind.kubeconfig, "apply", "--server-side", "--force-conflicts", "-f", "-"],
    JSON.stringify(secret),
  );
}

function alertValues(): string {
  const ref = (key: string) => ({ secretKeyRef: { name: "demo-alerts", key } });
  return JSON.stringify({
    alerts: {
      channels: ALERT_CHANNELS.map((name) => ({
        name,
        type: "webhook",
        url: ref("url"),
        signingKey: ref("signing-key"),
      })),
    },
  });
}

async function waitJournal(count: number) {
  kind.say(`waiting for ${count} calls in the journal`);
  let rows = 0;
  for (let i = 0; i < 120; i++) {
    rows = Number((await kind.psql("SELECT count(*) FROM journal_event"))[0][0]);
    if (rows >= count) return;
    await sleep(1000);
  }
  throw new Error(`${rows} of ${count} calls reached the journal`);
}

type Call = { cost: string[] | null; tokens: number[] };

const COST_ATTRIBUTES = [
  "agw.ai.usage.cost.total",
  "agw.ai.usage.cost.output",
  "agw.ai.usage.cost.cache_read",
  "agw.ai.usage.cost.cache_write",
];
const TOKEN_ATTRIBUTES = [
  "gen_ai.usage.input_tokens",
  "gen_ai.usage.output_tokens",
  "gen_ai.usage.cache_read.input_tokens",
  "gen_ai.usage.cache_creation.input_tokens",
];

function varint(value: number | bigint): number[] {
  let n = BigInt(value);
  const out: number[] = [];
  while (n >= 0x80n) {
    out.push(Number(n & 0x7fn) | 0x80);
    n >>= 7n;
  }
  out.push(Number(n));
  return out;
}

function message(field: number, body: ArrayLike<number>): number[] {
  return [...varint((field << 3) | 2), ...varint(body.length), ...Array.from(body)];
}

function attribute(key: string, value: string | number): number[] {
  const any =
    typeof value === "number" ? [...varint(3 << 3), ...varint(value)] : message(1, new TextEncoder().encode(value));
  return message(6, [...message(1, new TextEncoder().encode(key)), ...message(2, any)]);
}

function logRecord(at: Date, attributes: Record<string, string | number>): number[] {
  const time = new Uint8Array(8);
  new DataView(time.buffer).setBigUint64(0, BigInt(at.getTime()) * 1_000_000n, true);
  return [
    ...varint((1 << 3) | 1),
    ...time,
    ...Object.entries(attributes).flatMap(([key, value]) => attribute(key, value)),
    ...message(9, randomBytes(16)),
    ...message(10, randomBytes(8)),
  ];
}

async function history(): Promise<number> {
  const rows = await kind.psql(
    "SELECT DISTINCT ON (model) model, unpriced, cost_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens FROM journal_event WHERE caller_kind = 'virtual_key' ORDER BY model, occurred_at DESC",
  );
  const priced = new Map<string, Call>(
    rows.map(([model, unpriced, ...rest]) => [
      model,
      { cost: unpriced === "t" ? null : rest.slice(0, 4), tokens: rest.slice(4).map(Number) },
    ]),
  );
  const now = new Date();
  const thisMonth = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1);
  const previousMonth = Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1);
  const previousDays = Math.round((thisMonth - previousMonth) / 86400_000);
  const daysBeforeToday = Math.floor((now.getTime() - thisMonth) / 86400_000);
  const records: number[][] = [];
  const add = (
    k: number,
    calls: [string, number][],
    attributes: Record<string, string | number>,
    start: number,
    days: number,
  ) => {
    calls.forEach(([model, count], m) => {
      const call = priced.get(model);
      if (!call) throw new Error(`no journal row of ${model} to copy its price from`);
      const cost = call.cost;
      for (let day = 0; day < days; day++) {
        const midnight = start + day * 86400_000;
        const weekday = new Date(midnight).getUTCDay();
        const perDay = Math.max(1, Math.round(count / 8)) + ((day * 7 + k * 5 + m * 3) % 3) - 1;
        const n = weekday === 0 || weekday === 6 ? Math.floor(perDay / 3) : perDay;
        for (let i = 0; i < n; i++) {
          const at = new Date(midnight + (8 + ((i * 37 + k * 11) % 10)) * 3600_000 + (i * 7 + m) * 60_000);
          records.push(
            logRecord(at, {
              "gen_ai.request.model": model,
              ...(cost ? Object.fromEntries(COST_ATTRIBUTES.map((name, j) => [name, cost[j]])) : {}),
              ...Object.fromEntries(TOKEN_ATTRIBUTES.map((name, j) => [name, call.tokens[j]])),
              "http.response.status_code": 200,
              ...attributes,
            }),
          );
        }
      }
    });
  };
  KEYS.forEach((key, k) => {
    const tags = Object.fromEntries(
      Object.entries(key.metadata).map(([name, value]) => [`portal.tags.${name}`, value]),
    );
    add(
      k,
      key.calls,
      {
        caller_kind: "virtual_key",
        virtual_key: key.name,
        cost_center: key.cost_center,
        user_agent: key.client,
        ...tags,
      },
      previousMonth,
      previousDays,
    );
  });
  CALLERS.forEach((caller, c) => {
    const attributes = {
      caller_kind: caller.kind,
      "jwt.sub": caller.subject,
      "portal.caller_name": caller.name,
      ...(caller.cost_center ? { cost_center: caller.cost_center } : {}),
      user_agent: caller.client,
    };
    add(KEYS.length + c, caller.calls, attributes, previousMonth, previousDays);
    add(KEYS.length + c, caller.calls, attributes, thisMonth, daysBeforeToday);
  });
  kind.say(
    `sending ${records.length} calls to the journal's OTLP intake: the keys' of the previous month, and people's and applications' of this month and the previous one`,
  );
  const intake = await kind.forward("agentgateway-portal", "agentgateway-portal-otlp", 4318, await freePort());
  try {
    for (let at = 0; at < records.length; at += 1000) {
      const batch = records.slice(at, at + 1000);
      const body = Uint8Array.from(
        message(
          1,
          message(
            2,
            batch.flatMap((record) => message(2, record)),
          ),
        ),
      );
      const response = await fetch(`${intake}/v1/logs`, {
        method: "POST",
        headers: { "content-type": "application/x-protobuf" },
        body,
      });
      if (!response.ok) throw new Error(`POST /v1/logs: ${response.status} ${await response.text()}`);
    }
  } finally {
    kind.stopForwards();
  }
  return records.length;
}

async function superset() {
  await createReader(kind);
  kind.say("importing the assets of superset/assets");
  await importAssets(kind);
  await kind.applyTemplate("test/kind/demo-superset.yaml", { SUPERSET_PORT: String(SUPERSET_PORT) });
  const admin = new Superset(SUPERSET_URL, `http://127.0.0.1:${ISSUER_PORT}`);
  await until(
    async () => ({ status: (await fetch(`${SUPERSET_URL}/health`).catch(() => ({ status: 0 }))).status, text: "" }),
    (s) => s === 200,
    60,
  );
  await admin.signIn("admin1");
  const empty: string[] = [];
  for (const chart of await admin.charts()) {
    const data = await admin.chartData(chart.id);
    if (data.status !== 200)
      throw new Error(`chart ${chart.slice_name}: HTTP ${data.status} ${data.text.slice(0, 200)}`);
    kind.say(`chart ${chart.slice_name}: ${data.rows.length} row(s)`);
    if (data.rows.length === 0) empty.push(chart.slice_name);
  }
  if (empty.length > 0) throw new Error(`charts without rows: ${empty.join(", ")}`);
}

async function memory(): Promise<string> {
  const result = await kind.run("docker", [
    "stats",
    "--no-stream",
    "--format",
    "{{.MemUsage}}",
    `${CLUSTER}-control-plane`,
  ]);
  return result.code === 0 ? result.output.trim() : "unknown";
}

async function up(): Promise<number> {
  if (!(await kind.exists())) await hostPortsFree();
  const [created, fixtures, source] = await settle([
    kind.up(await clusterConfig()),
    kind.buildImage("agentgateway-portal-kind-fixtures", "test/kind/Dockerfile"),
    kind.portalSource(values.release),
  ]);
  if (!created) await hostPortsMapped();
  kind.say("loading the images into kind");
  await kind.load(fixtures);
  if (source.image) await kind.load(source.image);
  const client = portalClient(PORTAL_URL);
  client.redirectURIs.push(supersetRedirectURI(SUPERSET_URL));
  await kind.installStack(version, fixtures, ISSUER_URL, client, {
    path: "test/kind/demo.yaml",
    vars: { PORTAL_PORT: String(PORTAL_PORT), ISSUER_PORT: String(ISSUER_PORT), GATEWAY_PORT: String(GATEWAY_PORT) },
  });
  await issuerDNS();
  const installed = values.superset
    ? installSuperset(kind, ISSUER_URL, CLIENT_ID).then(
        () => undefined,
        (error: Error) => error,
      )
    : undefined;
  await alertChannels();
  await kind.installPortal(source, PORTAL_URL, ISSUER_URL, [`gateway.baseURL=${GATEWAY_URL}/v1`], alertValues);

  const portal = new Portal(PORTAL_URL, `http://127.0.0.1:${ISSUER_PORT}`);
  await until(
    async () => ({ status: (await fetch(PORTAL_URL).catch(() => ({ status: 0 }))).status, text: "" }),
    (s) => s === 200,
    60,
  );
  await portal.signIn("admin1");
  const existing = await portal.call("GET", "/keys/team-search");
  if (existing.status === 200) {
    kind.say("the demo keys exist; not seeding again");
  } else {
    const live = await seed(portal);
    await waitJournal(live);
    await waitJournal(live + (await history()));
  }
  if (installed) {
    kind.say("waiting for Superset");
    const error = await installed;
    if (error) throw error;
    await superset();
  }

  console.log(`
The demo runs on the kind cluster ${CLUSTER} (portal from ${source.describe}, agentgateway ${version}).

  Portal    ${PORTAL_URL}
            sign in as admin1 on the test provider's page, no password
            (admin2 is an admin too; employee1 is not)
  Issuer    ${ISSUER_URL}
  Gateway   ${GATEWAY_URL}/v1  (OpenAI-compatible; issue a key in the portal, then
            curl ${GATEWAY_URL}/v1/chat/completions -H "Authorization: Bearer <key>" \\
              -H 'content-type: application/json' -d '{"model":"chat-small","messages":[{"role":"user","content":"hi"}]}')
${
  values.superset
    ? `  Superset  ${SUPERSET_URL}/superset/dashboard/focus-costs/
            sign in with OIDC as admin1 (role Admin); Superset ${SUPERSET.tag.split("@")[0]}
`
    : ""
}  kubectl   kubectl --kubeconfig ${kind.kubeconfig} get pods --all-namespaces
  Memory    ${await memory()}

Remove it with: mise run demo:down
`);
  return 0;
}

async function main(): Promise<number> {
  if (values.down) {
    await mkdir(kind.work, { recursive: true });
    if (await kind.exists()) await kind.down();
    else kind.say(`there is no kind cluster ${CLUSTER}`);
    return 0;
  }
  try {
    return await up();
  } catch (error) {
    console.error(`[demo] failed: ${(error as Error).message}`);
    if (await kind.exists().catch(() => false)) {
      await kind.collectLogs(join(tmpdir(), `agp-kind-${CLUSTER}-logs`), values.superset ? SUPERSET_DUMPS : []);
      console.error(`[demo] kept the cluster ${CLUSTER}; remove it with mise run demo:down`);
    }
    return 1;
  }
}

if (values.help) {
  console.log(HELP);
} else if (!(version in VERSIONS)) {
  console.error(`unsupported agentgateway version ${version}\n\n${HELP}`);
  process.exitCode = 2;
} else {
  process.exitCode = await main();
}
