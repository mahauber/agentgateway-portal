import type {
  Budget,
  BudgetPage,
  BudgetRequest,
  Call,
  Contact,
  FocusRecord,
  Key,
  Me,
  Metadata,
  Revision,
  Usage,
} from "../../src/lib/types.ts";
import {
  budgetPage,
  type CallSeed,
  callFrom,
  emptyUsage,
  type Fixtures,
  focusCsv,
  type MonthlySum,
  type MyModelSeed,
  monthlySum,
  monthUsage,
  NOW,
  ORGANISATION_BUDGET,
  personBudgets,
} from "./data.ts";
import { MODELS_OVERVIEW } from "./models.ts";

const NAMESPACE = "ai-gateway";
const ADMIN = {
  name: "admin1",
  admin: true,
  roles: ["admin" as const],
  contact: { kind: "person" as const, email: "admin1@example.org", name: "admin1" },
  currency: "EUR",
};

export const SHOWCASE_PERSON: Me = {
  name: "employee1",
  admin: false,
  roles: [],
  contact: { kind: "person", email: "employee1@example.org", name: "employee1" },
  currency: "EUR",
};

const PERSON_MODELS: MyModelSeed[] = [
  { model: "medium", price: 0.0186, tokens: 3100, calls: (d) => (d % 7 === 5 || d % 7 === 6 ? 0 : 14 + ((d * 5) % 9)) },
  { model: "high", price: 0.1042, tokens: 6800, calls: (d) => (d % 7 === 5 || d % 7 === 6 ? 0 : (d * 3) % 5) },
  { model: "low", price: 0.0012, tokens: 900, calls: (d) => 6 + ((d * 7) % 11) },
];

const OWNERS: Record<string, Contact> = {
  "ci-nightly": { kind: "group", group: "/platform", email: "platform@example.org", name: "Platform team" },
  "docs-assistant": { kind: "group", group: "/docs", email: "docs@example.org", name: "Docs team" },
  "release-notes-bot": { kind: "group", group: "/platform", email: "platform@example.org", name: "Platform team" },
  "support-triage": {
    kind: "group",
    group: "/support/leads",
    email: "support-leads@example.org",
    name: "Support leads",
  },
  "team-search": { kind: "group", group: "/search", email: "search@example.org", name: "Search team" },
};

const METADATA: Record<string, Metadata> = {
  "ci-nightly": { project: "platform", environment: "ci" },
  "docs-assistant": { project: "docs", environment: "production" },
  "release-notes-bot": { project: "platform", environment: "ci" },
  "support-triage": { project: "support", environment: "production" },
  "team-search": { project: "search", environment: "production" },
};

type KeyData = Omit<Key, "resource_version" | "managed" | "generations" | "budget_mode" | "budget_warning"> &
  Partial<Pick<Key, "budget_mode" | "budget_warning">> & { generations: [number, string][] };

function personOwner(name: string): Contact {
  const owner: Contact = { kind: "person", email: `${name}@example.org`, name };
  if (name !== "admin1") return owner;
  return { ...owner, subject: "0b6f3c1e-admin1", issuer: "https://id.example.org", bound_at: "2026-11-03T08:12:00Z" };
}

function key(k: KeyData, i: number): Key {
  return {
    budget_mode: "hard",
    budget_warning: null,
    owner: OWNERS[k.name] ?? personOwner(k.created_by ?? "admin1"),
    metadata: METADATA[k.name] ?? {},
    ...k,
    managed: true,
    resource_version: String(7300 + i),
    generations: k.generations.map(([generation, expires]) => ({
      generation,
      expires,
      secret: `vk-${k.name}-${generation}`,
    })),
  };
}

