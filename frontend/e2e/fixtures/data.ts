import { recentMonths } from "../../src/lib/format.ts";
import { sumAmounts } from "../../src/lib/money.ts";
import type {
  AlertList,
  AmountRevision,
  Budget,
  BudgetDimension,
  BudgetPage,
  BudgetRequest,
  Call,
  CallerKind,
  CostSummary,
  FocusRecord,
  Gateway,
  GatewayInfo,
  Key,
  KeyLimits,
  Me,
  Model,
  ModelsOverview,
  ModelUsage,
  MyDay,
  MyUsage,
  PriceLoss,
  Revision,
  Usage,
} from "../../src/lib/types.ts";
import { MODELS_OVERVIEW } from "./models.ts";

export interface Fixtures {
  now: string;
  namespace: string;
  admin: Me;
  limits: KeyLimits;
  models: Model[];
  modelsOverview: ModelsOverview;
  gateway: Gateway;
  routeOverride: string;
  keys: () => Key[];
  revokedKeys: () => Key[];
  revisions: () => Revision[];
  usage: (key: Key) => Usage;
  summary: CostSummary;
  focusRows: FocusRecord[];
  focusCsv: string;
  calls: () => Call[];
  monthly: () => MonthlySum[];
  newKey: string;
  rotatedKey: string;
  memberships: Record<string, string[]>;
  myUsage: (month: string) => MyUsage | null;
  budgets: () => BudgetPage;
  personBudgets: (caller: string) => Budget[];
  costCentreBudgets?: (costCentre: string) => Budget[];
  modelBudgets?: (model: string) => Budget[];
  organisation: Budget[];
  amountRevisions?: () => AmountRevision[];
  budgetRequests?: () => BudgetRequest[];
}

export const NOW = "2026-12-11T14:10:00Z";
export const NAMESPACE = "ai-gateway-keys";
export const NEW_KEY = ["vk-Qm9xR2tUeWhw", "M3ZOa0x1WjhjRjFh", "UzdtV2VYcUJ0YzQ"].join("");
export const ROTATED_KEY = ["vk-TmV3S2V5QWZ0", "ZXJSb3RhdGlvbjFh", "UzdtV2VYcUJ0YzQ"].join("");

export const ADMIN: Me = {
  name: "admin1",
  admin: true,
  roles: ["admin"],
  contact: { kind: "person", email: "admin1@example.org", name: "admin1" },
  currency: "EUR",
};
export const EMPLOYEE: Me = {
  name: "employee1",
  admin: false,
  roles: [],
  contact: { kind: "person", email: "employee1@example.org", name: "employee1" },
  currency: "EUR",
};

export const OWNER: Me = {
  name: "employee2",
  admin: false,
  roles: [],
  contact: { kind: "person", email: "employee2@example.org", name: "employee2" },
  currency: "EUR",
};

export const READER: Me = {
  name: "reader1",
  admin: false,
  roles: ["reader"],
  contact: { kind: "person", email: "reader1@example.org", name: "reader1" },
  currency: "EUR",
};

export const COST_READER: Me = {
  name: "costreader1",
  admin: false,
  roles: ["cost_reader"],
  contact: { kind: "person", email: "costreader1@example.org", name: "costreader1" },
  currency: "EUR",
};

export const MEMBERSHIPS: Record<string, string[]> = {
  employee1: ["team-alpha@example.org"],
  reader1: ["team-alpha@example.org"],
  costreader1: ["team-alpha@example.org"],
};

export interface MyModelSeed {
  model: string;
  price: number;
  tokens: number;
  calls: (day: number) => number;
}

export function monthUsage(now: string, seeds: MyModelSeed[], month: string): MyUsage | null {
  const today = new Date(now);
  const months = recentMonths(today, 13);
  if (!months.includes(month || months[0])) return null;
  const chosen = month || months[0];
  const [year, m] = chosen.split("-").map(Number);
  const last =
    chosen === months[0] ? today.getUTCDate() : chosen === months[1] ? new Date(Date.UTC(year, m, 0)).getUTCDate() : 0;
  const days: MyDay[] = [];
  for (let d = 1; d <= last; d++) {
    const by = seeds
      .map((s) => ({ s, calls: s.calls(d) }))
      .filter(({ calls }) => calls > 0)
      .map(({ s, calls }) => ({
        model: s.model,
        calls,
        tokens: calls * s.tokens,
        cost: (calls * s.price).toFixed(5),
        unpriced_calls: s.price === 0 ? calls : 0,
      }))
      .sort((a, b) => Number(b.cost) - Number(a.cost));
    if (!by.length) continue;
    days.push({
      day: `${chosen}-${String(d).padStart(2, "0")}`,
      calls: by.reduce((n, x) => n + x.calls, 0),
      tokens: by.reduce((n, x) => n + x.tokens, 0),
      cost: sumAmounts(by.map((x) => x.cost)),
      unpriced_calls: by.reduce((n, x) => n + x.unpriced_calls, 0),
      by_model: by,
    });
  }
  const byModel = seeds
    .map((s) => {
      const rows = days.flatMap((d) => d.by_model.filter((x) => x.model === s.model));
      return {
        model: s.model,
        calls: rows.reduce((n, x) => n + x.calls, 0),
        tokens: rows.reduce((n, x) => n + x.tokens, 0),
        cost: sumAmounts(rows.map((x) => x.cost)),
        unpriced_calls: rows.reduce((n, x) => n + x.unpriced_calls, 0),
      };
    })
    .filter((x) => x.calls > 0)
    .sort((a, b) => Number(b.cost) - Number(a.cost));
  const tokens = byModel.reduce((n, x) => n + x.tokens, 0);
  return {
    month: chosen,
    months,
    spend: sumAmounts(days.map((d) => d.cost)),
    calls: days.reduce((n, d) => n + d.calls, 0),
    unpriced_calls: days.reduce((n, d) => n + d.unpriced_calls, 0),
    tokens_in: Math.round(tokens * 0.9),
    tokens_out: tokens - Math.round(tokens * 0.9),
    cache_read: 0,
    cache_write: 0,
    by_model: byModel,
    by_day: days,
    budgets: chosen === NOW.slice(0, 7) ? [ownBudget(sumAmounts(days.map((d) => d.cost)))] : [],
    budgets_unavailable: false,
    person_id_missing: false,
  };
}

