import { withQuery } from "./links";
import type { CallerKind } from "./types";

export type FocusFormat = "csv" | "parquet";

export interface FocusQuery {
  from: string;
  to: string;
  format: FocusFormat;
  caller_kind: CallerKind | "";
  cost_center: string;
}

export const CALLER_KINDS: { value: CallerKind; label: string }[] = [
  { value: "person", label: "People" },
  { value: "agent", label: "Agents" },
  { value: "virtual_key", label: "Virtual keys" },
  { value: "machine", label: "Machines" },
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
  });
}

export function focusFileName(q: FocusQuery): string {
  return `focus-${q.from}-${q.to}.${q.format}`;
}

export function parseCsv(text: string): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') {
        field += '"';
        i++;
      } else if (c === '"') {
        quoted = false;
      } else {
        field += c;
      }
    } else if (c === '"') {
      quoted = true;
    } else if (c === ",") {
      row.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = "";
    } else {
      field += c;
    }
  }
  if (field !== "" || row.length) {
    row.push(field);
    rows.push(row);
  }
  return rows;
}

export function completeLines(text: string, wanted: number): string | null {
  let quoted = false;
  let lines = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"') quoted = !quoted;
    else if (c === "\n" && !quoted && ++lines === wanted) return text.slice(0, i + 1);
  }
  return null;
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
}

const TAG = {
  costCenter: "agentgateway/cost_center",
  callerKind: "agentgateway/caller_kind",
  caller: "agentgateway/caller",
};

function json(text: string): Record<string, unknown> {
  try {
    const value = JSON.parse(text) as unknown;
    return value && typeof value === "object" ? (value as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

function text(value: unknown): string {
  return value === undefined || value === null || value === "" ? "—" : String(value);
}

export function previewRows(rows: string[][]): PreviewRow[] {
  const [header, ...data] = rows;
  if (!header) return [];
  const at = (row: string[], name: string) => row[header.indexOf(name)] ?? "";
  return data
    .filter((row) => row.length > 1)
    .map((row) => {
      const sku = json(at(row, "SkuPriceDetails"));
      const tags = json(at(row, "Tags"));
      return {
        chargePeriodStart: at(row, "ChargePeriodStart").slice(0, 10),
        serviceName: at(row, "ServiceName"),
        resourceName: at(row, "ResourceName"),
        consumedQuantity: at(row, "ConsumedQuantity"),
        consumedUnit: at(row, "ConsumedUnit"),
        billedCost: at(row, "BilledCost"),
        tokenDirection: text(sku.TokenDirection ?? sku.x_TokenDirection),
        tokenCacheAction: text(sku.TokenCacheAction ?? sku.x_TokenCacheAction),
        tags: [tags[TAG.costCenter], tags[TAG.callerKind], tags[TAG.caller]].map(text).join(" · "),
      };
    });
}
