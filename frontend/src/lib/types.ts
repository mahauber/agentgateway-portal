export type ContactKind = "person" | "group" | "subject";

export interface Contact {
  kind: ContactKind;
  email?: string;
  group?: string;
  subject?: string;
  issuer?: string;
  name?: string;
  bound_at?: string;
  ambiguous_since?: string;
}

export type Metadata = Record<string, string>;

export interface KeyAlerts {
  channel: string;
  budget_thresholds?: number[] | null;
}

export type AlertRule =
  | "budget"
  | "expiry"
  | "rotation_overlap"
  | "rotation_due"
  | "price_loss"
  | "organisation_budget"
  | "cost_center_budget"
  | "model_budget"
  | "budget_request"
  | "test";

export type ChannelType = "webhook" | "slack" | "teams" | "email";

export interface AlertChannel {
  name: string;
  type: ChannelType;
  admin: boolean;
}

export interface AlertEntry {
  id: number;
  rule: AlertRule;
  gateway: string | null;
  key: string | null;
  model: string | null;
  real_model: string | null;
  budget: string | null;
  value: string | null;
  request_id: number | null;
  threshold: number | null;
  month: string;
  channel: string;
  status: "sent" | "failed";
  attempts: number;
  error: string | null;
  message: string;
  first_at: string;
  last_at: string;
}

export interface AlertList {
  channels: AlertChannel[];
  alerts: AlertEntry[];
}

export type Role = "admin" | "reader" | "cost_reader";

export interface Me {
  name: string;
  admin: boolean;
  roles: Role[];
  contact?: Contact;
  currency: string;
}

export type KeyStatus =
  | "active"
  | "budget_used"
  | "over_budget"
  | "throttled"
  | "rotating"
  | "expiring"
  | "expired"
  | "foreign"
  | "revoked"
  | "removed";

export type BudgetMode = "hard" | "soft" | "throttle";

export interface Generation {
  generation: number;
  expires: string;
  secret: string;
}

export interface Key {
  name: string;
  status: KeyStatus;
  owner?: Contact | null;
  owner_ambiguous?: boolean;
  metadata?: Metadata;
  alerts?: KeyAlerts | null;
  cost_center?: string | null;
  models: string[];
  monthly_budget?: string | null;
  budget_mode: BudgetMode;
  throttle_requests_per_minute?: number | null;
  budget_warning: number | null;
  requests_per_minute?: number | null;
  tokens_per_minute?: number | null;
  expires?: string | null;
  beyond_max_lifetime?: boolean;
  rotation_interval_days?: number | null;
  rotation_due_at?: string | null;
  rotation_due?: boolean;
  generations: Generation[];
  spend_month: string | null;
  credited_month?: string | null;
  used_percent: number | null;
  last_call?: string | null;
  managed: boolean;
  purpose?: string | null;
  issued?: string | null;
  created_by?: string | null;
  resource_version: string;
  revoked_at?: string | null;
}

export interface KeyLimits {
  max_monthly_budget: string | null;
  default_monthly_budget: string;
  max_lifetime_days: number;
  remove_after_days: number;
  rotation_overlaps: number[];
  rotation_intervals: number[];
  budget_modes: BudgetMode[];
  default_throttle_requests_per_minute: number;
  budget_warnings: number[];
  metadata_names?: string[];
  alert_channels?: string[];
  alert_budget_thresholds?: number[];
}

export interface KeyList {
  gateway?: string;
  namespace: string;
  limits: KeyLimits;
  keys: Key[];
  spend_month: string | null;
  revoked_spend_month: string | null;
}

export interface ModelUsage {
  model: string;
  real_model?: string | null;
  calls: number;
  tokens: number;
  cost: string;
  unpriced_calls: number;
}

export interface PriceLoss {
  model: string;
  real_model: string;
  last_priced: string;
  first_unpriced: string;
  unpriced_calls: number;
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
  last_call?: string | null;
  price_losses: PriceLoss[];
}

export interface MyDay {
  day: string;
  calls: number;
  tokens: number;
  cost: string;
  unpriced_calls: number;
  by_model: ModelUsage[];
}

export interface MyUsage {
  month: string;
  months: string[];
  spend: string;
  calls: number;
  unpriced_calls: number;
  tokens_in: number;
  tokens_out: number;
  cache_read: number;
  cache_write: number;
  by_model: ModelUsage[];
  by_day: MyDay[];
  budgets: Budget[];
  budgets_unavailable: boolean;
  person_id_missing: boolean;
}

