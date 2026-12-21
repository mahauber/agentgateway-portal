import { beforeAll, describe, expect, it } from "vitest";
import {
  budgetHint,
  channelChoices,
  defaultExpiry,
  emptyForm,
  expiryHint,
  formOf,
  intervalChoices,
  type KeyForm,
  modeChoices,
  toNewKey,
  toPatch,
  validate,
} from "./keyform";
import { setCurrency } from "./money";
import type { Key, KeyLimits } from "./types";

const NOW = new Date("2026-12-11T14:10:00Z");
const LIMITS: KeyLimits = {
  max_monthly_budget: "50.00",
  default_monthly_budget: "20.00",
  max_lifetime_days: 365,
  remove_after_days: 30,
  rotation_overlaps: [0, 1, 7, 14],
  rotation_intervals: [30, 90, 180],
  budget_modes: ["hard", "soft"],
  default_throttle_requests_per_minute: 2,
  budget_warnings: [80, 100],
  metadata_names: ["project", "environment"],
};

const FORM: KeyForm = {
  ownerKind: "group",
  ownerAddress: " /teams/beta ",
  ownerContact: " beta-team@example.org ",
  ownerName: "Team Beta",
  ownerIssuer: "",
  metadata: { project: " beta ", environment: "" },
  name: "opencode-team-beta",
  purpose: " opencode for team Beta ",
  costCenter: "CC-1002",
  budget: "15",
  mode: "hard",
  throttle: "2",
  expires: "2027-06-11",
  models: ["low", "medium"],
  rpm: "",
  tpm: "200000",
  interval: "",
  alertChannel: "",
  alertThresholds: "",
};

const KEY: Key = {
  name: "demo",
  status: "active",
  owner: { kind: "subject", subject: "f3a1", issuer: "https://id.example.org", name: "Ada" },
  metadata: { project: "demo" },
  cost_center: "CC-1001",
  models: ["low", "medium"],
  monthly_budget: "1.00",
  budget_mode: "hard",
  budget_warning: null,
  requests_per_minute: 60,
  expires: "2027-11-11T00:00:00Z",
  generations: [],
  spend_month: "0",
  used_percent: 0,
  managed: true,
  purpose: "Demo",
  resource_version: "41",
};

beforeAll(() => setCurrency("EUR"));

describe("expiry", () => {
  it("defaults to six months and names the longest lifetime", () => {
    expect(defaultExpiry(NOW, LIMITS)).toBe("2027-06-11");
    expect(defaultExpiry(NOW, { ...LIMITS, max_lifetime_days: 30 })).toBe("2027-01-10");
    expect(expiryHint(NOW, LIMITS)).toBe("At most one year: 11 Dec 2027");
    expect(expiryHint(NOW, { ...LIMITS, max_lifetime_days: 90 })).toBe("At most 90 days: 11 Mar 2027");
  });
});

describe("budget", () => {
  it("suggests the default budget and names the limit only when there is one", () => {
    expect(emptyForm(NOW, LIMITS).budget).toBe("20.00");
    expect(budgetHint(LIMITS)).toBe("At most €50.00 per key");
    expect(budgetHint({ ...LIMITS, max_monthly_budget: null })).toBe("");
  });

  it("accepts any budget without a limit", () => {
    expect(validate({ ...FORM, budget: "100000" }, NOW, { ...LIMITS, max_monthly_budget: null }, true)).toEqual({});
  });

  it("names the currency in the budget's error", () => {
    expect(validate({ ...FORM, budget: "ten" }, NOW, LIMITS, true).budget).toBe(
      "An amount in EUR above zero, such as 15.00.",
    );
  });
});

