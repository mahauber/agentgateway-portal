import { randomBytes } from "node:crypto";
import { readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseArgs } from "node:util";
import { budgetChecks, requestChecks, resetBudgets, waitForSigningKey } from "./budgets-kind.ts";
import { FOCUS_EXPORT_DUMPS, FOCUS_EXPORT_VALUES, focusExportChecks } from "./focus-export-kind.ts";
import { accessLog, personClaimChecks } from "./person-kind.ts";
import {
  chat,
  freePort,
  IN_CLUSTER_ISSUER,
  Kind,
  NEWEST,
  otlpBody,
  otlpRecord,
  Portal,
  parseCSV,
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
const ALERTS = {
  channel: "finops",
  secret: "kind-alerts",
  url: "http://alert-receiver.agp-fixtures.svc.cluster.local/hook",
};
const OTLP_NODE_PORT = "31318";

const HELP = `Usage: bun run hack/test-kind.ts [--agentgateway-version <version>] [--release <version>] [--superset] [--second-cluster] [--cluster <name>] [--keep] [--logs <dir>]

Runs the portal end to end against a real agentgateway on a kind cluster of its own. Creates the
cluster <name> (default agp-e2e) with a kubeconfig file of its own under the system's temporary
folder, or reuses it when it exists, and never reads or changes any other kubeconfig or cluster.
Installs the Gateway API CRDs, agentgateway's CRDs and controller at the given version (default
${NEWEST}; supported: ${Object.keys(VERSIONS).join(", ")}; the node image, the agentgateway images and Postgres
come from test/versions through hack/versions.sh), the controller with AGW_BACKEND_REF_GRANT_MODE=route-and-policy
unless --release names a version before 0.4.0, Postgres, Valkey with Envoy's rate limit service, a
price catalog, the stub model upstream and OpenID provider of test/kind, and the portal with its gateway
policy: by default from charts/agentgateway-portal with an image built from the working tree
and loaded into kind, and currency EUR; with --release, the published chart and image of that release (such as 0.4.0),
both verified with cosign against the release workflow's identity first, the image pulled by digest, and currency EUR from 0.4.0 on.
Then checks through the gateway, with a key issued through the portal's API, that a call succeeds, a
model the key does not name is refused, an expired generation is refused, the budget answers 429, a
key with a soft budget keeps answering 200 past it, a throttled key gets its requests per minute and
429 beyond them, with a Retry-After of at most a minute, once its budget is used up and both show as such in the key list, a
model without a price works, does not count on the budget and is journalled at 0 marked unpriced, a
free one works, a revoked key gets 401 within seconds, a key owned by employee1's e-mail address is
bound to employee1's subject once employee1 signs in, and that the access log reaches the journal
with the cost per direction and the FOCUS 1.5 export in EUR. Without --release it also checks that /me
names EUR, and budgets beyond
keys on the listener people, whose policy test/kind/stack.yaml gives JWT authentication by the
provider and the budget descriptors of a tier per person and of a cost centre, with tokens that the
fixtures sign: that the tier's amount from budgets.defaults is rendered into the rate limit service's
ConfigMap, reloaded and confirmed, that the gateway refuses a person once it is used up and only that
person, that an amount set in the portal applies without a restart of the rate limit service, that a
cost centre's pot limits everyone in it and, used up, alerts the webhook channel that budgets.alerts
names for cost centres once at 80 and once at 100 percent (failed, since the channel's URL answers
nobody), that the audit log and a hand edit of the amounts show it,
that the page Usage shows an opened person's tier and use as the rate limit service counts them, that
what a person used moves with the tier to the larger one and back, where the next call is refused, that a person back in
a used-up tier is shown there and calls again after a raise, and that a change of the rendered ConfigMap is set back;
and budget requests and raises: a request of employee1 on a used-up tier that admin1 grants lets the
next call pass, a declined request, a credit above the counter that is cut to it until the counter in
Valkey is at zero, and a granted request on a key of employee1's that got 429. Without --release it also runs a second
gateway, ${REMOTE.GATEWAY}, in the namespace ${REMOTE.NAMESPACE} with a stub upstream of its own, and gives the
portal access to it the way a gateway in another cluster gets it: hack/remote-gateway.sh creates a
ServiceAccount with its RBAC and admission policy there and the kubeconfig Secret beside the portal,
which reaches the API server through it. It checks that a key issued for that gateway lives in its
namespace and works there only, that the gateway check and the models are those of that gateway, that
its calls reach the journal and the FOCUS export under its name, and that its revoke takes effect.
Without --release it then checks the claim that names people with a token of admin2 whose subject
differs from the portal's sign-in, as Entra ID issues it per app registration, and the same oid:
without people.idClaim admin2's My usage month is empty although the journal has the call; after
the people listener's access log adds portal.person and its budget policy reads that claim, and the
portal is upgraded with people.idClaim=oid, My usage shows admin2's calls and own tier budget. Last it
applies focus-export/ through the overlay test/kind/focus-export in a namespace that enforces the Pod
Security level restricted, with rclone serve s3 as the object storage and the provider's client
focus-export, starts Jobs from the CronJob and checks that both months arrive as Parquet with the
checksums of their manifests, that the CSV has the rows GET /costs/summary counts, that a second run
replaces the files and brings a late call of the previous month, that a client without the cost
reader role fails the Job and changes no file, and that no secret or token is in the logs or the storage.
With --second-cluster that gateway runs in a second kind cluster <name>-2 (default agp-e2e-2), whose
API server the portal reaches over the kind network, and which sends its access log to a NodePort of
the portal's OTLP port; the second cluster is created, reused and deleted like the first. With --superset it also installs the Superset
Kubernetes Operator ${SUPERSET.operatorVersion} and Superset (${SUPERSET.tag.split("@")[0]}) with sign-in
through the OpenID provider, creates the role focus_reader of superset/focus-reader.sql with currency EUR, imports the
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
const kind = new Kind(values.cluster, "test-kind", values.release);
const second = values["second-cluster"] ? new Kind(`${values.cluster}-2`, "test-kind-2", values.release) : undefined;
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

  if (!values.release)
    await check("page Models shows the catalog's prices as charged at last", async () => {
      const res = await portal.call("GET", "/models/overview");
      if (res.status !== 200) return [false, `GET /models/overview: HTTP ${res.status} ${res.text.slice(0, 200)}`];
      type Direction = { per_million: string } | null;
      const { models } = JSON.parse(res.text) as {
        models: {
          name: string;
          prices: ({ last_state: string } & Record<"input" | "output" | "cache_read" | "cache_write", Direction>)[];
        }[];
      };
      const shown = (name: string) =>
        (models.find((m) => m.name === name)?.prices ?? [])
          .map((p) =>
            [p.last_state, p.input, p.output, p.cache_read, p.cache_write]
              .map((v) => (typeof v === "string" ? v : (v?.per_million ?? "none")))
              .join(" "),
          )
          .join(", ");
      return [
        shown("stub-priced") === "priced 10 20 1 12.5" && shown("stub-unpriced") === "unpriced none none none none",
        `stub-priced: ${shown("stub-priced")}; stub-unpriced: ${shown("stub-unpriced")}`,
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
      if (row.BillingCurrency !== "EUR") problems.push(`${sku} BillingCurrency ${row.BillingCurrency}`);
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

const INTAKE = { portalSecret: "agentgateway-portal-otlp-tokens", senderSecret: "agentgateway-portal-otlp-token" };
const COLLECTOR = { namespace: "agp-fixtures", name: "otel-collector" };
const RELAY = { namespace: REMOTE.NAMESPACE, name: "otel-relay" };
const AUDIENCE = "agentgateway-portal";

function otlpToken(gateway: string, senderNamespace: string, sender: Kind, ...more: string[]): Promise<string> {
  return kind.must([
    "bun",
    "run",
    join(root, "hack/otlp-token.ts"),
    "issue",
    "--gateway",
    gateway,
    "--portal-kubeconfig",
    kind.kubeconfig,
    "--portal-secret",
    INTAKE.portalSecret,
    "--sender-namespace",
    senderNamespace,
    "--sender-kubeconfig",
    sender.kubeconfig,
    "--sender-secret",
    INTAKE.senderSecret,
    ...more,
  ]);
}

async function intakeSetup(target: Kind) {
  kind.say("issuing the gateways' tokens for the OTLP intake through hack/otlp-token.ts");
  await otlpToken("default", "ai-gateway", kind);
  await otlpToken(REMOTE.GATEWAY, REMOTE.NAMESPACE, target);
  for (const [cluster, sa] of [
    [kind, COLLECTOR],
    [target, RELAY],
  ] as const) {
    const manifest = { apiVersion: "v1", kind: "ServiceAccount", metadata: { name: sa.name, namespace: sa.namespace } };
    await cluster.must(
      ["kubectl", "--kubeconfig", cluster.kubeconfig, "apply", "--server-side", "--filename", "-"],
      JSON.stringify(manifest),
    );
  }
}

const metricsOf = new Map<string, string>();

async function portalMetrics(): Promise<string[]> {
  const pods = JSON.parse(
    await kind.kubectl(
      "get",
      "pods",
      "--namespace",
      "agentgateway-portal",
      "--selector",
      "app.kubernetes.io/name=agentgateway-portal",
      "--field-selector",
      "status.phase=Running",
      "--output",
      "json",
    ),
  ) as { items: { metadata: { name: string } }[] };
  const out: string[] = [];
  for (const { metadata } of pods.items) {
    let base = metricsOf.get(metadata.name);
    if (!base) {
      base = await kind.forwardTo("agentgateway-portal", `pod/${metadata.name}`, 9090, await freePort());
      metricsOf.set(metadata.name, base);
    }
    out.push(await (await fetch(`${base}/metrics`)).text());
  }
  return out;
}

function metric(texts: string[], name: string, labels: Record<string, string> = {}): number {
  let sum = 0;
  for (const line of texts.flatMap((t) => t.split("\n"))) {
    const m = /^([a-z_]+)(?:\{([^}]*)\})? (\S+)$/.exec(line);
    if (!m || m[1] !== name) continue;
    const have = Object.fromEntries([...(m[2] ?? "").matchAll(/(\w+)="([^"]*)"/g)].map((l) => [l[1], l[2]]));
    if (Object.entries(labels).every(([k, v]) => have[k] === v)) sum += Number(m[3]);
  }
  return sum;
}

function lastUsed(texts: string[], gateway: string, id: string): number {
  return Math.max(
    0,
    ...texts.map((t) =>
      metric([t], "journal_intake_credential_last_used_timestamp_seconds", { kind: "token", name: gateway, id }),
    ),
  );
}

async function tokenIDs(gateway: string): Promise<string[]> {
  const data = await kind.kubectl(
    "get",
    "secret",
    INTAKE.portalSecret,
    "--namespace",
    "agentgateway-portal",
    "--output",
    `jsonpath={.data.${gateway}}`,
  );
  return Buffer.from(data, "base64")
    .toString("utf8")
    .split("\n")
    .filter((l) => l.trim() !== "")
    .map((l) => l.trim().slice(0, 12));
}

async function senderToken(cluster: Kind, namespace: string): Promise<string> {
  const data = await cluster.kubectl(
    "get",
    "secret",
    INTAKE.senderSecret,
    "--namespace",
    namespace,
    "--output",
    "jsonpath={.data.Authorization}",
  );
  return Buffer.from(data, "base64").toString("utf8");
}

function intakeCall(caller: string, gateway: string, at = new Date(Date.now() - 60_000)): number[] {
  return otlpRecord(at, {
    caller_kind: "virtual_key",
    virtual_key: caller,
    "http.response.status_code": 200,
    "gen_ai.request.model": "stub-priced",
    "gen_ai.usage.input_tokens": 10,
    "gen_ai.usage.output_tokens": 2,
    "agw.ai.usage.cost.total": "0.001",
    "portal.gateway": gateway,
  });
}

function rejectedRecords(body: Uint8Array): number {
  let i = 0;
  const read = () => {
    let value = 0;
    let shift = 0;
    let b = 0;
    do {
      b = body[i++];
      value += (b & 0x7f) * 2 ** shift;
      shift += 7;
    } while (b & 0x80);
    return value;
  };
  if (body.length === 0) return 0;
  if (read() !== 0x0a) return -1;
  const end = read() + i;
  while (i < end) {
    const tag = read();
    if (tag === 0x08) return read();
    if ((tag & 7) === 2) i += read();
    else read();
  }
  return 0;
}

async function exportTo(intake: string, token: string | undefined, records: number[][]) {
  const response = await fetch(`${intake}/v1/logs`, {
    method: "POST",
    headers: { "content-type": "application/x-protobuf", ...(token ? { authorization: `Bearer ${token}` } : {}) },
    body: otlpBody(records),
  });
  return { status: response.status, rejected: rejectedRecords(new Uint8Array(await response.arrayBuffer())) };
}

async function gatewaysOf(caller: string, count: number): Promise<string[]> {
  let rows: string[][] = [];
  for (let i = 0; i < 30; i++) {
    rows = await kind.psql(
      `SELECT gateway FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${caller}' ORDER BY gateway`,
    );
    if (rows.length >= count) break;
    await sleep(1000);
  }
  return rows.map((r) => r[0]);
}

