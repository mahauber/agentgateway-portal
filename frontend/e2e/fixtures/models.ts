import type { ListenerModel, ModelPrice, ModelsOverview, RoutingTarget, TokenPrice } from "../../src/lib/types.ts";

const NAMESPACE = "ai-gateway";
const TODAY = "2026-12-11T13:52:00Z";

const cell = (per_million: string, at = TODAY, in_input = false): TokenPrice => ({ per_million, at, in_input });

function price(upstream: string, change: Partial<ModelPrice> = {}): ModelPrice {
  return {
    upstream_model: upstream,
    last_call: TODAY,
    last_state: "priced",
    input: null,
    output: null,
    cache_read: null,
    cache_write: null,
    ...change,
  };
}

function concrete(name: string, provider: string, change: Partial<ListenerModel> = {}): ListenerModel {
  const prices = change.prices ?? [];
  return {
    name,
    resource: `${NAMESPACE}/${name}`,
    on_listener: true,
    internal: false,
    pattern: false,
    accepted: true,
    problems: [],
    provider,
    host: "",
    upstream_model: name,
    upstream_computed: false,
    routing: null,
    calls: prices.length ? "seen" : "none",
    prices,
    ...change,
  };
}

const target = (name: string, change: Partial<RoutingTarget> = {}): RoutingTarget => ({
  model: name,
  resource: `${NAMESPACE}/${name}`,
  priority: null,
  weight: null,
  when: "",
  ...change,
});

const virtual = (name: string, routing: ListenerModel["routing"], change: Partial<ListenerModel> = {}): ListenerModel =>
  concrete(name, "", { upstream_model: "", routing, calls: null, ...change });

export const MODELS_OVERVIEW: ModelsOverview = {
  since: "2026-11-14",
  prices_available: true,
  models: [
    concrete("base-model", "Bedrock", {
      internal: true,
      upstream_model: "eu.base-model-v2",
      prices: [
        price("eu.base-model-v2", {
          input: cell("0.8"),
          output: cell("4"),
          cache_read: cell("0", TODAY, true),
        }),
      ],
    }),
    concrete("bge-m3", "Custom", {
      host: "embeddings.models.svc:8080",
      prices: [price("bge-m3", { input: cell("0") })],
    }),
    concrete("big-model", "Anthropic", {
      internal: true,
      prices: [
        price("big-model", {
          input: cell("3"),
          output: cell("15"),
          cache_read: cell("0.3"),
          cache_write: cell("3.75", "2026-12-09T08:20:00Z"),
        }),
      ],
    }),
    concrete("big-model-backup", "Azure", {
      internal: true,
      host: "ai-example.openai.azure.com",
      prices: [
        price("big-model-backup", {
          last_call: "2026-12-02T10:14:00Z",
          input: cell("3.3", "2026-12-02T10:14:00Z"),
          output: cell("16.5", "2026-12-02T10:14:00Z"),
        }),
      ],
    }),
    concrete("chat-preview", "OpenAI", { prices: [price("chat-preview", { last_state: "unpriced" })] }),
    concrete("long-context", "VertexAI"),
    concrete("open/*", "Openrouter", {
      resource: `${NAMESPACE}/open-any`,
      pattern: true,
      upstream_model: "",
      prices: [
        price("open/coder-30b", { input: cell("0.075"), output: cell("0.3") }),
        price("open/writer-8b", {
          last_call: "2026-12-08T09:30:00Z",
          input: cell("0.0425", "2026-12-08T09:30:00Z"),
          output: cell("0.085", "2026-12-08T09:30:00Z"),
        }),
      ],
    }),
    concrete("small-model", "Anthropic", {
      internal: true,
      prices: [
        price("small-model", {
          last_state: "unpriced",
          input: cell("0.25", "2026-12-10T16:05:00Z"),
          output: cell("1.25", "2026-12-10T16:05:00Z"),
        }),
      ],
    }),
    virtual("high", {
      kind: "failover",
      targets: [
        target("big-model", { priority: 1 }),
        target("big-model-backup", { priority: 2 }),
        target("base-model", { priority: 3 }),
      ],
    }),
    virtual("low", {
      kind: "conditional",
      targets: [
        target("long-context", { when: 'llmRequest.max_tokens > 8000 && "team-search" in jwt.groups' }),
        target("small-model"),
      ],
    }),
    virtual("medium", {
      kind: "weighted",
      targets: [
        target("base-model", { weight: 9 }),
        target("open/coder-30b", { resource: `${NAMESPACE}/open-any`, weight: 1 }),
      ],
    }),
  ].sort((a, b) => (a.name < b.name ? -1 : 1)),
};

export const STAGING_MODELS_OVERVIEW: ModelsOverview = {
  ...MODELS_OVERVIEW,
  models: [
    concrete("low", "Custom", {
      host: "stub.example.org",
      accepted: false,
      problems: ["Accepted: NotAllowedByListeners"],
    }),
  ],
};