function keys(): Key[] {
  const list: KeyData[] = [
    {
      name: "ci-nightly",
      status: "active",
      cost_center: "CC-5300",
      models: ["low", "medium"],
      monthly_budget: "10.00",
      budget_mode: "throttle",
      throttle_requests_per_minute: 2,
      requests_per_minute: 60,
      tokens_per_minute: 200000,
      expires: "2027-06-30T00:00:00Z",
      generations: [[1, "2027-06-30T00:00:00Z"]],
      spend_month: "6.18",
      used_percent: 61,
      last_call: "2026-12-11T03:12:00Z",
      purpose: "Test summaries and changelog drafts in the nightly CI pipeline.",
      issued: "2026-07-01T08:30:00Z",
      rotation_interval_days: 90,
      rotation_due_at: "2026-09-29T08:30:00Z",
      rotation_due: true,
      created_by: "admin1",
    },
    {
      name: "docs-assistant",
      status: "rotating",
      cost_center: "CC-4200",
      models: ["low"],
      monthly_budget: "5.00",
      expires: "2027-09-30T00:00:00Z",
      generations: [
        [3, "2026-12-16T10:20:00Z"],
        [4, "2027-09-30T00:00:00Z"],
      ],
      spend_month: "0.84",
      used_percent: 16,
      last_call: "2026-12-11T13:58:00Z",
      purpose: "Search assistant of the internal documentation site.",
      issued: "2026-12-09T10:20:00Z",
      created_by: "admin2",
    },
    {
      name: "eval-harness",
      status: "expired",
      cost_center: "CC-5300",
      models: ["medium", "high"],
      monthly_budget: "30.00",
      expires: "2026-12-01T00:00:00Z",
      generations: [[1, "2026-12-01T00:00:00Z"]],
      spend_month: "0",
      used_percent: 0,
      last_call: "2026-11-30T22:41:00Z",
      purpose: "Model evaluation runs of the platform team in November.",
      issued: "2026-11-02T09:00:00Z",
      created_by: "admin1",
    },
    {
      name: "load-test",
      status: "expiring",
      cost_center: "CC-5300",
      models: ["low"],
      monthly_budget: "2.00",
      requests_per_minute: 600,
      expires: "2026-12-15T00:00:00Z",
      generations: [[1, "2026-12-15T00:00:00Z"]],
      spend_month: "0.42",
      used_percent: 21,
      last_call: "2026-12-10T15:20:00Z",
      purpose: "Load tests of the gateway before the release.",
      issued: "2026-12-04T09:00:00Z",
      created_by: "admin2",
    },
    {
      name: "release-notes-bot",
      status: "budget_used",
      cost_center: "CC-4200",
      models: ["low"],
      monthly_budget: "3.00",
      expires: "2027-03-31T00:00:00Z",
      generations: [[1, "2027-03-31T00:00:00Z"]],
      spend_month: "3.00",
      used_percent: 100,
      budget_warning: 100,
      last_call: "2026-12-10T17:45:00Z",
      purpose: "Drafts release notes from merged pull requests.",
      issued: "2026-10-01T12:00:00Z",
      created_by: "admin1",
    },
    {
      name: "support-triage",
      status: "active",
      cost_center: "CC-4200",
      models: ["low", "medium"],
      monthly_budget: "25.00",
      expires: "2027-12-31T00:00:00Z",
      generations: [[1, "2027-12-31T00:00:00Z"]],
      spend_month: "20.10",
      used_percent: 80,
      budget_warning: 80,
      last_call: "2026-12-11T14:06:00Z",
      purpose: "Sorts incoming support tickets by product and urgency.",
      issued: "2026-08-17T07:45:00Z",
      created_by: "admin2",
    },
    {
      name: "team-search",
      status: "active",
      cost_center: "CC-4100",
      models: ["medium", "high"],
      monthly_budget: "40.00",
      budget_mode: "soft",
      expires: "2027-09-14T00:00:00Z",
      generations: [[2, "2027-09-14T00:00:00Z"]],
      spend_month: "27.35",
      used_percent: 68,
      last_call: "2026-12-11T14:02:00Z",
      purpose: "opencode for the developers of the search team on the shared build machines.",
      issued: "2026-11-20T08:15:00Z",
      rotation_interval_days: 90,
      rotation_due_at: "2027-02-18T08:15:00Z",
      rotation_due: false,
      created_by: "admin1",
    },
  ];
  return list.map(key);
}

function revokedKeys(): Key[] {
  return [
    {
      name: "prototype-chat",
      status: "revoked",
      cost_center: "CC-4100",
      models: ["low"],
      monthly_budget: "5.00",
      expires: "2027-02-28T00:00:00Z",
      generations: [],
      spend_month: "1.37",
      used_percent: 27,
      last_call: "2026-12-05T10:48:00Z",
      managed: true,
      purpose: "Chat prototype of the search team.",
      created_by: "admin2",
      resource_version: "",
      revoked_at: "2026-12-05T11:15:00Z",
      budget_mode: "hard",
      budget_warning: null,
    },
  ];
}

