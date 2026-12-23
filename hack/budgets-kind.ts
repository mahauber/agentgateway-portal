import { chat, type Kind, Portal, sleep, units, until } from "./kind.ts";

const PORTAL_CACHE_MS = 16_000;

type Check = (name: string, body: () => Promise<[boolean, string]>) => Promise<void>;

type Amount = { dimension: string; values: string[]; amount: string; source: string; state: string; message?: string };

type Budget = {
  dimension: string;
  entries: { name: string; value: string }[];
  amount: string;
  used: string;
  used_up: boolean;
  carried?: string;
};

type AuditRow = { kind: string; actor: string; reason: string; budget?: { dimension: string; values: string[] } };

export type BudgetRun = {
  kind: Kind;
  portal: Portal;
  check: Check;
  gateway: string;
  mint: string;
  run: string;
  perCall: string;
  alertChannel?: string;
  logToJournal: () => Promise<void>;
};

export async function token(
  mint: string,
  sub: string,
  groups: string[],
  costCenter: string,
  oid?: string,
): Promise<string> {
  const response = await fetch(`${mint}/mint`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ sub, oid, name: sub, groups, cost_center: costCenter, audience: "agentgateway" }),
  });
  if (!response.ok) throw new Error(`mint answered ${response.status}`);
  return ((await response.json()) as { access_token: string }).access_token;
}

async function amounts(portal: Portal): Promise<Amount[]> {
  const page = await portal.call("GET", "/budgets");
  if (page.status !== 200) throw new Error(`GET /budgets answered ${page.status}: ${page.text}`);
  return (JSON.parse(page.text) as { amounts: Amount[] }).amounts;
}

async function active(portal: Portal, dimension: string, values: string[], amount: string, seconds = 150) {
  const start = Date.now();
  let last: Amount | undefined;
  while (Date.now() - start < seconds * 1000) {
    last = (await amounts(portal)).find((a) => a.dimension === dimension && a.values.join("/") === values.join("/"));
    if (last && last.amount === amount && last.state === "active") return { ok: true, last, ms: Date.now() - start };
    await sleep(2000);
  }
  return { ok: false, last, ms: Date.now() - start };
}

async function loadedConfigs(kind: Kind): Promise<string[]> {
  const names = await kind.kubectl(
    "get",
    "pods",
    "--namespace",
    "agp-ratelimit",
    "--selector",
    "app.kubernetes.io/name=ratelimit",
    "--output",
    "jsonpath={.items[*].metadata.name}",
  );
  return Promise.all(
    names
      .trim()
      .split(/\s+/)
      .map((name) => kind.kubectl("get", "--raw", `/api/v1/namespaces/agp-ratelimit/pods/${name}:6070/proxy/rlconfig`)),
  );
}

type AlertEntry = {
  rule: string;
  budget: string | null;
  value: string | null;
  threshold: number | null;
  channel: string;
  status: string;
  attempts: number;
  error: string | null;
  message: string;
};

async function alerts(portal: Portal): Promise<AlertEntry[]> {
  const page = await portal.call("GET", "/alerts");
  if (page.status !== 200) throw new Error(`GET /alerts answered ${page.status}: ${page.text}`);
  return (JSON.parse(page.text) as { alerts: AlertEntry[] }).alerts;
}

export async function waitForSigningKey(gateway: string, mint: string, run: string) {
  const bearer = await token(mint, `e2e-${run}-signing-key`, [], `CC-${run}`);
  const last = await until(
    () => chat(gateway, bearer, "stub-priced", { prefix: "" }),
    (s) => s === 200,
    330,
  );
  if (last.status !== 200) throw new Error(`the gateway answers the provider's token ${last.status}: ${last.text}`);
}

