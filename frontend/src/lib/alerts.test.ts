import { describe, expect, it } from "vitest";
import {
  alertsSummary,
  channelTypeLabel,
  parseThresholds,
  ruleLabel,
  subjectHref,
  subjectOf,
  thresholdOf,
  thresholdsError,
} from "./alerts";
import type { AlertEntry } from "./types";

const ENTRY: AlertEntry = {
  id: 1,
  rule: "budget",
  gateway: "default",
  key: "team-a",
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
  message: "Key team-a …",
  first_at: "2026-12-16T10:00:00Z",
  last_at: "2026-12-16T10:00:00Z",
};

describe("thresholds", () => {
  it("reads a list of ascending percentages", () => {
    expect(parseThresholds("")).toEqual([]);
    expect(parseThresholds(" 50, 90 100% ")).toEqual([50, 90, 100]);
    expect(parseThresholds("90, 50")).toBeNull();
    expect(parseThresholds("50, 50")).toBeNull();
    expect(parseThresholds("0")).toBeNull();
    expect(parseThresholds("1001")).toBeNull();
    expect(parseThresholds("1,2,3,4,5,6,7,8,9,10,11")).toBeNull();
    expect(parseThresholds("eighty")).toBeNull();
    expect(thresholdsError("50, 90")).toBe("");
    expect(thresholdsError("x")).not.toBe("");
  });
});

describe("entries", () => {
  it("names the rule, the channel type and what an alert is about", () => {
    expect(ruleLabel("rotation_overlap")).toBe("Previous key stops");
    expect(ruleLabel("rotation_due")).toBe("Rotation due");
    expect(subjectHref({ ...ENTRY, rule: "rotation_due", threshold: null })).toBe("/keys/team-a");
    expect(ruleLabel("later")).toBe("later");
    expect(channelTypeLabel("teams")).toBe("Microsoft Teams");
    expect([subjectOf(ENTRY), subjectHref(ENTRY)]).toEqual(["team-a", "/keys/team-a"]);
    expect(subjectHref({ ...ENTRY, gateway: "staging" })).toBe("/keys/team-a?gateway=staging");
    const loss = { ...ENTRY, rule: "price_loss" as const, key: null, model: "chat", real_model: "chat-2" };
    expect([subjectOf(loss), subjectHref(loss)]).toEqual(["chat → chat-2", "/costs"]);
    const test = { ...ENTRY, rule: "test" as const, key: null, gateway: null };
    expect([subjectOf(test), subjectHref(test)]).toEqual(["search-team", null]);
    expect([thresholdOf(ENTRY), thresholdOf({ ...ENTRY, rule: "rotation_overlap", threshold: 2 })]).toEqual([80, null]);
  });

  it("names the budget an alert is about and links to the page Budgets", () => {
    const cc = {
      ...ENTRY,
      rule: "cost_center_budget" as const,
      key: null,
      budget: "cost_center",
      value: "CC-1",
      request_id: null,
      threshold: 90,
    };
    expect(ruleLabel(cc.rule)).toBe("Cost centre budget");
    expect([subjectOf(cc), subjectHref(cc), thresholdOf(cc)]).toEqual(["cost_center · CC-1", "/budgets", 90]);
    expect(subjectOf({ ...cc, budget: "cost_center_eu" })).toBe("cost_center_eu · CC-1");
    expect(subjectHref({ ...cc, gateway: "staging" })).toBe("/budgets?gateway=staging");
    const org = { ...cc, rule: "organisation_budget" as const, budget: "organisation", value: null };
    expect([ruleLabel(org.rule), subjectOf(org)]).toEqual(["Organisation budget", "organisation"]);
    expect(ruleLabel("model_budget")).toBe("Model budget");
  });

  it("names a budget request by its id and links to the page Budgets", () => {
    const req = { ...ENTRY, rule: "budget_request" as const, key: null, request_id: 17, threshold: null };
    expect([ruleLabel(req.rule), subjectOf(req), subjectHref(req), thresholdOf(req)]).toEqual([
      "Budget request",
      "Request 17",
      "/budgets",
      null,
    ]);
    expect(subjectHref({ ...req, gateway: "staging" })).toBe("/budgets?gateway=staging");
  });

  it("sums up a key's alerts", () => {
    expect(alertsSummary(null, [80, 100])).toBe("None");
    expect(alertsSummary({ channel: "billing" }, [80, 100])).toBe("To billing, at 80 %, 100 % of the budget");
    expect(alertsSummary({ channel: "billing", budget_thresholds: [50] }, [80, 100])).toBe(
      "To billing, at 50 % of the budget",
    );
  });
});