function revisions(): Revision[] {
  return [
    {
      name: "team-search",
      revision: 1,
      time: "2026-09-14T09:05:00Z",
      actor: "admin1",
      action: "created",
      result: "done",
      change: { after: { models: ["medium"], monthly_budget: "25.00", expires: "2027-09-14T00:00:00Z" } },
      reason: "",
    },
    {
      name: "team-search",
      revision: 2,
      time: "2026-10-02T13:40:00Z",
      actor: "admin2",
      action: "updated",
      result: "done",
      change: { before: { models: ["medium"] }, after: { models: ["medium", "high"] } },
      reason: "High tier for the ranking experiments",
    },
    {
      name: "team-search",
      revision: 3,
      time: "2026-11-20T08:15:00Z",
      actor: "admin1",
      action: "rotated",
      result: "done",
      change: { before: { generation: 1 }, after: { generation: 2, old_key_expires: "2026-11-27T08:15:00Z" } },
      reason: "Quarterly rotation",
    },
    {
      name: "team-search",
      revision: 4,
      time: "2026-12-03T10:02:00Z",
      actor: "admin2",
      action: "updated",
      result: "done",
      change: { before: { monthly_budget: "25.00" }, after: { monthly_budget: "40.00" } },
      reason: "Release month, agreed with the owner of CC-4100",
    },
    {
      name: "team-search",
      revision: 5,
      time: "2026-12-10T16:30:00Z",
      actor: "admin1",
      action: "updated",
      result: "refused",
      change: { before: { monthly_budget: "40.00" }, after: { monthly_budget: "150.00" } },
      reason: "Load tests next week",
      message: "above €100.00 per key",
    },
    {
      name: "eval-harness",
      revision: 2,
      time: "2026-12-01T00:00:00Z",
      actor: "system",
      action: "expired",
      result: "done",
      change: { after: { generation: 1, expires: "2026-12-01T00:00:00Z" } },
      reason: "",
    },
    {
      name: "load-test",
      revision: 1,
      time: "2026-12-04T09:00:00Z",
      actor: "admin2",
      action: "created",
      result: "done",
      change: { after: { models: ["low"], monthly_budget: "2.00", expires: "2026-12-15T00:00:00Z" } },
      reason: "",
    },
    {
      name: "prototype-chat",
      revision: 3,
      time: "2026-12-05T11:15:00Z",
      actor: "admin2",
      action: "revoked",
      result: "done",
      change: { before: { generation: 1 } },
      reason: "Prototype finished",
    },
    {
      name: "ci-nightly",
      revision: 2,
      time: "2026-12-08T16:40:00Z",
      actor: "admin1",
      action: "updated",
      result: "done",
      change: { before: { models: ["low"] }, after: { models: ["low", "medium"] } },
      reason: "",
    },
    {
      name: "docs-assistant",
      revision: 4,
      time: "2026-12-09T10:20:00Z",
      actor: "admin2",
      action: "rotated",
      result: "done",
      change: { before: { generation: 3 }, after: { generation: 4, old_key_expires: "2026-12-16T10:20:00Z" } },
      reason: "Planned rotation before the holidays",
    },
  ];
}

const TEAM_SEARCH_USAGE: Usage = {
  spend: "27.35",
  calls: 1912,
  tokens_in: 11_400_000,
  tokens_out: 1_150_000,
  cache_read: 3_100_000,
  cache_write: 0,
  by_model: [
    { model: "medium", real_model: "base-model", calls: 1604, tokens: 9_050_000, cost: "17.85", unpriced_calls: 0 },
    { model: "high", real_model: "big-model", calls: 308, tokens: 3_500_000, cost: "9.50", unpriced_calls: 0 },
  ],
  last_client: "opencode 1.18",
  price_losses: [],
};

const REAL_MODEL: Record<string, string> = { low: "small-model", medium: "base-model", high: "big-model" };

const SKU = {
  input: { TokenDirection: "Input", TokenCacheAction: "Uncached" },
  read: { TokenDirection: "Input", TokenCacheAction: "Read" },
  output: { TokenDirection: "Output" },
};