async function intakeChecks(portal: Portal, gateway: string, remoteGateway: string, run: string) {
  const target = second ?? kind;
  const intake = await kind.forward("agentgateway-portal", "agentgateway-portal-otlp", 4318, await freePort());

  await check("both gateways send the access log with their own token, and the portal enforces", async () => {
    const texts = await portalMetrics();
    const def = (await tokenIDs("default")).at(-1) ?? "";
    const remote = (await tokenIDs(REMOTE.GATEWAY)).at(-1) ?? "";
    const mode = metric(texts, "journal_intake_auth_mode", { mode: "enforce" });
    return [
      mode === texts.length && lastUsed(texts, "default", def) > 0 && lastUsed(texts, REMOTE.GATEWAY, remote) > 0,
      `${mode} of ${texts.length} pods enforce; last use of default/${def}: ${lastUsed(texts, "default", def)}, of ${REMOTE.GATEWAY}/${remote}: ${lastUsed(texts, REMOTE.GATEWAY, remote)}`,
    ];
  });

  await check("an export without a known token gets 401 and is counted", async () => {
    const caller = `e2e-${run}-intake-anonymous`;
    const before = await portalMetrics();
    const none = await exportTo(intake, undefined, [intakeCall(caller, "default")]);
    const wrong = await exportTo(intake, "not-a-known-token", [intakeCall(caller, "default")]);
    const after = await portalMetrics();
    const missing =
      metric(after, "journal_intake_unauthenticated_total", { reason: "missing" }) -
      metric(before, "journal_intake_unauthenticated_total", { reason: "missing" });
    const unknown =
      metric(after, "journal_intake_unauthenticated_total", { reason: "unknown" }) -
      metric(before, "journal_intake_unauthenticated_total", { reason: "unknown" });
    const rows = await kind.psql(`SELECT count(*) FROM journal_event WHERE caller_id = '${caller}'`);
    return [
      none.status === 401 && wrong.status === 401 && missing >= 1 && unknown >= 1 && rows[0][0] === "0",
      `without a token HTTP ${none.status}, with an unknown one HTTP ${wrong.status}; counted missing +${missing}, unknown +${unknown}; ${rows[0][0]} rows`,
    ];
  });

  await check("a record that claims another gateway is refused alone and counted", async () => {
    const caller = `e2e-${run}-intake-claim`;
    const before = metric(await portalMetrics(), "journal_records_ignored_total", { reason: "gateway_mismatch" });
    const res = await exportTo(intake, await senderToken(target, REMOTE.NAMESPACE), [
      intakeCall(caller, REMOTE.GATEWAY),
      intakeCall(caller, "default"),
    ]);
    const gateways = await gatewaysOf(caller, 1);
    const counted =
      metric(await portalMetrics(), "journal_records_ignored_total", { reason: "gateway_mismatch" }) - before;
    return [
      res.status === 200 && res.rejected === 1 && gateways.join(",") === REMOTE.GATEWAY && counted >= 1,
      `HTTP ${res.status}, ${res.rejected} rejected; journal rows under ${gateways.join(",") || "none"}; gateway_mismatch +${counted}`,
    ];
  });

  await check("an HTTPRoute to a gateway's token backend sends with its token", async () => {
    const name = `e2e-${run}-intake-route`;
    const plain = "e2e-otlp-plain";
    const tokenBackend = "agentgateway-portal-otlp";
    const key = await createKey(portal, name, ["*"], "1");
    const spec = await kind.kubectl(
      "get",
      "agentgatewaybackend",
      tokenBackend,
      "--namespace",
      "ai-gateway",
      "--output",
      "jsonpath={.spec}",
    );
    const rule = (backend: string) => ({
      matches: [{ path: { type: "PathPrefix", value: `/${backend}/v1` } }],
      filters: [
        { type: "URLRewrite", urlRewrite: { path: { type: "ReplacePrefixMatch", replacePrefixMatch: "/v1" } } },
      ],
      backendRefs: [{ group: "agentgateway.dev", kind: "AgentgatewayBackend", name: backend }],
    });
    const objects = JSON.stringify({
      apiVersion: "v1",
      kind: "List",
      items: [
        {
          apiVersion: "agentgateway.dev/v1alpha1",
          kind: "AgentgatewayBackend",
          metadata: { name: plain, namespace: "ai-gateway" },
          spec: JSON.parse(spec),
        },
        {
          apiVersion: "gateway.networking.k8s.io/v1",
          kind: "HTTPRoute",
          metadata: { name: "e2e-otlp", namespace: "ai-gateway" },
          spec: {
            parentRefs: [{ name: "agentgateway", sectionName: "direct" }],
            rules: [rule(plain), rule(tokenBackend)],
          },
        },
      ],
    });
    const send = async (backend: string) => {
      const response = await fetch(`${gateway}/${backend}/v1/logs`, {
        method: "POST",
        headers: { "content-type": "application/x-protobuf", authorization: `Bearer ${key}` },
        body: otlpBody([intakeCall(`${name}-${backend}`, "default")]),
      });
      return { status: response.status, text: await response.text() };
    };
    const missing = async () =>
      metric(await portalMetrics(), "journal_intake_unauthenticated_total", { reason: "missing" });
    try {
      await kind.kubectlIn(objects, "apply", "--server-side", "--force-conflicts", "--filename", "-");
      const before = await missing();
      const without = await until(
        () => send(plain),
        (s) => s === 401,
        30,
      );
      const counted = (await missing()) - before;
      const withToken = await send(tokenBackend);
      const written = await gatewaysOf(`${name}-${tokenBackend}`, 1);
      const refused = await gatewaysOf(`${name}-${plain}`, 0);
      return [
        without.status === 401 &&
          counted >= 1 &&
          refused.length === 0 &&
          withToken.status === 200 &&
          written.join(",") === "default",
        `through a backend without the token policy HTTP ${without.status}, counted missing +${counted}, ${refused.length} rows; through the token backend HTTP ${withToken.status}, journal rows under ${written.join(",") || "none"}`,
      ];
    } finally {
      await kind.kubectlIn(objects, "delete", "--ignore-not-found", "--filename", "-");
    }
  });

  await check("a collector's ServiceAccount token writes for its gateways only", async () => {
    const caller = `e2e-${run}-intake-collector`;
    const token = (
      await kind.kubectl(
        "create",
        "token",
        COLLECTOR.name,
        "--namespace",
        COLLECTOR.namespace,
        "--audience",
        AUDIENCE,
        "--duration",
        "10m",
      )
    ).trim();
    const res = await exportTo(intake, token, [intakeCall(caller, "default"), intakeCall(caller, REMOTE.GATEWAY)]);
    const plain = (
      await kind.kubectl("create", "token", COLLECTOR.name, "--namespace", COLLECTOR.namespace, "--duration", "10m")
    ).trim();
    const otherAudience = await exportTo(intake, plain, [intakeCall(caller, "default")]);
    const gateways = await gatewaysOf(caller, 1);
    return [
      res.status === 200 && res.rejected === 1 && otherAudience.status === 401 && gateways.join(",") === "default",
      `HTTP ${res.status}, ${res.rejected} rejected; without the audience HTTP ${otherAudience.status}; journal rows under ${gateways.join(",") || "none"}`,
    ];
  });

  await check("a collector in the second gateway's cluster is checked there", async () => {
    const caller = `e2e-${run}-intake-relay`;
    const token = (
      await target.kubectl(
        "create",
        "token",
        RELAY.name,
        "--namespace",
        RELAY.namespace,
        "--audience",
        AUDIENCE,
        "--duration",
        "10m",
      )
    ).trim();
    const res = await exportTo(intake, token, [intakeCall(caller, REMOTE.GATEWAY), intakeCall(caller, "default")]);
    const gateways = await gatewaysOf(caller, 1);
    return [
      res.status === 200 && res.rejected === 1 && gateways.join(",") === REMOTE.GATEWAY,
      `HTTP ${res.status}, ${res.rejected} rejected; journal rows under ${gateways.join(",") || "none"}`,
    ];
  });

  await check("a token rotation under continuous calls loses no record", async () => {
    const name = `e2e-${run}-rotation`;
    const key = await createKey(portal, name, ["stub-priced"], "50");
    const old = await tokenIDs("default");
    let ok = 0;
    let refused = 0;
    let running = true;
    const calls = (async () => {
      while (running) {
        const r = await chat(gateway, key, "stub-priced");
        if (r.status === 200) ok++;
        else refused++;
        await sleep(400);
      }
    })();
    let id = "";
    let switched = false;
    try {
      id = (await otlpToken("default", "ai-gateway", kind)).trim().split("\n").at(-1) ?? "";
      for (let i = 0; i < 90 && !switched; i++) {
        switched = lastUsed(await portalMetrics(), "default", id) > 0;
        if (!switched) await sleep(1000);
      }
      await sleep(5000);
    } finally {
      running = false;
      await calls;
    }
    let rows: string[][] = [];
    for (let i = 0; i < 90; i++) {
      rows = await kind.psql(
        `SELECT count(*) FROM journal_event WHERE caller_kind = 'virtual_key' AND caller_id = '${name}'`,
      );
      if (Number(rows[0][0]) >= ok) break;
      await sleep(1000);
    }
    await sleep(20_000);
    for (const retired of old) {
      await kind.must([
        "bun",
        "run",
        join(root, "hack/otlp-token.ts"),
        "retire",
        "--gateway",
        "default",
        "--token",
        retired,
        "--sender-namespace",
        "ai-gateway",
        "--idle",
        "15",
        "--confirm",
        "--portal-kubeconfig",
        kind.kubeconfig,
        "--portal-secret",
        INTAKE.portalSecret,
      ]);
    }
    const left = await tokenIDs("default");
    const retireCurrent = (senderNamespace: string) =>
      kind.run("bun", [
        "run",
        join(root, "hack/otlp-token.ts"),
        "retire",
        "--gateway",
        "default",
        "--token",
        id,
        "--sender-namespace",
        senderNamespace,
        "--idle",
        "0",
        "--confirm",
        "--portal-kubeconfig",
        kind.kubeconfig,
        "--portal-secret",
        INTAKE.portalSecret,
      ]);
    const current = await retireCurrent("ai-gateway");
    const elsewhere = await retireCurrent("agp-fixtures");
    const kept = (await tokenIDs("default")).join(",") === id;
    return [
      switched &&
        ok > 0 &&
        refused === 0 &&
        Number(rows[0][0]) === ok &&
        left.join(",") === id &&
        current.code !== 0 &&
        current.output.includes("still holds") &&
        elsewhere.code !== 0 &&
        elsewhere.output.includes("does not exist") &&
        kept,
      `the gateway switched to ${id}: ${switched}; ${ok} calls answered 200, ${refused} otherwise, ${rows[0][0]} journal rows; tokens left ${left.join(",")}, retired ${old.join(",")}; retiring the token the gateway holds: exit ${current.code}, with a namespace without the sender's Secret: exit ${elsewhere.code}, kept: ${kept}`,
    ];
  });

  if (!second) await grantChecks(remoteGateway);
}