export interface MyKey {
  gateway: string;
  name: string;
  status: KeyStatus;
  owner: Contact;
  purpose: string;
  cost_center: string;
  models: string[];
  monthly_budget: string | null;
  budget_mode: BudgetMode;
  spend_month: string | null;
  credited_month?: string | null;
  calls_month: number | null;
  used_percent: number | null;
  last_call: string | null;
  expires: string | null;
  rotation_due: boolean;
  rotation_due_at?: string | null;
  managed: boolean;
  alerts: KeyAlerts | null;
  previous_expires: string | null;
  resource_version: string;
}

export interface MyGateway {
  name: string;
  base_url?: string;
  rotation_overlaps: number[];
  alert_channels: string[];
  budgets?: boolean;
}

export interface MyKeys {
  keys: MyKey[];
  gateways: MyGateway[];
}

export interface MyIssued {
  key: MyKey;
  secret: string;
}

export interface MyUpdated {
  key: MyKey;
}

export type RevisionAction =
  | "created"
  | "updated"
  | "rotated"
  | "previous_revoked"
  | "rotation_due"
  | "owner_bound"
  | "owner_unbound"
  | "owner_ambiguous"
  | "revoked"
  | "expired"
  | "removed"
  | "refused"
  | "failed";
export type RevisionResult = "pending" | "done" | "refused" | "failed" | "unknown";

export interface KeyFields {
  owner?: Contact | null;
  metadata?: Metadata | null;
  purpose?: string | null;
  models?: string[] | null;
  monthly_budget?: string | null;
  budget_mode?: BudgetMode | null;
  throttle_requests_per_minute?: number | null;
  expires?: string | null;
  cost_center?: string | null;
  requests_per_minute?: number | null;
  tokens_per_minute?: number | null;
  generation?: number | null;
  old_key_expires?: string | null;
  rotation_interval_days?: number | null;
  rotation_due?: string | null;
  alerts?: KeyAlerts | null;
  sign_ins?: SignIn[] | null;
}

export interface SignIn {
  subject: string;
  issuer: string;
  name?: string;
}

export interface Change {
  before?: KeyFields | null;
  after?: KeyFields | null;
}

export type ActorRole = "admin" | "owner";

export interface Revision {
  kind?: "key";
  name: string;
  revision: number;
  time: string;
  actor: string;
  action: RevisionAction;
  result: RevisionResult;
  change?: Change | null;
  reason?: string | null;
  message?: string | null;
  actor_subject?: string | null;
  actor_issuer?: string | null;
  actor_role?: ActorRole | null;
  count?: number | null;
  last_time?: string | null;
}

export interface BudgetChange {
  dimension: string;
  values: string[];
  month: string;
  amount: string | null;
  previous_amount: string | null;
  target?: "budget" | "key";
  key?: string;
  request_id?: number;
  raise_id?: number;
}

export type BudgetAuditKind = "amount" | "request" | "decline" | "raise" | "carry_over";

export type BudgetAction =
  | "amount_set"
  | "amount_removed"
  | "budget_requested"
  | "request_declined"
  | "budget_raised"
  | "budget_carried_over";

export interface AmountRevision {
  kind: BudgetAuditKind;
  time: string;
  actor: string;
  actor_subject?: string | null;
  actor_issuer?: string | null;
  action: BudgetAction;
  result: "done" | "failed" | "pending" | "unknown";
  reason: string;
  message?: string;
  budget: BudgetChange;
}

export type AuditRow = Revision | AmountRevision;

export type AuditKind = "key" | BudgetAuditKind;

export interface KeyDetail {
  key: Key;
  usage: Usage | null;
  revisions: Revision[];
}

export interface NewKey {
  owner?: Contact;
  metadata?: Metadata;
  alerts?: KeyAlerts;
  name: string;
  purpose: string;
  cost_center: string;
  models: string[];
  monthly_budget: string;
  expires: string;
  requests_per_minute?: number;
  tokens_per_minute?: number;
  budget_mode: BudgetMode;
  throttle_requests_per_minute?: number;
  rotation_interval_days?: number;
}

export interface KeyPatch {
  owner?: Contact;
  metadata?: Metadata;
  alerts?: KeyAlerts;
  purpose?: string;
  models?: string[];
  monthly_budget?: string;
  expires?: string;
  cost_center?: string;
  limits?: { requests_per_minute: number | null; tokens_per_minute: number | null };
  budget_mode?: BudgetMode;
  throttle_requests_per_minute?: number;
  rotation_interval_days?: number;
  reason: string;
}

export interface Issued {
  key: Key;
  secret: string;
}

export interface Shown {
  key: Pick<Key, "models" | "monthly_budget" | "expires">;
  secret: string;
}

export interface Updated {
  key: Key;
}

export interface Revoked {
  name: string;
  revoked: boolean;
}

export interface Model {
  name: string;
  resource: string;
  virtual: boolean;
  accepted: boolean;
}

export interface TokenPrice {
  per_million: string;
  at: string;
  in_input: boolean;
}

