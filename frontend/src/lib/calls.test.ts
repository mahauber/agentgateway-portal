import { describe, expect, it } from "vitest";
import {
  callerKindName,
  callsQuery,
  filtered,
  formatCallTime,
  formatClock,
  formatDuration,
  parseRange,
  rangeStart,
  startsBeforeKept,
  statusTone,
} from "./calls";

const NOW = new Date("2026-12-11T14:10:00Z");
const NONE = {
  range: "24h" as const,
  caller_kind: "" as const,
  caller: "",
  cost_center: "",
  model: "",
  client: "",
  gateway: "",
  metadata: {},
  unpriced: false,
  oldest: false,
};

describe("ranges", () => {
  it("falls back to the last 24 hours", () => {
    expect(parseRange("7d")).toBe("7d");
    expect(parseRange("")).toBe("24h");
    expect(parseRange("2w")).toBe("24h");
  });

  it("starts each range before now", () => {
    expect(rangeStart("1h", NOW)).toBe("2026-12-11T13:10:00.000Z");
    expect(rangeStart("24h", NOW)).toBe("2026-12-10T14:10:00.000Z");
    expect(rangeStart("30d", NOW)).toBe("2026-11-11T14:10:00.000Z");
    expect(rangeStart("all", NOW)).toBe("1970-01-01T00:00:00Z");
  });
});

describe("query", () => {
  it("sends only the filters that are set", () => {
    expect(filtered(NONE)).toBe(false);
    expect(filtered({ ...NONE, unpriced: true })).toBe(true);
    expect(filtered({ ...NONE, gateway: "staging" })).toBe(true);
    expect(callsQuery({ ...NONE, gateway: "staging" }, "a", "b", 50)).toMatchObject({ gateway: "staging" });
    expect(filtered({ ...NONE, metadata: { project: "search" } })).toBe(true);
    expect(callsQuery({ ...NONE, metadata: { project: "search" } }, "a", "b", 50)).toMatchObject({
      "metadata.project": "search",
    });
    expect(callsQuery(NONE, "a", "b", 50)).toEqual({
      from: "a",
      to: "b",
      caller_kind: "",
      caller: "",
      cost_center: "",
      model: "",
      client: "",
      gateway: "",
      unpriced: "",
      dir: "",
      limit: 50,
      cursor: "",
    });
    expect(
      callsQuery(
        { ...NONE, caller_kind: "virtual_key", caller: "team-search", unpriced: true, oldest: true },
        "a",
        "b",
        10,
        "c1",
      ),
    ).toMatchObject({ caller_kind: "virtual_key", caller: "team-search", unpriced: "true", dir: "asc", cursor: "c1" });
  });
});

describe("cells", () => {
  it("names caller kinds in the singular", () => {
    expect(callerKindName("virtual_key")).toBe("Key");
    expect(callerKindName("person")).toBe("Person");
    expect(callerKindName("machine")).toBe("Application");
    expect(callerKindName("robot")).toBe("robot");
  });

  it("formats durations", () => {
    expect(formatDuration(null)).toBe("–");
    expect(formatDuration(0)).toBe("0 ms");
    expect(formatDuration(840)).toBe("840 ms");
    expect(formatDuration(1234)).toBe("1.23 s");
    expect(formatDuration(12_345)).toBe("12.3 s");
    expect(formatDuration(125_000)).toBe("2 min 5 s");
  });

  it("colours the status", () => {
    expect(statusTone(200)).toBe("ok");
    expect(statusTone(429)).toBe("bad");
    expect(statusTone(null)).toBe("off");
  });

  it("shows the time of day in UTC with seconds", () => {
    expect(formatClock("2026-12-11T09:05:07.123456Z")).toBe("09:05:07");
    expect(formatCallTime("2026-12-11T09:05:07Z", NOW)).toBe("11 Dec, 09:05:07");
    expect(formatCallTime("2025-12-31T23:59:59Z", NOW)).toBe("31 Dec 2025, 23:59:59");
  });
});

describe("startsBeforeKept", () => {
  it("tells whether the range starts before the oldest kept single call", () => {
    const kept_from = "2026-11-01T00:00:00Z";
    expect(startsBeforeKept({ from: "2026-10-31T23:59:59Z", kept_from })).toBe(true);
    expect(startsBeforeKept({ from: "1970-01-01T00:00:00Z", kept_from })).toBe(true);
    expect(startsBeforeKept({ from: kept_from, kept_from })).toBe(false);
    expect(startsBeforeKept({ from: "2026-12-10T14:10:00Z", kept_from })).toBe(false);
  });
});