function focusRow(
  day: number,
  caller: string,
  costCenter: string,
  model: string,
  sku: keyof typeof SKU,
  quantity: number,
  cost: string,
): FocusRecord {
  return {
    BilledCost: cost,
    BillingAccountId: "agentgateway",
    BillingCurrency: "EUR",
    BillingPeriodEnd: "2026-12-01T00:00:00Z",
    BillingPeriodStart: "2026-11-01T00:00:00Z",
    ChargeCategory: "Usage",
    ChargeDescription: `${model} tokens`,
    ChargePeriodEnd: `2026-11-${String(day + 1).padStart(2, "0")}T00:00:00Z`,
    ChargePeriodStart: `2026-11-${String(day).padStart(2, "0")}T00:00:00Z`,
    ConsumedQuantity: String(quantity),
    ConsumedUnit: "Tokens",
    EffectiveCost: cost,
    ListCost: cost,
    ResourceName: model,
    ServiceCategory: "AI and Machine Learning",
    ServiceName: "agentgateway",
    SkuPriceDetails: { ModelId: REAL_MODEL[model], ...SKU[sku] },
    Tags: {
      "agentgateway/caller": caller,
      "agentgateway/caller_kind": "virtual_key",
      "agentgateway/client": caller === "team-search" ? "opencode" : "python-httpx",
      "agentgateway/cost_center": costCenter,
      "agentgateway/gateway": "default",
    },
  };
}

const FOCUS_ROWS: FocusRecord[] = [
  focusRow(1, "ci-nightly", "CC-5300", "low", "input", 412_880, "0.0412880"),
  focusRow(1, "ci-nightly", "CC-5300", "low", "output", 38_410, "0.0153640"),
  focusRow(1, "ci-nightly", "CC-5300", "medium", "input", 905_220, "0.2715660"),
  focusRow(1, "ci-nightly", "CC-5300", "medium", "read", 1_204_000, "0.0361200"),
  focusRow(1, "ci-nightly", "CC-5300", "medium", "output", 61_900, "0.0928500"),
  focusRow(2, "team-search", "CC-4100", "medium", "input", 1_830_400, "0.5491200"),
  focusRow(2, "team-search", "CC-4100", "medium", "read", 2_210_000, "0.0663000"),
  focusRow(2, "team-search", "CC-4100", "medium", "output", 140_250, "0.2103750"),
];

const CALLERS: Omit<CallSeed, "minutesAgo" | "input" | "output" | "cost">[] = [
  {
    kind: "virtual_key",
    caller: "team-search",
    costCenter: "CC-4100",
    model: "medium",
    realModel: "base-model",
    client: "opencode",
  },
  {
    kind: "person",
    caller: "3c9e1f52-7a4d-4b8e-9f21-6d0c5a7e8b13",
    costCenter: "CC-4100",
    model: "high",
    realModel: "big-model",
    client: "claude-cli",
  },
  {
    kind: "agent",
    caller: "support-agents",
    costCenter: "CC-6100",
    model: "low",
    realModel: "small-model",
    client: "agent",
  },
  {
    kind: "virtual_key",
    caller: "docs-assistant",
    costCenter: "CC-4200",
    model: "low",
    realModel: "small-model",
    client: "python-httpx",
  },
  {
    kind: "person",
    caller: "a71b0d4e-2c58-4f63-8e9a-15b7c3d2f604",
    costCenter: "CC-2300",
    model: "medium",
    realModel: "base-model",
    client: "librechat",
  },
  {
    kind: "virtual_key",
    caller: "support-triage",
    costCenter: "CC-6100",
    model: "low",
    realModel: "small-model",
    client: "python-httpx",
  },
  {
    kind: "virtual_key",
    caller: "ci-nightly",
    costCenter: "CC-5300",
    model: "medium",
    realModel: "base-model",
    client: "python-httpx",
  },
  {
    kind: "machine",
    caller: "report-builder",
    costCenter: "CC-5300",
    model: "low",
    realModel: "small-model",
    client: "go-http-client",
  },
];

const PRICE: Record<string, [number, number]> = { low: [0.1, 0.4], medium: [0.3, 1.5], high: [3, 15] };