describe("validate", () => {
  it("accepts a complete form", () => {
    expect(validate(FORM, NOW, LIMITS, true)).toEqual({});
  });

  it("reports every problem", () => {
    const errors = validate(
      { ...FORM, name: "Bad_Name", costCenter: " ", budget: "80", expires: "2028-01-01", models: [], rpm: "1.5" },
      NOW,
      LIMITS,
      true,
    );
    expect(Object.keys(errors).sort()).toEqual(["budget", "costCenter", "expires", "models", "name", "rpm"]);
    expect(errors.budget).toBe("At most €50.00.");
    expect(errors.expires).toBe("At most 11 Dec 2027.");
  });

  it("leaves an unchanged expiry of an existing key alone", () => {
    const kept = { ...FORM, expires: "2028-06-01" };
    expect(validate(kept, NOW, LIMITS, false, "2028-06-01")).toEqual({});
    expect(validate({ ...kept, expires: "2028-05-01" }, NOW, LIMITS, false, "2028-06-01")).toEqual({
      expires: "At most 11 Dec 2027.",
    });
    expect(validate({ ...FORM, expires: "2026-12-01" }, NOW, LIMITS, false, "2026-12-01")).toEqual({});
  });

  it("refuses a date in the past and does not check the name of an existing key", () => {
    expect(validate({ ...FORM, name: "", expires: "2026-12-11" }, NOW, LIMITS, false)).toEqual({
      expires: "The date must lie in the future.",
    });
  });
});

describe("requests", () => {
  it("builds the create request with optional limits only when set", () => {
    expect(toNewKey(FORM)).toEqual({
      owner: { kind: "group", group: "/teams/beta", email: "beta-team@example.org", name: "Team Beta" },
      metadata: { project: "beta" },
      name: "opencode-team-beta",
      purpose: "opencode for team Beta",
      cost_center: "CC-1002",
      models: ["low", "medium"],
      monthly_budget: "15.00",
      budget_mode: "hard",
      expires: "2027-06-11",
      tokens_per_minute: 200000,
    });
  });

  it("sends the throttle rate only in the budget mode throttle", () => {
    expect(toNewKey({ ...FORM, mode: "throttle", throttle: " 5 " })).toMatchObject({
      budget_mode: "throttle",
      throttle_requests_per_minute: 5,
    });
    expect(toNewKey({ ...FORM, mode: "soft" })).not.toHaveProperty("throttle_requests_per_minute");
    expect(toPatch({ ...formOf(KEY, LIMITS), mode: "throttle" }, KEY, "r")).toEqual({
      budget_mode: "throttle",
      throttle_requests_per_minute: 2,
      reason: "r",
    });
    expect(toPatch({ ...formOf(KEY, LIMITS), mode: "soft" }, KEY, "r")).toEqual({ budget_mode: "soft", reason: "r" });
    const throttled: Key = { ...KEY, budget_mode: "throttle", throttle_requests_per_minute: 3 };
    expect(toPatch({ ...formOf(throttled), throttle: "4" }, throttled, "r")).toEqual({
      throttle_requests_per_minute: 4,
      reason: "r",
    });
  });

  it("preselects the first offered mode and keeps a mode that is no longer offered", () => {
    expect(emptyForm(NOW, { ...LIMITS, budget_modes: ["soft", "hard"] }).mode).toBe("soft");
    expect(modeChoices(LIMITS, "throttle")).toEqual(["hard", "soft", "throttle"]);
    expect(modeChoices(LIMITS, "soft")).toEqual(["hard", "soft"]);
    expect(validate({ ...FORM, mode: "throttle", throttle: "0" }, NOW, LIMITS, true)).toEqual({
      throttle: "A whole number above zero.",
    });
  });

  it("offers the rotation intervals and sends one only when chosen or changed", () => {
    expect(intervalChoices(LIMITS, "").map((c) => c.label)).toEqual(["None", "30 days", "90 days", "180 days"]);
    expect(intervalChoices(LIMITS, "60").map((c) => c.value)).toEqual(["", "30", "90", "180", "60"]);
    expect(intervalChoices({ ...LIMITS, max_lifetime_days: 90 }, "").map((c) => c.value)).toEqual(["", "30", "90"]);
    expect(intervalChoices({ ...LIMITS, rotation_intervals: [] }, "")).toHaveLength(1);
    expect(emptyForm(NOW, LIMITS).interval).toBe("");
    expect(toNewKey(FORM)).not.toHaveProperty("rotation_interval_days");
    expect(toNewKey({ ...FORM, interval: "90" })).toMatchObject({ rotation_interval_days: 90 });
    const scheduled: Key = { ...KEY, rotation_interval_days: 90 };
    expect(formOf(scheduled).interval).toBe("90");
    expect(toPatch(formOf(scheduled), scheduled, "r")).toBeNull();
    expect(toPatch({ ...formOf(scheduled), interval: "30" }, scheduled, "r")).toEqual({
      rotation_interval_days: 30,
      reason: "r",
    });
    expect(toPatch({ ...formOf(scheduled), interval: "" }, scheduled, "r")).toEqual({
      rotation_interval_days: 0,
      reason: "r",
    });
  });

  it("keeps the owner of a bound person out of the patch unless an editable field changes", () => {
    const bound: Key = {
      ...KEY,
      owner: {
        kind: "person",
        email: "jane@example.org",
        name: "Jane",
        subject: "sub-jane",
        issuer: "https://id.example",
        bound_at: "2026-12-20T09:00:00Z",
      },
    };
    expect(toPatch(formOf(bound), bound, "r")).toBeNull();
    expect(toPatch({ ...formOf(bound), ownerName: "Jane Doe" }, bound, "r")).toEqual({
      owner: { kind: "person", email: "jane@example.org", name: "Jane Doe" },
      reason: "r",
    });
  });

  it("sends only the changed fields with the reason", () => {
    const form = { ...formOf(KEY), budget: "2", models: ["medium", "low"] };
    expect(toPatch(form, KEY, " more calls ")).toEqual({ monthly_budget: "2.00", reason: "more calls" });
  });

  it("sends both limits when one changes and nothing when nothing changed", () => {
    expect(toPatch({ ...formOf(KEY), rpm: "" }, KEY, "r")).toEqual({
      limits: { requests_per_minute: null, tokens_per_minute: null },
      reason: "r",
    });
    expect(toPatch(formOf(KEY, LIMITS), KEY, "r")).toBeNull();
  });
});