const TIER: BudgetDimension = {
  id: "tier/user",
  entries: [
    { name: "tier", label: "Tier", field: "tier" },
    { name: "user", label: "Person", field: "caller" },
  ],
  policies: ["ai-gateway/people-budgets"],
  max_values: 1,
  per_person: true,
  organisation: false,
  alerts: null,
};

const COST_CENTRE: BudgetDimension = {
  id: "cost_center",
  entries: [{ name: "cost_center", label: "Cost centre", field: "cost_center" }],
  policies: ["ai-gateway/people-budgets"],
  max_values: 1,
  per_person: false,
  organisation: false,
  alerts: { channel: "billing", thresholds: [90, 100] },
};

const ORGANISATION: BudgetDimension = {
  id: "organisation",
  entries: [{ name: "organisation", label: "Organisation", field: "organisation" }],
  policies: ["ai-gateway-keys/agentgateway-portal-keys"],
  max_values: 0,
  per_person: false,
  organisation: true,
  alerts: { channel: "platform-admins", thresholds: [80, 100] },
};

export function budgetPage(): BudgetPage {
  return {
    gateway: "default",
    portal_managed: true,
    units_per_currency_unit: 100000,
    max_amount: "42949.67295",
    domain: "agentgateway-portal",
    writable: true,
    warnings: [],
    rendered_at: "2026-12-11T14:05:00Z",
    used_unavailable: false,
    dimensions: [TIER, COST_CENTRE, ORGANISATION],
    amounts: [
      {
        dimension: "tier/user",
        values: ["small"],
        amount: "25.00",
        source: "portal",
        git_amount: "20.00",
        state: "active",
        confirmed_at: "2026-12-11T14:05:30Z",
        used: null,
      },
      {
        dimension: "tier/user",
        values: ["large"],
        amount: "100.00",
        source: "default",
        git_amount: null,
        state: "active",
        confirmed_at: "2026-12-11T14:05:30Z",
        used: null,
      },
      {
        dimension: "cost_center",
        values: ["CC-1001"],
        amount: "500.00",
        source: "portal",
        git_amount: null,
        state: "saved",
        message: "not yet loaded by 1 of 2 rate limit replicas",
        detail: "10.244.0.7:8081 answers no limit; the configuration holds 50000000 units",
        confirmed_at: null,
        used: "61.30",
      },
      {
        dimension: "cost_center",
        values: [],
        amount: "200.00",
        source: "default",
        git_amount: null,
        state: "active",
        confirmed_at: "2026-12-11T14:05:30Z",
        used: null,
      },
      {
        dimension: "organisation",
        values: [],
        amount: "10000.00",
        source: "portal",
        git_amount: null,
        state: "not_confirmed",
        message: "not yet loaded by 2 of 2 rate limit replicas",
        detail:
          "10.244.0.7:8081 answers no limit; 10.244.0.8:8081 answers no limit; the configuration holds 1000000000 units",
        confirmed_at: null,
        used: "812.40",
      },
    ],
  };
}

function ownBudget(spend: string): Budget {
  const percent = Math.round((Number(spend) / 25) * 100);
  return {
    gateway: "default",
    dimension: "tier/user",
    entries: [
      { name: "tier", label: "Tier", field: "tier", value: "small" },
      { name: "user", label: "Person", field: "caller", value: "me" },
    ],
    amount: "25.00",
    used: spend,
    remaining: (25 - Number(spend)).toFixed(2),
    percent,
    used_up: false,
  };
}

export function personBudgets(caller: string): Budget[] {
  if (caller !== ADMIN1_SUBJECT) return [];
  return [
    {
      gateway: "default",
      dimension: "tier/user",
      entries: [
        { name: "tier", label: "Tier", field: "tier", value: "small" },
        { name: "user", label: "Person", field: "caller", value: caller },
      ],
      amount: "25.00",
      used: "25.00",
      remaining: "0.00",
      percent: 100,
      used_up: true,
    },
  ];
}

const POTS: Record<string, Budget> = {
  "CC-1001": {
    gateway: "default",
    dimension: "cost_center",
    entries: [{ name: "cost_center", label: "Cost centre", field: "cost_center", value: "CC-1001" }],
    amount: "500.00",
    used: "61.30",
    remaining: "438.70",
    percent: 12,
    used_up: false,
  },
  "CC-2001": {
    gateway: "default",
    dimension: "cost_center",
    entries: [{ name: "cost_center", label: "Cost centre", field: "cost_center", value: "CC-2001" }],
    amount: "200.00",
    used: "200.00",
    remaining: "0.00",
    percent: 100,
    used_up: true,
  },
};

export function costCentreBudgets(costCentre: string): Budget[] {
  return POTS[costCentre] ? [POTS[costCentre]] : [];
}

export function modelBudgets(model: string): Budget[] {
  if (model !== "high") return [];
  return [
    {
      gateway: "default",
      dimension: "model",
      entries: [{ name: "model", label: "Model", field: "model", value: model }],
      amount: "50.00",
      used: "41.00",
      remaining: "9.00",
      percent: 82,
      used_up: false,
    },
  ];
}