function showcaseCalls(): Call[] {
  return Array.from({ length: 64 }, (_, i) => {
    const who = CALLERS[(i * 5 + (i >> 2)) % CALLERS.length];
    const input = 600 + ((i * 7919) % 14_000);
    const output = 40 + ((i * 104_729) % 1_800);
    const [pin, pout] = PRICE[who.model];
    const cost = ((input * pin + output * pout) / 1_000_000).toFixed(6);
    const seed: CallSeed = {
      ...who,
      minutesAgo: 8 + i * 7 + (i % 3),
      input,
      output,
      cost,
      cacheRead: i % 4 ? 0 : Math.floor(input * 0.6),
      metadata: who.kind === "virtual_key" ? (METADATA[who.caller] ?? {}) : {},
    };
    if (i === 5)
      return callFrom({ ...seed, model: "chat-preview", realModel: "chat-preview", cost: "0", unpriced: true }, i, NOW);
    if (i === 9) return callFrom({ ...seed, status: 429, cost: "0.000412" }, i, NOW);
    return callFrom(seed, i, NOW);
  });
}

const PEOPLE: [string, string, string, string, string, number][] = [
  ["3f9a1c22-4b7e", "Mira Hollstein", "CC-4100", "high", "31.40", 7],
  ["8d2e0b71-91aa", "Jonas Albrecht", "CC-4100", "medium", "24.85", 22],
  ["c41b77e0-2f3d", "Lea Okonkwo", "CC-5300", "high", "19.72", 14],
  ["0e6d93a4-7c15", "Tariq Benali", "CC-4200", "medium", "16.08", 9],
  ["5a7f2e19-d4c0", "Sofie Brandt", "CC-5300", "medium", "13.44", 41],
  ["b2c80f6d-3e81", "Paul Ostrander", "CC-4100", "low", "11.90", 3],
  ["e7a4d1b3-60f2", "Nora Lindqvist", "CC-6100", "high", "9.65", 18],
  ["19df5c8e-a2b4", "Emil Stark", "CC-4200", "medium", "8.12", 30],
  ["6c0b3a9f-e57d", "Hana Moravcik", "CC-6100", "medium", "6.37", 12],
  ["d8e1f420-9b6c", "Ruben Castell", "", "low", "4.90", 55],
  ["42ab6e7c-1d09", "Irene Kowalski", "CC-5300", "low", "3.26", 26],
  ["f05c8d31-b7e2", "Malte Jansen", "CC-4200", "low", "1.84", 48],
  ["a9e3b6c4-5f18", "", "", "low", "0.62", 70],
];

const KEY_SPEND: [string, string, string, string][] = [
  ["team-search", "CC-4100", "medium", "27.35"],
  ["support-triage", "CC-4200", "medium", "20.10"],
  ["ci-nightly", "CC-5300", "low", "6.18"],
  ["release-notes-bot", "CC-4200", "low", "3.00"],
  ["prototype-chat", "CC-4100", "high", "1.37"],
  ["docs-assistant", "CC-4200", "low", "0.84"],
  ["load-test", "CC-5300", "low", "0.42"],
];

