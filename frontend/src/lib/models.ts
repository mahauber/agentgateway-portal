import { formatDayMonth } from "./format";
import type { ListenerModel, ModelPrice, ModelsOverview, Routing, TokenPrice } from "./types";

export const DIRECTIONS = ["input", "output", "cache_read", "cache_write"] as const;

export interface Line {
  key: string;
  name: string;
  lead: string;
  when: string;
  model: ListenerModel | null;
  price: ModelPrice | null;
  note: string;
}

export interface ModelGroup {
  model: ListenerModel;
  lines: Line[];
}

const ROUTINGS: Record<Routing["kind"], { label: string; rule: string }> = {
  failover: { label: "Failover", rule: "tried in this order" },
  weighted: { label: "Weighted", rule: "each call goes to one of these by weight" },
  conditional: { label: "Conditional", rule: "the first condition that holds" },
  callout: { label: "Callout", rule: "an external service chooses; below, the model when it fails" },
};

export function routingLabel(routing: Routing): string {
  return ROUTINGS[routing.kind].label;
}

const ranksOf = (routing: Routing) => new Set(routing.targets.map((t) => t.priority));

export function routingRule(routing: Routing): string {
  if (routing.kind === "callout" && !routing.targets.length) return "an external service chooses the model";
  const { rule } = ROUTINGS[routing.kind];
  const shared = routing.kind === "failover" && ranksOf(routing).size < routing.targets.length;
  return shared ? `${rule}; models of one number share the calls by health and latency` : rule;
}

export function badges(model: ListenerModel, name: string): string[] {
  const out: string[] = [];
  if (model.internal) out.push("Internal");
  if (model.pattern) out.push(name === model.name ? "Pattern" : `through ${model.name}`);
  if (!model.on_listener) out.push("Not on this listener");
  return out;
}

export function status(model: ListenerModel): { tone: "ok" | "warn" | "bad"; label: string; detail: string } {
  const detail = model.problems.join(" · ");
  if (!model.accepted) {
    if (detail === "Accepted: not reported") return { tone: "warn", label: "Not reported", detail: "" };
    return { tone: "bad", label: "Not accepted", detail };
  }
  return model.problems.length
    ? { tone: "warn", label: "Accepted", detail }
    : { tone: "ok", label: "Accepted", detail: "" };
}

export function weightShares(weights: number[]): string[] {
  const total = weights.reduce((sum, w) => sum + w, 0);
  return weights.map((w) => {
    const percent = (100 * w) / total;
    if (percent < 1) return "<1 %";
    if (percent > 99 && percent < 100) return ">99 %";
    return `${Math.round(percent)} %`;
  });
}

function leads(routing: Routing): string[] {
  const { kind, targets } = routing;
  if (kind === "weighted") return weightShares(targets.map((t) => t.weight ?? 1));
  if (kind === "callout") return targets.map(() => "Fallback");
  if (kind === "conditional") return targets.map((_, i) => String(i + 1));
  const ranks = [...ranksOf(routing)];
  return targets.map((t) => String(ranks.indexOf(t.priority) + 1));
}

const hasPrice = (price: ModelPrice) => DIRECTIONS.some((direction) => price[direction] !== null);

function priceNote(price: ModelPrice): string {
  if (hasPrice(price) || price.last_state === "priced") return "";
  return price.last_state === "unpriced" ? "No price" : "No cost per direction";
}

function missingNote(model: ListenerModel, since: string): string {
  switch (model.calls) {
    case "none":
      return `No calls since ${formatDayMonth(since)}`;
    case "unclear":
      return "Calls cannot be told apart";
    case "unknown":
      return "Price not available right now";
    default:
      return "";
  }
}

export function warning(price: ModelPrice): string {
  if (!hasPrice(price) || price.last_state === "priced") return "";
  return price.last_state === "unpriced" ? "newest call without a price" : "newest call without a cost per direction";
}

export function chargedOn(price: ModelPrice): string {
  const days = DIRECTIONS.map((direction) => price[direction]?.at ?? "").sort();
  return days[days.length - 1] || price.last_call;
}

export function otherDay(price: ModelPrice, cell: TokenPrice): string {
  return cell.at.slice(0, 10) === chargedOn(price).slice(0, 10) ? "" : formatDayMonth(cell.at);
}

function line(key: string, name: string, model: ListenerModel | null, price: ModelPrice | null, note: string): Line {
  return { key, name, lead: "", when: "", model, price, note: price ? priceNote(price) : note };
}

function targetLines(overview: ModelsOverview, routing: Routing): Line[] {
  const numbers = leads(routing);
  return routing.targets.map((target, i) => {
    const model = overview.models.find((m) => m.resource === target.resource) ?? null;
    let price: ModelPrice | null = null;
    let note = "No such model";
    if (model?.routing) {
      note = "Virtual: see its own targets";
    } else if (model?.pattern) {
      price = model.prices.find((p) => p.upstream_model === target.model) ?? null;
      const renamed = model.upstream_model !== "" || model.upstream_computed;
      const unseen = { ...model, calls: model.calls === "seen" ? ("none" as const) : model.calls };
      note = renamed && model.calls === "seen" ? `See ${model.name}` : missingNote(unseen, overview.since);
    } else if (model) {
      price = model.prices[0] ?? null;
      note = missingNote(model, overview.since);
    }
    const last = routing.kind === "conditional" && !target.when;
    return {
      ...line(`${i}/${target.model}`, target.model, model, price, note),
      lead: numbers[i],
      when: last ? "otherwise" : target.when,
    };
  });
}

export function groupsOf(overview: ModelsOverview): { virtual: ModelGroup[]; concrete: ModelGroup[] } {
  const virtual: ModelGroup[] = [];
  const concrete: ModelGroup[] = [];
  for (const model of overview.models) {
    const served = (prices: ModelPrice[]) =>
      prices.map((p) => line(`served/${p.upstream_model}`, p.upstream_model, null, p, ""));
    if (model.routing) {
      virtual.push({ model, lines: [...targetLines(overview, model.routing), ...served(model.prices)] });
      continue;
    }
    const own = model.pattern ? null : (model.prices[0] ?? null);
    const note = model.prices.length ? "Prices by the name called" : missingNote(model, overview.since);
    concrete.push({
      model,
      lines: [
        line("own", model.name, model, own, note),
        ...served(model.pattern ? model.prices : model.prices.slice(1)),
      ],
    });
  }
  return { virtual, concrete };
}

export function upstreamName(entry: Line): string {
  const { model, price, name } = entry;
  if (!model || model.routing) return "";
  const upstream = price?.upstream_model || model.upstream_model;
  if (upstream) return upstream === name ? "" : upstream;
  return model.upstream_computed ? "name set by an expression" : "";
}