export interface ModelPrice {
  upstream_model: string;
  last_call: string;
  last_state: "priced" | "unsplit" | "unpriced";
  input: TokenPrice | null;
  output: TokenPrice | null;
  cache_read: TokenPrice | null;
  cache_write: TokenPrice | null;
}

export interface RoutingTarget {
  model: string;
  resource: string;
  priority: number | null;
  weight: number | null;
  when: string;
}

export interface Routing {
  kind: "failover" | "weighted" | "conditional" | "callout";
  targets: RoutingTarget[];
}

export interface ListenerModel {
  name: string;
  resource: string;
  on_listener: boolean;
  internal: boolean;
  pattern: boolean;
  accepted: boolean;
  problems: string[];
  provider: string;
  host: string;
  upstream_model: string;
  upstream_computed: boolean;
  routing: Routing | null;
  calls: "seen" | "none" | "unclear" | "unknown" | null;
  prices: ModelPrice[];
}

export interface ModelsOverview {
  since: string;
  prices_available: boolean;
  models: ListenerModel[];
}

export interface Condition {
  type: string;
  status: string;
  reason: string;
  message: string;
  last_transition_time: string;
}

export interface Ancestor {
  kind: string;
  namespace: string;
  name: string;
  section_name?: string;
  controller: string;
  conditions: Condition[];
}

export interface Gateway {
  policy: string;
  found: boolean;
  accepted: boolean;
  attached: boolean;
  selector_matches: boolean;
  message?: string | null;
  gateway: string;
  listener: string;
  selector: string;
  key_entries: number;
  budget_descriptor?: string | null;
  checked_at: string;
  base_url?: string | null;
  ancestors: Ancestor[];
  warnings?: string[];
  budget_mode_warnings?: string[];
  intake_warning?: string;
  token_reference_warnings?: string[];
}

export interface GatewayInfo {
  name: string;
  display_name: string;
  default: boolean;
  budgets?: boolean;
}

export interface GatewayList {
  gateways: GatewayInfo[];
}

export type CallerKind = "person" | "agent" | "virtual_key" | "machine";

export interface CallerKindCost {
  caller_kind: CallerKind;
  cost: string;
  calls: number;
}

export interface GatewayCost {
  gateway: string;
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
  by_gateway?: GatewayCost[];
  unpriced: number;
  unpriced_calls: number;
  journal_start?: string | null;
  price_losses: PriceLoss[];
}

export type FocusRecord = Record<string, unknown>;

export interface FocusPreview {
  version: string;
  rows: FocusRecord[];
}

export interface CallTokens {
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}

export interface CallCosts {
  input: string;
  output: string;
  cache_read: string;
  cache_write: string;
}

export interface Call {
  type: string;
  time: string;
  request_id: string;
  trace_id: string | null;
  trace_url: string | null;
  caller_kind: CallerKind;
  caller: string;
  cost_center: string;
  client: string;
  gateway: string;
  status: number | null;
  duration_ms: number | null;
  model: string;
  real_model: string;
  tokens: CallTokens;
  cost: string;
  cost_by_direction: CallCosts | null;
  unpriced: boolean;
  metadata?: Metadata;
}

export interface CallList {
  from: string;
  to: string;
  kept_from: string;
  calls: Call[];
  next_cursor: string | null;
}

export type UsageBy = "person" | "machine" | "cost_center" | "key" | "agent" | "model";

export type UsageMeasure = "cost" | "tokens" | "requests";

export interface UsageBudget {
  used: string;
  limit: string;
  percent: number;
}

export interface UsageRow {
  id: string;
  gateway: string | null;
  name: string | null;
  cost: string;
  tokens: number;
  requests: number;
  previous_cost: string;
  top_model: string | null;
  last_call: string | null;
  budget: UsageBudget | null;
  budgets: Budget[];
}

export interface UsageTotal {
  rows: number;
  cost: string;
  tokens: number;
  requests: number;
}

export interface UsageTable {
  by: UsageBy;
  from: string;
  to: string;
  previous_from: string;
  previous_to: string;
  total: UsageTotal;
  rows: UsageRow[];
  next_cursor: string | null;
  organisation: Budget[];
  budgets: Budget[];
  shared_budgets: Budget[];
  budgets_unavailable: boolean;
}

export interface BudgetEntryValue {
  name: string;
  label: string;
  field: BudgetField;
  value: string;
}

export interface Budget {
  gateway: string;
  dimension: string;
  entries: BudgetEntryValue[];
  amount: string;
  used: string;
  remaining: string;
  percent: number;
  used_up: boolean;
  carried?: string;
}

export type BudgetField = "caller" | "cost_center" | "model" | "tier" | "organisation" | "";