function showcaseMonthly(): MonthlySum[] {
  const out: MonthlySum[] = [];
  PEOPLE.forEach(([sub, name, cc, model, cost, change], i) => {
    const extra = name ? { name } : {};
    const tokens = Math.round(Number(cost) * 41_000);
    const last = `2026-12-${String(11 - (i % 9)).padStart(2, "0")}T${String(8 + (i % 8)).padStart(2, "0")}:${String((i * 7) % 60).padStart(2, "0")}:00Z`;
    out.push(monthlySum("2026-12", "person", sub, cc, model, cost, tokens, Math.round(tokens / 2600), last, extra));
    const before = ((Number(cost) * 100) / (100 + change)).toFixed(2);
    out.push(monthlySum("2026-11", "person", sub, cc, model, before, Math.round(tokens * 0.9), 0, null, extra));
  });
  KEY_SPEND.forEach(([key, cc, model, cost], i) => {
    const tokens = Math.round(Number(cost) * 52_000);
    out.push(
      monthlySum(
        "2026-12",
        "virtual_key",
        key,
        cc,
        model,
        cost,
        tokens,
        Math.round(tokens / 3100),
        `2026-12-11T${String(13 - i).padStart(2, "0")}:40:00Z`,
      ),
    );
    out.push(monthlySum("2026-11", "virtual_key", key, cc, model, (Number(cost) * 0.8).toFixed(2), tokens, 0, null));
  });
  out.push(
    monthlySum("2026-12", "machine", "7d41c0e2-svc", "CC-5300", "low", "4.12", 210_000, 96, "2026-12-11T05:00:00Z", {
      name: "nightly-report-builder",
    }),
    monthlySum("2026-12", "machine", "b19e5a73-svc", "CC-4200", "medium", "2.75", 120_000, 41, "2026-12-11T13:30:00Z", {
      name: "ticket-classifier",
    }),
    monthlySum("2026-11", "machine", "7d41c0e2-svc", "CC-5300", "low", "3.90", 200_000, 0, null, {
      name: "nightly-report-builder",
    }),
  );
  out.push(
    monthlySum("2026-12", "agent", "it-helpdesk", "CC-6100", "medium", "18.20", 760_000, 310, "2026-12-11T13:58:00Z"),
  );
  out.push(
    monthlySum("2026-12", "agent", "hr-policies", "CC-6100", "low", "5.05", 260_000, 140, "2026-12-11T12:21:00Z"),
  );
  out.push(monthlySum("2026-11", "agent", "it-helpdesk", "CC-6100", "medium", "21.70", 900_000, 0, null));
  return out;
}

const SHOWCASE_BUDGETS: Record<string, [string, string, string, number]> = {
  "3f9a1c22-4b7e": ["large", "30.00", "30.00", 100],
  "8d2e0b71-91aa": ["large", "30.00", "24.85", 83],
  "c41b77e0-2f3d": ["small", "20.00", "19.72", 99],
  "0e6d93a4-7c15": ["small", "20.00", "16.08", 80],
};

function showcaseBudgets(caller: string): Budget[] {
  const found = SHOWCASE_BUDGETS[caller];
  if (!found) return personBudgets(caller);
  const [tier, amount, used, percent] = found;
  return [
    {
      gateway: "default",
      dimension: "tier/user",
      entries: [
        { name: "tier", label: "Tier", field: "tier", value: tier },
        { name: "user", label: "Person", field: "caller", value: caller },
      ],
      amount,
      used,
      remaining: (Number(amount) - Number(used)).toFixed(2),
      percent,
      used_up: percent >= 100,
    },
  ];
}

function showcaseBudgetPage(): BudgetPage {
  const page = budgetPage();
  return {
    ...page,
    amounts: page.amounts.map((a) =>
      a.dimension === "organisation"
        ? { ...a, state: "active", message: undefined, detail: undefined, confirmed_at: "2026-12-11T09:05:30Z" }
        : a,
    ),
  };
}

function showcaseRequest(
  id: number,
  name: string,
  subject: string,
  tier: string,
  amount: string,
  reason: string,
  created: string,
): BudgetRequest {
  return {
    id,
    gateway: "default",
    month: "2026-12",
    created,
    requester: { name, subject },
    target: {
      kind: "budget",
      dimension: "tier/user",
      values: [tier, subject],
      entries: [
        { name: "tier", label: "Tier", field: "tier", value: tier },
        { name: "user", label: "Person", field: "caller", value: subject },
      ],
    },
    amount,
    reason,
    state: "open",
    pending: false,
    decided_at: null,
    decided_by: null,
    decision: "",
    granted: null,
    raise: null,
  };
}

function showcaseRequests(): BudgetRequest[] {
  const lea = showcaseRequest(
    7,
    "Lea Okonkwo",
    "c41b77e0-2f3d",
    "small",
    "10.00",
    "Contract review for the Q1 bid",
    "2026-12-11T11:42:00Z",
  );
  const granted = showcaseRequest(
    5,
    "Mira Hollstein",
    "3f9a1c22-4b7e",
    "large",
    "15.00",
    "Search relevance tests",
    "2026-12-09T08:15:00Z",
  );
  const declined = showcaseRequest(
    4,
    "employee1",
    "sub-employee1",
    "small",
    "25.00",
    "Prototype for the help desk",
    "2026-12-04T16:20:00Z",
  );
  return [
    lea,
    {
      ...granted,
      state: "granted",
      granted: "10.00",
      decided_at: "2026-12-09T09:02:00Z",
      decided_by: { name: "admin1" },
      decision: "10 € now, more after the tests",
    },
    {
      ...declined,
      state: "declined",
      decided_at: "2026-12-05T08:30:00Z",
      decided_by: { name: "admin2" },
      decision: "Please use the team key opencode-team-alpha",
    },
  ];
}