export async function resetBudgets(kind: Kind, portal: Portal) {
  kind.say("removing the budget counters, amounts and open requests of earlier runs");
  await valkey(kind, "FLUSHALL");
  const reason = "kind end-to-end test, reset";
  const start = Date.now();
  for (;;) {
    const left = (await amounts(portal)).filter((a) => a.source === "portal");
    if (left.length === 0) break;
    if (Date.now() - start > 60_000) throw new Error(`amounts of an earlier run stay: ${JSON.stringify(left)}`);
    for (const { dimension, values, amount } of left) {
      const answer = await portal.call("PUT", "/budgets/amounts", {
        dimension,
        values,
        amount: null,
        seen: amount,
        reason,
      });
      if (answer.status === 409) await sleep(2000);
      else body(answer, 200, "PUT /budgets/amounts");
    }
  }
  const list = body<{ requests: Request[] }>(await portal.call("GET", "/budget-requests"), 200, "GET /budget-requests");
  for (const { id } of list.requests.filter((q) => q.state === "open")) {
    const path = `/budget-requests/${id}/decline`;
    body(await portal.call("POST", path, { reason }), 200, `POST ${path}`);
  }
}

async function set(portal: Portal, dimension: string, values: string[], amount: string, seen: string | null) {
  const answer = await portal.call("PUT", "/budgets/amounts", {
    dimension,
    values,
    amount,
    seen,
    reason: "kind end-to-end test",
  });
  if (answer.status !== 200) throw new Error(`PUT /budgets/amounts answered ${answer.status}: ${answer.text}`);
}

async function spend(gateway: string, bearer: string, most: number): Promise<number[]> {
  const statuses: number[] = [];
  while (statuses.length < most && statuses.at(-1) !== 429) {
    statuses.push((await chat(gateway, bearer, "stub-priced", { prefix: "" })).status);
    await sleep(300);
  }
  return statuses;
}

function allowed(amount: string, perCall: string, already = 0n): number {
  const left = units(amount) - already;
  return Number((left + units(perCall) - 1n) / units(perCall));
}

async function pods(kind: Kind): Promise<string> {
  return (
    await kind.kubectl(
      "get",
      "pods",
      "--namespace",
      "agp-ratelimit",
      "--selector",
      "app.kubernetes.io/name=ratelimit",
      "--output",
      "jsonpath={range .items[*]}{.metadata.name}:{.status.containerStatuses[0].restartCount} {end}",
    )
  ).trim();
}

async function replaceData(kind: Kind, namespace: string, name: string, key: string, data: string) {
  const cm = JSON.parse(await kind.kubectl("get", "configmap", "--namespace", namespace, name, "--output", "json")) as {
    data: Record<string, string>;
  };
  cm.data = { [key]: data };
  await kind.kubectlIn(JSON.stringify(cm), "replace", "--filename", "-");
}