async function lateCall(run: string): Promise<string> {
  const now = new Date();
  const at = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 15, 12));
  const caller = `e2e-${run}-late`;
  const intake = await kind.forward("agentgateway-portal", "agentgateway-portal-otlp", 4318, await freePort());
  const res = await exportTo(intake, await senderToken(kind, "ai-gateway"), [intakeCall(caller, "default", at)]);
  if (res.status !== 200 || res.rejected !== 0 || (await gatewaysOf(caller, 1)).length !== 1) {
    throw new Error(`the late call was not recorded: HTTP ${res.status}, ${res.rejected} rejected`);
  }
  return at.toISOString().slice(0, 7);
}

const ACCESS_LOG_POLICY = "agentgateway-portal-keys-access-log";
const OWN_BACKEND = { backendRef: { namespace: null }, filter: "has(llm.requestModel)" };

async function patchAccessLog(otlp: Record<string, unknown>) {
  await kind.kubectl(
    "patch",
    "agentgatewaypolicy",
    ACCESS_LOG_POLICY,
    "--namespace",
    REMOTE.NAMESPACE,
    "--type",
    "merge",
    "--patch",
    JSON.stringify({ spec: { frontend: { accessLog: { otlp } } } }),
  );
}

async function accessLogStatus(): Promise<string> {
  return kind.kubectl(
    "get",
    "agentgatewaypolicy",
    ACCESS_LOG_POLICY,
    "--namespace",
    REMOTE.NAMESPACE,
    "--output",
    "jsonpath={.status.ancestors[*].conditions[*].message}",
  );
}

