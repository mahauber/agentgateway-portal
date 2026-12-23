import { beforeAll, describe, expect, it } from "vitest";
import {
  attention,
  barLevel,
  barWidth,
  describe as describeRevision,
  ended,
  filterKeys,
  issuedAt,
  maskSecret,
  nameError,
  oldGeneration,
  ownerBinding,
  previousKey,
  repeats,
  rotationText,
  spendKnown,
  spendSummary,
  statusLabel,
  statusTone,
  tokenParts,
  tokenTotal,
} from "./keys";
import { setCurrency } from "./money";
import type { Key, KeyList, Revision, Usage } from "./types";

const NOW = new Date("2026-12-11T14:10:00Z");

function key(over: Partial<Key>): Key {
  return {
    name: "demo",
    status: "active",
    cost_center: "CC-1001",
    models: ["low"],
    monthly_budget: "1.00",
    budget_mode: "hard",
    budget_warning: null,
    expires: "2027-11-11T00:00:00Z",
    generations: [{ generation: 1, expires: "2027-11-11T00:00:00Z", secret: "vk-demo-1" }],
    spend_month: "0.12",
    used_percent: 12,
    last_call: null,
    managed: true,
    purpose: "Demo for the sales team",
    created_by: "admin1",
    resource_version: "41",
    ...over,
  };
}

function rev(over: Partial<Revision>): Revision {
  return {
    kind: "key",
    name: "demo",
    revision: 1,
    time: "2026-12-02T09:14:00Z",
    actor: "admin1",
    action: "updated",
    result: "done",
    change: null,
    reason: "",
    ...over,
  };
}

beforeAll(() => setCurrency("EUR"));

describe("nameError mirrors the server's name rule", () => {
  it.each(["a", "demo", "opencode-team-alpha", "a1", "x".repeat(42), "a-b-c"])("accepts %s", (name) => {
    expect(nameError(name)).toBe("");
  });

  it.each(["", "-a", "a-", "Demo", "a_b", "a.b", "x".repeat(43), "ä"])("refuses %s", (name) => {
    expect(nameError(name)).not.toBe("");
  });
});

describe("status labels", () => {
  it("names every status with its tone", () => {
    expect([statusLabel("active"), statusTone("active")]).toEqual(["Active", "ok"]);
    expect([statusLabel("budget_used"), statusTone("budget_used")]).toEqual(["Budget used", "bad"]);
    expect([statusLabel("rotating"), statusTone("rotating")]).toEqual(["Rotating", "warn"]);
    expect([statusLabel("expiring"), statusTone("expiring")]).toEqual(["Expiring", "warn"]);
    expect([statusLabel("expired"), statusTone("expired")]).toEqual(["Expired", "off"]);
    expect([statusLabel("foreign"), statusTone("foreign")]).toEqual(["Not from portal", "off"]);
  });
});

describe("budget bars", () => {
  it("are purple below 75, amber from 75 and red from 90 percent", () => {
    expect(barLevel(0)).toBe("ok");
    expect(barLevel(74.9)).toBe("ok");
    expect(barLevel(75)).toBe("warn");
    expect(barLevel(89.9)).toBe("warn");
    expect(barLevel(90)).toBe("bad");
    expect(barLevel(130)).toBe("bad");
    expect(barLevel(null)).toBe("ok");
  });

  it("clamp their width to 0 to 100", () => {
    expect(barWidth(-3)).toBe(0);
    expect(barWidth(62)).toBe(62);
    expect(barWidth(130)).toBe(100);
    expect(barWidth(undefined)).toBe(0);
  });
});

