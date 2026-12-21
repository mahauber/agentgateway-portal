import type { Tone } from "./keys";
import { formatAmount } from "./money";
import type { Budget, BudgetRequest, RaiseTarget, RequestState } from "./types";

export function budgetTarget(b: Budget): RaiseTarget {
  return { kind: "budget", dimension: b.dimension, values: b.entries.map((e) => e.value), entries: b.entries };
}

export function keyTarget(name: string): RaiseTarget {
  return { kind: "key", key: name };
}

export function wire(t: RaiseTarget): RaiseTarget {
  return t.kind === "key" ? { kind: "key", key: t.key } : { kind: "budget", dimension: t.dimension, values: t.values };
}

export function targetLabel(t: RaiseTarget): string {
  if (t.kind === "key") return `Key ${t.key ?? ""}`;
  const entries = t.entries ?? [];
  if (entries.some((e) => e.field === "organisation")) return "Organisation";
  const parts = entries.filter((e) => e.field !== "caller").map((e) => `${e.label || e.name} ${e.value}`);
  if (parts.length) return parts.join(" · ");
  return entries.length ? "Per person" : (t.dimension ?? "");
}

export function isPerPerson(b: Budget): boolean {
  return b.entries.some((e) => e.field === "caller");
}

const STATES: Record<RequestState, { label: string; tone: Tone }> = {
  open: { label: "Open", tone: "warn" },
  granted: { label: "Granted", tone: "ok" },
  declined: { label: "Declined", tone: "bad" },
  expired: { label: "Expired", tone: "off" },
};

export function requestStateLabel(r: BudgetRequest): string {
  if (r.state === "open" && r.pending) return "Being granted";
  if (r.state === "open" && r.raise?.state === "failed") return "Open, the last grant failed";
  if (r.state === "open" && r.raise?.state === "unknown") return "Open, the last grant's outcome is unknown";
  return STATES[r.state].label;
}

export function spentText(spend: string, credited: string | null | undefined): string {
  return credited
    ? `${formatAmount(spend)} spent · ${formatAmount(credited)} credited`
    : `${formatAmount(spend)} spent`;
}

export function requestStateTone(r: BudgetRequest): Tone {
  return STATES[r.state].tone;
}

export function decidable(r: BudgetRequest): boolean {
  return r.state === "open" && !r.pending;
}

export function hasOpenRequest(requests: BudgetRequest[], gateway: string, target: RaiseTarget): boolean {
  const key = targetKey(target);
  return requests.some((r) => r.gateway === gateway && r.state === "open" && targetKey(r.target) === key);
}

function targetKey(t: RaiseTarget): string {
  return t.kind === "key" ? `key/${t.key}` : `budget/${t.dimension}/${(t.values ?? []).join("/")}`;
}