export async function budgetChecks(r: BudgetRun) {
  const { portal, check, gateway, run, perCall, kind } = r;
  const ann = await token(r.mint, `e2e-${run}-ann`, [], `CC-${run}`);
  const bob = await token(r.mint, `e2e-${run}-bob`, [], `CC-${run}`);
  const potCenter = `CC-POT-${run}`;
  const carl = await token(r.mint, `e2e-${run}-carl`, ["budget-large"], potCenter);
  let restarts = "";

  await check("the tier amount from Git is rendered, reloaded and confirmed by every replica", async () => {
    const got = await active(portal, "tier/user", ["small"], "0.02");
    restarts = await pods(kind);
    return [got.ok, `small tier ${JSON.stringify(got.last)} after ${got.ms} ms; rate limit pods ${restarts}`];
  });

  await check("the gateway refuses a person once the tier's amount is used up, and only that person", async () => {
    const want = allowed("0.02", perCall);
    const statuses = await spend(gateway, ann, want + 3);
    const other = (await chat(gateway, bob, "stub-priced", { prefix: "" })).status;
    const passed = statuses.filter((s) => s === 200).length;
    const ok = statuses.at(-1) === 429 && passed >= want && passed <= want + 1 && other === 200;
    return [ok, `€0.02 at €${perCall} a call: statuses ${statuses.join(",")}, another person of the tier ${other}`];
  });

  await check("an amount set in the portal reloads without a restart and applies", async () => {
    await set(portal, "tier/user", ["small"], "0.04", null);
    const got = await active(portal, "tier/user", ["small"], "0.04");
    const after = await pods(kind);
    const statuses = got.ok ? await spend(gateway, ann, 6) : [];
    const ok = got.ok && statuses[0] === 200 && statuses.at(-1) === 429 && after === restarts;
    return [
      ok,
      `active after ${got.ms} ms (${JSON.stringify(got.last)}); statuses ${statuses.join(",")}; pods ${restarts} before, ${after} after`,
    ];
  });

  await check("a cost centre's pot from the portal limits everyone in it", async () => {
    await set(portal, "cost_center", [potCenter], "0.01", null);
    const got = await active(portal, "cost_center", [potCenter], "0.01");
    const want = allowed("0.01", perCall);
    const statuses = got.ok ? await spend(gateway, carl, want + 3) : [];
    const passed = statuses.filter((s) => s === 200).length;
    const ok = got.ok && statuses.at(-1) === 429 && passed >= want && passed <= want + 1;
    return [ok, `pot €0.01 active after ${got.ms} ms; a person of the large tier there: ${statuses.join(",")}`];
  });

  if (r.alertChannel) {
    const channel = r.alertChannel;
    await check("the used-up pot alerts its budget's channel once at 80 and once at 100 percent", async () => {
      const start = Date.now();
      let found: AlertEntry[] = [];
      while (Date.now() - start < 150_000) {
        found = (await alerts(portal)).filter((a) => a.rule === "cost_center_budget" && a.value === potCenter);
        if (found.length >= 2) break;
        await sleep(5000);
      }
      await sleep(65_000);
      const again = (await alerts(portal)).filter((a) => a.rule === "cost_center_budget" && a.value === potCenter);
      const thresholds = again.map((a) => a.threshold).sort((x, y) => (x ?? 0) - (y ?? 0));
      const ok =
        again.length === 2 &&
        thresholds.join(",") === "80,100" &&
        again.every((a) => a.budget === "cost_center" && a.channel === channel && a.message.includes(potCenter));
      return [
        ok,
        `after ${Date.now() - start} ms: ${again.map((a) => `${a.threshold} % to ${a.channel} ${a.status} (${a.attempts} tries: ${a.error ?? "sent"})`).join("; ")}`,
      ];
    });
  }

  await check("the audit log lists the amounts set in the portal with actor and reason", async () => {
    const audit = await portal.call("GET", "/audit?kind=amount");
    const rows = JSON.parse(audit.text) as AuditRow[];
    const mine = rows.filter((a) => a.reason === "kind end-to-end test" && a.actor === "admin1");
    const ok =
      audit.status === 200 &&
      mine.some((a) => a.budget?.values[0] === potCenter) &&
      rows.every((a) => a.kind === "amount");
    return [ok, `${audit.status}: ${mine.length} rows of this run`];
  });

  await check("Usage shows an opened person's tier and use from the rate limit service", async () => {
    const month = new Date().toISOString().slice(0, 7);
    const opened = async (who: string) => {
      const usage = await portal.call(
        "GET",
        `/usage?by=model&from=${month}&to=${month}&caller_kind=person&caller=e2e-${run}-${who}`,
      );
      const page = JSON.parse(usage.text) as { budgets: Budget[]; budgets_unavailable: boolean };
      return {
        status: usage.status,
        unavailable: page.budgets_unavailable,
        tiers: page.budgets.filter((b) => b.dimension === "tier/user"),
      };
    };
    const tierOf = (b: Budget) => b.entries.find((e) => e.name === "tier")?.value;
    const a = await opened("ann");
    const c = await opened("carl");
    const ok =
      a.status === 200 &&
      !a.unavailable &&
      a.tiers.length === 1 &&
      tierOf(a.tiers[0]) === "small" &&
      a.tiers[0].amount === "0.04" &&
      a.tiers[0].used === "0.04" &&
      a.tiers[0].used_up &&
      c.tiers.length === 1 &&
      tierOf(c.tiers[0]) === "large" &&
      units(c.tiers[0].used) > 0n;
    return [ok, `ann ${JSON.stringify(a)}; carl ${JSON.stringify(c)}`];
  });

  await tierChangeCheck(r);

  await check("a valid hand edit of the amounts is taken over and audited", async () => {
    const hand = `CC-HAND-${run}`;
    const current = await kind.kubectl(
      "get",
      "configmap",
      "--namespace",
      "ai-gateway",
      "budget-amounts-default",
      "--output",
      "jsonpath={.data.amounts\\.yaml}",
    );
    await replaceData(
      kind,
      "ai-gateway",
      "budget-amounts-default",
      "amounts.yaml",
      `${current}- descriptor: [cost_center]\n  values: [${hand}]\n  units: 50000\n`,
    );
    const got = await active(portal, "cost_center", [hand], "0.50");
    const audit = JSON.parse(
      (await portal.call("GET", "/audit?kind=amount&actor=outside%20the%20portal")).text,
    ) as AuditRow[];
    const ok = got.ok && audit.some((a) => a.budget?.values[0] === hand);
    return [ok, `taken over after ${got.ms} ms (${JSON.stringify(got.last)}); ${audit.length} rows outside the portal`];
  });

  await check("a change of the rendered configuration is set back and every replica counts on it again", async () => {
    await replaceData(
      kind,
      "agp-ratelimit",
      "budget-ratelimit-default",
      "config.yaml",
      '{"domain":"agentgateway-portal","descriptors":[]}\n',
    );
    const start = Date.now();
    const seconds = () => Math.round((Date.now() - start) / 1000);
    let restored = 0;
    while (restored === 0 && seconds() < 60) {
      const data = await kind.kubectl(
        "get",
        "configmap",
        "--namespace",
        "agp-ratelimit",
        "budget-ratelimit-default",
        "--output",
        "jsonpath={.data.config\\.yaml}",
      );
      if (data.includes('"small"')) restored = seconds();
      else await sleep(2000);
    }
    if (restored === 0) return [false, "still empty after 60 s"];
    await sleep(PORTAL_CACHE_MS);
    let emptied = 0;
    while (seconds() < 240) {
      const missing = (await loadedConfigs(kind)).filter((config) => !config.includes("tier_small")).length;
      emptied = Math.max(emptied, missing);
      if (missing === 0) {
        return [
          true,
          `set back after about ${restored} s, loaded by every replica after ${seconds()} s; ${emptied} had loaded the change`,
        ];
      }
      await sleep(2000);
    }
    return [false, `set back after about ${restored} s, but a replica still lacks the budgets after ${seconds()} s`];
  });
}