describe("owner and metadata", () => {
  it("prefills the owner with the person who signs in and offers every metadata name", () => {
    const form = emptyForm(NOW, LIMITS, { kind: "person", email: "admin1@example.org", name: "admin1" });
    expect([form.ownerKind, form.ownerAddress, form.ownerName]).toEqual(["person", "admin1@example.org", "admin1"]);
    expect(form.metadata).toEqual({ project: "", environment: "" });
    expect(emptyForm(NOW, { ...LIMITS, metadata_names: undefined }).metadata).toEqual({});
  });

  it("keeps a pair whose name is no longer offered", () => {
    const form = formOf({ ...KEY, metadata: { team: "a" } }, LIMITS);
    expect(form.metadata).toEqual({ project: "", environment: "", team: "a" });
  });

  it("requires an owner and checks its address and the values", () => {
    expect(validate({ ...FORM, ownerKind: "person", ownerAddress: " " }, NOW, LIMITS, true)).toEqual({
      ownerAddress: "An e-mail address is required.",
    });
    expect(validate({ ...FORM, ownerKind: "person", ownerAddress: "Team <a@example.org>" }, NOW, LIMITS, true)).toEqual(
      {
        ownerAddress: "An e-mail address such as team@example.org.",
      },
    );
    expect(validate({ ...FORM, ownerContact: "Team <a@example.org>" }, NOW, LIMITS, true)).toEqual({
      ownerContact: "An e-mail address such as team@example.org, or nothing.",
    });
    expect(validate({ ...FORM, ownerContact: "" }, NOW, LIMITS, true)).toEqual({});
    expect(validate({ ...FORM, ownerAddress: " " }, NOW, LIMITS, true)).toEqual({
      ownerAddress: "A group is required.",
    });
    for (const group of [
      "/platform/search",
      "3f2c8a1e-5b7d-4c0e-9a61-2d4f8b9c0e17",
      "EXAMPLE\\Search Team",
      "g".repeat(256),
    ]) {
      expect(validate({ ...FORM, ownerAddress: group }, NOW, LIMITS, true)).toEqual({});
    }
    expect(validate({ ...FORM, ownerAddress: "g".repeat(257) }, NOW, LIMITS, true)).toEqual({
      ownerAddress: "At most 256 characters.",
    });
    expect(validate({ ...FORM, ownerAddress: "search\tteam" }, NOW, LIMITS, true)).toEqual({
      ownerAddress: "No control characters.",
    });
    expect(validate({ ...FORM, ownerKind: "subject", ownerAddress: "" }, NOW, LIMITS, true)).toEqual({
      ownerAddress: "A subject is required.",
    });
    expect(validate({ ...FORM, ownerKind: "subject", ownerAddress: "f3a1" }, NOW, LIMITS, true)).toEqual({});
    expect(validate({ ...FORM, metadata: { project: "a".repeat(129) } }, NOW, LIMITS, true)).toEqual({
      metadata: { project: "At most 128 characters." },
    });
  });

  it("sends the owner and the whole metadata only when they change", () => {
    const form = formOf(KEY, LIMITS);
    expect(toPatch({ ...form, ownerName: "Ada L." }, KEY, "r")).toEqual({
      owner: { kind: "subject", subject: "f3a1", issuer: "https://id.example.org", name: "Ada L." },
      reason: "r",
    });
    expect(toPatch({ ...form, metadata: { ...form.metadata, environment: "prod" } }, KEY, "r")).toEqual({
      metadata: { project: "demo", environment: "prod" },
      reason: "r",
    });
    expect(toPatch({ ...form, metadata: { project: "" } }, KEY, "r")).toEqual({ metadata: {}, reason: "r" });
  });
});