describe("owner binding", () => {
  const person = { kind: "person" as const, email: "jane@example.org" };

  it("says whether a person owner is bound to a sign-in", () => {
    expect(
      ownerBinding({ ...person, subject: "sub-jane", issuer: "https://id.example", bound_at: "2026-12-20T09:00:00Z" }),
    ).toBe("bound to a sign-in on 20 Dec 2026");
    expect(ownerBinding(person)).toBe("not yet bound");
    expect(ownerBinding({ kind: "group", group: "search" })).toBeNull();
    expect(ownerBinding({ kind: "subject", subject: "sub-jane" })).toBeNull();
    expect(ownerBinding(null)).toBeNull();
  });

  it("lists an ambiguous owner among the keys that need attention", () => {
    const notes = attention(
      [key({ name: "twins", owner: person, owner_ambiguous: true }), key({ owner: person })],
      NOW,
    );
    expect(notes.map((n) => `${n.name} ${n.short}: ${n.text}`)).toEqual([
      "twins owner ambiguous: has an ambiguous owner: more than one person signed in with jane@example.org, so no one owns the key until an admin edits the owner.",
    ]);
  });

  it("describes the revisions of the binding", () => {
    const signIn = { subject: "sub-jane", issuer: "https://id.example", name: "jane" };
    const bound = describeRevision(
      rev({
        action: "owner_bound",
        actor: "portal",
        change: { before: { owner: person }, after: { owner: { ...person, subject: "sub-jane" }, sign_ins: [signIn] } },
      }),
    );
    expect([bound.title, text(bound.detail)]).toEqual([
      "Owner bound",
      "jane@example.org to the sign-in of jane (sub-jane)",
    ]);
    const unbound = describeRevision(
      rev({
        action: "owner_unbound",
        change: { before: { owner: { ...person, subject: "sub-jane" } }, after: { owner: person } },
      }),
    );
    expect([unbound.title, text(unbound.detail)]).toEqual([
      "Owner unbound",
      "jane@example.org matches by e-mail address again",
    ]);
    const ambiguous = describeRevision(
      rev({
        action: "owner_ambiguous",
        actor: "portal",
        change: {
          after: { owner: person, sign_ins: [signIn, { subject: "sub-guest", issuer: "https://id.example" }] },
        },
      }),
    );
    expect([ambiguous.title, text(ambiguous.detail)]).toEqual([
      "Owner ambiguous",
      "jane@example.org signed in as jane (sub-jane), sub-guest",
    ]);
  });

  it("describes them without the people the retention removed", () => {
    for (const action of ["owner_bound", "owner_unbound", "owner_ambiguous"] as const) {
      expect(describeRevision(rev({ action, change: { before: {}, after: {} } })).detail).toEqual([]);
    }
    expect(describeRevision(rev({ change: { before: {}, after: {} } }))).toEqual({ title: "Updated", detail: [] });
  });
});

