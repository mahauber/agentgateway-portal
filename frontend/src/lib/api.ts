import { type FocusQuery, focusPreviewPath } from "./focus";
import { loginPath, type Params, withQuery } from "./links";
import { metadataParams } from "./metadata";
import type {
  AlertEntry,
  AlertList,
  AmountChange,
  AuditRow,
  BudgetPage,
  BudgetRaise,
  BudgetRequest,
  BudgetRequestList,
  CallList,
  CostSummary,
  Erasure,
  ErasureActions,
  ErasurePreview,
  FocusPreview,
  Gateway,
  GatewayList,
  Issued,
  KeyDetail,
  KeyList,
  KeyPatch,
  Me,
  Metadata,
  Model,
  ModelsOverview,
  MyBudgetRequests,
  MyIssued,
  MyKeys,
  MyUpdated,
  MyUsage,
  NewBudgetRequest,
  NewKey,
  NewRaise,
  PeopleFound,
  PersonIds,
  Revoked,
  Updated,
  UsageTable,
} from "./types";

const BASE = "/api/v1";

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

async function failure(res: Response): Promise<ApiError> {
  let code = `http_${res.status}`;
  let message = `The portal answered with status ${res.status}.`;
  try {
    const data = (await res.json()) as { error?: { code?: string; message?: string } };
    code = data.error?.code ?? code;
    message = data.error?.message ?? message;
  } catch {}
  return new ApiError(res.status, code, message);
}

