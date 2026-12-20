import { describe, expect, it } from "vitest";
import type { UsageRow } from "./types";
import {
  addressParams,
  apiParams,
  change,
  crumbs,
  drill,
  formatChange,
  monthChoices,
  parseUsage,
  rowLabel,
  sortTo,
  topBars,
  type UsageFilter,
  validRange,
} from "./usage";

const NOW = new Date("2026-12-11T14:10:00Z");

const BASE: UsageFilter = parseUsage(new URLSearchParams(), NOW);

function row(id: string, cost: string, extra: Partial<UsageRow> = {}): UsageRow {
  return {
    id,
    gateway: null,
    name: null,
    cost,
    tokens: 0,
    requests: 0,
    previous_cost: "0",
    top_model: null,
    last_call: null,
    budget: null,
    budgets: [],
    ...extra,
  };
}

describe("the address", () => {
  it("defaults to people of the current month by cost", () => {
    expect(BASE).toEqual({
      by: "person",
      from: "2026-12",
      to: "2026-12",
      gateway: "",
      cost_center: "",
      without_cost_center: false,
      caller_kind: "",
      caller: "",
      q: "",
      sort: "cost",
      dir: "desc",
    });
  });

  it("reads every parameter and drops what it does not know", () => {
    const q = new URLSearchParams(
      "by=key&from=2026-01&to=2026-11&gateway=staging&cost_center=CC-1&caller_kind=person&caller=sub&q=x&sort=tokens&dir=asc",
    );
    expect(parseUsage(q, NOW)).toEqual({
      by: "key",
      from: "2026-01",
      to: "2026-11",
      gateway: "staging",
      cost_center: "CC-1",
      without_cost_center: false,
      caller_kind: "person",
      caller: "sub",
      q: "x",
      sort: "tokens",
      dir: "asc",
    });
    const odd = parseUsage(new URLSearchParams("by=team&from=2020-01&to=2027-01&sort=name&caller_kind=robot"), NOW);
    expect([odd.by, odd.from, odd.to, odd.sort, odd.caller_kind]).toEqual(["person", "2026-12", "2026-12", "cost", ""]);
  });

  it("reads calls without a cost centre", () => {
    expect(parseUsage(new URLSearchParams("without_cost_center=1"), NOW).without_cost_center).toBe(true);
    expect(parseUsage(new URLSearchParams("without_cost_center=1&cost_center=CC-1"), NOW).without_cost_center).toBe(
      false,
    );
  });

  it("leaves defaults out of the address and writes them for the API", () => {
    expect(addressParams(BASE, NOW)).toEqual({
      by: "",
      from: "",
      to: "",
      gateway: "",
      cost_center: "",
      without_cost_center: "",
      caller_kind: "",
      caller: "",
      q: "",
      sort: "",
      dir: "",
    });
    const f = { ...BASE, from: "2026-10", without_cost_center: true, sort: "requests" as const, dir: "asc" as const };
    expect(apiParams(f, 50, "abc")).toMatchObject({
      by: "person",
      from: "2026-10",
      to: "2026-12",
      without_cost_center: "true",
      sort: "requests",
      dir: "asc",
      limit: 50,
      cursor: "abc",
    });
    expect(apiParams({ ...BASE, caller_kind: "person" })).toMatchObject({ caller_kind: "", caller: "" });
  });

  it("offers the last 13 months", () => {
    const months = monthChoices(NOW);
    expect(months).toHaveLength(13);
    expect(months[0]).toEqual({ value: "2026-12", label: "December 2026" });
    expect(months[12]).toEqual({ value: "2025-12", label: "December 2025" });
  });

  it("refuses a range that ends before it starts", () => {
    expect(validRange({ ...BASE, from: "2026-11" })).toBe(true);
    expect(validRange({ ...BASE, to: "2026-11" })).toBe(false);
  });
});

describe("sorting", () => {
  it("sorts a new column highest first, then lowest first, then by cost", () => {
    expect(sortTo(BASE, "tokens")).toEqual({ sort: "tokens", dir: "desc" });
    expect(sortTo({ ...BASE, sort: "tokens" }, "tokens")).toEqual({ sort: "tokens", dir: "asc" });
    expect(sortTo({ ...BASE, sort: "tokens", dir: "asc" }, "tokens")).toEqual({ sort: "cost", dir: "desc" });
    expect(sortTo(BASE, "cost")).toEqual({ sort: "cost", dir: "asc" });
  });
});