describe("attention", () => {
  it("lists keys over budget, rotating, expiring and not from the portal", () => {
    const keys = [
      key({ name: "fine" }),
      key({ name: "jira-summaries", status: "budget_used" }),
      key({
        name: "grafana-assistant",
        status: "rotating",
        generations: [
          { generation: 1, expires: "2026-12-18T14:10:00Z", secret: "vk-grafana-assistant-1" },
          { generation: 2, expires: "2027-12-11T00:00:00Z", secret: "vk-grafana-assistant-2" },
        ],
      }),
      key({ name: "short-lived", status: "expiring", expires: "2026-12-20T00:00:00Z" }),
      key({ name: "manual-test", status: "foreign", managed: false }),
    ];
    const notes = attention(keys, NOW);
    expect(notes.map((n) => `${n.name} ${n.text}`)).toEqual([
      "jira-summaries has used its budget for December; calls get 429 until 1 Jan or until the budget is raised.",
      "grafana-assistant is being rotated; the old key stops working on 18 Dec 2026.",
      "short-lived expires on 20 Dec 2026.",
      "manual-test was not created in the portal. It works at the gateway, but has no revisions.",
    ]);
    expect(notes.map((n) => n.short)).toEqual(["over budget", "rotating", "expiring", "not from portal"]);
  });

  it("lists keys due for rotation and keys beyond the maximum lifetime besides other notes", () => {
    const keys = [
      key({
        name: "due",
        status: "budget_used",
        rotation_interval_days: 90,
        rotation_due_at: "2026-11-30T11:20:00Z",
        rotation_due: true,
      }),
      key({
        name: "scheduled",
        rotation_interval_days: 90,
        rotation_due_at: "2027-02-28T11:20:00Z",
        rotation_due: false,
      }),
      key({ name: "long", expires: "2028-06-01T00:00:00Z", beyond_max_lifetime: true }),
    ];
    const notes = attention(keys, NOW, 365);
    expect(notes.map((n) => `${n.name} ${n.text}`)).toEqual([
      "due is due for rotation since 30 Nov 2026 (every 90 days).",
      "due has used its budget for December; calls get 429 until 1 Jan or until the budget is raised.",
      "long expires on 1 Jun 2028, later than the maximum lifetime of 365 days allows.",
    ]);
    expect(notes.map((n) => n.short)).toEqual(["rotation due", "over budget", "beyond max lifetime"]);
    expect(keys.map(rotationText)).toEqual([
      "every 90 days · due since 30 Nov 2026",
      "every 90 days · next due 28 Feb 2027",
      "no reminder",
    ]);
  });

  it("names soft budgets, throttled keys and keys past a warning threshold", () => {
    const keys = [
      key({ name: "soft", status: "over_budget", budget_mode: "soft", used_percent: 130, budget_warning: 100 }),
      key({ name: "slow", status: "throttled", budget_mode: "throttle", throttle_requests_per_minute: 1 }),
      key({ name: "near", used_percent: 85, budget_warning: 80 }),
      key({
        name: "near-slow",
        used_percent: 81,
        budget_warning: 80,
        budget_mode: "throttle",
        throttle_requests_per_minute: 2,
      }),
      key({ name: "near-soft", used_percent: 90, budget_warning: 80, budget_mode: "soft" }),
    ];
    const notes = attention(keys, NOW);
    expect(notes.map((n) => `${n.name} ${n.text}`)).toEqual([
      "soft has spent 130 % of its soft budget for December; calls go on.",
      "slow has used its budget for December; calls go on at 1 request per minute until 1 Jan or until the budget is raised.",
      "near has spent 85 % of its budget for December; at 100 % calls get 429.",
      "near-slow has spent 81 % of its budget for December; at 100 % calls slow down to 2 requests per minute.",
      "near-soft has spent 90 % of its budget for December; the soft budget never stops calls.",
    ]);
    expect(notes.map((n) => n.short)).toEqual([
      "over soft budget",
      "throttled",
      "80 % of budget",
      "80 % of budget",
      "80 % of budget",
    ]);
    expect([statusLabel("throttled"), statusTone("over_budget")]).toEqual(["Throttled", "warn"]);
  });

  it("describes a change of the budget mode", () => {
    const rev = {
      kind: "key",
      name: "demo",
      revision: 2,
      time: "2026-12-11T10:00:00Z",
      actor: "admin1",
      action: "updated",
      result: "done",
      change: { before: { budget_mode: "hard" }, after: { budget_mode: "throttle", throttle_requests_per_minute: 2 } },
    } as Revision;
    expect(describeRevision(rev)).toEqual({
      title: "Updated",
      detail: ["Hard → Throttle", " · ", "throttle requests per minute none → 2"],
    });
    expect(
      describeRevision({ ...rev, change: { before: { budget_mode: "hard" }, after: { budget_mode: "soft" } } }),
    ).toEqual({
      title: "Budget mode changed",
      detail: ["Hard → Soft"],
    });
  });

  it("finds the old generation of a rotation", () => {
    const k = key({
      generations: [
        { generation: 3, expires: "2027-12-11T00:00:00Z", secret: "vk-demo-3" },
        { generation: 2, expires: "2026-12-18T00:00:00Z", secret: "vk-demo-2" },
      ],
    });
    expect(oldGeneration(k)?.generation).toBe(2);
  });

  it("finds a previous key only while it still works", () => {
    const now = new Date("2026-12-11T14:10:00Z");
    const k = key({
      generations: [
        { generation: 1, expires: "2026-12-11T14:10:00Z", secret: "vk-demo-1" },
        { generation: 3, expires: "2027-12-11T00:00:00Z", secret: "vk-demo-3" },
        { generation: 2, expires: "2026-12-18T00:00:00Z", secret: "vk-demo-2" },
      ],
    });
    expect(previousKey(k, now)?.generation).toBe(2);
    expect(previousKey(k, new Date("2026-12-18T00:00:00Z"))).toBeUndefined();
    expect(previousKey(key({}), now)).toBeUndefined();
  });
});