async function tieredPerson(r: BudgetRun, subject: string) {
  const month = new Date().toISOString().slice(0, 7);
  const bearers: Record<string, string> = {
    small: await token(r.mint, subject, [], `CC-${r.run}`),
    large: await token(r.mint, subject, ["budget-large"], `CC-${r.run}`),
  };
  const person = {
    seen: [] as string[],
    calls: 0,
    own: [] as Budget[],
    async call(tier: string): Promise<number> {
      const { status } = await chat(r.gateway, bearers[tier], "stub-priced", { prefix: "" });
      person.seen.push(`${tier} ${status}`);
      if (status === 200) person.calls++;
      return status;
    },
    async shows(tier: string): Promise<boolean> {
      const start = Date.now();
      while (Date.now() - start < 45_000) {
        const usage = await r.portal.call(
          "GET",
          `/usage?by=person&from=${month}&to=${month}&caller_kind=person&caller=${subject}`,
        );
        const page = JSON.parse(usage.text) as { budgets: Budget[]; total: { requests: number } };
        person.own = page.budgets.filter((b) => b.dimension === "tier/user");
        const [b, ...more] = person.own;
        const one = b !== undefined && more.length === 0 && b.entries.some((e) => e.name === "tier" && e.value === tier);
        if (one && page.total.requests > 0 && units(b.used) === units(r.perCall) * BigInt(person.calls)) return true;
        await sleep(2000);
      }
      return false;
    },
    async settle(tier: string, wanted = 200): Promise<boolean> {
      for (let i = 0; i < 3; i++) {
        if ((await person.call(tier)) !== wanted) return false;
        if (await person.shows(tier)) return true;
      }
      return false;
    },
  };
  return person;
}

