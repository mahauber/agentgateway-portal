import type {
  CostSummary,
  FocusRecord,
  Gateway,
  GatewayInfo,
  Key,
  KeyLimits,
  Me,
  Model,
  ModelUsage,
  PriceLoss,
  Revision,
  Usage,
} from "../../src/lib/types.ts";

export interface Fixtures {
  now: string;
  namespace: string;
  admin: Me;
  limits: KeyLimits;
  models: Model[];
  gateway: Gateway;
  routeOverride: string;
  keys: () => Key[];
  revokedKeys: () => Key[];
  revisions: () => Revision[];
  usage: (key: Key) => Usage;
  summary: CostSummary;
  focusRows: FocusRecord[];
  focusCsv: string;
  newKey: string;
  rotatedKey: string;
}

export const NOW = "2026-12-11T14:10:00Z";
export const NAMESPACE = "ai-gateway-keys";
export const NEW_KEY = ["vk-Qm9xR2tUeWhw", "M3ZOa0x1WjhjRjFh", "UzdtV2VYcUJ0YzQ"].join("");
export const ROTATED_KEY = ["vk-TmV3S2V5QWZ0", "ZXJSb3RhdGlvbjFh", "UzdtV2VYcUJ0YzQ"].join("");

export const ADMIN: Me = { name: "admin1", admin: true };
export const EMPLOYEE: Me = { name: "employee1", admin: false };

export const LIMITS: KeyLimits = {
  max_monthly_budget: "50.00",
  default_monthly_budget: "20.00",
  max_lifetime_days: 365,
  remove_after_days: 30,
  rotation_overlaps: [0, 1, 7, 14],
  budget_modes: ["hard", "soft", "throttle"],
  default_throttle_requests_per_minute: 2,
  budget_warnings: [80, 100],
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
  { name: "default", display_name: "Production", default: true },
  { name: "staging", display_name: "Staging", default: false },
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
    },
  ];
  return list.map(withMeta);
}

export function revokedKeys(): Key[] {
  return [
    {
      name: "demo-old",
      status: "revoked",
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

export const FIXTURES: Fixtures = {
  now: NOW,
  namespace: NAMESPACE,
  admin: ADMIN,
  limits: LIMITS,
  models: MODELS,
  gateway: GATEWAY,
  routeOverride: ROUTE_OVERRIDE,
  keys,
  revokedKeys,
  revisions,
  usage: (key) => (key.name === "opencode-team-alpha" ? ALPHA_USAGE : emptyUsage(key.spend_month ?? "0")),
  summary: SUMMARY,
  focusRows: FOCUS_ROWS,
  focusCsv: focusCsv(FOCUS_ROWS),
  newKey: NEW_KEY,
  rotatedKey: ROTATED_KEY,
};