async function send(method: string, path: string, body?: unknown, headers: Record<string, string> = {}) {
  const write = method !== "GET";
  const res = await fetch(BASE + path, {
    method,
    credentials: "same-origin",
    headers: {
      Accept: "application/json",
      ...(write ? { "Content-Type": "application/json", "X-Portal-Request": "1" } : {}),
      ...headers,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401) {
    location.assign(loginPath(location));
    throw new ApiError(401, "unauthenticated", "Your session has ended. Signing in again.");
  }
  if (!res.ok) throw await failure(res);
  return res;
}

async function call<T>(method: string, path: string, body?: unknown, headers?: Record<string, string>): Promise<T> {
  const res = await send(method, path, body, headers);
  const text = await res.text();
  return (text ? JSON.parse(text) : null) as T;
}

async function download(res: Response, fallback: string): Promise<{ file: Blob; name: string }> {
  const name = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "")?.[1];
  return { file: await res.blob(), name: name ?? fallback };
}

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

const keyUrl = (name: string) => `/keys/${encodeURIComponent(name)}`;
const at = (path: string, gateway?: string, params: Params = {}) => withQuery(path, { ...params, gateway });

export interface AuditFilter extends Params {
  kind?: string;
  month?: string;
  action?: string;
  actor?: string;
  key?: string;
  gateway?: string;
}

export const api = {
  me: () => call<Me>("GET", "/me"),
  myUsage: (month?: string) => call<MyUsage>("GET", withQuery("/me/usage", { month })),
  myData: async () => download(await send("GET", "/me/export"), "my-data.json"),
  myKeys: () => call<MyKeys>("GET", "/me/keys"),
  rotateMyKey: (gateway: string, name: string, overlapDays: number, reason: string) =>
    call<MyIssued>("POST", at(`/me${keyUrl(name)}/rotate`, gateway), { overlap_days: overlapDays, reason }),
  revokeMyPrevious: (gateway: string, name: string, etag: string, reason: string) =>
    call<MyUpdated>("POST", at(`/me${keyUrl(name)}/revoke-previous`, gateway), { reason }, { "If-Match": etag }),
  revokeMyKey: (gateway: string, name: string, reason: string, confirmName: string) =>
    call<Revoked>("POST", at(`/me${keyUrl(name)}/revoke`, gateway), { reason, confirm_name: confirmName }),
  setMyAlertChannel: (gateway: string, name: string, etag: string, channel: string, reason: string) =>
    call<MyUpdated>("PATCH", at(`/me${keyUrl(name)}`, gateway), { alerts: { channel }, reason }, { "If-Match": etag }),
  gateways: () => call<GatewayList>("GET", "/gateways"),
  keys: (gateway?: string) => call<KeyList>("GET", at("/keys", gateway, { revoked: "true" })),
  key: async (name: string, gateway?: string): Promise<{ detail: KeyDetail; etag: string }> => {
    const res = await send("GET", at(keyUrl(name), gateway, { revoked: "true" }));
    return { detail: (await res.json()) as KeyDetail, etag: res.headers.get("ETag") ?? "" };
  },
  createKey: (input: NewKey, gateway?: string) => call<Issued>("POST", at("/keys", gateway), input),
  updateKey: (name: string, etag: string, patch: KeyPatch, gateway?: string) =>
    call<Updated>("PATCH", at(keyUrl(name), gateway), patch, { "If-Match": etag }),
  rotateKey: (name: string, overlapDays: number, reason: string, gateway?: string) =>
    call<Issued>("POST", at(`${keyUrl(name)}/rotate`, gateway), { overlap_days: overlapDays, reason }),
  revokePrevious: (name: string, etag: string, reason: string, gateway?: string) =>
    call<Updated>("POST", at(`${keyUrl(name)}/revoke-previous`, gateway), { reason }, { "If-Match": etag }),
  unbindOwner: (name: string, etag: string, reason: string, gateway?: string) =>
    call<Updated>("POST", at(`${keyUrl(name)}/owner/unbind`, gateway), { reason }, { "If-Match": etag }),
  revokeKey: (name: string, reason: string, confirmName: string, gateway?: string) =>
    call<Revoked>("POST", at(`${keyUrl(name)}/revoke`, gateway), { reason, confirm_name: confirmName }),
  audit: (filter: AuditFilter) => call<AuditRow[]>("GET", withQuery("/audit", filter)),
  auditCsvUrl: (filter: AuditFilter) => withQuery(`${BASE}/audit.csv`, filter),
  models: (gateway?: string) => call<Model[]>("GET", at("/models", gateway)),
  modelsOverview: (gateway?: string) => call<ModelsOverview>("GET", at("/models/overview", gateway)),
  gateway: (gateway?: string) => call<Gateway>("GET", at("/gateway", gateway)),
  calls: (params: Params) => call<CallList>("GET", withQuery("/calls", params)),
  costSummary: (from: string, to: string, gateway?: string, metadata: Metadata = {}) =>
    call<CostSummary>("GET", withQuery("/costs/summary", { from, to, gateway, ...metadataParams(metadata) })),
  focusPreview: (query: FocusQuery, limit: number) =>
    call<FocusPreview>("GET", focusPreviewPath(query, limit).slice(BASE.length)),
  usage: (params: Params) => call<UsageTable>("GET", withQuery("/usage", params)),
  usageCsvUrl: (params: Params) => withQuery(`${BASE}/usage.csv`, params),
  budgets: (gateway?: string) => call<BudgetPage>("GET", at("/budgets", gateway)),
  setBudgetAmount: (change: AmountChange, gateway?: string) =>
    call<unknown>("PUT", at("/budgets/amounts", gateway), change),
  budgetRequests: (gateway?: string, month?: string) =>
    call<BudgetRequestList>("GET", at("/budget-requests", gateway, { month })),
  declineRequest: (id: number, reason: string, gateway?: string) =>
    call<{ request: BudgetRequest }>("POST", at(`/budget-requests/${id}/decline`, gateway), { reason }),
  raise: (input: NewRaise, idempotencyKey: string, gateway?: string) =>
    call<{ raise: BudgetRaise }>("POST", at("/raises", gateway), input, { "Idempotency-Key": idempotencyKey }),
  myRequests: () => call<MyBudgetRequests>("GET", "/me/budget-requests"),
  requestBudget: (gateway: string, input: NewBudgetRequest) =>
    call<{ request: BudgetRequest }>("POST", at("/me/budget-requests", gateway), input),
  alerts: () => call<AlertList>("GET", "/alerts"),
  testChannel: (name: string) =>
    call<{ alert: AlertEntry }>("POST", `/alerts/channels/${encodeURIComponent(name)}/test`),
  searchPeople: (text: string) => call<PeopleFound>("POST", "/people/search", { text }),
  exportPerson: async (ids: PersonIds, reason: string) =>
    download(await send("POST", "/people/export", { ...ids, reason }), "person-export.json"),
  previewErasure: (ids: PersonIds, actions: ErasureActions) =>
    call<ErasurePreview>("POST", "/erasures", { ...ids, actions, preview: true }),
  startErasure: (ids: PersonIds, actions: ErasureActions, reason: string) =>
    call<{ erasure: Erasure }>("POST", "/erasures", { ...ids, actions, reason }),
  erasures: () => call<{ erasures: Erasure[] }>("GET", "/erasures"),
};
