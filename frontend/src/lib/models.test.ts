import { describe, expect, it } from "vitest";
import {
  badges,
  chargedOn,
  groupsOf,
  otherDay,
  routingRule,
  status,
  upstreamName,
  warning,
  weightShares,
} from "./models";
import type { ListenerModel, ModelPrice, Routing, RoutingTarget } from "./types";

const at = (day: number) => `2026-12-${String(day).padStart(2, "0")}T09:00:00Z`;
const cell = (per_million: string, day: number) => ({ per_million, at: at(day), in_input: false });

const price = (upstream_model: string, change: Partial<ModelPrice> = {}): ModelPrice => ({
  upstream_model,
  last_call: at(10),
  last_state: "priced",
  input: null,
  output: null,
  cache_read: null,
  cache_write: null,
  ...change,
});

const model = (name: string, change: Partial<ListenerModel> = {}): ListenerModel => ({
  name,
  resource: `ai/${name}`,
  on_listener: true,
  internal: false,
  pattern: false,
  accepted: true,
  problems: [],
  provider: "OpenAI",
  host: "",
  upstream_model: name,
  upstream_computed: false,
  routing: null,
  calls: change.prices?.length ? "seen" : "none",
  prices: [],
  ...change,
});

const target = (name: string, change: Partial<RoutingTarget> = {}): RoutingTarget => ({
  model: name,
  resource: `ai/${name}`,
  priority: null,
  weight: null,
  when: "",
  ...change,
});

const virtual = (name: string, routing: Routing, prices: ModelPrice[] = []) =>
  model(name, { routing, prices, calls: null, upstream_model: "" });

const groups = (...models: ListenerModel[]) => groupsOf({ since: "2026-11-14", prices_available: true, models });

const text = (routing: Routing, ...models: ListenerModel[]) =>
  groups(virtual("v", routing), ...models).virtual[0].lines.map((l) =>
    [l.lead, l.name, l.when, l.note || l.price?.upstream_model].filter(Boolean).join(" | "),
  );

describe("groupsOf", () => {
  const priced = model("a", { prices: [price("a", { input: cell("3", 10) })] });

  it("numbers a failover by priority, equal priorities alike", () => {
    const targets = [target("a", { priority: 10 }), target("b", { priority: 10 }), target("c", { priority: 30 })];
    expect(text({ kind: "failover", targets }, priced, model("b"))).toEqual([
      "1 | a | a",
      "1 | b | No calls since 14 Nov",
      "2 | c | No such model",
    ]);
  });

  it("shows weights as shares, conditions as they are and the last one as otherwise", () => {
    const weighted = [target("a", { weight: 9 }), target("b", { weight: 1 })];
    expect(text({ kind: "weighted", targets: weighted }, priced, model("b", { calls: "unknown" }))).toEqual([
      "90 % | a | a",
      "10 % | b | Price not available right now",
    ]);
    const conditional = [target("a", { when: 'jwt.tier == "x"' }), target("b")];
    expect(text({ kind: "conditional", targets: conditional }, priced, model("b", { calls: "unclear" }))).toEqual([
      '1 | a | jwt.tier == "x" | a',
      "2 | b | otherwise | Calls cannot be told apart",
    ]);
  });

  it("takes the price of the name a target selects from a pattern", () => {
    const pattern = model("gpt-*", {
      pattern: true,
      upstream_model: "",
      prices: [price("gpt-large"), price("gpt-mini", { input: cell("1", 9) })],
    });
    const through = (name: string) => target(name, { resource: pattern.resource, weight: 1 });
    const routing: Routing = { kind: "weighted", targets: [through("gpt-mini"), through("gpt-nano")] };
    expect(text(routing, pattern)).toEqual(["50 % | gpt-mini | gpt-mini", "50 % | gpt-nano | No calls since 14 Nov"]);
    expect(text(routing, { ...pattern, upstream_computed: true })[1]).toBe("50 % | gpt-nano | See gpt-*");
    expect(groups(pattern).concrete[0].lines.map((l) => l.note || l.name)).toEqual([
      "Prices by the name called",
      "gpt-large",
      "gpt-mini",
    ]);
  });

  it("names a virtual target and lists calls no target explains", () => {
    const inner = virtual("inner", { kind: "callout", targets: [] });
    const outer = virtual("outer", { kind: "failover", targets: [target("inner", { priority: 1 })] }, [
      price("renamed"),
    ]);
    expect(groups(inner, outer).virtual[1].lines.map((l) => [l.name, l.lead, l.note])).toEqual([
      ["inner", "1", "Virtual: see its own targets"],
      ["renamed", "", ""],
    ]);
  });

  it("tells no price, no cost per direction and no calls apart", () => {
    const note = (change: Partial<ListenerModel>) => groups(model("a", change)).concrete[0].lines[0].note;
    expect(note({ prices: [price("a", { last_state: "unpriced" })] })).toBe("No price");
    expect(note({ prices: [price("a", { last_state: "unsplit" })] })).toBe("No cost per direction");
    expect(note({})).toBe("No calls since 14 Nov");
  });

  it("lists an earlier upstream name below the newest", () => {
    const renamed = model("a", { upstream_model: "a-2", prices: [price("a-2"), price("a-1")] });
    const [{ lines }] = groups(renamed).concrete;
    expect(lines.map((l) => [l.name, l.price?.upstream_model])).toEqual([
      ["a", "a-2"],
      ["a-1", "a-1"],
    ]);
    expect(upstreamName(lines[0])).toBe("a-2");
  });
});