describe("drill-down", () => {
  it("opens the people of a cost centre and those without one", () => {
    const cc = { ...BASE, by: "cost_center" as const, q: "cc" };
    expect(drill(cc, row("CC-1", "1"))).toMatchObject({ by: "person", cost_center: "CC-1", q: "" });
    expect(drill(cc, row("", "1"))).toMatchObject({ by: "person", cost_center: "", without_cost_center: true });
  });

  it("opens the models of a person, key or agent", () => {
    expect(drill(BASE, row("sub-ada", "1"))).toMatchObject({ by: "model", caller_kind: "person", caller: "sub-ada" });
    expect(drill({ ...BASE, by: "key" }, row("team-a", "1", { gateway: "staging" }))).toMatchObject({
      by: "model",
      caller_kind: "virtual_key",
      caller: "team-a",
      gateway: "staging",
    });
    expect(drill({ ...BASE, by: "agent" }, row("hr", "1"))).toMatchObject({ caller_kind: "agent", caller: "hr" });
    expect(drill({ ...BASE, by: "machine" }, row("svc-1", "1"))).toMatchObject({
      by: "model",
      caller_kind: "machine",
      caller: "svc-1",
    });
    expect(drill({ ...BASE, by: "model" }, row("low", "1"))).toBeNull();
  });

  it("names the path down to the open level", () => {
    expect(crumbs(BASE, "")).toEqual([]);
    const person = {
      ...BASE,
      by: "model" as const,
      cost_center: "CC-1",
      caller_kind: "person" as const,
      caller: "sub",
    };
    const path = crumbs(person, "Ada");
    expect(path.map((c) => c.label)).toEqual(["All", "CC-1", "Ada"]);
    expect(path[0].filter).toMatchObject({ by: "model", cost_center: "", caller: "" });
    expect(path[1].filter).toMatchObject({ by: "person", cost_center: "CC-1", caller: "" });
    expect(path[2].filter).toBeNull();
    expect(crumbs({ ...BASE, without_cost_center: true }, "").map((c) => c.label)).toEqual([
      "All",
      "Without cost centre",
    ]);
    expect(crumbs({ ...BASE, caller_kind: "virtual_key", caller: "team-a" }, "").map((c) => c.label)).toEqual([
      "All",
      "team-a",
    ]);
  });

  it("labels a row by its name, its id, or as without cost centre", () => {
    expect(rowLabel("person", row("sub", "1", { name: "Ada" }))).toBe("Ada");
    expect(rowLabel("person", row("sub", "1"))).toBe("sub");
    expect(rowLabel("machine", row("svc-1", "1", { name: "batch-exporter" }))).toBe("batch-exporter");
    expect(rowLabel("cost_center", row("", "1"))).toBe("Without cost centre");
  });
});

describe("change against the previous period", () => {
  it("is a rounded percentage, new, or none", () => {
    expect(formatChange(change("1.50", "1.00"))).toBe("+50 %");
    expect(formatChange(change("0.75", "1.00"))).toBe("−25 %");
    expect(formatChange(change("1.001", "1.00"))).toBe("±0 %");
    expect(formatChange(change("2.00", "0"))).toBe("new");
    expect(formatChange(change("0", "0"))).toBe("–");
    expect(formatChange(change("0", "3.00"))).toBe("−100 %");
  });
});

describe("top 10", () => {
  it("draws the first ten rows relative to the largest", () => {
    const rows = Array.from({ length: 12 }, (_, i) => row(`r${i}`, String(12 - i), { tokens: 100 * (12 - i) }));
    const bars = topBars("person", rows, "cost");
    expect(bars).toHaveLength(10);
    expect(bars[0]).toEqual({ label: "r0", value: 12, width: 100 });
    expect(bars[9].width).toBe(25);
    expect(topBars("person", rows, "tokens")[1]).toEqual({ label: "r1", value: 1100, width: (1100 / 1200) * 100 });
    expect(topBars("person", [row("a", "0")], "cost")[0].width).toBe(0);
  });
});