describe("filterKeys", () => {
  const keys = [
    key({ name: "alpha", status: "active", cost_center: "CC-1", models: ["low", "high"] }),
    key({
      name: "beta",
      status: "budget_used",
      cost_center: "CC-2",
      models: ["low"],
      purpose: "Jira summaries",
      created_by: "admin2",
    }),
    key({ name: "gamma", status: "revoked", cost_center: "CC-1", generations: [], revoked_at: "2026-12-04T11:15:00Z" }),
  ];
  const none = { status: "", costCenter: "", model: "", search: "", revoked: false };

  it("filters by status, cost centre, model and search", () => {
    expect(filterKeys(keys, none).map((k) => k.name)).toEqual(["alpha", "beta"]);
    expect(filterKeys(keys, { ...none, status: "budget_used" }).map((k) => k.name)).toEqual(["beta"]);
    expect(filterKeys(keys, { ...none, costCenter: "CC-1" }).map((k) => k.name)).toEqual(["alpha"]);
    expect(filterKeys(keys, { ...none, model: "high" }).map((k) => k.name)).toEqual(["alpha"]);
    expect(filterKeys(keys, { ...none, search: "JIRA" }).map((k) => k.name)).toEqual(["beta"]);
    expect(filterKeys(keys, { ...none, search: "alp" }).map((k) => k.name)).toEqual(["alpha"]);
    expect(filterKeys(keys, { ...none, search: "Admin2" }).map((k) => k.name)).toEqual(["beta"]);
  });

  it("shows revoked keys only when asked, and then like any other", () => {
    const revoked = { ...none, revoked: true };
    expect(filterKeys(keys, revoked).map((k) => k.name)).toEqual(["alpha", "beta", "gamma"]);
    expect(filterKeys(keys, { ...revoked, costCenter: "CC-1" }).map((k) => k.name)).toEqual(["alpha", "gamma"]);
    expect(filterKeys(keys, { ...revoked, status: "revoked" }).map((k) => k.name)).toEqual(["gamma"]);
    expect(filterKeys(keys, { ...none, status: "revoked" })).toEqual([]);
  });
});

describe("revoked keys", () => {
  it("are revoked or removed", () => {
    expect(
      ["active", "expired", "foreign", "revoked", "removed"].map((s) => ended(key({ status: s as Key["status"] }))),
    ).toEqual([false, false, false, true, true]);
    expect([statusLabel("revoked"), statusTone("revoked"), statusLabel("removed"), statusTone("removed")]).toEqual([
      "Revoked",
      "off",
      "Removed",
      "off",
    ]);
  });
});

describe("spendSummary", () => {
  const list = (spend: string | null, revoked: string | null): KeyList => ({
    namespace: "keys",
    limits: {
      max_monthly_budget: null,
      default_monthly_budget: "1.00",
      max_lifetime_days: 365,
      remove_after_days: 30,
      rotation_overlaps: [],
      rotation_intervals: [30],
      budget_modes: ["hard"],
      default_throttle_requests_per_minute: 2,
      budget_warnings: [80, 100],
    },
    keys: [],
    spend_month: spend,
    revoked_spend_month: revoked,
  });

  it("gives the journal's total and the part of revoked keys", () => {
    expect(spendSummary(list("1.24", "0.08"))).toBe("spend €1.24, of it €0.08 by revoked keys");
    expect(spendSummary(list("1.24", "0.00"))).toBe("spend €1.24");
    expect(spendSummary(list("0.00001", "0.00001"))).toBe("spend €0.00001, of it €0.00001 by revoked keys");
    expect(spendSummary(list(null, null))).toBe("spend not available");
  });
});

describe("spendKnown", () => {
  it("is false only for a key of the portal whose spend the journal could not report", () => {
    expect(spendKnown(key({}))).toBe(true);
    expect(spendKnown(key({ spend_month: null, used_percent: null }))).toBe(false);
    expect(spendKnown(key({ spend_month: null, used_percent: null, managed: false, status: "foreign" }))).toBe(true);
  });
});

