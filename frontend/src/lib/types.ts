export interface Me {
  name: string;
  admin: boolean;
}

export type KeyStatus = "active" | "budget_used" | "rotating" | "expiring" | "expired" | "foreign";

export interface Generation {
  generation: number;
  expires: string;
  secret: string;
}

export interface Key {
  name: string;
  status: KeyStatus;
  cost_center?: string | null;
  models: string[];
  monthly_budget?: string | null;
  requests_per_minute?: number | null;
  tokens_per_minute?: number | null;
  expires?: string | null;
  generations: Generation[];
  spend_month: string;
  used_percent?: number | null;
  last_call?: string | null;
  managed: boolean;
  purpose?: string | null;
}

export interface KeyLimits {
  max_monthly_budget?: string | null;
  max_lifetime_days: number;
  remove_after_days: number;
  rotation_overlaps: number[];
}

export interface KeyList {
  namespace: string;
  limits: KeyLimits;
  keys: Key[];
}

export interface ModelUsage {
  model: string;
  real_model?: string | null;
  calls: number;
  tokens: number;
  cost: string;
}

export interface Usage {
  spend: string;
  calls: number;
  tokens_in: number;
  tokens_out: number;
  cache_read: number;
  cache_write: number;
  by_model: ModelUsage[];
  last_client?: string | null;
}

export type RevisionAction =
  | "created"
  | "updated"
  | "rotated"
  | "revoked"
  | "expired"
  | "removed"
  | "refused"
  | "failed";
export type RevisionResult = "pending" | "done" | "refused" | "failed";

export interface KeyFields {
  purpose?: string | null;
  models?: string[] | null;
  monthly_budget?: string | null;
  expires?: string | null;
  cost_center?: string | null;
  requests_per_minute?: number | null;
  tokens_per_minute?: number | null;
  generation?: number | null;
  old_key_expires?: string | null;
}

export interface Change {
  before?: KeyFields | null;
  after?: KeyFields | null;
}

export interface Revision {
  name: string;
  revision: number;
  time: string;
  actor: string;
  action: RevisionAction;
  result: RevisionResult;
  change?: Change | null;
  reason?: string | null;
  message?: string | null;
}

export interface KeyDetail {
  key: Key;
  usage: Usage;
  revisions: Revision[];
}

export interface NewKey {
  name: string;
  purpose: string;
  cost_center: string;
  models: string[];
  monthly_budget: string;
  expires: string;
  requests_per_minute?: number;
  tokens_per_minute?: number;
}

export interface KeyPatch {
  purpose?: string;
  models?: string[];
  monthly_budget?: string;
  expires?: string;
  cost_center?: string;
  limits?: { requests_per_minute: number | null; tokens_per_minute: number | null };
  reason: string;
}

export interface Issued {
  key: Key;
  secret: string;
}

export interface Model {
  name: string;
}

export interface Gateway {
  policy: string;
  accepted: boolean;
  message?: string | null;
  gateway: string;
  listener: string;
  selector: string;
  key_entries: number;
  budget_descriptor?: string | null;
  checked_at: string;
  base_url?: string | null;
}

export type CallerKind = "person" | "agent" | "virtual_key" | "machine";

export interface CallerKindCost {
  caller_kind: CallerKind;
  cost: string;
  calls: number;
}

export interface CostSummary {
  from: string;
  to: string;
  currency: string;
  cost: string;
  calls: number;
  tokens: number;
  rows: number;
  by_caller_kind: CallerKindCost[];
  unpriced: number;
  journal_start?: string | null;
}
