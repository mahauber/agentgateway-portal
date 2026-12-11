import { completeLines, type FocusQuery, focusPath, parseCsv } from "./focus";
import { type Params, withQuery } from "./links";
import type {
  CostSummary,
  Gateway,
  Issued,
  KeyDetail,
  KeyList,
  KeyPatch,
  Me,
  Model,
  NewKey,
  Revision,
  Revoked,
  Updated,
} from "./types";

const BASE = "/api/v1";
export const LOGIN_PATH = "/auth/login";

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
    location.assign(LOGIN_PATH);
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

export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

const keyUrl = (name: string) => `/keys/${encodeURIComponent(name)}`;

export interface AuditFilter extends Params {
  month?: string;
  action?: string;
  actor?: string;
  key?: string;
}

export const api = {
  me: () => call<Me>("GET", "/me"),
  keys: () => call<KeyList>("GET", "/keys"),
  key: async (name: string): Promise<{ detail: KeyDetail; etag: string }> => {
    const res = await send("GET", keyUrl(name));
    return { detail: (await res.json()) as KeyDetail, etag: res.headers.get("ETag") ?? "" };
  },
  createKey: (input: NewKey) => call<Issued>("POST", "/keys", input),
  updateKey: (name: string, etag: string, patch: KeyPatch) =>
    call<Updated>("PATCH", keyUrl(name), patch, { "If-Match": etag }),
  rotateKey: (name: string, overlapDays: number, reason: string) =>
    call<Issued>("POST", `${keyUrl(name)}/rotate`, { overlap_days: overlapDays, reason }),
  revokeKey: (name: string, reason: string, confirmName: string) =>
    call<Revoked>("POST", `${keyUrl(name)}/revoke`, { reason, confirm_name: confirmName }),
  audit: (filter: AuditFilter) => call<Revision[]>("GET", withQuery("/audit", filter)),
  auditCsvUrl: (filter: AuditFilter) => withQuery(`${BASE}/audit.csv`, filter),
  models: () => call<Model[]>("GET", "/models"),
  gateway: () => call<Gateway>("GET", "/gateway"),
  costSummary: (from: string, to: string) => call<CostSummary>("GET", withQuery("/costs/summary", { from, to })),
  focusPreview: async (query: FocusQuery, rows: number): Promise<string[][]> => {
    const res = await send("GET", focusPath({ ...query, format: "csv" }).slice(BASE.length));
    const reader = res.body?.getReader();
    if (!reader) return parseCsv(await res.text()).slice(0, rows + 1);
    const decoder = new TextDecoder();
    let text = "";
    for (;;) {
      const { done, value } = await reader.read();
      if (value) text += decoder.decode(value, { stream: !done });
      const head = completeLines(text, rows + 1);
      if (head !== null) {
        await reader.cancel();
        return parseCsv(head);
      }
      if (done) return parseCsv(text);
    }
  },
};
