import { describe, expect, it } from "vitest";
import {
  budgetTarget,
  decidable,
  hasOpenRequest,
  isPerPerson,
  keyTarget,
  requestStateLabel,
  requestStateTone,
  spentText,
  targetLabel,
  wire,
} from "./requests";
import type { Budget, BudgetRequest } from "./types";

const tier: Budget = {
  gateway: "default",
  dimension: "tier/user",
  entries: [
    { name: "tier", label: "Tier", field: "tier", value: "large" },
    { name: "user", label: "Person", field: "caller", value: "sub-alice" },
  ],
  amount: "50.00",
  used: "50.00",
  remaining: "0.00",
  percent: 100,
  used_up: true,
};

function request(over: Partial<BudgetRequest>): BudgetRequest {
  return {
    id: 1,
    gateway: "default",
    month: "2026-12",
    created: "2026-12-16T09:00:00Z",
    requester: { name: "Alice" },
    target: budgetTarget(tier),
    amount: "20.00",
    reason: "deadline",
    state: "open",
    pending: false,
    decided_at: null,
    decided_by: null,
    decision: "",
    granted: null,
    raise: null,
    ...over,
  };
}

describe("targets", () => {
  it("takes a budget's dimension and every value, the person's included", () => {
    expect(wire(budgetTarget(tier))).toEqual({
      kind: "budget",
      dimension: "tier/user",
      values: ["large", "sub-alice"],
    });
    expect(wire(keyTarget("ci"))).toEqual({ kind: "key", key: "ci" });
  });

  it("labels a target without the person's subject", () => {
    expect(targetLabel(budgetTarget(tier))).toBe("Tier large");
    expect(targetLabel(keyTarget("ci"))).toBe("Key ci");
    expect(targetLabel({ kind: "budget", dimension: "user", values: ["x"], entries: [tier.entries[1]] })).toBe(
      "Per person",
    );
    expect(targetLabel({ kind: "budget", dimension: "cost_center", values: ["CC-1"] })).toBe("cost_center");
  });

  it("tells a person's budget from a pot", () => {
    expect(isPerPerson(tier)).toBe(true);
    expect(
      isPerPerson({
        ...tier,
        entries: [{ name: "cost_center", label: "Cost centre", field: "cost_center", value: "CC-1" }],
      }),
    ).toBe(false);
  });
});

describe("request states", () => {
  it("names a pending and a failed grant", () => {
    expect(requestStateLabel(request({}))).toBe("Open");
    expect(requestStateLabel(request({ pending: true }))).toBe("Being granted");
    expect(requestStateLabel(request({ raise: { state: "failed" } as BudgetRequest["raise"] }))).toBe(
      "Open, the last grant failed",
    );
    expect(requestStateLabel(request({ raise: { state: "unknown" } as BudgetRequest["raise"] }))).toBe(
      "Open, the last grant's outcome is unknown",
    );
    expect(requestStateLabel(request({ state: "expired" }))).toBe("Expired");
    expect(requestStateTone(request({ state: "granted" }))).toBe("ok");
    expect(requestStateTone(request({ state: "declined" }))).toBe("bad");
  });

  it("lets admins decide open requests only", () => {
    expect(decidable(request({}))).toBe(true);
    expect(decidable(request({ pending: true }))).toBe(false);
    expect(decidable(request({ state: "expired" }))).toBe(false);
    expect(decidable(request({ state: "granted" }))).toBe(false);
  });

  it("finds an open request for the same counter", () => {
    const list = [request({}), request({ id: 2, target: keyTarget("ci"), state: "declined" })];
    expect(hasOpenRequest(list, "default", budgetTarget(tier))).toBe(true);
    expect(hasOpenRequest(list, "staging", budgetTarget(tier))).toBe(false);
    expect(hasOpenRequest(list, "default", keyTarget("ci"))).toBe(false);
  });
});

describe("credited spend", () => {
  it("names what raises credited beside the journal's spend", () => {
    expect(spentText("15.00", null)).toMatch(/^.15\.00 spent$/);
    expect(spentText("15.00", "5.00")).toMatch(/^.15\.00 spent · .5\.00 credited$/);
  });
});