describe("alerts", () => {
  const limits: KeyLimits = {
    ...LIMITS,
    alert_channels: ["search-team", "billing"],
    alert_budget_thresholds: [80, 100],
  };

  it("offers the channels and keeps one that is no longer offered", () => {
    expect(channelChoices(limits, "")).toEqual(["search-team", "billing"]);
    expect(channelChoices(limits, "old")).toEqual(["search-team", "billing", "old"]);
    expect(channelChoices(LIMITS, "")).toEqual([]);
  });

  it("sends a channel and the thresholds of a new key only when one is chosen", () => {
    expect(toNewKey(FORM).alerts).toBeUndefined();
    expect(toNewKey({ ...FORM, alertChannel: "billing" }).alerts).toEqual({ channel: "billing" });
    expect(toNewKey({ ...FORM, alertChannel: "billing", alertThresholds: "50, 90 %" }).alerts).toEqual({
      channel: "billing",
      budget_thresholds: [50, 90],
    });
  });

  it("checks the thresholds only with a channel", () => {
    const error = "Up to 10 whole percentages from 1 to 1000, ascending, such as 50, 90.";
    expect(validate({ ...FORM, alertChannel: "billing", alertThresholds: "90, 50" }, NOW, limits, true)).toEqual({
      alertThresholds: error,
    });
    expect(validate({ ...FORM, alertChannel: "billing", alertThresholds: "0" }, NOW, limits, true)).toEqual({
      alertThresholds: error,
    });
    expect(validate({ ...FORM, alertThresholds: "nonsense" }, NOW, limits, true)).toEqual({});
  });

  it("reads a key's alerts into the form and patches them only when they change", () => {
    const key: Key = { ...KEY, alerts: { channel: "billing", budget_thresholds: [50, 90] } };
    const form = formOf(key, limits);
    expect([form.alertChannel, form.alertThresholds]).toEqual(["billing", "50, 90"]);
    expect(toPatch(form, key, "r")).toBeNull();
    expect(toPatch({ ...form, alertThresholds: "" }, key, "r")).toEqual({
      alerts: { channel: "billing" },
      reason: "r",
    });
    expect(toPatch({ ...form, alertChannel: "" }, key, "r")).toEqual({ alerts: { channel: "" }, reason: "r" });
    expect(toPatch({ ...formOf(KEY, limits), alertChannel: "search-team" }, KEY, "r")).toEqual({
      alerts: { channel: "search-team" },
      reason: "r",
    });
  });
});