async function tierChangeCheck(r: BudgetRun) {
  const { portal, check, run, perCall } = r;
  await r.logToJournal();

  await check("a person whose tier changes keeps one budget for the month, there and back", async () => {
    const dora = `e2e-${run}-dora`;
    const person = await tieredPerson(r, dora);
    const spendMore = async () => {
      for (let i = 0; i < 5; i++) await person.call("large");
      return person.shows("large");
    };
    const settled =
      (await person.settle("small")) &&
      (await person.settle("large")) &&
      (await spendMore()) &&
      (await person.settle("small"));
    const { own, calls } = person;
    const refused = await person.call("small");
    const again = await person.call("large");
    const inValkey = await counter(r.kind, dora);
    const audit = JSON.parse((await portal.call("GET", "/audit?kind=carry_over")).text) as (AuditRow & {
      result: string;
    })[];
    const mine = audit.filter((a) => a.budget?.values.includes(dora));
    const ok =
      settled &&
      refused === 429 &&
      again === 200 &&
      own[0].used_up &&
      units(own[0].used) > units(own[0].amount) &&
      units(own[0].carried ?? "0") > 0n &&
      BigInt(inValkey) * 10n ** 13n === units(perCall) * BigInt(calls) &&
      mine.length >= 2 &&
      mine.length <= 3 &&
      mine.every((a) => a.result === "done" && a.actor === "portal");
    return [
      ok,
      `calls ${person.seen.join(", ")}; own budget ${JSON.stringify(own)}; ${inValkey} units on the counter of small after ${calls} calls; audit ${mine.map((a) => `${a.budget?.values[0]}: ${a.reason}`).join("; ")}`,
    ];
  });

  await check("a person back in a used-up tier is shown there after a 429 and calls again after a raise", async () => {
    const eli = `e2e-${run}-eli`;
    const person = await tieredPerson(r, eli);
    if (!(await person.settle("small"))) return [false, `small was never settled: ${person.seen.join(", ")}`];
    while (person.seen.length < 12 && person.seen.at(-1) !== "small 429") {
      await person.call("small");
      await sleep(300);
    }
    const moved = await person.settle("large");
    const back = await person.settle("small", 429);
    const [shown] = person.own;
    if (!moved || !back || !shown) {
      return [false, `calls ${person.seen.join(", ")}; own budget ${JSON.stringify(person.own)}`];
    }
    const raise = body<{ raise: Raise }>(
      await portal.call("POST", "/raises", {
        target: { kind: "budget", dimension: shown.dimension, values: shown.entries.map((e) => e.value) },
        amount: "0.04",
        reason: "kind end-to-end test",
      }),
      201,
      "POST /raises",
    ).raise;
    const after = await person.call("small");
    const ok =
      shown.used_up &&
      units(shown.used) > units(shown.amount) &&
      raise.state === "applied" &&
      raise.used_up === false &&
      after === 200;
    return [
      ok,
      `calls ${person.seen.join(", ")}; shown ${JSON.stringify(shown)}; raise of ${raise.amount} leaves ${raise.counter} before, used up ${raise.used_up}`,
    ];
  });
}

type Request = { id: number; state: string; amount: string; decision: string; granted: string | null };

type Raise = {
  state: string;
  amount: string;
  requested: string;
  counter: string;
  capped: boolean;
  used_up: boolean | null;
};

const EMPLOYEE1 = "9c4e1f20-employee1";

function body<T>(answer: { status: number; text: string }, want: number, what: string): T {
  if (answer.status !== want) throw new Error(`${what} answered ${answer.status}: ${answer.text}`);
  return JSON.parse(answer.text) as T;
}

async function myRequest(person: Portal, target: unknown, amount: string, reason: string): Promise<Request> {
  const answer = await person.call("POST", "/me/budget-requests", { target, amount, reason });
  return body<{ request: Request }>(answer, 201, "POST /me/budget-requests").request;
}