export const ORGANISATION_BUDGET: Budget[] = [
  {
    gateway: "default",
    dimension: "organisation",
    entries: [{ name: "organisation", label: "Organisation", field: "organisation", value: "all" }],
    amount: "10000.00",
    used: "812.40",
    remaining: "9187.60",
    percent: 8,
    used_up: false,
  },
];

const MY_MODELS: MyModelSeed[] = [
  { model: "medium", price: 0.0124, tokens: 2400, calls: (d) => (d % 7 === 6 || d % 7 === 0 ? 0 : (d % 4) + 2) },
  { model: "high", price: 0.0915, tokens: 5200, calls: (d) => (d % 3 === 0 ? 1 : 0) },
  { model: "local-test", price: 0, tokens: 800, calls: (d) => (d === 9 ? 2 : 0) },
];

export const LIMITS: KeyLimits = {
  max_monthly_budget: "50.00",
  default_monthly_budget: "20.00",
  max_lifetime_days: 365,
  remove_after_days: 30,
  rotation_overlaps: [0, 1, 7, 14],
  rotation_intervals: [30, 90, 180],
  budget_modes: ["hard", "soft", "throttle"],
  default_throttle_requests_per_minute: 2,
  budget_warnings: [80, 100],
  metadata_names: ["project", "environment"],
  alert_channels: ["search-team", "billing"],
  alert_budget_thresholds: [80, 100],
};

export const ALERTS: AlertList = {
  channels: [
    { name: "search-team", type: "slack", admin: false },
    { name: "billing", type: "teams", admin: false },
    { name: "platform-admins", type: "webhook", admin: true },
  ],
  alerts: [
    {
      id: 3,
      rule: "budget",
      gateway: "default",
      key: "opencode-team-alpha",
      model: null,
      real_model: null,
      budget: null,
      value: null,
      request_id: null,
      threshold: 80,
      month: "2026-12",
      channel: "search-team",
      status: "sent",
      attempts: 1,
      error: null,
      message:
        "Key opencode-team-alpha on gateway default has used 80% of its monthly budget: €12.00 of €15.00 in December 2026.",
      first_at: "2026-12-11T13:58:00Z",
      last_at: "2026-12-11T13:58:00Z",
    },
    {
      id: 2,
      rule: "price_loss",
      gateway: "default",
      key: null,
      model: "chat-preview",
      real_model: "chat-preview",
      budget: null,
      value: null,
      request_id: null,
      threshold: null,
      month: "2026-12",
      channel: "platform-admins",
      status: "failed",
      attempts: 4,
      error: "the channel answered 404: no such hook",
      message:
        "Model chat-preview on gateway default has no price since 11 December 2026 09:12 UTC: 5 calls were recorded at €0. Its last call with a price was on 10 December 2026 16:40 UTC. Check the gateway's price catalog.",
      first_at: "2026-12-11T09:15:00Z",
      last_at: "2026-12-11T14:09:00Z",
    },
    {
      id: 1,
      rule: "expiry",
      gateway: "staging",
      key: "ci-nightly",
      model: null,
      real_model: null,
      budget: null,
      value: null,
      request_id: null,
      threshold: null,
      month: "2026-12",
      channel: "billing",
      status: "sent",
      attempts: 1,
      error: null,
      message:
        "Key ci-nightly on gateway staging expires on 15 December 2026 00:00 UTC. Extend it, or replace it before then.",
      first_at: "2026-12-08T00:01:00Z",
      last_at: "2026-12-08T00:01:00Z",
    },
    {
      id: 0,
      rule: "cost_center_budget",
      gateway: "default",
      key: null,
      model: null,
      real_model: null,
      budget: "cost_center",
      value: "CC-1001",
      request_id: null,
      threshold: 90,
      month: "2026-12",
      channel: "billing",
      status: "sent",
      attempts: 1,
      error: null,
      message:
        "The budget Cost centre CC-1001 on gateway default has reached 90%: 270.00 EUR of 300.00 EUR used in December 2026, as the rate limit service counts it. At 100% the gateway refuses the calls that count on it.",
      first_at: "2026-12-07T16:20:00Z",
      last_at: "2026-12-07T16:20:00Z",
    },
  ],
};

export const MODELS: Model[] = [
  { name: "bge-m3", resource: "ai-gateway/bge-m3", virtual: false, accepted: true },
  { name: "high", resource: "ai-gateway/high", virtual: true, accepted: true },
  { name: "low", resource: "ai-gateway/low", virtual: true, accepted: true },
  { name: "medium", resource: "ai-gateway/medium", virtual: true, accepted: true },
];

export const GATEWAY: Gateway = {
  policy: "portal-keys",
  found: true,
  accepted: true,
  attached: true,
  selector_matches: true,
  message: "",
  gateway: "ai-gateway/agentgateway",
  listener: "direct",
  selector: "agentgateway-portal.dev/key=true",
  key_entries: 8,
  budget_descriptor: "virtual_key",
  checked_at: "2026-12-11T14:05:00Z",
  base_url: "https://ai.example.com/v1",
  ancestors: [
    {
      kind: "Gateway",
      namespace: "ai-gateway",
      name: "agentgateway",
      section_name: "direct",
      controller: "agentgateway.dev/agentgateway",
      conditions: [
        {
          type: "Accepted",
          status: "True",
          reason: "Accepted",
          message: "",
          last_transition_time: "2026-12-01T08:00:00Z",
        },
        {
          type: "Attached",
          status: "True",
          reason: "Attached",
          message: "",
          last_transition_time: "2026-12-01T08:00:00Z",
        },
      ],
    },
  ],
  warnings: [],
  budget_mode_warnings: [],
};

export const GATEWAYS: GatewayInfo[] = [
  { name: "default", display_name: "Production", default: true, budgets: true },
  { name: "staging", display_name: "Staging", default: false, budgets: false },
];