describe("a price", () => {
  const p = price("a", { last_state: "unpriced", input: cell("3", 9), cache_read: cell("0.3", 4) });

  it("carries the day of its newest direction and the days that differ", () => {
    expect(chargedOn(p)).toBe(at(9));
    expect(otherDay(p, cell("3", 9))).toBe("");
    expect(otherDay(p, cell("0.3", 4))).toBe("4 Dec");
    expect(chargedOn(price("a"))).toBe(at(10));
  });

  it("warns when newer calls had none", () => {
    expect(warning(p)).toBe("newest call without a price");
    expect(warning({ ...p, last_state: "unsplit" })).toBe("newest call without a cost per direction");
    expect(warning({ ...p, last_state: "priced" })).toBe("");
    expect(warning(price("a", { last_state: "unpriced" }))).toBe("");
  });
});

describe("a model", () => {
  it("shows what the gateway says about it", () => {
    expect(status(model("a"))).toEqual({ tone: "ok", label: "Accepted", detail: "" });
    expect(status(model("a", { problems: ["ResolvedRefs: Invalid"] }))).toEqual({
      tone: "warn",
      label: "Accepted",
      detail: "ResolvedRefs: Invalid",
    });
    expect(status(model("a", { accepted: false, problems: ["Accepted: NoMatchingParent"] })).tone).toBe("bad");
    expect(status(model("a", { accepted: false, problems: ["Accepted: not reported"] })).label).toBe("Not reported");
  });

  it("is marked as internal, as a pattern or as reached through one, and as foreign to the listener", () => {
    const gpt = model("gpt-*", { internal: true, pattern: true, on_listener: false });
    expect(badges(gpt, "gpt-*")).toEqual(["Internal", "Pattern", "Not on this listener"]);
    expect(badges(gpt, "gpt-mini")).toEqual(["Internal", "through gpt-*", "Not on this listener"]);
    expect(badges(model("a"), "a")).toEqual([]);
  });

  it("names the upstream only when it differs", () => {
    const line = (m: ListenerModel) => groups(m).concrete[0].lines[0];
    expect(upstreamName(line(model("a")))).toBe("");
    expect(upstreamName(line(model("a", { upstream_model: "a-2" })))).toBe("a-2");
    expect(upstreamName(line(model("a", { upstream_model: "", upstream_computed: true })))).toBe(
      "name set by an expression",
    );
  });
});

describe("routing", () => {
  it("keeps tiny and nearly full shares readable", () => {
    expect(weightShares([1, 999_999])).toEqual(["<1 %", ">99 %"]);
    expect(weightShares([5])).toEqual(["100 %"]);
  });

  it("explains shared numbers only where there are some", () => {
    const failover = (...priorities: number[]): Routing => ({
      kind: "failover",
      targets: priorities.map((priority, i) => target(`m${i}`, { priority })),
    });
    expect(routingRule(failover(1, 2))).toBe("tried in this order");
    expect(routingRule(failover(1, 1))).toContain("share the calls by health and latency");
    expect(routingRule({ kind: "callout", targets: [] })).toBe("an external service chooses the model");
  });
});