async function mine(person: Portal, id: number): Promise<Request | undefined> {
  const list = body<{ requests: Request[] }>(
    await person.call("GET", "/me/budget-requests"),
    200,
    "GET /me/budget-requests",
  );
  return list.requests.find((r) => r.id === id);
}

async function valkey(kind: Kind, ...args: string[]): Promise<string> {
  const out = await kind.kubectl(
    "exec",
    "--namespace",
    "agp-ratelimit",
    "deploy/valkey",
    "--",
    "valkey-cli",
    "-e",
    ...args,
  );
  return out.trim();
}

async function counter(kind: Kind, subject: string): Promise<number> {
  const keys = (await valkey(kind, "--scan", "--pattern", `*_tier_small_user_${subject}_*`)).split("\n");
  if (keys.length !== 1 || !keys[0]) throw new Error(`counters of ${subject}: ${JSON.stringify(keys)}`);
  return Number(await valkey(kind, "GET", keys[0]));
}

async function auditCounts(portal: Portal): Promise<Record<string, number>> {
  const kinds = await Promise.all(
    ["request", "decline", "raise"].map(async (kind) => {
      const rows = body<AuditRow[]>(await portal.call("GET", `/audit?kind=${kind}`), 200, `GET /audit?kind=${kind}`);
      return [kind, rows.length] as const;
    }),
  );
  return Object.fromEntries(kinds);
}

