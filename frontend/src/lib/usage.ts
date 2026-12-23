import { monthLabel, monthOf, recentMonths } from "./format";
import type { Params } from "./links";
import { amountOrder } from "./money";
import { personName } from "./people";
import type { CallerKind, UsageBy, UsageMeasure, UsageRow } from "./types";

export const MONTHS_BACK = 13;

export const TABS: { value: UsageBy; label: string; one: string; many: string }[] = [
  { value: "person", label: "People", one: "person", many: "people" },
  { value: "machine", label: "Applications", one: "application", many: "applications" },
  { value: "cost_center", label: "Cost centres", one: "cost centre", many: "cost centres" },
  { value: "key", label: "Keys", one: "key", many: "keys" },
  { value: "agent", label: "Agents", one: "agent", many: "agents" },
  { value: "model", label: "Models", one: "model", many: "models" },
];

export const MEASURES: { value: UsageMeasure; label: string }[] = [
  { value: "cost", label: "Cost" },
  { value: "tokens", label: "Tokens" },
  { value: "requests", label: "Requests" },
];

export const WITHOUT_COST_CENTER = "Without cost centre";

const CALLER_KINDS: CallerKind[] = ["person", "agent", "virtual_key", "machine"];

const BUDGET_TABS: UsageBy[] = ["person", "machine", "cost_center", "key", "model"];

const NAMED: CallerKind[] = ["person", "machine"];

export interface UsageFilter {
  by: UsageBy;
  from: string;
  to: string;
  gateway: string;
  cost_center: string;
  without_cost_center: boolean;
  caller_kind: CallerKind | "";
  caller: string;
  q: string;
  sort: UsageMeasure;
  dir: "desc" | "asc";
}

export function monthChoices(now: Date): { value: string; label: string }[] {
  return recentMonths(now, MONTHS_BACK).map((m) => ({ value: m, label: monthLabel(m) }));
}

export function parseUsage(query: URLSearchParams, now: Date): UsageFilter {
  const months = recentMonths(now, MONTHS_BACK);
  const month = (name: string, fallback: string) => {
    const v = query.get(name) ?? "";
    return months.includes(v) ? v : fallback;
  };
  const to = month("to", monthOf(now));
  const by = query.get("by") ?? "";
  const kind = query.get("caller_kind") ?? "";
  const sort = query.get("sort") ?? "";
  const costCenter = query.get("cost_center") ?? "";
  return {
    by: TABS.some((t) => t.value === by) ? (by as UsageBy) : "person",
    from: month("from", to),
    to,
    gateway: query.get("gateway") ?? "",
    cost_center: costCenter,
    without_cost_center: !costCenter && query.get("without_cost_center") === "1",
    caller_kind: (CALLER_KINDS as string[]).includes(kind) ? (kind as CallerKind) : "",
    caller: query.get("caller") ?? "",
    q: query.get("q") ?? "",
    sort: MEASURES.some((m) => m.value === sort) ? (sort as UsageMeasure) : "cost",
    dir: query.get("dir") === "asc" ? "asc" : "desc",
  };
}

export function validRange(f: UsageFilter): boolean {
  return f.from <= f.to;
}

export function apiParams(f: UsageFilter, limit?: number, cursor?: string | null): Params {
  return {
    by: f.by,
    from: f.from,
    to: f.to,
    gateway: f.gateway,
    cost_center: f.cost_center,
    without_cost_center: f.without_cost_center ? "true" : "",
    caller_kind: f.caller ? f.caller_kind : "",
    caller: f.caller_kind ? f.caller : "",
    q: f.q.trim(),
    sort: f.sort === "cost" ? "" : f.sort,
    dir: f.dir === "asc" ? "asc" : "",
    limit,
    cursor: cursor ?? "",
  };
}

