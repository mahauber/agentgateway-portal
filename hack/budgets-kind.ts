import { chat, type Kind, type Portal, sleep, units } from "./kind.ts";

type Check = (name: string, body: () => Promise<[boolean, string]>) => Promise<void>;

type Amount = { dimension: string; values: string[]; amount: string; source: string; state: string; message?: string };

type Budget = {
  dimension: string;
  entries: { name: string; value: string }[];
  amount: string;
  used: string;
  used_up: boolean;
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
};

async function token(mint: string, sub: string, groups: string[], costCenter: string): Promise<string> {
  const response = await fetch(`${mint}/mint`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ sub, name: sub, groups, cost_center: costCenter, audience: "agentgateway" }),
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

  await check("a person whose tier changes in the month shows the use of both tiers", async () => {
    const month = new Date().toISOString().slice(0, 7);
    const dora = `e2e-${run}-dora`;
    const small = await token(r.mint, dora, [], `CC-${run}`);
    const large = await token(r.mint, dora, ["budget-large"], `CC-${run}`);
    const statuses = [
      (await chat(gateway, small, "stub-priced", { prefix: "" })).status,
      (await chat(gateway, large, "stub-priced", { prefix: "" })).status,
    ];
    const usage = await portal.call(
      "GET",
      `/usage?by=person&from=${month}&to=${month}&caller_kind=person&caller=${dora}`,
    );
    const page = JSON.parse(usage.text) as { budgets: Budget[] };
    const tiers = page.budgets
      .filter((b) => b.dimension === "tier/user")
      .map((b) => `${b.entries.find((e) => e.name === "tier")?.value}:${b.used}`)
      .sort();
    const ok =
      statuses.every((s) => s === 200) &&
      tiers.length === 2 &&
      tiers[0].startsWith("large:") &&
      tiers[1].startsWith("small:");
    return [ok, `calls ${statuses.join(",")}; tiers with use ${tiers.join(", ")}`];
  });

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

  await check("a change of the rendered configuration is set back", async () => {
    await replaceData(
      kind,
      "agp-ratelimit",
      "budget-ratelimit-default",
      "config.yaml",
      '{"domain":"agentgateway-portal","descriptors":[]}\n',
    );
    for (let i = 0; i < 30; i++) {
      const data = await kind.kubectl(
        "get",
        "configmap",
        "--namespace",
        "agp-ratelimit",
        "budget-ratelimit-default",
        "--output",
        "jsonpath={.data.config\\.yaml}",
      );
      if (data.includes('"small"')) return [true, `set back after about ${i * 2} s`];
      await sleep(2000);
    }
    return [false, "still empty after 60 s"];
  });
}