function text(parts: ReturnType<typeof describeRevision>["detail"]): string {
  return parts.map((p) => (typeof p === "string" ? p : p.code)).join("");
}

describe("revision descriptions", () => {
  it("describes a creation", () => {
    const d = describeRevision(
      rev({
        action: "created",
        change: { after: { models: ["low", "medium"], monthly_budget: "15.00", expires: "2027-03-01T00:00:00Z" } },
      }),
    );
    expect(d.title).toBe("Created");
    expect(text(d.detail)).toBe("low, medium · €15.00 · until 1 Mar 2027");
  });

  it("names a new owner and changed metadata", () => {
    const owner = describeRevision(
      rev({
        change: {
          before: {},
          after: { owner: { kind: "subject", subject: "0b6f3c1e-admin1", name: "admin1" } },
        },
      }),
    );
    expect([owner.title, text(owner.detail)]).toEqual(["Owner changed", "– → admin1"]);
    const metadata = describeRevision(
      rev({
        change: {
          before: { metadata: { project: "checkout", environment: "prod" } },
          after: { metadata: { project: "checkout-v2" } },
        },
      }),
    );
    expect([metadata.title, text(metadata.detail)]).toEqual([
      "Metadata changed",
      "environment: prod · project: checkout → project: checkout-v2",
    ]);
  });

  it("names a raised and a lowered budget", () => {
    const raised = describeRevision(
      rev({ change: { before: { monthly_budget: "15.00" }, after: { monthly_budget: "20.00" } } }),
    );
    expect([raised.title, text(raised.detail)]).toEqual(["Budget raised", "€15.00 → €20.00"]);
    const lowered = describeRevision(
      rev({ change: { before: { monthly_budget: "3" }, after: { monthly_budget: "2" } } }),
    );
    expect(lowered.title).toBe("Budget lowered");
  });

  it("names model changes", () => {
    const added = describeRevision(
      rev({ change: { before: { models: ["low"] }, after: { models: ["low", "high"] } } }),
    );
    expect([added.title, text(added.detail)]).toEqual(["Model added", "+ high"]);
    const changed = describeRevision(
      rev({ change: { before: { models: ["low", "medium"] }, after: { models: ["medium", "high"] } } }),
    );
    expect([changed.title, text(changed.detail)]).toEqual(["Models changed", "+ high − low"]);
  });

  it("joins several changes", () => {
    const d = describeRevision(
      rev({
        change: {
          before: { monthly_budget: "1.00", requests_per_minute: null },
          after: { monthly_budget: "2.00", requests_per_minute: 60 },
        },
      }),
    );
    expect([d.title, text(d.detail)]).toEqual(["Updated", "€1.00 → €2.00 · requests per minute none → 60"]);
  });

  it("describes rotation, removal and the rest", () => {
    const rotated = describeRevision(
      rev({
        action: "rotated",
        time: "2026-11-12T10:31:00Z",
        change: { before: { generation: 2 }, after: { generation: 3, old_key_expires: "2026-11-19T10:31:00Z" } },
      }),
    );
    expect([rotated.title, text(rotated.detail)]).toEqual(["Rotated", "old key valid until 19 Nov 2026"]);
    const offAtOnce = describeRevision(
      rev({
        action: "rotated",
        time: "2026-11-12T10:31:00Z",
        change: { before: { generation: 2 }, after: { generation: 3, old_key_expires: "2026-11-12T10:31:00Z" } },
      }),
    );
    expect(text(offAtOnce.detail)).toBe("old key off at once");
    const expired = describeRevision(
      rev({
        action: "expired",
        actor: "system",
        change: { after: { generation: 1, expires: "2026-12-01T00:00:00Z" } },
      }),
    );
    expect(expired.title).toBe("Expired");
    const removed = describeRevision(
      rev({ action: "removed", actor: "system", change: { before: { generation: 2 } } }),
    );
    expect(removed.title).toBe("Old key removed");
    const due = describeRevision(
      rev({
        action: "rotation_due",
        actor: "system",
        change: { after: { generation: 2, rotation_interval_days: 90, rotation_due: "2026-11-30T11:20:00Z" } },
      }),
    );
    expect([due.title, text(due.detail)]).toEqual(["Rotation due", "generation 2, every 90 days"]);
    const interval = describeRevision(
      rev({
        action: "updated",
        change: { before: { rotation_interval_days: 0 }, after: { rotation_interval_days: 30 } },
      }),
    );
    expect([interval.title, text(interval.detail)]).toEqual(["Rotation reminder changed", "none → every 30 days"]);
    expect(describeRevision(rev({ action: "revoked" })).title).toBe("Revoked");
    const previous = describeRevision(
      rev({
        action: "previous_revoked",
        change: {
          before: { generation: 3, old_key_expires: "2026-12-18T14:10:00Z" },
          after: { generation: 3, old_key_expires: "2026-12-11T14:10:00Z" },
        },
      }),
    );
    expect([previous.title, text(previous.detail)]).toEqual([
      "Previous key revoked",
      "old key off, was valid until 18 Dec 2026",
    ]);
  });

  it("finds when the current key was issued", () => {
    const revisions = [
      rev({ revision: 1, action: "created", time: "2026-09-01T11:20:00Z" }),
      rev({ revision: 3, action: "rotated", time: "2026-11-12T10:31:00Z" }),
      rev({ revision: 4, action: "rotated", result: "failed", time: "2026-12-01T10:31:00Z" }),
    ];
    expect(issuedAt(revisions)).toBe("2026-11-12T10:31:00Z");
  });
});