export const STAGING_NAMESPACE = "ai-staging-keys";

export const STAGING_GATEWAY: Gateway = {
  ...GATEWAY,
  gateway: "ai-staging/agentgateway",
  key_entries: 1,
  base_url: "https://ai-staging.example.com/v1",
  ancestors: [],
};

export function stagingKeys(): Key[] {
  return [
    {
      name: "staging-smoke",
      status: "active",
      owner: { kind: "group", email: "team-alpha@example.org", name: "Team Alpha" },
      cost_center: "CC-2001",
      models: ["low"],
      monthly_budget: "5.00",
      budget_mode: "hard",
      budget_warning: null,
      expires: "2027-02-01T00:00:00Z",
      generations: [{ generation: 1, expires: "2027-02-01T00:00:00Z", secret: "vk-staging-smoke-1" }],
      spend_month: "0.40",
      used_percent: 8,
      last_call: "2026-12-11T13:40:00Z",
      managed: true,
      purpose: "Smoke tests of the staging gateway.",
      issued: "2026-12-01T09:00:00Z",
      created_by: "admin1",
      resource_version: "7001",
    },
  ];
}

export const ROUTE_OVERRIDE =
  "the AgentgatewayPolicy ai-gateway/chat-limits on the HTTPRoute ai-gateway/chat sets traffic.rateLimit.global, which replaces the budget and per-minute limits for that route";

function generation(name: string, n: number, expires: string) {
  return { generation: n, expires, secret: `vk-${name}-${n}` };
}

type KeyData = Omit<Key, "resource_version" | "issued" | "created_by" | "budget_mode" | "budget_warning"> &
  Partial<Key>;

function withMeta(key: KeyData, i: number): Key {
  return {
    owner: key.managed ? { kind: "person", email: "admin1@example.org", name: "admin1" } : null,
    metadata: {},
    budget_mode: "hard",
    budget_warning: null,
    issued: key.managed ? "2026-09-01T11:20:00Z" : null,
    created_by: key.managed ? "admin1" : null,
    resource_version: String(4100 + i),
    ...key,
  };
}

export function keys(): Key[] {
  const list: KeyData[] = [
    {
      name: "opencode-team-alpha",
      status: "active",
      owner: { kind: "group", email: "team-alpha@example.org", name: "Team Alpha" },
      metadata: { project: "checkout", environment: "production" },
      cost_center: "CC-1001",
      models: ["low", "medium", "high"],
      monthly_budget: "20.00",
      budget_mode: "throttle",
      throttle_requests_per_minute: 2,
      budget_warning: 80,
      expires: "2027-03-01T00:00:00Z",
      generations: [generation("opencode-team-alpha", 2, "2027-03-01T00:00:00Z")],
      spend_month: "18.20",
      used_percent: 91,
      last_call: "2026-12-11T14:02:00Z",
      managed: true,
      purpose: "opencode for the developers of team Alpha on the shared build machines.",
      issued: "2026-11-12T10:31:00Z",
    },
    {
      name: "jira-summaries",
      status: "budget_used",
      cost_center: "CC-3002",
      models: ["low"],
      monthly_budget: "3.00",
      budget_warning: 100,
      expires: "2027-06-30T00:00:00Z",
      generations: [generation("jira-summaries", 1, "2027-06-30T00:00:00Z")],
      spend_month: "3.00",
      used_percent: 100,
      last_call: "2026-12-10T17:45:00Z",
      managed: true,
      purpose: "Summaries of Jira tickets for the service desk.",
      created_by: "admin2",
      owner: { kind: "subject", subject: "5d2a9e47-admin2", issuer: "https://id.example.org", name: "admin2" },
    },
    {
      name: "ci-report-generator",
      status: "active",
      cost_center: "CC-2001",
      models: ["low", "medium"],
      monthly_budget: "5.00",
      budget_mode: "soft",
      requests_per_minute: 60,
      tokens_per_minute: 200000,
      expires: "2027-06-30T00:00:00Z",
      generations: [generation("ci-report-generator", 1, "2027-06-30T00:00:00Z")],
      spend_month: "3.10",
      used_percent: 62,
      last_call: "2026-12-11T06:00:00Z",
      managed: true,
      purpose: "Nightly test reports in CI.",
    },
    {
      name: "grafana-assistant",
      status: "rotating",
      cost_center: "CC-3002",
      models: ["low"],
      monthly_budget: "2.00",
      expires: "2027-12-11T00:00:00Z",
      generations: [
        generation("grafana-assistant", 1, "2026-12-18T14:10:00Z"),
        generation("grafana-assistant", 2, "2027-12-11T00:00:00Z"),
      ],
      spend_month: "0.16",
      used_percent: 8,
      last_call: "2026-12-11T13:58:00Z",
      managed: true,
      purpose: "Grafana's assistant for the operations team.",
      owner: {
        kind: "person",
        email: "employee2@example.org",
        name: "employee2",
        subject: "7e3b5d10-employee2",
        issuer: "https://id.example.org",
        bound_at: "2026-12-02T08:40:00Z",
      },
      alerts: { channel: "billing", budget_thresholds: [50, 90] },
    },
    {
      name: "demo",
      status: "active",
      cost_center: "CC-1001",
      models: ["low", "medium"],
      monthly_budget: "1.00",
      expires: "2027-11-11T00:00:00Z",
      generations: [generation("demo", 1, "2027-11-11T00:00:00Z")],
      spend_month: "0.12",
      used_percent: 12,
      last_call: "2026-12-09T16:05:00Z",
      managed: true,
      purpose: "Demos for customers.",
    },
    {
      name: "manual-test",
      status: "foreign",
      cost_center: "",
      models: ["*"],
      monthly_budget: null,
      expires: "2026-12-31T00:00:00Z",
      generations: [{ generation: 0, expires: "2026-12-31T00:00:00Z", secret: "manual-test" }],
      spend_month: null,
      used_percent: null,
      last_call: null,
      managed: false,
      purpose: "",
    },
    {
      name: "legacy-batch",
      status: "expired",
      cost_center: "CC-2001",
      models: ["medium"],
      monthly_budget: "10.00",
      expires: "2026-12-01T00:00:00Z",
      generations: [generation("legacy-batch", 1, "2026-12-01T00:00:00Z")],
      spend_month: "0",
      used_percent: 0,
      last_call: "2026-11-28T02:00:00Z",
      managed: true,
      purpose: "The old nightly batch.",
      owner: { kind: "person", email: "employee2@example.org", name: "employee2" },
    },
  ];
  return list.map(withMeta);
}