function exported(texts: string[]): number {
  return metric(texts, "journal_records_ignored_total", { reason: "no_cost" });
}

async function grantChecks(remoteGateway: string) {
  await check("an access log policy of another namespace cannot send through a gateway's token backend", async () => {
    const def = (await tokenIDs("default")).at(-1) ?? "";
    const remote = (await tokenIDs(REMOTE.GATEWAY)).at(-1) ?? "";
    const send = async () => {
      for (let i = 0; i < 5; i++) await chat(remoteGateway, "not-a-key", "stub-priced");
    };
    let status = "";
    let crossed = 0;
    let control = 0;
    let remoteUsed = false;
    try {
      await patchAccessLog({ backendRef: { namespace: "ai-gateway" }, filter: "true" });
      for (let i = 0; i < 30 && !status.includes("ReferenceGrant"); i++) {
        await sleep(1000);
        status = await accessLogStatus();
      }
      await sleep(3000);
      const before = await portalMetrics();
      await send();
      await sleep(15_000);
      const after = await portalMetrics();
      crossed = exported(after) - exported(before);
      const defaultUsed = lastUsed(after, "default", def) > lastUsed(before, "default", def);

      await patchAccessLog({ backendRef: { namespace: null }, filter: "true" });
      await sleep(5000);
      const base = await portalMetrics();
      await send();
      for (let i = 0; i < 30 && control < 5; i++) {
        await sleep(1000);
        const now = await portalMetrics();
        control = exported(now) - exported(base);
        remoteUsed = lastUsed(now, REMOTE.GATEWAY, remote) > lastUsed(base, REMOTE.GATEWAY, remote);
      }
      if (defaultUsed) crossed = Math.max(crossed, 1);
    } finally {
      await patchAccessLog(OWN_BACKEND);
    }
    return [
      status.includes("ReferenceGrant") && crossed === 0 && control >= 5 && remoteUsed,
      `policy status: ${status.trim() || "none"}; records through the other namespace's backend: ${crossed}; through its own backend: ${control}, its token used: ${remoteUsed}`,
    ];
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

async function alertSetup(): Promise<Record<string, unknown>> {
  const secret = {
    apiVersion: "v1",
    kind: "Secret",
    metadata: { name: ALERTS.secret, namespace: "agentgateway-portal" },
    stringData: { url: ALERTS.url, "signing-key": randomBytes(32).toString("hex") },
  };
  await kind.must(
    ["kubectl", "--kubeconfig", kind.kubeconfig, "apply", "--server-side", "--force-conflicts", "-f", "-"],
    JSON.stringify(secret),
  );
  const ref = (key: string) => ({ secretKeyRef: { name: ALERTS.secret, key } });
  return {
    alerts: { channels: [{ name: ALERTS.channel, type: "webhook", url: ref("url"), signingKey: ref("signing-key") }] },
    budgets: { alerts: { cost_center: { channel: ALERTS.channel } } },
  };
}

async function remoteSetup(fixtures: string): Promise<(cidrs: string[]) => string> {
  const target = second ?? kind;
  const vars: Record<string, string> = {
    ...REMOTE,
    OTLP_HOST: second
      ? `portal-otlp.${REMOTE.NAMESPACE}.svc.cluster.local`
      : "agentgateway-portal-otlp.agentgateway-portal.svc.cluster.local",
    OTLP_PORT: "4318",
  };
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
    await patchAccessLog(OWN_BACKEND);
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
    "--token-review",
  ]);
  await intakeSetup(target);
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
      gatewayPolicy: { accessLog: { tokenSecret: INTAKE.senderSecret } },
      journal: {
        intake: {
          auth: {
            enabled: true,
            tokenHashesSecret: INTAKE.portalSecret,
            collectors: [
              {
                name: "fixtures",
                namespace: COLLECTOR.namespace,
                serviceAccount: COLLECTOR.name,
                gateways: ["default"],
              },
              {
                name: "relay",
                cluster: REMOTE.GATEWAY,
                namespace: RELAY.namespace,
                serviceAccount: RELAY.name,
                gateways: [REMOTE.GATEWAY],
              },
            ],
          },
        },
      },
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
      kind.portalSource(),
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
    const alertValues = values.release ? {} : await alertSetup();
    const installPortal = (sets: string[]) =>
      kind.installPortal(
        source,
        `http://127.0.0.1:${portalPort}`,
        IN_CLUSTER_ISSUER,
        sets,
        remoteValues &&
          ((cidrs) => JSON.stringify({ ...JSON.parse(remoteValues(cidrs)), ...alertValues, ...FOCUS_EXPORT_VALUES })),
      );
    await installPortal([]);
    const portalURL = await kind.forward("agentgateway-portal", "agentgateway-portal", 8080, portalPort);
    const gateway = await kind.forward("ai-gateway", "agentgateway", 8080, await freePort());
    const issuer = await kind.forward("agp-fixtures", "fixtures", 8080, await freePort());
    kind.say(`running the checks against agentgateway ${version} and the portal from ${source.describe}`);
    const portal = new Portal(portalURL, issuer);
    const prefix = await checks(portal, gateway);
    let people = "";
    let mint = "";
    if (!values.release) {
      await check("the portal names the configured currency in /me", async () => {
        const res = await portal.call("GET", "/me");
        const currency = res.status === 200 ? (JSON.parse(res.text) as { currency?: string }).currency : undefined;
        return [currency === "EUR", `GET /me: HTTP ${res.status}, currency ${currency}`];
      });
      people = await kind.forward("ai-gateway", "agentgateway", 8082, await freePort());
      mint = await kind.forward("agp-fixtures", "fixtures", 8082, await freePort());
      await resetBudgets(kind, portal);
      kind.say("waiting until the gateway accepts the provider's signing key");
      await waitForSigningKey(people, mint, run);
      kind.say("running the checks of budgets beyond keys");
      await budgetChecks({
        kind,
        portal,
        check,
        gateway: people,
        mint,
        run,
        perCall: PRICED.total,
        alertChannel: ALERTS.channel,
        logToJournal: () => accessLog(kind, remoteValues !== undefined, false),
      });
      kind.say("running the checks of budget requests and raises");
      await requestChecks({ kind, portal, check, gateway: people, mint, run, perCall: PRICED.total, keys: gateway });
    }
    if (remoteValues) {
      const remoteGateway = await (second ?? kind).forward(REMOTE.NAMESPACE, "agentgateway", 8080, await freePort());
      kind.say(`running the checks of the gateway ${REMOTE.GATEWAY}${second ? ` in ${second.cluster}` : ""}`);
      await remoteChecks(portal, gateway, remoteGateway, prefix.slice("e2e-".length, -1));
      kind.say("running the checks of the OTLP intake's credentials");
      await intakeChecks(portal, gateway, remoteGateway, prefix.slice("e2e-".length, -1));
    }
    if (!values.release) {
      kind.say("running the checks of the claim that names people");
      await personClaimChecks({
        kind,
        portal,
        check,
        gateway: people,
        mint,
        run,
        tokenBackend: remoteValues !== undefined,
        reinstall: async (sets) => {
          await installPortal(sets);
          await kind.forward("agentgateway-portal", "agentgateway-portal", 8080, portalPort);
        },
      });
      kind.say("running the checks of the FOCUS export CronJob");
      await focusExportChecks({ kind, portal, check, run, lateCall: () => lateCall(run) });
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
      await kind.collectLogs(logs, [
        ...(values.superset ? SUPERSET_DUMPS : []),
        ...(values.release ? [] : FOCUS_EXPORT_DUMPS),
        ...remoteDumps,
      ]);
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
