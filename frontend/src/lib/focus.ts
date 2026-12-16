import { withQuery } from "./links";
import { metadataParams } from "./metadata";
import type { CallerKind, FocusRecord, Metadata } from "./types";

export type FocusFormat = "csv" | "parquet";

export interface FocusQuery {
  from: string;
  to: string;
  format: FocusFormat;
  caller_kind: CallerKind | "";
  cost_center: string;
  gateway?: string;
  metadata?: Metadata;
}

export const CALLER_KINDS: { value: CallerKind; label: string }[] = [
  { value: "person", label: "People" },
  { value: "agent", label: "Agents" },
  { value: "virtual_key", label: "Virtual keys" },
  { value: "machine", label: "Applications" },
];

export function callerKindLabel(kind: string): string {
  return CALLER_KINDS.find((k) => k.value === kind)?.label ?? kind;
}

export function focusPath(q: FocusQuery): string {
  return withQuery("/api/v1/focus", {
    from: q.from,
    to: q.to,
    format: q.format,
    caller_kind: q.caller_kind,
    cost_center: q.cost_center.trim(),
    gateway: q.gateway,
    ...metadataParams(q.metadata ?? {}),
  });
}

export function focusPreviewPath(q: FocusQuery, limit: number): string {
  return withQuery("/api/v1/focus/preview", {
    from: q.from,
    to: q.to,
    caller_kind: q.caller_kind,
    cost_center: q.cost_center.trim(),
    gateway: q.gateway,
    ...metadataParams(q.metadata ?? {}),
    limit,
  });
}

export function focusFileName(q: FocusQuery): string {
  return `focus-${q.from}-${q.to}.${q.format}`;
}

export interface PreviewRow {
  chargePeriodStart: string;
  serviceName: string;
  resourceName: string;
  consumedQuantity: string;
  consumedUnit: string;
  billedCost: string;
  tokenDirection: string;
  tokenCacheAction: string;
  tags: string;
  unpriced: boolean;
}

const TAG = {
  costCenter: "agentgateway/cost_center",
  callerKind: "agentgateway/caller_kind",
  caller: "agentgateway/caller",
  unpriced: "agentgateway/unpriced",
  gateway: "agentgateway/gateway",
};

function object(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function text(value: unknown): string {
  return value === undefined || value === null || value === "" ? "—" : String(value);
}

function plain(value: unknown): string {
  return value === undefined || value === null ? "" : String(value);
}

export function previewRows(rows: FocusRecord[], withGateway = false): PreviewRow[] {
  return rows.map((row) => {
    const sku = object(row.SkuPriceDetails);
    const tags = object(row.Tags);
    return {
      chargePeriodStart: plain(row.ChargePeriodStart).slice(0, 10),
      serviceName: plain(row.ServiceName),
      resourceName: plain(row.ResourceName),
      consumedQuantity: plain(row.ConsumedQuantity),
      consumedUnit: plain(row.ConsumedUnit),
      billedCost: plain(row.BilledCost),
      tokenDirection: text(sku.TokenDirection ?? sku.x_TokenDirection),
      tokenCacheAction: text(sku.TokenCacheAction ?? sku.x_TokenCacheAction),
      tags: [...(withGateway ? [tags[TAG.gateway]] : []), tags[TAG.costCenter], tags[TAG.callerKind], tags[TAG.caller]]
        .map(text)
        .join(" · "),
      unpriced: tags[TAG.unpriced] === true,
    };
  });
}