export const SHOWCASE: Fixtures = {
  budgets: showcaseBudgetPage,
  budgetRequests: showcaseRequests,
  personBudgets: showcaseBudgets,
  amountRevisions: () => [
    {
      kind: "amount",
      time: "2026-12-07T09:30:00Z",
      actor: "admin1",
      action: "amount_set",
      result: "done",
      reason: "Search team plan for December",
      budget: {
        dimension: "cost_center",
        values: ["CC-4100"],
        month: "2026-12",
        amount: "500.00",
        previous_amount: "300.00",
      },
    },
    {
      kind: "amount",
      time: "2026-12-02T14:05:00Z",
      actor: "admin2",
      action: "amount_set",
      result: "done",
      reason: "Small tier raised for the pilot",
      budget: { dimension: "tier/user", values: ["small"], month: "2026-12", amount: "20.00", previous_amount: null },
    },
  ],
  organisation: ORGANISATION_BUDGET,
  now: NOW,
  namespace: NAMESPACE,
  admin: ADMIN,
  limits: {
    max_monthly_budget: "100.00",
    default_monthly_budget: "20.00",
    max_lifetime_days: 365,
    remove_after_days: 30,
    rotation_overlaps: [0, 1, 7, 14],
    rotation_intervals: [30, 90, 180],
    budget_modes: ["hard", "soft", "throttle"],
    default_throttle_requests_per_minute: 2,
    budget_warnings: [80, 100],
    metadata_names: ["project", "environment"],
    alert_channels: ["search-team", "finops"],
    alert_budget_thresholds: [80, 100],
  },
  models: ["high", "low", "medium"].map((name) => ({
    name,
    resource: `${NAMESPACE}/${name}`,
    virtual: true,
    accepted: true,
  })),
  modelsOverview: MODELS_OVERVIEW,
  gateway: {
    policy: "agentgateway-portal-keys",
    found: true,
    accepted: true,
    attached: true,
    selector_matches: true,
    message: "",
    gateway: `${NAMESPACE}/agentgateway`,
    listener: "direct",
    selector: "agentgateway-portal.dev/key=true",
    key_entries: 8,
    budget_descriptor: "virtual_key",
    checked_at: "2026-12-11T14:09:30Z",
    base_url: "https://ai.example.org/v1",
    ancestors: [],
    warnings: [],
  },
  routeOverride: "",
  keys,
  revokedKeys,
  revisions,
  usage: (k) => (k.name === "team-search" ? TEAM_SEARCH_USAGE : emptyUsage(k.spend_month ?? "0")),
  summary: {
    from: "2026-11-01",
    to: "2026-11-30",
    currency: "EUR",
    cost: "1284.62",
    calls: 48_310,
    tokens: 391_000_000,
    rows: 6244,
    by_caller_kind: [
      { caller_kind: "person", cost: "702.40", calls: 29_870 },
      { caller_kind: "agent", cost: "391.18", calls: 12_044 },
      { caller_kind: "virtual_key", cost: "172.66", calls: 5_902 },
      { caller_kind: "machine", cost: "18.38", calls: 494 },
    ],
    unpriced: 3,
    unpriced_calls: 0,
    journal_start: "2026-09-01T00:00:00Z",
    price_losses: [],
  },
  focusRows: FOCUS_ROWS,
  focusCsv: focusCsv(FOCUS_ROWS),
  calls: showcaseCalls,
  monthly: showcaseMonthly,
  newKey: ["vk-example", "_only_not_a_real_key", "_shown_once_0000"].join(""),
  rotatedKey: ["vk-example", "_only_not_a_real_key", "_rotated_0000000"].join(""),
  memberships: { employee1: ["/search", "/employees"] },
  myUsage: (month) => monthUsage(NOW, PERSON_MODELS, month),
};