export function addressParams(f: UsageFilter, now: Date): Params {
  const current = monthOf(now);
  return {
    by: f.by === "person" ? "" : f.by,
    from: f.from === f.to ? "" : f.from,
    to: f.to === current ? "" : f.to,
    gateway: f.gateway,
    cost_center: f.cost_center,
    without_cost_center: f.without_cost_center ? "1" : "",
    caller_kind: f.caller ? f.caller_kind : "",
    caller: f.caller_kind ? f.caller : "",
    q: f.q,
    sort: f.sort === "cost" ? "" : f.sort,
    dir: f.dir === "asc" ? "asc" : "",
  };
}

export function sortTo(f: UsageFilter, column: UsageMeasure): { sort: UsageMeasure; dir: "desc" | "asc" } {
  if (f.sort !== column) return { sort: column, dir: "desc" };
  if (f.dir === "desc") return { sort: column, dir: "asc" };
  return { sort: "cost", dir: "desc" };
}

export function rowLabel(by: UsageBy, row: UsageRow): string {
  if (by === "cost_center" && row.id === "") return WITHOUT_COST_CENTER;
  return row.name || (by === "person" ? personName(row.id) : row.id);
}

const CALLER_OF: Partial<Record<UsageBy, CallerKind>> = {
  person: "person",
  machine: "machine",
  key: "virtual_key",
  agent: "agent",
};

export function drill(f: UsageFilter, row: UsageRow): UsageFilter | null {
  if (f.by === "cost_center") {
    return { ...f, by: "person", cost_center: row.id, without_cost_center: row.id === "", q: "" };
  }
  const kind = CALLER_OF[f.by];
  if (!kind) return null;
  return {
    ...f,
    by: "model",
    caller_kind: kind,
    caller: row.id,
    gateway: f.by === "key" ? (row.gateway ?? f.gateway) : f.gateway,
    q: "",
  };
}

export interface Crumb {
  label: string;
  filter: UsageFilter | null;
}

export function crumbs(f: UsageFilter, callerLabel: string): Crumb[] {
  const top = { ...f, cost_center: "", without_cost_center: false, caller_kind: "" as const, caller: "", q: "" };
  const list: Crumb[] = [{ label: "All", filter: top }];
  if (f.cost_center || f.without_cost_center) {
    list.push({
      label: f.without_cost_center ? WITHOUT_COST_CENTER : f.cost_center,
      filter: { ...top, by: "person", cost_center: f.cost_center, without_cost_center: f.without_cost_center },
    });
  }
  if (f.caller_kind && f.caller) list.push({ label: callerLabel || f.caller, filter: null });
  if (list.length === 1) return [];
  list[list.length - 1].filter = null;
  return list;
}

export function named(kind: CallerKind | UsageBy | ""): kind is "person" | "machine" {
  return (NAMED as string[]).includes(kind);
}

export function hasBudget(by: UsageBy): boolean {
  return BUDGET_TABS.includes(by);
}

export type Change = { kind: "none" } | { kind: "new" } | { kind: "percent"; value: number };

export function change(cost: string, previous: string): Change {
  const now = amountOrder(cost);
  const before = amountOrder(previous);
  if (before === 0n) return now === 0n ? { kind: "none" } : { kind: "new" };
  return { kind: "percent", value: (Number(now - before) / Number(before)) * 100 };
}

export function formatChange(c: Change): string {
  if (c.kind === "none") return "–";
  if (c.kind === "new") return "new";
  const rounded = Math.round(c.value);
  if (rounded === 0) return "±0 %";
  return `${rounded > 0 ? "+" : "−"}${Math.abs(rounded)} %`;
}

export function measureOf(row: UsageRow, m: UsageMeasure): number {
  if (m === "tokens") return row.tokens;
  if (m === "requests") return row.requests;
  return Number(amountOrder(row.cost)) / 1e18;
}

export interface Bar {
  label: string;
  value: number;
  width: number;
}

export function topBars(by: UsageBy, rows: UsageRow[], m: UsageMeasure): Bar[] {
  const top = rows.slice(0, 10);
  const max = Math.max(0, ...top.map((r) => measureOf(r, m)));
  return top.map((r) => {
    const value = measureOf(r, m);
    return { label: rowLabel(by, r), value, width: max > 0 ? Math.max((value / max) * 100, value > 0 ? 0.5 : 0) : 0 };
  });
}