export function revokedKeys(): Key[] {
  return [
    {
      name: "demo-old",
      status: "revoked",
      owner: { kind: "person", email: "admin2@example.org", name: "admin2" },
      metadata: {},
      cost_center: "CC-1001",
      models: ["low"],
      monthly_budget: "1.00",
      expires: "2027-01-31T00:00:00Z",
      generations: [],
      spend_month: "0.08",
      used_percent: 8,
      last_call: "2026-12-04T10:58:00Z",
      managed: true,
      purpose: "Demos at the autumn trade fair.",
      created_by: "admin2",
      resource_version: "",
      revoked_at: "2026-12-04T11:15:00Z",
      budget_mode: "hard",
      budget_warning: null,
    },
  ];
}

export const ALPHA_USAGE: Usage = {
  spend: "18.20",
  calls: 1284,
  tokens_in: 8_700_000,
  tokens_out: 900_000,
  cache_read: 600_000,
  cache_write: 0,
  by_model: [
    { model: "medium", real_model: "spark-base", calls: 902, tokens: 6_400_000, cost: "11.90", unpriced_calls: 0 },
    { model: "high", real_model: "spark-base", calls: 118, tokens: 2_300_000, cost: "5.75", unpriced_calls: 0 },
    { model: "low", real_model: "spark-base", calls: 252, tokens: 860_000, cost: "0.55", unpriced_calls: 0 },
    { model: "local-test", real_model: "local-test", calls: 12, tokens: 40_000, cost: "0.00", unpriced_calls: 12 },
  ],
  last_client: "opencode 1.18",
  price_losses: [],
};

export function emptyUsage(spend: string): Usage {
  return {
    spend,
    calls: 0,
    tokens_in: 0,
    tokens_out: 0,
    cache_read: 0,
    cache_write: 0,
    by_model: [],
    last_client: null,
    price_losses: [],
  };
}

export function revisions(): Revision[] {
  return [
    {
      name: "opencode-team-alpha",
      revision: 1,
      time: "2026-09-01T11:20:00Z",
      actor: "admin1",
      action: "created",
      result: "done",
      change: {
        after: { models: ["low", "medium"], monthly_budget: "15.00", expires: "2027-03-01T00:00:00Z" },
      },
      reason: "",
    },
    {
      name: "opencode-team-alpha",
      revision: 2,
      time: "2026-10-03T15:02:00Z",
      actor: "admin1",
      action: "updated",
      result: "done",
      change: { before: { models: ["low", "medium"] }, after: { models: ["low", "medium", "high"] } },
      reason: "",
    },
    {
      name: "opencode-team-alpha",
      revision: 3,
      time: "2026-11-12T10:31:00Z",
      actor: "admin1",
      action: "rotated",
      result: "done",
      change: { before: { generation: 1 }, after: { generation: 2, old_key_expires: "2026-11-19T10:31:00Z" } },
      reason: "Key was pasted into a ticket.",
    },
    {
      name: "opencode-team-alpha",
      revision: 4,
      time: "2026-11-19T00:00:00Z",
      actor: "system",
      action: "removed",
      result: "done",
      change: { before: { generation: 1, expires: "2026-11-19T10:31:00Z" } },
      reason: "",
    },
    {
      name: "opencode-team-alpha",
      revision: 5,
      time: "2026-12-02T09:14:00Z",
      actor: "admin2",
      action: "updated",
      result: "done",
      change: { before: { monthly_budget: "15.00" }, after: { monthly_budget: "20.00" } },
      reason: "Release month, agreed with the cost centre owner.",
    },
    {
      name: "legacy-batch",
      revision: 2,
      time: "2026-12-01T00:00:00Z",
      actor: "system",
      action: "expired",
      result: "done",
      change: { after: { generation: 1, expires: "2026-12-01T00:00:00Z" } },
      reason: "",
    },
    {
      name: "sales-bot",
      revision: 1,
      time: "2026-12-01T10:03:00Z",
      actor: "admin1",
      action: "created",
      result: "failed",
      change: { after: { models: ["low"], monthly_budget: "5.00", expires: "2027-06-01T00:00:00Z" } },
      reason: "",
      message: "Kubernetes API: timeout, nothing written",
    },
    {
      name: "demo-old",
      revision: 3,
      time: "2026-12-04T11:15:00Z",
      actor: "admin2",
      action: "revoked",
      result: "done",
      change: { before: { generation: 1 } },
      reason: "Demo over",
    },
    {
      name: "ci-report-generator",
      revision: 2,
      time: "2026-12-08T16:40:00Z",
      actor: "admin1",
      action: "updated",
      result: "done",
      change: { before: { models: ["low"] }, after: { models: ["low", "medium"] } },
      reason: "",
    },
    {
      name: "jira-summaries",
      revision: 3,
      time: "2026-12-11T09:02:00Z",
      actor: "admin2",
      actor_subject: "5d2a9e47-admin2",
      actor_issuer: "https://id.example.com/realms/agentic",
      action: "updated",
      result: "refused",
      change: { before: { monthly_budget: "3.00" }, after: { monthly_budget: "80.00" } },
      reason: "Quarter end",
      message: "above €50.00 per key",
      count: 3,
      last_time: "2026-12-11T09:40:00Z",
    },
    {
      name: "grafana-assistant",
      revision: 2,
      time: "2026-12-11T14:10:00Z",
      actor: "admin1",
      action: "rotated",
      result: "done",
      change: { before: { generation: 1 }, after: { generation: 2, old_key_expires: "2026-12-18T14:10:00Z" } },
      reason: "Quarterly rotation",
    },
  ];
}