describe("repeats", () => {
  it("counts a revision without a count once", () => {
    expect(repeats(rev({}))).toBe(1);
    expect(repeats(rev({ count: null }))).toBe(1);
  });

  it("reads the count of a repeated refusal", () => {
    expect(repeats(rev({ result: "refused", count: 4, last_time: "2026-12-11T10:00:00Z" }))).toBe(4);
  });
});

describe("maskSecret", () => {
  it("keeps only the start and the end", () => {
    expect(maskSecret("vk-Qm9xR2tUeWhwM3ZOa0x1WjhjRjFhUzdtV2VYcUJ0YzQ")).toBe("vk-Qm9x…YzQ");
    expect(maskSecret("short")).toBe("…");
  });
});

describe("tokens of the month", () => {
  function usage(over: Partial<Usage>): Usage {
    return {
      spend: "0.10",
      calls: 4,
      tokens_in: 0,
      tokens_out: 0,
      cache_read: 0,
      cache_write: 0,
      by_model: [],
      price_losses: [],
      ...over,
    };
  }

  it("counts cache tokens once, as part of the input, so the total equals the rows by model", () => {
    const u = usage({
      tokens_in: 50_000,
      tokens_out: 5_000,
      cache_read: 20_000,
      cache_write: 5_000,
      by_model: [
        { model: "medium", calls: 3, tokens: 40_000, cost: "0.08", unpriced_calls: 0 },
        { model: "low", calls: 1, tokens: 15_000, cost: "0.02", unpriced_calls: 0 },
      ],
    });
    expect(tokenTotal(u)).toBe(55_000);
    expect(tokenTotal(u)).toBe(u.by_model.reduce((sum, m) => sum + m.tokens, 0));
    expect(tokenParts(u)).toBe("uncached input 25 k · output 5 k · cache read 20 k · cache write 5 k");
  });

  it("names the input plainly when nothing came from the cache", () => {
    expect(tokenParts(usage({ tokens_in: 8_100_000, tokens_out: 900_000 }))).toBe("input 8.1 M · output 0.9 M");
  });

  it("floors the uncached input at zero", () => {
    expect(tokenParts(usage({ tokens_in: 1_000, cache_read: 1_200 }))).toBe("cache read 1.2 k");
  });

  it("is empty without tokens", () => {
    expect(tokenTotal(usage({}))).toBe(0);
    expect(tokenParts(usage({}))).toBe("");
  });
});
