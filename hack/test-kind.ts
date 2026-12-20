import { readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { budgetChecks } from "./budgets-kind.ts";
import {
  chat,
  freePort,
  IN_CLUSTER_ISSUER,
  Kind,
  NEWEST,
  Portal,
  portalClient,
  root,
  settle,
  sleep,
  units,
  until,
  VERSIONS,
} from "./kind.ts";
import {
  createReader,
  installSuperset,
  SUPERSET,
  SUPERSET_DUMPS,
  Superset,
  supersetChecks,
  supersetRedirectURI,
} from "./superset-kind.ts";

const PRICED = { input: "0.005", output: "0.002", cacheRead: "0.0003", cacheWrite: "0.0025", total: "0.0098" };
const TOKENS = { input: 1000, output: 100, cacheRead: 300, cacheWrite: 200 };
const BUDGET = "0.02";
const run = Date.now().toString(36);
const METADATA: Record<string, string> = { environment: "kind test", project: `e2e-${run}` };

function canonical(o: Record<string, string>): string {
  return JSON.stringify(Object.fromEntries(Object.entries(o).sort(([a], [b]) => a.localeCompare(b))));
}
const THROTTLE = 2;

const REMOTE = { GATEWAY: "remote", NAMESPACE: "ai-gateway-2" };
const OTLP_NODE_PORT = "31318";

const HELP = `Usage: bun run hack/test-kind.ts [--agentgateway-version <version>] [--release <version>] [--superset] [--second-cluster] [--cluster <name>] [--keep] [--logs <dir>]

Runs the portal end to end against a real agentgateway on a kind cluster of its own. Creates the
cluster <name> (default agp-e2e) with a kubeconfig file of its own under the system's temporary
folder, or reuses it when it exists, and never reads or changes any other kubeconfig or cluster.
Installs the Gateway API CRDs, agentgateway's CRDs and controller at the given version (default
${NEWEST}; supported: ${Object.keys(VERSIONS).join(", ")}; the node image, the agentgateway images and Postgres
come from test/versions through hack/versions.sh), Postgres, Valkey with Envoy's rate limit service, a
price catalog, the stub model upstream and OpenID provider of test/kind, and the portal with its gateway
policy: by default from charts/agentgateway-portal with an image built from the working tree
and loaded into kind; with --release, the published chart and image of that release (such as 0.1.0),
both verified with cosign against the release workflow's identity first, the image pulled by digest.
Then checks through the gateway, with a key issued through the portal's API, that a call succeeds, a
model the key does not name is refused, an expired generation is refused, the budget answers 429, a
key with a soft budget keeps answering 200 past it, a throttled key gets its requests per minute and
429 beyond them, with a Retry-After of at most a minute, once its budget is used up and both show as such in the key list, a
model without a price works, does not count on the budget and is journalled at 0 marked unpriced, a
free one works, a revoked key gets 401 within seconds, a key owned by employee1's e-mail address is
bound to employee1's subject once employee1 signs in, and that the access log reaches the journal
with the cost per direction and the FOCUS 1.5 export. Without --release it also checks budgets beyond
keys on the listener people, whose policy test/kind/stack.yaml gives JWT authentication by the
provider and the budget descriptors of a tier per person and of a cost centre, with tokens that the
fixtures sign: that the tier's amount from budgets.defaults is rendered into the rate limit service's
ConfigMap, reloaded and confirmed, that the gateway refuses a person once it is used up and only that
person, that an amount set in the portal applies without a restart of the rate limit service, that a
cost centre's pot limits everyone in it, that the audit log and a hand edit of the amounts show it,
that the page Usage shows an opened person's tier and use as the rate limit service counts them, and both tiers of a person whose tier changes, and that a change of the rendered ConfigMap is set back. Without --release it also runs a second
gateway, ${REMOTE.GATEWAY}, in the namespace ${REMOTE.NAMESPACE} with a stub upstream of its own, and gives the
portal access to it the way a gateway in another cluster gets it: hack/remote-gateway.sh creates a
ServiceAccount with its RBAC and admission policy there and the kubeconfig Secret beside the portal,
which reaches the API server through it. It checks that a key issued for that gateway lives in its
namespace and works there only, that the gateway check and the models are those of that gateway, that
its calls reach the journal and the FOCUS export under its name, and that its revoke takes effect.
With --second-cluster that gateway runs in a second kind cluster <name>-2 (default agp-e2e-2), whose
API server the portal reaches over the kind network, and which sends its access log to a NodePort of
the portal's OTLP port; the second cluster is created, reused and deleted like the first. With --superset it also installs the Superset
Kubernetes Operator ${SUPERSET.operatorVersion} and Superset (${SUPERSET.tag.split("@")[0]}) with sign-in
through the OpenID provider, creates the role focus_reader of superset/focus-reader.sql, imports the
assets of superset/assets with a Job and checks that a chart of the dashboard returns the FOCUS rows of
the keys and the calls without a price, also filtered by the dashboard's filters Gateway and Key
metadata, read as admin1, and that employee1 may not read it. Prints
PASS or FAIL per check on stdout, writes the cluster's state and logs to <dir> (default under the
system's temporary folder) when a check fails, and deletes the cluster at the end unless --keep.
Needs Docker; kind, kubectl, helm and cosign come from mise.`;

const { values } = parseArgs({
  args: Bun.argv.slice(2),
  options: {
    "agentgateway-version": { type: "string", default: NEWEST },
    release: { type: "string" },
    superset: { type: "boolean", default: false },
    "second-cluster": { type: "boolean", default: false },
    cluster: { type: "string", default: "agp-e2e" },
    keep: { type: "boolean", default: false },
    logs: { type: "string" },
    help: { type: "boolean", short: "h", default: false },
  },
  strict: true,
});

const version = values["agentgateway-version"];
const kind = new Kind(values.cluster, "test-kind");
const second = values["second-cluster"] ? new Kind(`${values.cluster}-2`, "test-kind-2") : undefined;
const logs = values.logs ?? join(tmpdir(), `agp-kind-${values.cluster}-logs`);

function createKey(
  portal: Portal,
  name: string,
  models: string[],
  budget: string,
  mode: Pick<
    Parameters<Portal["createKey"]>[0],
    "budget_mode" | "throttle_requests_per_minute" | "owner" | "metadata"
  > = {},
): Promise<string> {
  return portal.createKey({
    name,
    purpose: "kind end-to-end test",
    cost_center: "CC-E2E",
    models,
    monthly_budget: budget,
    days: 30,
    ...mode,
  });
}

async function keyState(portal: Portal, name: string): Promise<{ status: string; budget_warning: number | null }> {
  const res = await portal.call("GET", `/keys/${name}`);
  if (res.status !== 200) throw new Error(`GET /keys/${name}: ${res.status} ${res.text}`);
  return (JSON.parse(res.text) as { key: { status: string; budget_warning: number | null } }).key;
}

async function budgetModes(portal: Portal): Promise<string[]> {
  const res = await portal.call("GET", "/keys");
  if (res.status !== 200) throw new Error(`GET /keys: ${res.status} ${res.text}`);
  return (JSON.parse(res.text) as { limits: { budget_modes?: string[] } }).limits.budget_modes ?? [];
}

async function spendBudget(gateway: string, key: string): Promise<number[]> {
  const allowed = Number((units(BUDGET) + units(PRICED.total) - 1n) / units(PRICED.total));
  const first = await until(
    () => chat(gateway, key, "stub-priced"),
    (s) => s === 200,
    30,
  );
  const statuses = [first.status];
  while (statuses.length < allowed + 1 && statuses.at(-1) === 200) {
    await sleep(500);
    statuses.push((await chat(gateway, key, "stub-priced")).status);
  }
  return statuses;
}

async function nextMinute() {
  await sleep(63_000 - (Date.now() % 60_000));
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
  return kind.psql(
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

async function checks(portal: Portal, gateway: string): Promise<string> {
  const main = `e2e-${run}-main`;
  const expiry = `e2e-${run}-expiry`;
  const previous = `e2e-${run}-previous`;
  const budget = `e2e-${run}-budget`;
  const price = `e2e-${run}-price`;
  let mainCalls = 0;
  let expiredKey = "";
  let budgetKey = "";

  await portal.signIn("admin1");
  const mainKey = await createKey(portal, main, ["stub-priced"], "1", {
    owner: { kind: "group", group: "/e2e-team", email: "e2e-team@example.org", name: "E2E team" },
    metadata: METADATA,
  });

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
    const oldKey = await createKey(portal, expiry, ["stub-priced"], "1");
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

  await check("previous key revoked during the overlap is refused while the current key works", async () => {
    const oldKey = await createKey(portal, previous, ["stub-priced"], "1");
    const first = await until(
      () => chat(gateway, oldKey, "stub-priced"),
      (s) => s === 200,
      30,
    );
    if (first.status !== 200) return [false, `the new key never worked: HTTP ${first.status}`];
    const rotated = await portal.call("POST", `/keys/${previous}/rotate`, { overlap_days: 1, reason: "e2e overlap" });
    if (rotated.status !== 200) return [false, `rotate: HTTP ${rotated.status} ${rotated.text}`];
    const issued = JSON.parse(rotated.text) as { secret: string; key: { resource_version: string } };
    const fresh = await until(
      () => chat(gateway, issued.secret, "stub-priced"),
      (s) => s === 200,
      30,
    );
    const overlap = await chat(gateway, oldKey, "stub-priced");
    if (fresh.status !== 200 || overlap.status !== 200) {
      return [false, `during the overlap: new key HTTP ${fresh.status}, old key HTTP ${overlap.status}`];
    }
    const ifMatch = { "if-match": `"${issued.key.resource_version}"` };
    const res = await portal.call(
      "POST",
      `/keys/${previous}/revoke-previous`,
      { reason: "e2e revoke previous" },
      ifMatch,
    );
    if (res.status !== 200) return [false, `revoke-previous: HTTP ${res.status} ${res.text}`];
    const status = (JSON.parse(res.text) as { key: { status: string } }).key.status;
    const refused = await until(
      () => chat(gateway, oldKey, "stub-priced"),
      (s) => s === 401 || s === 403,
      10,
    );
    const current = await chat(gateway, issued.secret, "stub-priced");
    const again = await portal.call("POST", `/keys/${previous}/revoke-previous`, { reason: "e2e again" }, ifMatch);
    return [
      (refused.status === 401 || refused.status === 403) &&
        current.status === 200 &&
        status !== "rotating" &&
        again.status === 409,
      `old key HTTP ${refused.status} ${refused.ms} ms after the revoke (${refused.text.slice(0, 120)}); current key HTTP ${current.status}; status ${status}; a second revoke HTTP ${again.status}`,
    ];
  });

  await check("budget limitOverride answers 429 after the limit", async () => {
    const key = await createKey(portal, budget, ["stub-priced"], BUDGET);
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
    const retryAfter = Number((await chat(gateway, key, "stub-priced")).retryAfter);
    const ok = statuses.at(-1) === 429 && passed >= allowed && passed <= allowed + 1 && retryAfter > 60;
    return [
      ok,
      `budget €${BUDGET} at €${PRICED.total} per call: ${passed} calls with 200, then HTTP ${statuses.at(-1)} (statuses ${statuses.join(",")}), Retry-After ${retryAfter} s`,
    ];
  });

  const soft = `e2e-${run}-soft`;
  const throttle = `e2e-${run}-throttle`;
  let softCalls = 0;
  let throttleCalls = 0;
  const offered = await budgetModes(portal);
  if (!offered.includes("soft") || !offered.includes("throttle")) {
    kind.say(
      `the portal offers the budget modes ${offered.join(", ") || "hard"} only; skipping the soft and throttle checks`,
    );
  }

  if (offered.includes("soft"))
    await check("soft budget keeps answering 200 past the budget", async () => {
      const key = await createKey(portal, soft, ["stub-priced"], BUDGET, { budget_mode: "soft" });
      const statuses = await spendBudget(gateway, key);
      for (let i = 0; i < 3; i++) {
        await sleep(300);
        statuses.push((await chat(gateway, key, "stub-priced")).status);
      }
      softCalls = statuses.filter((s) => s === 200).length;
      return [
        statuses.every((s) => s === 200) && times(PRICED.total, softCalls) > units(BUDGET),
        `budget €${BUDGET} at €${PRICED.total} per call: statuses ${statuses.join(",")}`,
      ];
    });

  if (offered.includes("throttle"))
    await check("throttled key slows to its rate after the budget", async () => {
      const key = await createKey(portal, throttle, ["stub-priced"], BUDGET, {
        budget_mode: "throttle",
        throttle_requests_per_minute: THROTTLE,
      });
      const before = await spendBudget(gateway, key);
      throttleCalls += before.filter((s) => s === 200).length;
      await nextMinute();
      const after: number[] = [];
      let retryAfter = Number.NaN;
      for (let i = 0; i < THROTTLE + 2; i++) {
        const r = await chat(gateway, key, "stub-priced");
        after.push(r.status);
        if (r.status === 429) retryAfter = Number(r.retryAfter);
        await sleep(200);
      }
      throttleCalls += after.filter((s) => s === 200).length;
      const expected = [...Array(THROTTLE).fill(200), 429, 429];
      return [
        before.slice(0, 3).every((s) => s === 200) &&
          after.join(",") === expected.join(",") &&
          retryAfter >= 0 &&
          retryAfter <= 60,
        `budget €${BUDGET}, ${THROTTLE} requests per minute after it: ${before.join(",")} while spending it, then in a new minute ${after.join(",")}, Retry-After ${retryAfter} s`,
      ];
    });

  await check("route policy that allows everything cannot widen the key policy", async () => {
    const control = await until(
      () => chat(gateway, mainKey, "stub-priced", { prefix: "/widening" }),
      (s) => s === 200,
      60,
    );
    if (control.status === 200) mainCalls++;
    const expired = await chat(gateway, expiredKey, "stub-priced", { prefix: "/widening" });
    const other = await chat(gateway, mainKey, "stub-other", { prefix: "/widening" });
    const over = await chat(gateway, budgetKey, "stub-priced", { prefix: "/widening" });
    return [
      control.status === 200 && expired.status === 403 && other.status === 403 && over.status === 429,
      `through the HTTPRoute with an Allow-all rule and a rate limit of its own: allowed model HTTP ${control.status}, expired generation HTTP ${expired.status}, model the key does not name HTTP ${other.status}, key over budget HTTP ${over.status}`,
    ];
  });

  const priceKey = await createKey(portal, price, ["stub-free", "stub-unpriced"], "1");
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
    const key = await createKey(portal, unpricedBudget, ["stub-unpriced", "stub-priced"], "0.00001");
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

  if (softCalls > 0 && throttleCalls > 0)
    await check("key list marks the soft and the throttled key once the journal has their calls", async () => {
      await waitJournal(soft, "stub-priced", softCalls);
      await waitJournal(throttle, "stub-priced", throttleCalls);
      const [s, t] = [await keyState(portal, soft), await keyState(portal, throttle)];
      return [
        s.status === "over_budget" && s.budget_warning === 100 && t.status === "throttled" && t.budget_warning === 100,
        `${soft}: ${s.status}, warning ${s.budget_warning}; ${throttle}: ${t.status}, warning ${t.budget_warning}`,
      ];
    });

  await check("free model is recorded with 0 € in the journal", async () => {
    const rows = await waitJournal(price, "stub-free", freeCalls);
    const zero = rows.every((row) => row.slice(0, 5).every((v) => units(v) === 0n));
    const marked = await kind.psql(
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
    const marked = await kind.psql(
      `SELECT count(*) FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${unpricedBudget}' AND model = 'stub-unpriced' AND unpriced`,
    );
    return [
      rows.length === unpricedCalls && unpricedCalls > 0 && zero && marked[0]?.[0] === String(unpricedCalls),
      `${rows.length} row(s) for stub-unpriced with cost ${rows.map((r) => r[0]).join(",")}; ${marked[0]?.[0]} marked unpriced`,
    ];
  });

  await check("key keeps its owner and metadata, a new key's owner defaults to the creator", async () => {
    const own = await portal.call("GET", `/keys/${main}`);
    const list = await portal.call("GET", "/keys");
    if (own.status !== 200 || list.status !== 200) return [false, `GET /keys: HTTP ${own.status}, ${list.status}`];
    type Owned = {
      name: string;
      owner: { kind: string; email?: string; group?: string } | null;
      metadata: Record<string, string>;
    };
    const key = (JSON.parse(own.text) as { key: Owned }).key;
    const listed = (JSON.parse(list.text) as { keys: Owned[] }).keys;
    const others = listed.filter((k) => k.name.startsWith(`e2e-${run}-`) && k.name !== main);
    const ok =
      key.owner?.kind === "group" &&
      key.owner.group === "/e2e-team" &&
      key.owner.email === "e2e-team@example.org" &&
      canonical(key.metadata) === canonical(METADATA) &&
      listed.some((k) => k.name === main && k.owner?.email === "e2e-team@example.org") &&
      others.length > 0 &&
      others.every((k) => k.owner?.kind === "person" && k.owner.email === "admin1@example.org");
    return [
      ok,
      `owner ${JSON.stringify(key.owner)}, metadata ${JSON.stringify(key.metadata)}, ${others.length} other key(s) of the run`,
    ];
  });

  await check("a person owner is bound to the sign-in of its e-mail address", async () => {
    const owned = `e2e-${run}-person`;
    await createKey(portal, owned, ["stub-priced"], "1", { owner: { kind: "person", email: "employee1@example.org" } });
    const employee = new Portal(portal.base, portal.issuer);
    await employee.signIn("employee1");
    type Owner = { kind: string; email?: string; subject?: string; issuer?: string; bound_at?: string } | null;
    const start = Date.now();
    let owner: Owner = null;
    while (Date.now() - start < 150_000) {
      const res = await portal.call("GET", `/keys/${owned}`);
      owner = res.status === 200 ? (JSON.parse(res.text) as { key: { owner: Owner } }).key.owner : null;
      if (owner?.subject) break;
      await sleep(2000);
    }
    const mine = await employee.call("GET", "/me/keys");
    const listed =
      mine.status === 200 && (JSON.parse(mine.text) as { keys: { name: string }[] }).keys.some((k) => k.name === owned);
    const audit = await portal.call("GET", `/audit?kind=key&key=${owned}`);
    const revision =
      audit.status === 200 &&
      (JSON.parse(audit.text) as { action: string; actor: string; result: string }[]).some(
        (r) => r.action === "owner_bound" && r.actor === "portal" && r.result === "done",
      );
    return [
      owner?.subject === "9c4e1f20-employee1" &&
        owner.issuer === IN_CLUSTER_ISSUER &&
        Boolean(owner.bound_at) &&
        listed &&
        revision,
      `owner ${JSON.stringify(owner)} after ${Math.round((Date.now() - start) / 1000)} s; on employee1's My usage: ${listed}; owner_bound revision: ${revision}`,
    ];
  });

  await check("call log lists the key's calls with status and duration", async () => {
    const res = await portal.call("GET", `/calls?key=${main}&model=stub-priced&limit=200`);
    if (res.status !== 200) return [false, `GET /calls: HTTP ${res.status} ${res.text.slice(0, 200)}`];
    const calls = (
      JSON.parse(res.text) as {
        calls: { status: number | null; duration_ms: number | null; trace_id: string | null }[];
      }
    ).calls;
    const complete = calls.filter((c) => c.status === 200 && c.duration_ms !== null && c.duration_ms >= 0);
    return [
      calls.length === mainCalls && complete.length === mainCalls,
      `${calls.length} call(s), ${complete.length} with status 200 and a duration; statuses ${calls.map((c) => c.status).join(",")}, durations ${calls.map((c) => c.duration_ms).join(",")} ms, trace ids ${calls.map((c) => c.trace_id ?? "none").join(",")}`,
    ];
  });

  await check("journal rows carry the key's metadata from the access log", async () => {
    const want = canonical(METADATA);
    const events = await kind.psql(
      `SELECT DISTINCT tags::text FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${main}'`,
    );
    const daily = await kind.psql(
      `SELECT DISTINCT tags::text FROM journal_daily WHERE caller_kind = 'virtual_key' AND caller_id = '${main}'`,
    );
    const same = (rows: string[][]) => rows.length === 1 && canonical(JSON.parse(rows[0][0])) === want;
    return [
      same(events) && same(daily),
      `journal_event ${JSON.stringify(events)}, journal_daily ${JSON.stringify(daily)}`,
    ];
  });

  await check("call log and FOCUS export filter by metadata and tag the rows", async () => {
    const day = (offset: number) => new Date(Date.now() + offset * 86400_000).toISOString().slice(0, 10);
    const filter = Object.entries(METADATA)
      .map(([k, v]) => `metadata.${k}=${encodeURIComponent(v)}`)
      .join("&");
    const calls = await portal.call("GET", `/calls?${filter}&limit=200`);
    const focus = await portal.call("GET", `/focus?from=${day(-1)}&to=${day(1)}&format=csv&version=1.5&${filter}`);
    if (calls.status !== 200 || focus.status !== 200) return [false, `HTTP ${calls.status}, ${focus.status}`];
    const callers = new Set(
      (JSON.parse(calls.text) as { calls: { caller: string; metadata: Record<string, string> }[] }).calls.map(
        (c) => `${c.caller} ${canonical(c.metadata)}`,
      ),
    );
    const rows = parseCSV(focus.text);
    const tagged = rows.filter((r) => {
      const tags = JSON.parse(r.Tags) as Record<string, string>;
      return (
        r.PrincipalId === `virtual_key:${main}` &&
        Object.entries(METADATA).every(([k, v]) => tags[`agentgateway/${k}`] === v)
      );
    });
    return [
      callers.size === 1 &&
        [...callers][0] === `${main} ${canonical(METADATA)}` &&
        rows.length === 4 &&
        tagged.length === 4,
      `calls of ${[...callers].join(", ")}; ${rows.length} FOCUS row(s), ${tagged.length} of ${main} with the tags`,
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

  await check("a metadata change during the day splits the daily sums and FOCUS rows exactly", async () => {
    const changed = { ...METADATA, project: `${METADATA.project}-changed` };
    const own = await portal.call("GET", `/keys/${main}`);
    if (own.status !== 200) return [false, `GET /keys/${main}: HTTP ${own.status}`];
    const version = (JSON.parse(own.text) as { key: { resource_version: string } }).key.resource_version;
    const edit = await portal.call(
      "PATCH",
      `/keys/${main}`,
      { metadata: changed, reason: "e2e metadata change" },
      { "if-match": `"${version}"` },
    );
    if (edit.status !== 200) return [false, `PATCH /keys/${main}: HTTP ${edit.status} ${edit.text.slice(0, 200)}`];
    const byTags = async (sql: string) =>
      new Map(
        (await kind.psql(sql)).map(([tags, calls, cost]) => [canonical(JSON.parse(tags)), `${calls} ${units(cost)}`]),
      );
    const where = `caller_kind = 'virtual_key' AND caller_id = '${main}' AND model = 'stub-priced'`;
    let events = new Map<string, string>();
    for (let i = 0; i < 30 && events.size < 2; i++) {
      if ((await chat(gateway, mainKey, "stub-priced")).status === 200) mainCalls++;
      await waitJournal(main, "stub-priced", mainCalls);
      events = await byTags(
        `SELECT coalesce(tags, '{}')::text, count(*), sum(cost_eur) FROM journal_event WHERE ${where} GROUP BY 1`,
      );
      if (events.size < 2) await sleep(1000);
    }
    const daily = await byTags(`SELECT tags::text, requests, cost_eur FROM journal_daily WHERE ${where}`);
    const day = (offset: number) => new Date(Date.now() + offset * 86400_000).toISOString().slice(0, 10);
    const focus = async (metadata: Record<string, string>) => {
      const filter = Object.entries(metadata)
        .map(([k, v]) => `metadata.${k}=${encodeURIComponent(v)}`)
        .join("&");
      const res = await portal.call("GET", `/focus?from=${day(-1)}&to=${day(1)}&format=csv&version=1.5&${filter}`);
      const rows = parseCSV(res.text).filter(
        (r) => r.PrincipalId === `virtual_key:${main}` && r.SkuId.startsWith("stub-priced/"),
      );
      return `${res.status} ${rows.reduce((sum, r) => sum + units(r.BilledCost), 0n)}`;
    };
    const calls = (metadata: Record<string, string>) => Number(events.get(canonical(metadata))?.split(" ")[0] ?? 0);
    const [before, after] = [calls(METADATA), calls(changed)];
    const [oldFocus, newFocus] = [await focus(METADATA), await focus(changed)];
    const same = daily.size === 2 && [...events].every(([tags, sums]) => daily.get(tags) === sums);
    return [
      same &&
        before > 0 &&
        after > 0 &&
        oldFocus === `200 ${times(PRICED.total, before)}` &&
        newFocus === `200 ${times(PRICED.total, after)}`,
      `journal_event ${JSON.stringify([...events])}, journal_daily ${JSON.stringify([...daily])}; FOCUS ${oldFocus} for ${before} call(s) before, ${newFocus} for ${after} after`,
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
  return `e2e-${run}-`;
}

async function remoteChecks(portal: Portal, gateway: string, remoteGateway: string, run: string) {
  const name = `e2e-${run}-remote`;
  const q = `gateway=${REMOTE.GATEWAY}`;
  let key = "";
  let calls = 0;

  await check("key of the second gateway lives in its namespace only", async () => {
    const expires = new Date(Date.now() + 30 * 86400_000).toISOString().slice(0, 10);
    const res = await portal.call("POST", `/keys?${q}`, {
      name,
      purpose: "kind end-to-end test of a second gateway",
      cost_center: "CC-E2E",
      models: ["stub-priced"],
      monthly_budget: "1",
      expires,
    });
    if (res.status !== 201) return [false, `POST /keys?${q}: HTTP ${res.status} ${res.text}`];
    key = (JSON.parse(res.text) as { secret: string }).secret;
    const remoteList = JSON.parse((await portal.call("GET", `/keys?${q}`)).text) as {
      gateway: string;
      namespace: string;
      keys: { name: string }[];
    };
    const defaultList = JSON.parse((await portal.call("GET", "/keys")).text) as { keys: { name: string }[] };
    const secrets = await (second ?? kind).kubectl(
      "get",
      "secrets",
      "--namespace",
      REMOTE.NAMESPACE,
      "--selector",
      `agentgateway-portal.dev/name=${name}`,
      "--output",
      "name",
    );
    const listed = remoteList.keys.some((k) => k.name === name);
    const leaked = defaultList.keys.some((k) => k.name === name);
    return [
      listed &&
        !leaked &&
        remoteList.gateway === REMOTE.GATEWAY &&
        remoteList.namespace === REMOTE.NAMESPACE &&
        secrets.trim() === `secret/vk-${name}-1`,
      `listed on ${remoteList.gateway} in ${remoteList.namespace}: ${listed}; on the default gateway: ${leaked}; Secrets: ${secrets.trim()}`,
    ];
  });

  await check("key of the second gateway works there and not at the default gateway", async () => {
    const r = await until(
      () => chat(remoteGateway, key, "stub-priced"),
      (s) => s === 200,
      60,
    );
    if (r.status === 200) calls++;
    const other = await chat(gateway, key, "stub-priced");
    return [
      r.status === 200 && other.status === 401,
      `second gateway HTTP ${r.status} after ${r.ms} ms; default gateway HTTP ${other.status}`,
    ];
  });

  await check("gateway check and models are those of the second gateway", async () => {
    const st = JSON.parse((await portal.call("GET", `/gateway?${q}`)).text) as {
      found: boolean;
      accepted: boolean;
      gateway: string;
      key_entries: number;
    };
    const models = JSON.parse((await portal.call("GET", `/models?${q}`)).text) as { name: string; resource: string }[];
    const unknown = await portal.call("GET", "/keys?gateway=nope");
    return [
      st.found &&
        st.accepted &&
        st.gateway === `${REMOTE.NAMESPACE}/agentgateway` &&
        st.key_entries >= 1 &&
        models.length === 1 &&
        models[0].name === "stub-priced" &&
        unknown.status === 404,
      `found ${st.found}, accepted ${st.accepted}, gateway ${st.gateway}, ${st.key_entries} key entries; models ${models.map((m) => m.name).join(",")}; unknown gateway HTTP ${unknown.status}`,
    ];
  });

  await check("calls of the second gateway reach the journal under its name", async () => {
    let rows: string[][] = [];
    for (let i = 0; i < 90 && rows.length < calls; i++) {
      rows = await kind.psql(
        `SELECT gateway, cost_eur FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${name}'`,
      );
      if (rows.length < calls) await sleep(1000);
    }
    const others = await kind.psql(
      `SELECT DISTINCT gateway FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id LIKE 'e2e-${run}-%' AND caller_id <> '${name}'`,
    );
    return [
      rows.length === calls &&
        calls > 0 &&
        rows.every((r) => r[0] === REMOTE.GATEWAY && units(r[1]) === units(PRICED.total)) &&
        others.map((r) => r[0]).join(",") === "default",
      `${rows.length} row(s) for ${name}: ${rows.map((r) => r.join(" ")).join(", ")}; the default gateway's keys under ${others.map((r) => r[0]).join(",")}`,
    ];
  });

  await check("FOCUS export and cost summary filter by the gateway", async () => {
    const day = (offset: number) => new Date(Date.now() + offset * 86400_000).toISOString().slice(0, 10);
    const res = await portal.call("GET", `/focus?from=${day(-1)}&to=${day(1)}&format=csv&version=1.5&${q}`);
    if (res.status !== 200) return [false, `GET /focus: HTTP ${res.status} ${res.text.slice(0, 200)}`];
    const rows = parseCSV(res.text);
    const tags = rows.map((r) => (JSON.parse(r.Tags) as Record<string, string>)["agentgateway/gateway"]);
    const mine = rows.filter((r) => r.PrincipalId === `virtual_key:${name}`);
    const summary = JSON.parse((await portal.call("GET", `/costs/summary?from=${day(-1)}&to=${day(1)}`)).text) as {
      by_gateway: { gateway: string; calls: number }[];
    };
    const gateways = summary.by_gateway.map((g) => g.gateway).sort();
    return [
      mine.length > 0 && tags.every((t) => t === REMOTE.GATEWAY) && gateways.join(",") === `default,${REMOTE.GATEWAY}`,
      `${rows.length} rows of ${REMOTE.GATEWAY}, ${mine.length} of ${name}, tags ${[...new Set(tags)].join(",")}; summary by gateway ${gateways.join(",")}`,
    ];
  });

  await check("revoked key of the second gateway gets 401 within seconds", async () => {
    const res = await portal.call("POST", `/keys/${name}/revoke?${q}`, { reason: "e2e revoke", confirm_name: name });
    if (res.status !== 200) return [false, `revoke: HTTP ${res.status} ${res.text}`];
    const r = await until(
      () => chat(remoteGateway, key, "stub-priced"),
      (s) => s === 401,
      10,
    );
    return [r.status === 401, `HTTP ${r.status} ${r.ms} ms after the revoke`];
  });
}

async function cleanup() {
  kind.stopForwards();
  second?.stopForwards();
  if (values.keep) {
    kind.say(`kept the cluster ${kind.cluster}; kubeconfig ${kind.kubeconfig}`);
    if (second) second.say(`kept the cluster ${second.cluster}; kubeconfig ${second.kubeconfig}`);
    return;
  }
  await kind.down();
  await second?.down();
}

async function remoteSetup(fixtures: string): Promise<(cidrs: string[]) => string> {
  const target = second ?? kind;
  const vars: Record<string, string> = second
    ? { ...REMOTE, OTLP_SERVICE: "portal-otlp", OTLP_NAMESPACE: REMOTE.NAMESPACE, OTLP_PORT: "4318" }
    : { ...REMOTE, OTLP_SERVICE: "agentgateway-portal-otlp", OTLP_NAMESPACE: "agentgateway-portal", OTLP_PORT: "4318" };
  let server = "https://kubernetes.default.svc";
  let remoteIP = "";
  if (second) {
    const portalIP = await kind.nodeIP();
    remoteIP = await second.nodeIP();
    server = `https://${remoteIP}:6443`;
    await kind.applyTemplate("test/kind/otlp-nodeport.yaml", { OTLP_NODE_PORT });
    await second.installRemoteGateway(version, fixtures, vars, true, {
      path: "test/kind/remote-otlp.yaml",
      vars: { NAMESPACE: REMOTE.NAMESPACE, OTLP_NODE_PORT, PORTAL_NODE_IP: portalIP },
    });
  } else {
    await kind.installRemoteGateway(version, fixtures, vars, false);
  }
  kind.say(`giving the portal access to the gateway ${REMOTE.GATEWAY} through hack/remote-gateway.sh (${server})`);
  await kind.must([
    join(root, "hack/remote-gateway.sh"),
    "--name",
    REMOTE.GATEWAY,
    "--keys-namespace",
    REMOTE.NAMESPACE,
    "--portal-namespace",
    "agentgateway-portal",
    "--remote-kubeconfig",
    target.kubeconfig,
    "--portal-kubeconfig",
    kind.kubeconfig,
    "--server",
    server,
    "--duration",
    "2h",
  ]);
  const proxy = { podSelector: { matchLabels: { "gateway.networking.k8s.io/gateway-name": "agentgateway" } } };
  const ns = (name: string) => ({ namespaceSelector: { matchLabels: { "kubernetes.io/metadata.name": name } } });
  return (cidrs) =>
    JSON.stringify({
      gateway: { displayName: "Primary" },
      gateways: [
        {
          name: REMOTE.GATEWAY,
          displayName: "Remote",
          kubeconfigSecret: { name: `agentgateway-portal-${REMOTE.GATEWAY}` },
          keysNamespace: REMOTE.NAMESPACE,
          gatewayNamespace: REMOTE.NAMESPACE,
          gatewayName: "agentgateway",
          listener: "direct",
          modelNamespace: REMOTE.NAMESPACE,
        },
      ],
      networkPolicy: {
        ingress: {
          otlp: [
            { ...ns("ai-gateway"), ...proxy },
            second ? { ipBlock: { cidr: `${remoteIP}/32` } } : { ...ns(REMOTE.NAMESPACE), ...proxy },
          ],
        },
        egress: { apiServer: { cidrs: second ? [...cidrs, `${remoteIP}/32`] : cidrs } },
      },
    });
}

async function main(): Promise<number> {
  const started = Date.now();
  let failed = false;
  try {
    const config = await readFile(join(root, "test/kind/cluster.yaml"), "utf8");
    const [, fixtures, source] = await settle([
      kind.up(config),
      kind.buildImage("agentgateway-portal-kind-fixtures", "test/kind/Dockerfile"),
      kind.portalSource(values.release),
      second ? second.up(config) : Promise.resolve(false),
    ]);
    kind.say("loading the images into kind");
    await kind.load(fixtures);
    if (second) await second.load(fixtures);
    if (source.image) await kind.load(source.image);
    const portalPort = await freePort();
    const supersetPort = values.superset ? await freePort() : 0;
    const client = portalClient(`http://127.0.0.1:${portalPort}`);
    if (values.superset) client.redirectURIs.push(supersetRedirectURI(`http://127.0.0.1:${supersetPort}`));
    await kind.installStack(version, fixtures, IN_CLUSTER_ISSUER, client);
    const superset = values.superset
      ? installSuperset(kind, IN_CLUSTER_ISSUER, "agentgateway-portal").then(
          () => undefined,
          (error: Error) => error,
        )
      : undefined;
    const remoteValues = values.release ? undefined : await remoteSetup(fixtures);
    await kind.installPortal(source, `http://127.0.0.1:${portalPort}`, IN_CLUSTER_ISSUER, [], remoteValues);
    const portalURL = await kind.forward("agentgateway-portal", "agentgateway-portal", 8080, portalPort);
    const gateway = await kind.forward("ai-gateway", "agentgateway", 8080, await freePort());
    const issuer = await kind.forward("agp-fixtures", "fixtures", 8080, await freePort());
    kind.say(`running the checks against agentgateway ${version} and the portal from ${source.describe}`);
    const portal = new Portal(portalURL, issuer);
    const prefix = await checks(portal, gateway);
    if (!values.release) {
      const people = await kind.forward("ai-gateway", "agentgateway", 8082, await freePort());
      const mint = await kind.forward("agp-fixtures", "fixtures", 8082, await freePort());
      kind.say("running the checks of budgets beyond keys");
      await budgetChecks({ kind, portal, check, gateway: people, mint, run, perCall: PRICED.total });
    }
    if (remoteValues) {
      const remoteGateway = await (second ?? kind).forward(REMOTE.NAMESPACE, "agentgateway", 8080, await freePort());
      kind.say(`running the checks of the gateway ${REMOTE.GATEWAY}${second ? ` in ${second.cluster}` : ""}`);
      await remoteChecks(portal, gateway, remoteGateway, prefix.slice("e2e-".length, -1));
    }
    if (superset) {
      kind.say("waiting for Superset");
      const error = await superset;
      if (error) throw error;
      await createReader(kind);
      const supersetURL = await kind.forward("superset", "superset-web-server", 8088, supersetPort);
      await supersetChecks(kind, check, () => new Superset(supersetURL, issuer), prefix, {
        gateway: remoteValues ? REMOTE.GATEWAY : "default",
        metadata: METADATA,
      });
    }
    failed = results.some((r) => !r.ok);
  } catch (error) {
    console.log(`FAIL setup: ${(error as Error).message}`);
    failed = true;
  }
  try {
    if (failed) {
      const remoteDumps: [string, string[]][] = second
        ? []
        : [
            [
              "remote.yaml",
              ["get", "all,agentgatewaypolicies,secrets", "--namespace", REMOTE.NAMESPACE, "--output", "yaml"],
            ],
            [
              "remote-proxy.log",
              [
                "logs",
                "--namespace",
                REMOTE.NAMESPACE,
                "--selector",
                "gateway.networking.k8s.io/gateway-name=agentgateway",
                "--tail",
                "-1",
              ],
            ],
          ];
      await kind.collectLogs(logs, [...(values.superset ? SUPERSET_DUMPS : []), ...remoteDumps]);
      if (second) await second.collectLogs(`${logs}-2`);
    }
  } finally {
    await cleanup();
  }
  const passed = results.filter((r) => r.ok).length;
  console.log(
    `${failed ? "FAILED" : "PASSED"}: agentgateway ${version}, portal ${values.release ?? "working tree"}${values.superset ? ", Superset" : ""}${second ? `, second cluster ${second.cluster}` : ""}, ${passed} of ${results.length} checks passed in ${Math.round((Date.now() - started) / 1000)} s`,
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
