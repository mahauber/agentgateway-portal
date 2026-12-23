import type { Tone } from "./keys";
import { compareAmounts, currency, formatAmount, withoutCurrency } from "./money";
import type { AmountRevision, AmountState, Budget, BudgetAmount, BudgetDimension, BudgetEntryValue } from "./types";

export const AMOUNT_ACTIONS = [
  "amount_set",
  "amount_removed",
  "budget_requested",
  "request_declined",
  "budget_raised",
  "budget_carried_over",
];

export function dimensionLabel(dim: BudgetDimension): string {
  if (dim.organisation) return "Organisation";
  const shown = dim.entries.filter((e) => e.field !== "caller").map((e) => e.label || e.name);
  return dim.per_person ? `${shown.join(" · ") || "Everyone"}, per person` : shown.join(" · ");
}

export function alertsLine(dim: BudgetDimension): string | null {
  const a = dim.alerts;
  if (!a) return null;
  if (!a.channel || a.thresholds.length === 0) return "No alerts";
  const counter = dim.organisation ? "the amount" : "each amount";
  return `Alerts to ${a.channel} at ${a.thresholds.map((t) => `${t} %`).join(", ")} of ${counter}`;
}

export function valuesLabel(dim: BudgetDimension | undefined, values: string[]): string {
  if (dim?.organisation) return "Every call";
  if (values.length === 0) {
    const first = dim?.entries[0];
    return dim && dim.max_values > 0 && first ? `Every other ${(first.label || first.name).toLowerCase()}` : "Everyone";
  }
  return values.join(" · ");
}

const STATES: Record<AmountState, { label: string; tone: Tone }> = {
  active: { label: "Active", tone: "ok" },
  saved: { label: "Saved", tone: "warn" },
  not_confirmed: { label: "Not confirmed", tone: "bad" },
  not_applied: { label: "Not applied", tone: "bad" },
};

export function stateLabel(state: AmountState): string {
  return STATES[state].label;
}

export function stateTone(state: AmountState): Tone {
  return STATES[state].tone;
}

export function stateHint(amount: BudgetAmount): string {
  switch (amount.state) {
    case "saved":
      return amount.message || "Waiting for the rate limit service to load it.";
    case "not_confirmed":
      return amount.message || "The rate limit service has not answered with it for more than two minutes.";
    case "not_applied":
      return amount.message || "The portal does not render it.";
    default:
      return "";
  }
}

export function amountsOf(amounts: BudgetAmount[], dim: BudgetDimension): BudgetAmount[] {
  return amounts
    .filter((a) => a.dimension === dim.id)
    .sort(
      (a, b) => a.values.length - b.values.length || a.values.join("\u0000").localeCompare(b.values.join("\u0000")),
    );
}

export function parseAmount(input: string): string | null {
  const text = withoutCurrency(input).replace(",", ".");
  const match = /^(\d+)(?:\.(\d{1,5}))?$/.exec(text);
  if (!match) return null;
  const whole = match[1].replace(/^0+(?=\d)/, "");
  return `${whole}.${(match[2] ?? "").padEnd(2, "0")}`;
}

export function amountError(input: string, max: string): string {
  const amount = parseAmount(input);
  if (amount === null) return `Enter an amount in ${currency()} with at most five decimals.`;
  if (compareAmounts(amount, max) > 0)
    return `The amount may be at most ${formatAmount(max)}, the largest counter of the rate limit service.`;
  return "";
}

export function budgetLabel(b: Budget): string {
  if (b.entries.some((e) => e.field === "organisation")) return "Organisation";
  const parts = b.entries.filter((e) => e.field !== "caller").map((e) => `${e.label || e.name} ${e.value}`);
  const each = b.entries.some((e) => e.field === "caller");
  return `${parts.join(" · ") || "Everyone"}${each ? ", per person" : ""}`;
}

export function isCostCentrePot(entries: BudgetEntryValue[]): boolean {
  return entries.length === 1 && entries[0].field === "cost_center";
}

export function budgetKey(b: Budget): string {
  return [b.gateway, b.dimension, ...b.entries.map((e) => e.value)].join("/");
}

export function tightest(list: Budget[]): Budget | null {
  return list.length ? list.reduce((a, b) => (b.percent > a.percent ? b : a)) : null;
}

export function amountChange(r: AmountRevision): string {
  const amount = r.budget.amount === null ? "none" : formatAmount(r.budget.amount);
  switch (r.kind) {
    case "request":
      return `asks for ${amount} more`;
    case "decline":
      return `${amount} declined`;
    case "raise":
      return `${amount} credited${r.budget.previous_amount === null ? "" : `, ${formatAmount(r.budget.previous_amount)} used before`}`;
    case "carry_over": {
      const back = r.budget.amount?.startsWith("-") ?? false;
      const moved = back ? `${formatAmount(r.budget.amount?.slice(1))} taken off` : `${amount} carried over`;
      return `${moved}, ${formatAmount(r.budget.previous_amount)} used before`;
    }
    default: {
      const from = r.budget.previous_amount === null ? "none" : formatAmount(r.budget.previous_amount);
      return `${from} → ${amount}`;
    }
  }
}

export function amountTarget(r: AmountRevision): string {
  if (r.budget.target === "key") return `key ${r.budget.key ?? r.budget.values[0] ?? ""}`;
  if (r.kind !== "amount") return `${r.budget.dimension}: ${r.budget.values.join(" · ")}`;
  const first = r.budget.dimension.split("/")[0];
  return r.budget.values.length
    ? `${r.budget.dimension}: ${r.budget.values.join(" · ")}`
    : `${r.budget.dimension}: every other ${first}`;
}
