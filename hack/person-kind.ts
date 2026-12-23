import { token } from "./budgets-kind.ts";
import { chat, type Kind, Portal, sleep, units } from "./kind.ts";

type Check = (name: string, body: () => Promise<[boolean, string]>) => Promise<void>;

type Budget = { dimension: string; entries: { name: string; value: string }[]; used: string };

type MyUsage = { calls: number; budgets: Budget[]; budgets_unavailable: boolean; person_id_missing: boolean };

type Spec = Record<string, unknown>;

export type PersonRun = {
  kind: Kind;
  portal: Portal;
  check: Check;
  gateway: string;
  mint: string;
  run: string;
  tokenBackend: boolean;
  reinstall: (sets: string[]) => Promise<void>;
};

const ADMIN2 = { username: "admin2", oid: "oid-2f93d6b0-admin2" };

async function apply(kind: Kind, name: string, change: (spec: Spec) => void) {
  const live = JSON.parse(
    await kind.kubectl("get", "agentgatewaypolicy", "--namespace", "ai-gateway", name, "--output", "json"),
  ) as { apiVersion: string; kind: string; spec: Spec };
  change(live.spec);
  const object = {
    apiVersion: live.apiVersion,
    kind: live.kind,
    metadata: { name, namespace: "ai-gateway" },
    spec: live.spec,
  };
  await kind.kubectlIn(JSON.stringify(object), "apply", "--server-side", "--force-conflicts", "--filename", "-");
}

export function accessLog(kind: Kind, tokenBackend: boolean, person: boolean) {
  return apply(kind, "people-access-log", (spec) => {
    const log = (spec.frontend as { accessLog: { attributes: { add: { name: string }[] }; otlp: Spec } }).accessLog;
    log.attributes.add = log.attributes.add.filter((a) => a.name !== "portal.person");
    if (person) log.attributes.add.push({ name: "portal.person", expression: 'jwt["oid"]' } as { name: string });
    if (tokenBackend) {
      log.otlp.backendRef = { group: "agentgateway.dev", kind: "AgentgatewayBackend", name: "agentgateway-portal-otlp" };
    }
  });
}

function personEntries(kind: Kind, expression: string) {
  return apply(kind, "people-budgets", (spec) => {
    const global = (spec.traffic as { rateLimit: { global: { descriptors: { entries: Spec[] }[] } } }).rateLimit.global;
    for (const d of global.descriptors) {
      for (const e of d.entries) if (e.name === "user") e.expression = expression;
    }
  });
}

async function journalled(portal: Portal, caller: string): Promise<number> {
  const month = new Date().toISOString().slice(0, 7);
  const page = await portal.call(
    "GET",
    `/usage?by=person&from=${month}&to=${month}&caller_kind=person&caller=${encodeURIComponent(caller)}`,
  );
  if (page.status !== 200) throw new Error(`GET /usage answered ${page.status}: ${page.text}`);
  return (JSON.parse(page.text) as { total: { requests: number } }).total.requests;
}

async function waitJournalled(portal: Portal, caller: string, wanted: number, seconds = 45): Promise<number> {
  const start = Date.now();
  let seen = 0;
  while (Date.now() - start < seconds * 1000) {
    seen = await journalled(portal, caller);
    if (seen >= wanted) return seen;
    await sleep(2000);
  }
  return seen;
}

async function myUsage(person: Portal): Promise<MyUsage> {
  const page = await person.call("GET", "/me/usage");
  if (page.status !== 200) throw new Error(`GET /me/usage answered ${page.status}: ${page.text}`);
  return JSON.parse(page.text) as MyUsage;
}

function ownTier(mine: MyUsage): Budget | undefined {
  return mine.budgets.find(
    (b) => b.dimension === "tier/user" && b.entries.some((e) => e.name === "user" && e.value === ADMIN2.oid),
  );
}

export async function personClaimChecks(r: PersonRun) {
  const { kind, portal, check, gateway, run } = r;
  const gatewaySubject = `app-${run}-admin2`;
  const bearer = await token(r.mint, gatewaySubject, [], `CC-${run}`, ADMIN2.oid);
  await accessLog(kind, r.tokenBackend, false);

  await check("without people.idClaim, a person whose gateway token has another subject sees an empty month", async () => {
    const statuses: number[] = [];
    let recorded = 0;
    for (let i = 0; i < 3 && recorded === 0; i++) {
      statuses.push((await chat(gateway, bearer, "stub-priced", { prefix: "" })).status);
      recorded = await waitJournalled(portal, gatewaySubject, 1, 20);
    }
    const person = new Portal(portal.base, portal.issuer);
    await person.signIn(ADMIN2.username);
    const mine = await myUsage(person);
    const ok =
      statuses.includes(200) &&
      recorded >= 1 &&
      mine.calls === 0 &&
      mine.budgets.length === 0 &&
      !mine.budgets_unavailable &&
      !mine.person_id_missing;
    return [
      ok,
      `calls ${statuses.join(",")}; ${recorded} journalled under the gateway's subject; My usage ${mine.calls} calls, budgets ${JSON.stringify(mine.budgets)}`,
    ];
  });

  kind.say("reading the claim oid for people: access log, budget policy and the portal with people.idClaim=oid");
  await accessLog(kind, r.tokenBackend, true);
  await personEntries(kind, "default(jwt.oid, jwt.sub)");
  await r.reinstall(["people.idClaim=oid"]);
  const before = await journalled(portal, ADMIN2.oid);

  await check("with people.idClaim oid, My usage shows the person's calls and own budgets", async () => {
    const person = new Portal(portal.base, portal.issuer);
    await person.signIn(ADMIN2.username);
    const statuses: number[] = [];
    let mine = await myUsage(person);
    for (let i = 0; i < 3 && !(mine.calls > before && ownTier(mine)); i++) {
      statuses.push((await chat(gateway, bearer, "stub-priced", { prefix: "" })).status);
      await waitJournalled(portal, ADMIN2.oid, before + 1, 20);
      mine = await myUsage(person);
    }
    const recorded = await journalled(portal, ADMIN2.oid);
    const tier = ownTier(mine);
    const ok =
      statuses.includes(200) &&
      recorded > before &&
      mine.calls === recorded &&
      !mine.person_id_missing &&
      tier !== undefined &&
      units(tier.used) > 0n;
    return [
      ok,
      `calls ${statuses.join(",")}; ${recorded} journalled under the oid, ${before} of them by earlier runs; My usage ${mine.calls} calls, budgets ${JSON.stringify(mine.budgets)}`,
    ];
  });
}