export interface BudgetEntry {
  name: string;
  label: string;
  field: BudgetField;
}

export interface BudgetDimension {
  id: string;
  entries: BudgetEntry[];
  policies: string[];
  max_values: number;
  per_person: boolean;
  organisation: boolean;
  alerts: BudgetAlerts | null;
}

export interface BudgetAlerts {
  channel: string | null;
  thresholds: number[];
}

export type AmountSource = "portal" | "default";

export type AmountState = "saved" | "active" | "not_confirmed" | "not_applied";

export interface BudgetAmount {
  dimension: string;
  values: string[];
  amount: string;
  source: AmountSource;
  git_amount: string | null;
  state: AmountState;
  message?: string;
  detail?: string;
  confirmed_at: string | null;
  used: string | null;
}

export interface BudgetPage {
  gateway: string;
  portal_managed: boolean;
  units_per_currency_unit: number;
  max_amount: string;
  domain: string;
  writable: boolean;
  warnings: string[];
  error?: string;
  rendered_at: string | null;
  dimensions: BudgetDimension[];
  amounts: BudgetAmount[];
  used_unavailable: boolean;
}

export interface AmountChange {
  dimension: string;
  values: string[];
  amount: string | null;
  seen: string | null;
  reason: string;
}

export interface RaiseTarget {
  kind: "budget" | "key";
  dimension?: string;
  values?: string[];
  key?: string;
  entries?: BudgetEntryValue[];
}

export interface RequestActor {
  name: string;
  subject?: string;
}

export type RaiseState = "pending" | "applied" | "failed" | "unknown";

export interface BudgetRaise {
  id: number;
  gateway: string;
  month: string;
  created: string;
  actor: RequestActor;
  target: RaiseTarget;
  requested: string;
  amount: string;
  counter: string;
  capped: boolean;
  reason: string;
  request_id: number | null;
  state: RaiseState;
  error?: string;
  remaining: string | null;
  used_up: boolean | null;
  done_at: string | null;
}

export type RequestState = "open" | "granted" | "declined" | "expired";

export interface BudgetRequest {
  id: number;
  gateway: string;
  month: string;
  created: string;
  requester: RequestActor;
  target: RaiseTarget;
  amount: string;
  reason: string;
  state: RequestState;
  pending: boolean;
  decided_at: string | null;
  decided_by: RequestActor | null;
  decision: string;
  granted: string | null;
  raise: BudgetRaise | null;
}

export interface BudgetRequestList {
  gateway: string;
  month: string;
  months: string[];
  open: number;
  requests: BudgetRequest[];
  truncated?: boolean;
}

export interface MyBudgetRequests {
  requests: BudgetRequest[];
  truncated?: boolean;
}

export interface NewBudgetRequest {
  target: RaiseTarget;
  amount: string;
  reason: string;
}

export interface NewRaise {
  target?: RaiseTarget;
  amount?: string;
  reason: string;
  request_id?: number;
}

export interface PersonSignIn {
  subject: string;
  issuer: string;
}

export interface PersonIds {
  journal_ids: string[];
  sign_ins: PersonSignIn[];
  emails: string[];
  names: string[];
}

export interface FoundJournalId {
  id: string;
  name: string;
  first_month: string;
  last_month: string;
  calls: number;
}

export interface FoundSignIn extends PersonSignIn {
  name: string;
  email: string;
  journal_id: string;
}

export interface FoundOwner {
  kind: ContactKind;
  email?: string;
  subject?: string;
  issuer?: string;
  name?: string;
  names?: string[];
  keys: string[];
}

export interface PeopleFound {
  journal_ids: FoundJournalId[];
  sign_ins: FoundSignIn[];
  owners: FoundOwner[];
  truncated: boolean;
}

export type ErasureActions = "keep" | "replace";

export type ErasureCounts = Record<string, number>;

export interface ErasureBlocker {
  code: "working_key" | "open_request";
  gateway: string;
  key?: string;
  request?: number;
}

export interface ErasurePreview {
  counts: ErasureCounts;
  left: ErasureCounts;
  blocked: ErasureBlocker[];
  unknown: Omit<PersonIds, "names">;
  by_address: { gateway: string; key: string }[];
  names: NamedId[];
}

export interface NamedId {
  kind: "journal_id" | "sign_in" | "email";
  id: string;
  issuer?: string;
  names: string[];
}

export interface Erasure {
  id: number;
  created: string;
  by: { name: string; subject: string };
  reason: string;
  state: "open" | "done" | "failed";
  actions: ErasureActions;
  erased_id?: string;
  counts: ErasureCounts;
  left: ErasureCounts;
  passes: number;
  first_pass_at: string | null;
  last_pass_at: string | null;
  next_pass_at: string | null;
  done_at: string | null;
  errors: ErasureCounts;
}