export const SUMMARY: CostSummary = {
  from: "2026-11-01",
  to: "2026-11-30",
  currency: "EUR",
  cost: "412.36",
  calls: 31904,
  tokens: 248_000_000,
  rows: 4812,
  by_caller_kind: [
    { caller_kind: "person", cost: "244.10", calls: 20410 },
    { caller_kind: "agent", cost: "121.70", calls: 8120 },
    { caller_kind: "virtual_key", cost: "38.92", calls: 3010 },
    { caller_kind: "machine", cost: "7.64", calls: 364 },
  ],
  unpriced: 17,
  unpriced_calls: 42,
  journal_start: "2026-11-11T00:00:00Z",
  price_losses: [],
};

export const CHAT_LARGE_LOSS: PriceLoss = {
  model: "chat-large",
  real_model: "chat-large-2026",
  last_priced: "2026-12-10T09:30:00Z",
  first_unpriced: "2026-12-10T09:31:05Z",
  unpriced_calls: 37,
};

export const PRICE_LOSS: { summary: PriceLoss[]; key: string; usage: PriceLoss[]; byModel: ModelUsage[] } = {
  summary: [CHAT_LARGE_LOSS],
  key: "opencode-team-alpha",
  usage: [{ ...CHAT_LARGE_LOSS, first_unpriced: "2026-12-10T11:02:00Z", unpriced_calls: 9 }],
  byModel: [
    { model: "chat-large", real_model: "chat-large-2026", calls: 61, tokens: 310_000, cost: "0.92", unpriced_calls: 9 },
    { model: "bge-m3", real_model: "bge-m3", calls: 40, tokens: 52_000, cost: "0.00", unpriced_calls: 0 },
  ],
};

const FOCUS_COLUMNS = [
  "BilledCost",
  "BillingAccountId",
  "BillingCurrency",
  "BillingPeriodEnd",
  "BillingPeriodStart",
  "ChargeCategory",
  "ChargeDescription",
  "ChargePeriodEnd",
  "ChargePeriodStart",
  "ConsumedQuantity",
  "ConsumedUnit",
  "EffectiveCost",
  "ListCost",
  "ResourceName",
  "ServiceCategory",
  "ServiceName",
  "SkuPriceDetails",
  "Tags",
];

