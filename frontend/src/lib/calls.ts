import { formatDate, formatDayMonth } from "./format";
import type { Params } from "./links";
import { metadataParams } from "./metadata";
import type { Call, CallerKind, Metadata } from "./types";

export const RANGES = [
  { value: "1h", label: "Last hour", hours: 1 },
  { value: "24h", label: "Last 24 hours", hours: 24 },
  { value: "7d", label: "Last 7 days", hours: 7 * 24 },
  { value: "30d", label: "Last 30 days", hours: 30 * 24 },
  { value: "90d", label: "Last 90 days", hours: 90 * 24 },
  { value: "all", label: "Any time", hours: 0 },
] as const;

export type Range = (typeof RANGES)[number]["value"];

export const DEFAULT_RANGE: Range = "24h";

const EPOCH = "1970-01-01T00:00:00Z";

export function parseRange(value: string): Range {
  return RANGES.find((r) => r.value === value)?.value ?? DEFAULT_RANGE;
}

export function rangeLabel(range: Range): string {
  return RANGES.find((r) => r.value === range)?.label ?? range;
}

export function rangeStart(range: Range, now: Date): string {
  const hours = RANGES.find((r) => r.value === range)?.hours ?? 24;
  return hours ? new Date(now.getTime() - hours * 3_600_000).toISOString() : EPOCH;
}

export function startsBeforeKept(list: { from: string; kept_from: string }): boolean {
  return Date.parse(list.from) < Date.parse(list.kept_from);
}

export interface CallFilter {
  range: Range;
  caller_kind: CallerKind | "";
  caller: string;
  cost_center: string;
  model: string;
  client: string;
  gateway: string;
  metadata: Metadata;
  unpriced: boolean;
  oldest: boolean;
}

export function filtered(f: CallFilter): boolean {
  return Boolean(
    f.caller_kind ||
      f.caller ||
      f.cost_center ||
      f.model ||
      f.client ||
      f.gateway ||
      f.unpriced ||
      Object.keys(f.metadata).length,
  );
}

export function callsQuery(f: CallFilter, from: string, to: string, limit: number, cursor = ""): Params {
  return {
    from,
    to,
    caller_kind: f.caller_kind,
    caller: f.caller,
    cost_center: f.cost_center,
    model: f.model,
    client: f.client,
    gateway: f.gateway,
    ...metadataParams(f.metadata),
    unpriced: f.unpriced ? "true" : "",
    dir: f.oldest ? "asc" : "",
    limit,
    cursor,
  };
}

const KIND: Record<CallerKind, string> = {
  person: "Person",
  agent: "Agent",
  virtual_key: "Key",
  machine: "Application",
};

export function callerKindName(kind: string): string {
  return KIND[kind as CallerKind] ?? kind;
}

export function formatDuration(ms: number | null): string {
  if (ms === null) return "–";
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 2 : 1)} s`;
  const minutes = Math.floor(ms / 60_000);
  return `${minutes} min ${Math.round((ms % 60_000) / 1000)} s`;
}

export function statusTone(status: number | null): "ok" | "bad" | "off" {
  if (status === null) return "off";
  return status >= 200 && status < 300 ? "ok" : "bad";
}

export function formatClock(iso: string): string {
  const d = new Date(iso);
  const pad = (n: number, w = 2) => String(n).padStart(w, "0");
  return `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}`;
}

export function formatCallTime(iso: string, now: Date): string {
  const day = new Date(iso).getUTCFullYear() === now.getUTCFullYear() ? formatDayMonth(iso) : formatDate(iso);
  return `${day}, ${formatClock(iso)}`;
}

export function callKey(call: Call): string {
  return `${call.type}/${call.time}/${call.request_id}`;
}

export function distinctSorted(values: string[]): string[] {
  return [...new Set(values.filter(Boolean))].sort((a, b) => a.localeCompare(b));
}