export async function requestChecks(r: Omit<BudgetRun, "logToJournal"> & { keys: string }) {
  const { portal, check, gateway, run } = r;
  const audited = await auditCounts(portal);
  const person = new Portal(portal.base, portal.issuer);
  await person.signIn("employee1");
  const bearer = await token(r.mint, EMPLOYEE1, [], `CC-${run}`);
  const tier = { kind: "budget", dimension: "tier/user", values: ["small", EMPLOYEE1] };

  await check("a person who used up the tier asks for more, an admin grants it and the next call passes", async () => {
    const statuses = await spend(gateway, bearer, 12);
    if (statuses.at(-1) !== 429) return [false, `the tier was never used up: ${statuses.join(",")}`];
    const usage = body<{ budgets: Budget[] }>(await person.call("GET", "/me/usage"), 200, "GET /me/usage");
    const own = usage.budgets.find((b) => b.dimension === "tier/user");
    const asked = await myRequest(person, tier, "0.03", "kind end-to-end test");
    const open = body<{ open: number; requests: Request[] }>(
      await portal.call("GET", "/budget-requests"),
      200,
      "GET /budget-requests",
    );
    const raise = body<{ raise: Raise }>(
      await portal.call("POST", "/raises", { request_id: asked.id }),
      201,
      "POST /raises",
    ).raise;
    const after = (await chat(gateway, bearer, "stub-priced", { prefix: "" })).status;
    const seen = await mine(person, asked.id);
    const ok =
      own?.used_up === true &&
      open.requests.some((q) => q.id === asked.id && q.state === "open") &&
      raise.state === "applied" &&
      raise.amount === "0.03" &&
      !raise.capped &&
      raise.used_up === false &&
      after === 200 &&
      seen?.state === "granted" &&
      seen.granted === "0.03";
    return [
      ok,
      `calls ${statuses.join(",")}; own budget ${JSON.stringify(own)}; raise ${JSON.stringify(raise)}; next call ${after}; the person sees ${JSON.stringify(seen)}`,
    ];
  });

  await check("an admin declines a request with a reason and the person sees it", async () => {
    const asked = await myRequest(person, tier, "0.01", "kind end-to-end test, to decline");
    const again = await person.call("POST", "/me/budget-requests", { target: tier, amount: "0.01", reason: "twice" });
    const declined = await portal.call("POST", `/budget-requests/${asked.id}/decline`, { reason: "not this month" });
    const late = await portal.call("POST", "/raises", { request_id: asked.id });
    const seen = await mine(person, asked.id);
    const ok =
      again.status === 409 &&
      declined.status === 200 &&
      late.status === 409 &&
      seen?.state === "declined" &&
      seen.decision === "not this month";
    return [
      ok,
      `second request ${again.status}, decline ${declined.status}, grant afterwards ${late.status}; ${JSON.stringify(seen)}`,
    ];
  });

  await check(
    "a credit above the counter is cut to it, the counter ends at zero, and then nothing is left to credit",
    async () => {
      const subject = `e2e-${run}-ann`;
      const ann = { kind: "budget", dimension: "tier/user", values: ["small", subject] };
      const before = await counter(r.kind, subject);
      const raises: Raise[] = [];
      let last = { status: 0, text: "" };
      for (let i = 0; i < 3; i++) {
        last = await portal.call("POST", "/raises", { target: ann, amount: "5.00", reason: "kind end-to-end test" });
        if (last.status !== 201) break;
        raises.push((JSON.parse(last.text) as { raise: Raise }).raise);
      }
      const left = await counter(r.kind, subject);
      const credited = raises.reduce((sum, x) => sum + units(x.amount), 0n);
      const annToken = await token(r.mint, subject, [], `CC-${run}`);
      const after = (await chat(gateway, annToken, "stub-priced", { prefix: "" })).status;
      const ok =
        raises.length === 1 &&
        raises.every((x) => x.state === "applied" && x.capped && units(x.amount) === units(x.counter)) &&
        units(raises[0].amount) > units("0.04") &&
        credited === BigInt(before) * 10n ** 13n &&
        left === 0 &&
        last.status === 409 &&
        (JSON.parse(last.text) as { error: { code: string } }).error.code === "nothing_to_credit" &&
        after === 200;
      return [
        ok,
        `counter ${before} units before, ${left} after; raises ${JSON.stringify(raises)}; then ${last.status} ${last.text.trim()}; next call ${after}`,
      ];
    },
  );

  await check(
    "a granted request on an own key that used up its budget lets it call again, is not repeated, and shows on the key as credited and active",
    async () => {
      const name = `e2e-${run}-credit`;
      const key = await portal.createKey({
        name,
        purpose: "kind end-to-end test",
        cost_center: "CC-E2E",
        models: ["stub-priced"],
        monthly_budget: "0.02",
        days: 30,
        owner: { kind: "person", email: "employee1@example.org" },
      });
      const statuses = [(await chat(r.keys, key, "stub-priced")).status];
      for (let i = 0; i < 8 && statuses.at(-1) !== 429; i++) {
        await sleep(500);
        statuses.push((await chat(r.keys, key, "stub-priced")).status);
      }
      if (statuses.at(-1) !== 429) return [false, `the key never got 429: ${statuses.join(",")}`];
      const asked = await myRequest(person, { kind: "key", key: name }, "0.02", "kind end-to-end test");
      const grant = { request_id: asked.id };
      const raise = body<{ raise: Raise }>(
        await portal.call("POST", "/raises", grant, { "idempotency-key": `kind-${run}-credit` }),
        201,
        "POST /raises",
      ).raise;
      const repeat = await portal.call("POST", "/raises", grant, { "idempotency-key": `kind-${run}-credit` });
      const after = (await chat(r.keys, key, "stub-priced")).status;
      const state = body<{ key: { status: string; credited_month?: string } }>(
        await portal.call("GET", `/keys/${name}`),
        200,
        `GET /keys/${name}`,
      ).key;
      const ok =
        raise.state === "applied" &&
        raise.amount === "0.02" &&
        repeat.status === 200 &&
        after === 200 &&
        state.status === "active" &&
        state.credited_month === "0.02";
      return [
        ok,
        `key calls ${statuses.join(",")}; raise ${JSON.stringify(raise)}; repeat ${repeat.status}; next call ${after}; key ${JSON.stringify(state)}`,
      ];
    },
  );

  await check("the audit log lists the requests, the decline and the raises", async () => {
    const now = await auditCounts(portal);
    const count = Object.fromEntries(Object.entries(now).map(([kind, rows]) => [kind, rows - audited[kind]]));
    return [count.request >= 3 && count.decline >= 1 && count.raise >= 3, JSON.stringify(count)];
  });
}
