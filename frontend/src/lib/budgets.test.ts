import { beforeEach, describe, expect, it } from "vitest";
import {
  alertsLine,
  amountChange,
  amountError,
  amountTarget,
  budgetLabel,
  dimensionLabel,
  parseAmount,
  stateHint,
  tightest,
  valuesLabel,
} from "./budgets";
import { setCurrency } from "./money";
import type { AmountRevision, Budget, BudgetAmount, BudgetDimension } from "./types";

const tier: BudgetDimension = {
  id: "tier/user",
  entries: [
    { name: "tier", label: "Tier", field: "tier" },
    { name: "user", label: "Person", field: "caller" },
  ],
  policies: [],
  max_values: 1,
  per_person: true,
  organisation: false,
  alerts: null,
};

const org: BudgetDimension = {
  id: "organisation",
  entries: [{ name: "organisation", label: "Organisation", field: "organisation" }],
  policies: [],
  max_values: 0,
  per_person: false,
  organisation: true,
  alerts: { channel: "platform-admins", thresholds: [80, 100] },
};

function budget(over: Partial<Budget>): Budget {
  return {
    gateway: "default",
    dimension: "tier/user",
    entries: [],
    amount: "10.00",
    used: "1.00",
    remaining: "9.00",
    percent: 10,
    used_up: false,
    ...over,
  };
}

beforeEach(() => setCurrency("EUR"));

describe("labels", () => {
  it("names a dimension by its entries, per person or for the organisation", () => {
    expect(dimensionLabel(tier)).toBe("Tier, per person");
    expect(dimensionLabel(org)).toBe("Organisation");
    expect(dimensionLabel({ ...tier, entries: [tier.entries[1]] })).toBe("Everyone, per person");
  });

  it("says where the alerts of a budget go", () => {
    expect(alertsLine(tier)).toBeNull();
    expect(alertsLine(org)).toBe("Alerts to platform-admins at 80 %, 100 % of the amount");
    const cc = { ...org, id: "cost_center", organisation: false, alerts: { channel: "finops", thresholds: [90] } };
    expect(alertsLine(cc)).toBe("Alerts to finops at 90 % of each amount");
    expect(alertsLine({ ...org, alerts: { channel: "platform-admins", thresholds: [] } })).toBe("No alerts");
    expect(alertsLine({ ...org, alerts: { channel: null, thresholds: [80] } })).toBe("No alerts");
  });

  it("names the values of an amount, the default and the organisation", () => {
    expect(valuesLabel(tier, ["large"])).toBe("large");
    expect(valuesLabel(tier, [])).toBe("Every other tier");
    expect(valuesLabel(org, [])).toBe("Every call");
  });

  it("names a budget without the person's subject", () => {
    const b = budget({
      entries: [
        { name: "tier", label: "Tier", field: "tier", value: "small" },
        { name: "user", label: "Person", field: "caller", value: "sub-1" },
      ],
    });
    expect(budgetLabel(b)).toBe("Tier small, per person");
    expect(budgetLabel(budget({ entries: [{ name: "o", label: "O", field: "organisation", value: "" }] }))).toBe(
      "Organisation",
    );
  });
});

describe("amounts", () => {
  it("reads an amount with the currency in front, zero included", () => {
    expect(parseAmount("€ 12,5")).toBe("12.50");
    expect(parseAmount("eur 3")).toBe("3.00");
    expect(parseAmount("$ 3")).toBeNull();
    expect(parseAmount("0")).toBe("0.00");
    expect(parseAmount("1.123456")).toBeNull();
    expect(parseAmount("-1")).toBeNull();
  });

  it("refuses an amount above the largest counter", () => {
    expect(amountError("42949.67295", "42949.67295")).toBe("");
    expect(amountError("42949.67296", "42949.67295")).toContain("at most €42,949.67");
    expect(amountError("x", "1")).toContain("in EUR");
  });

  it("explains a state that is not active", () => {
    const a = { state: "saved", message: "" } as BudgetAmount;
    expect(stateHint(a)).toContain("Waiting");
    expect(stateHint({ ...a, state: "not_confirmed", message: "answers no limit" })).toBe("answers no limit");
    expect(stateHint({ ...a, state: "active" })).toBe("");
  });

  it("picks the budget used most", () => {
    expect(tightest([])).toBeNull();
    expect(tightest([budget({ percent: 10 }), budget({ percent: 120, dimension: "x" })])?.dimension).toBe("x");
  });

  it("describes a change in the audit log", () => {
    const r = {
      kind: "amount",
      budget: { dimension: "cost_center", values: ["CC-1"], month: "2026-12", amount: "5.00", previous_amount: null },
    } as AmountRevision;
    expect(amountChange(r)).toBe("none → €5.00");
    expect(amountChange({ ...r, budget: { ...r.budget, previous_amount: "42949.67295", amount: "1234.5" } })).toBe(
      "€42,949.67 → €1,234.50",
    );
    const carried = {
      kind: "carry_over",
      budget: { dimension: "tier/user", values: ["large", "ada"], amount: "4.00", previous_amount: "0.10" },
    } as AmountRevision;
    expect(amountChange(carried)).toBe("€4.00 carried over, €0.10 used before");
    expect(amountChange({ ...carried, budget: { ...carried.budget, amount: "-3.00" } })).toBe(
      "€3.00 taken off, €0.10 used before",
    );
    expect(amountTarget(carried)).toBe("tier/user: large · ada");
    expect(amountTarget(r)).toBe("cost_center: CC-1");
    expect(amountTarget({ ...r, budget: { ...r.budget, values: [] } })).toBe("cost_center: every other cost_center");
    expect(amountTarget({ ...r, budget: { ...r.budget, dimension: "tier/user", values: [] } })).toBe(
      "tier/user: every other tier",
    );
  });
});