function csvField(value: unknown): string {
  const text = typeof value === "object" && value !== null ? JSON.stringify(value) : String(value ?? "");
  return /[",\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
}

function focusRow(
  model: string,
  quantity: number,
  cost: string,
  sku: Record<string, string>,
  tags: Record<string, string | boolean>,
): FocusRecord {
  return {
    BilledCost: cost,
    BillingAccountId: "agentgateway",
    BillingCurrency: "EUR",
    BillingPeriodEnd: "2026-12-01T00:00:00Z",
    BillingPeriodStart: "2026-11-01T00:00:00Z",
    ChargeCategory: "Usage",
    ChargeDescription: `${model} tokens`,
    ChargePeriodEnd: "2026-12-01T00:00:00Z",
    ChargePeriodStart: "2026-11-30T00:00:00Z",
    ConsumedQuantity: String(quantity),
    ConsumedUnit: "Tokens",
    EffectiveCost: cost,
    ListCost: cost,
    ResourceName: model,
    ServiceCategory: "AI and Machine Learning",
    ServiceName: "agentgateway",
    SkuPriceDetails: { ModelId: "spark-base", ...sku },
    Tags: tags,
  };
}

const ALPHA_TAGS = {
  "agentgateway/cost_center": "CC-1001",
  "agentgateway/caller_kind": "virtual_key",
  "agentgateway/caller": "opencode-team-alpha",
  "agentgateway/client": "opencode",
  "agentgateway/gateway": "default",
  "agentgateway/project": "checkout",
  "agentgateway/environment": "production",
};

export const FOCUS_ROWS: FocusRecord[] = [
  focusRow("medium", 1_204_880, "1.2049", { TokenDirection: "Input" }, ALPHA_TAGS),
  focusRow("medium", 118_402, "0.4736", { TokenDirection: "Output" }, ALPHA_TAGS),
  focusRow("medium", 402_112, "0.0402", { TokenDirection: "Input", TokenCacheAction: "Read" }, ALPHA_TAGS),
  focusRow(
    "local-test",
    88_310,
    "0",
    { TokenDirection: "Input" },
    {
      "agentgateway/cost_center": "CC-1002",
      "agentgateway/caller_kind": "person",
      "agentgateway/caller": "employee2",
      "agentgateway/client": "curl",
      "agentgateway/gateway": "default",
      "agentgateway/unpriced": true,
    },
  ),
  focusRow("low", 9_120, "0.0091", { TokenDirection: "Output" }, ALPHA_TAGS),
  focusRow(
    "low",
    4_210,
    "0.0042",
    { TokenDirection: "Input" },
    {
      "agentgateway/cost_center": "CC-2001",
      "agentgateway/caller_kind": "virtual_key",
      "agentgateway/caller": "staging-smoke",
      "agentgateway/client": "curl",
      "agentgateway/gateway": "staging",
    },
  ),
];

export function focusCsv(rows: FocusRecord[]): string {
  return `${[FOCUS_COLUMNS.join(","), ...rows.map((row) => FOCUS_COLUMNS.map((c) => csvField(row[c])).join(","))].join(
    "\r\n",
  )}\r\n`;
}

export interface MonthlySum {
  month: string;
  caller_kind: CallerKind;
  caller: string;
  name?: string;
  cost_center: string;
  model: string;
  gateway: string;
  cost: string;
  tokens: number;
  requests: number;
  last_call: string | null;
}

export function monthlySum(
  month: string,
  kind: CallerKind,
  caller: string,
  cost_center: string,
  model: string,
  cost: string,
  tokens: number,
  requests: number,
  last_call: string | null,
  extra: Partial<MonthlySum> = {},
): MonthlySum {
  return {
    month,
    caller_kind: kind,
    caller,
    cost_center,
    model,
    gateway: "default",
    cost,
    tokens,
    requests,
    last_call,
    ...extra,
  };
}

export const ADMIN1_SUBJECT = "0b6f3c1e-admin1";

function monthly(): MonthlySum[] {
  const admin1 = { name: "admin1@example.org" };
  return [
    monthlySum(
      "2026-12",
      "person",
      ADMIN1_SUBJECT,
      "CC-1001",
      "medium",
      "4.20",
      52_000,
      120,
      "2026-12-11T13:55:00Z",
      admin1,
    ),
    monthlySum(
      "2026-12",
      "person",
      ADMIN1_SUBJECT,
      "CC-1001",
      "high",
      "2.10",
      9_000,
      12,
      "2026-12-10T09:00:00Z",
      admin1,
    ),
    monthlySum("2026-12", "person", "7c1d0a52-ada", "CC-1001", "low", "1.30", 30_000, 80, "2026-12-11T12:00:00Z", {
      name: "Ada Brenner",
    }),
    monthlySum("2026-12", "person", "9e2f41b7-bob", "CC-2001", "medium", "0.90", 20_000, 40, "2026-12-09T08:30:00Z"),
    monthlySum("2026-12", "person", "a1b24c90-cy", "", "low", "0.15", 4_000, 10, "2026-12-05T16:00:00Z", {
      name: "Cy",
    }),
    monthlySum(
      "2026-12",
      "virtual_key",
      "opencode-team-alpha",
      "CC-1001",
      "medium",
      "12.40",
      300_000,
      800,
      "2026-12-11T14:00:00Z",
    ),
    monthlySum(
      "2026-12",
      "virtual_key",
      "ci-report-generator",
      "CC-2001",
      "low",
      "3.10",
      90_000,
      300,
      "2026-12-11T06:00:00Z",
    ),
    monthlySum(
      "2026-12",
      "virtual_key",
      "jira-summaries",
      "CC-3002",
      "high",
      "2.05",
      21_000,
      25,
      "2026-12-08T10:00:00Z",
    ),
    monthlySum("2026-12", "agent", "it-helpdesk", "", "medium", "1.75", 40_000, 60, "2026-12-11T11:00:00Z"),
    monthlySum("2026-12", "machine", "svc-batch-7f3a", "CC-2001", "low", "0.40", 12_000, 30, "2026-12-10T02:00:00Z", {
      name: "batch-exporter",
    }),
    monthlySum("2026-11", "person", ADMIN1_SUBJECT, "CC-1001", "medium", "3.00", 40_000, 90, null, admin1),
    monthlySum("2026-11", "person", "7c1d0a52-ada", "CC-1001", "low", "1.60", 35_000, 90, null, {
      name: "Ada Brenner",
    }),
    monthlySum("2026-11", "person", "9e2f41b7-bob", "CC-2001", "medium", "0.20", 4_000, 10, null),
    monthlySum("2026-11", "virtual_key", "opencode-team-alpha", "CC-1001", "medium", "10.00", 250_000, 700, null),
    monthlySum("2026-11", "virtual_key", "ci-report-generator", "CC-2001", "low", "4.00", 100_000, 320, null),
    monthlySum("2026-11", "agent", "it-helpdesk", "", "medium", "2.00", 45_000, 70, null),
  ];
}

export function budgetRequests(): BudgetRequest[] {
  const tier = (subject: string, value = "small") => ({
    kind: "budget" as const,
    dimension: "tier/user",
    values: [value, subject],
    entries: [
      { name: "tier", label: "Tier", field: "tier" as const, value },
      { name: "user", label: "Person", field: "caller" as const, value: subject },
    ],
  });
  return [
    {
      id: 12,
      gateway: "default",
      month: "2026-12",
      created: "2026-12-11T09:30:00Z",
      requester: { name: "Ada Brenner", subject: "7c1d0a52-ada" },
      target: tier("7c1d0a52-ada"),
      amount: "15.00",
      reason: "Quarter-end report runs",
      state: "open",
      pending: false,
      decided_at: null,
      decided_by: null,
      decision: "",
      granted: null,
      raise: null,
    },
    {
      id: 11,
      gateway: "default",
      month: "2026-12",
      created: "2026-12-08T16:05:00Z",
      requester: { name: "employee1", subject: "sub-employee1" },
      target: { kind: "key", key: "opencode-team-alpha" },
      amount: "40.00",
      reason: "Migration sprint",
      state: "declined",
      pending: false,
      decided_at: "2026-12-09T08:00:00Z",
      decided_by: { name: "admin1" },
      decision: "Use the team budget from January",
      granted: null,
      raise: null,
    },
  ];
}

export const FIXTURES: Fixtures = {
  budgets: budgetPage,
  budgetRequests,
  personBudgets,
  costCentreBudgets,
  modelBudgets,
  organisation: ORGANISATION_BUDGET,
  now: NOW,
  namespace: NAMESPACE,
  admin: ADMIN,
  limits: LIMITS,
  models: MODELS,
  modelsOverview: MODELS_OVERVIEW,
  gateway: GATEWAY,
  routeOverride: ROUTE_OVERRIDE,
  keys,
  revokedKeys,
  revisions,
  usage: (key) => (key.name === "opencode-team-alpha" ? ALPHA_USAGE : emptyUsage(key.spend_month ?? "0")),
  summary: SUMMARY,
  focusRows: FOCUS_ROWS,
  focusCsv: focusCsv(FOCUS_ROWS),
  calls,
  monthly,
  newKey: NEW_KEY,
  rotatedKey: ROTATED_KEY,
  memberships: MEMBERSHIPS,
  myUsage: (month) => monthUsage(NOW, MY_MODELS, month),
};

const TRACE_UI = "https://grafana.example.org/explore?traceId=";

export interface CallSeed {
  minutesAgo: number;
  kind: Call["caller_kind"];
  caller: string;
  costCenter: string;
  model: string;
  realModel: string;
  client: string;
  gateway?: string;
  input: number;
  output: number;
  cost: string;
  status?: number | null;
  durationMs?: number | null;
  unpriced?: boolean;
  cacheRead?: number;
  noTrace?: boolean;
  metadata?: Record<string, string>;
}

function hex(n: number, width: number): string {
  let out = "";
  let x = n * 2654435761;
  while (out.length < width) {
    x = (x * 1103515245 + 12345) % 2147483648;
    out += x.toString(16).padStart(8, "0");
  }
  return out.slice(0, width);
}

export function callFrom(seed: CallSeed, i: number, now: string): Call {
  const trace = hex(i + 1, 32);
  const id = seed.noTrace ? `sha256-${hex(i + 7, 32)}` : `${trace}-${hex(i + 3, 16)}`;
  const cacheRead = seed.cacheRead ?? 0;
  return {
    type: "model",
    time: new Date(Date.parse(now) - seed.minutesAgo * 60_000 - i * 1000).toISOString(),
    request_id: id,
    trace_id: seed.noTrace ? null : trace,
    trace_url: seed.noTrace ? null : `${TRACE_UI}${trace}`,
    caller_kind: seed.kind,
    caller: seed.caller,
    cost_center: seed.costCenter,
    client: seed.client,
    gateway: seed.gateway ?? "default",
    status: seed.status === undefined ? 200 : seed.status,
    duration_ms: seed.durationMs === undefined ? 600 + ((i * 137) % 2400) : seed.durationMs,
    model: seed.model,
    real_model: seed.realModel,
    tokens: { input: seed.input, output: seed.output, cache_read: cacheRead, cache_write: 0 },
    cost: seed.cost,
    cost_by_direction: seed.unpriced
      ? { input: "0", output: "0", cache_read: "0", cache_write: "0" }
      : { input: seed.cost, output: "0", cache_read: "0", cache_write: "0" },
    unpriced: seed.unpriced ?? false,
    metadata:
      seed.metadata ??
      (seed.caller === "opencode-team-alpha" ? { project: "checkout", environment: "production" } : {}),
  };
}

export function calls(): Call[] {
  const seeds: CallSeed[] = [
    {
      minutesAgo: 8,
      kind: "virtual_key",
      caller: "opencode-team-alpha",
      costCenter: "CC-1001",
      model: "medium",
      realModel: "claude-sonnet",
      client: "opencode",
      input: 12_400,
      output: 820,
      cost: "0.0496",
      cacheRead: 10_000,
      durationMs: 4210,
    },
    {
      minutesAgo: 20,
      kind: "person",
      caller: "6f1c2b9e-0d7a-4c55-9a51-2f4e8c1d3b70",
      costCenter: "CC-2002",
      model: "low",
      realModel: "spark-base",
      client: "claude-cli",
      input: 1834,
      output: 212,
      cost: "0.002046",
    },
    {
      minutesAgo: 35,
      kind: "virtual_key",
      caller: "grafana-assistant",
      costCenter: "CC-4001",
      model: "chat-large",
      realModel: "chat-large",
      client: "python-httpx",
      input: 900,
      output: 120,
      cost: "0",
      unpriced: true,
    },
    {
      minutesAgo: 52,
      kind: "agent",
      caller: "it-helpdesk",
      costCenter: "",
      model: "low",
      realModel: "spark-base",
      client: "agent",
      input: 3100,
      output: 400,
      cost: "0.0031",
      status: 429,
      durationMs: null,
      noTrace: true,
    },
  ];
  const filler: CallSeed[] = Array.from({ length: 58 }, (_, i) => ({
    minutesAgo: 60 + i * 15,
    kind: "virtual_key",
    caller: i % 2 ? "ci-report-generator" : "opencode-team-alpha",
    costCenter: i % 2 ? "CC-3001" : "CC-1001",
    model: i % 3 ? "low" : "medium",
    realModel: i % 3 ? "spark-base" : "claude-sonnet",
    client: i % 2 ? "python-requests" : "opencode",
    input: 800 + i * 37,
    output: 60 + i * 3,
    cost: `0.00${String(100 + i * 7).padStart(4, "0")}`,
  }));
  const older: CallSeed[] = [
    {
      minutesAgo: 3 * 24 * 60,
      kind: "machine",
      caller: "batch-job",
      costCenter: "CC-3001",
      model: "low",
      realModel: "spark-base",
      client: "python-requests",
      input: 400,
      output: 30,
      cost: "0.00043",
    },
  ];
  return [...seeds, ...filler, ...older].map((seed, i) => callFrom(seed, i, NOW));
}
