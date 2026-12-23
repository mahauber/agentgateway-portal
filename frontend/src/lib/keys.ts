import { addDays, formatDate, formatDayMonth, formatTokens, monthName, nextMonthStart } from "./format";
import { contactLabel, isBound, metadataText } from "./metadata";
import { compareAmounts, formatAmount } from "./money";
import { personName } from "./people";
import type {
  BudgetMode,
  Contact,
  Generation,
  Key,
  KeyFields,
  KeyList,
  KeyStatus,
  Revision,
  RevisionResult,
  SignIn,
  Usage,
} from "./types";

export const NAME_PATTERN = /^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$/;

export function nameError(name: string): string {
  if (name === "") return "A name is required.";
  if (name.length > 42) return "At most 42 characters.";
  if (!NAME_PATTERN.test(name))
    return "Use lowercase letters, digits and dashes; start and end with a letter or digit.";
  return "";
}

export type Tone = "ok" | "warn" | "bad" | "off";

const STATUS: Record<KeyStatus, { label: string; tone: Tone }> = {
  active: { label: "Active", tone: "ok" },
  budget_used: { label: "Budget used", tone: "bad" },
  over_budget: { label: "Over budget", tone: "warn" },
  throttled: { label: "Throttled", tone: "warn" },
  rotating: { label: "Rotating", tone: "warn" },
  expiring: { label: "Expiring", tone: "warn" },
  expired: { label: "Expired", tone: "off" },
  foreign: { label: "Not from portal", tone: "off" },
  revoked: { label: "Revoked", tone: "off" },
  removed: { label: "Removed", tone: "off" },
};

export const STATUSES = Object.keys(STATUS) as KeyStatus[];

export function ended(key: Key): boolean {
  return key.status === "revoked" || key.status === "removed";
}

export function spendSummary(list: KeyList): string {
  if (list.spend_month === null) return "spend not available";
  const total = `spend ${formatAmount(list.spend_month)}`;
  const revoked = list.revoked_spend_month ?? "0";
  return compareAmounts(revoked, "0") > 0 ? `${total}, of it ${formatAmount(revoked)} by revoked keys` : total;
}

export function statusLabel(status: KeyStatus): string {
  return STATUS[status]?.label ?? status;
}

export function statusTone(status: KeyStatus): Tone {
  return STATUS[status]?.tone ?? "off";
}

const RESULT: Record<RevisionResult, { label: string; tone: Tone }> = {
  done: { label: "Done", tone: "ok" },
  pending: { label: "Pending", tone: "warn" },
  refused: { label: "Refused", tone: "bad" },
  failed: { label: "Failed", tone: "bad" },
  unknown: { label: "Outcome unknown", tone: "warn" },
};

export function resultLabel(result: RevisionResult): string {
  return RESULT[result]?.label ?? result;
}

export function resultTone(result: RevisionResult): Tone {
  return RESULT[result]?.tone ?? "off";
}

export type BarLevel = "ok" | "warn" | "bad";

export function barLevel(percent: number | null | undefined): BarLevel {
  const p = percent ?? 0;
  if (p >= 90) return "bad";
  if (p >= 75) return "warn";
  return "ok";
}

export function barWidth(percent: number | null | undefined): number {
  return Math.max(0, Math.min(100, percent ?? 0));
}

export function byGeneration(key: Key): Generation[] {
  return [...key.generations].sort((a, b) => b.generation - a.generation);
}

export function currentGeneration(key: Key): Generation | undefined {
  return byGeneration(key)[0];
}

export function oldGeneration(key: Key): Generation | undefined {
  return byGeneration(key)[1];
}

export function previousKey(key: Key, now: Date): Generation | undefined {
  return byGeneration(key)
    .slice(1)
    .find((g) => Date.parse(g.expires) > now.getTime());
}

export function removalDate(key: Key, removeAfterDays: number): string | null {
  return key.expires ? addDays(new Date(key.expires), removeAfterDays).toISOString() : null;
}

export interface Attention {
  name: string;
  text: string;
  short: string;
}

const MODES: Record<BudgetMode, string> = { hard: "Hard", soft: "Soft", throttle: "Throttle" };

export function modeLabel(mode: BudgetMode | null | undefined): string {
  return MODES[mode ?? "hard"] ?? mode ?? "Hard";
}

function perMinute(n: number | null | undefined): string {
  return `${n ?? "?"} ${n === 1 ? "request" : "requests"} per minute`;
}

export function modeText(mode: BudgetMode | null | undefined, throttle?: number | null): string {
  switch (mode ?? "hard") {
    case "soft":
      return "Soft: warns, never refuses calls";
    case "throttle":
      return `Throttle: ${perMinute(throttle)} once used up`;
    default:
      return "Hard: calls get 429 once used up";
  }
}

export function modeShort(key: Key): string {
  if (key.budget_mode === "soft") return "soft";
  if (key.budget_mode === "throttle") return `then ${key.throttle_requests_per_minute ?? "?"}/min`;
  return "";
}

export function budgetNote(key: Key, now: Date): { text: string; short: string } | null {
  const month = monthName(now);
  const reset = formatDayMonth(nextMonthStart(now).toISOString());
  switch (key.status) {
    case "budget_used":
      return {
        text: `has used its budget for ${month}; calls get 429 until ${reset} or until the budget is raised.`,
        short: "over budget",
      };
    case "throttled":
      return {
        text: `has used its budget for ${month}; calls go on at ${perMinute(key.throttle_requests_per_minute)} until ${reset} or until the budget is raised.`,
        short: "throttled",
      };
    case "over_budget":
      return {
        text: `has spent ${key.used_percent ?? "?"} % of its soft budget for ${month}; calls go on.`,
        short: "over soft budget",
      };
  }
  if (!key.budget_warning || ended(key)) return null;
  const next =
    key.budget_mode === "soft"
      ? "the soft budget never stops calls"
      : key.budget_mode === "throttle"
        ? `at 100 % calls slow down to ${perMinute(key.throttle_requests_per_minute)}`
        : "at 100 % calls get 429";
  return {
    text: `has spent ${key.used_percent ?? key.budget_warning} % of its budget for ${month}; ${next}.`,
    short: `${key.budget_warning} % of budget`,
  };
}

export function rotationNote(key: Key): { text: string; short: string } | null {
  if (!key.rotation_due || !key.rotation_due_at) return null;
  return {
    text: `is due for rotation since ${formatDate(key.rotation_due_at)} (every ${key.rotation_interval_days} days).`,
    short: "rotation due",
  };
}

export function lifetimeNote(key: Key, maxLifetimeDays: number): { text: string; short: string } | null {
  if (!key.beyond_max_lifetime || !key.expires) return null;
  return {
    text: `expires on ${formatDate(key.expires)}, later than the maximum lifetime of ${maxLifetimeDays} days allows.`,
    short: "beyond max lifetime",
  };
}

export function ownerBinding(owner: Contact | null | undefined): string | null {
  if (owner?.kind !== "person") return null;
  if (!isBound(owner)) return "not yet bound";
  return owner.bound_at ? `bound to a sign-in on ${formatDate(owner.bound_at)}` : "bound to a sign-in";
}

export function ownerNote(key: Key): { text: string; short: string } | null {
  if (!key.owner_ambiguous) return null;
  return {
    text: `has an ambiguous owner: more than one person signed in with ${key.owner?.email ?? "its e-mail address"}, so no one owns the key until an admin edits the owner.`,
    short: "owner ambiguous",
  };
}

export function rotationText(key: Key): string {
  if (!key.rotation_interval_days) return "no reminder";
  const every = `every ${key.rotation_interval_days} days`;
  if (!key.rotation_due_at) return every;
  return `${every} · ${key.rotation_due ? "due since" : "next due"} ${formatDate(key.rotation_due_at)}`;
}

export function attention(keys: Key[], now: Date, maxLifetimeDays = 0): Attention[] {
  const items: Attention[] = [];
  for (const key of keys) {
    const rotation = rotationNote(key);
    if (rotation) items.push({ name: key.name, ...rotation });
    const lifetime = lifetimeNote(key, maxLifetimeDays);
    if (lifetime) items.push({ name: key.name, ...lifetime });
    const owner = ownerNote(key);
    if (owner) items.push({ name: key.name, ...owner });
    const note =
      key.status === "budget_used" || key.status === "throttled" || key.status === "over_budget"
        ? budgetNote(key, now)
        : null;
    if (note) {
      items.push({ name: key.name, ...note });
    } else if (key.status === "rotating") {
      const old = oldGeneration(key);
      items.push({
        name: key.name,
        text: old ? `is being rotated; the old key stops working on ${formatDate(old.expires)}.` : "is being rotated.",
        short: "rotating",
      });
    } else if (key.status === "expiring" && key.expires) {
      items.push({ name: key.name, text: `expires on ${formatDate(key.expires)}.`, short: "expiring" });
    } else if (key.status === "foreign" || !key.managed) {
      items.push({
        name: key.name,
        text: "was not created in the portal. It works at the gateway, but has no revisions.",
        short: "not from portal",
      });
    } else {
      const warning = budgetNote(key, now);
      if (warning) items.push({ name: key.name, ...warning });
    }
  }
  return items;
}

export interface KeyFilter {
  status: string;
  costCenter: string;
  model: string;
  search: string;
  revoked: boolean;
}

export function filterKeys(keys: Key[], f: KeyFilter): Key[] {
  const search = f.search.trim().toLowerCase();
  return keys.filter(
    (k) =>
      (f.revoked || !ended(k)) &&
      (!f.status || k.status === f.status) &&
      (!f.costCenter || k.cost_center === f.costCenter) &&
      (!f.model || k.models.includes(f.model)) &&
      (!search ||
        k.name.includes(search) ||
        (k.purpose ?? "").toLowerCase().includes(search) ||
        (k.created_by ?? "").toLowerCase().includes(search) ||
        [k.owner?.name, k.owner?.email, k.owner?.group, k.owner?.subject].some((v) =>
          (v ?? "").toLowerCase().includes(search),
        )),
  );
}

export function spendKnown(key: Key): boolean {
  return key.spend_month !== null || !key.managed;
}

export function distinct(values: (string | null | undefined)[]): string[] {
  return [...new Set(values.filter((v): v is string => !!v))].sort();
}

export type Segment = string | { code: string };

export interface Described {
  title: string;
  detail: Segment[];
}

function joinSegments(parts: Segment[][], separator: string): Segment[] {
  const out: Segment[] = [];
  parts.forEach((part, i) => {
    if (i > 0) out.push(separator);
    out.push(...part);
  });
  return out;
}

function codes(values: string[], separator = ", "): Segment[] {
  return joinSegments(
    values.map((v) => [{ code: v }]),
    separator,
  );
}

function limitText(value: number | null | undefined): string {
  return value === null || value === undefined ? "none" : String(value);
}

function summary(fields: KeyFields): Segment[] {
  const parts: Segment[][] = [];
  if (fields.models?.length) parts.push(codes(fields.models));
  if (fields.monthly_budget) parts.push([formatAmount(fields.monthly_budget)]);
  if (fields.budget_mode && fields.budget_mode !== "hard")
    parts.push([modeText(fields.budget_mode, fields.throttle_requests_per_minute)]);
  if (fields.expires) parts.push([`until ${formatDate(fields.expires)}`]);
  if (fields.rotation_interval_days) parts.push([`rotation every ${fields.rotation_interval_days} days`]);
  return joinSegments(parts, " · ");
}

type Field = keyof KeyFields;

const SAME = (a: unknown, b: unknown) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

function changedFields(before: KeyFields, after: KeyFields): Field[] {
  const fields: Field[] = [
    "monthly_budget",
    "budget_mode",
    "throttle_requests_per_minute",
    "models",
    "expires",
    "cost_center",
    "purpose",
    "requests_per_minute",
    "tokens_per_minute",
    "rotation_interval_days",
    "owner",
    "metadata",
    "alerts",
  ];
  return fields.filter(
    (f) => (f in after || (f === "alerts" && f in before)) && !SAME(before[f] ?? null, after[f] ?? null),
  );
}

function alertsText(alerts: KeyFields["alerts"]): string {
  if (!alerts?.channel) return "none";
  return alerts.budget_thresholds?.length
    ? `${alerts.channel} at ${alerts.budget_thresholds.join(", ")} %`
    : alerts.channel;
}

function modelChange(before: string[], after: string[]): Segment[] {
  const added = after.filter((m) => !before.includes(m));
  const removed = before.filter((m) => !after.includes(m));
  const parts: Segment[][] = [];
  if (added.length) parts.push(["+ ", ...codes(added, " ")]);
  if (removed.length) parts.push(["− ", ...codes(removed, " ")]);
  return joinSegments(parts, " ");
}

function fieldChange(field: Field, before: KeyFields, after: KeyFields): Described {
  switch (field) {
    case "monthly_budget": {
      const from = before.monthly_budget ?? "0";
      const to = after.monthly_budget ?? "0";
      const raised = compareAmounts(to, from) > 0;
      return {
        title: raised ? "Budget raised" : "Budget lowered",
        detail: [`${formatAmount(before.monthly_budget)} → ${formatAmount(after.monthly_budget)}`],
      };
    }
    case "models": {
      const b = before.models ?? [];
      const a = after.models ?? [];
      const added = a.filter((m) => !b.includes(m));
      const removed = b.filter((m) => !a.includes(m));
      const title =
        added.length === 1 && !removed.length
          ? "Model added"
          : removed.length === 1 && !added.length
            ? "Model removed"
            : "Models changed";
      return { title, detail: modelChange(b, a) };
    }
    case "expires":
      return {
        title: "Expiry changed",
        detail: [
          `${before.expires ? formatDate(before.expires) : "none"} → ${after.expires ? formatDate(after.expires) : "none"}`,
        ],
      };
    case "budget_mode":
      return {
        title: "Budget mode changed",
        detail: [`${modeLabel(before.budget_mode)} → ${modeLabel(after.budget_mode)}`],
      };
    case "throttle_requests_per_minute":
      return {
        title: "Throttle changed",
        detail: [
          `throttle requests per minute ${limitText(before.throttle_requests_per_minute)} → ${limitText(after.throttle_requests_per_minute)}`,
        ],
      };
    case "cost_center":
      return { title: "Cost centre changed", detail: [`${before.cost_center ?? "–"} → ${after.cost_center ?? "–"}`] };
    case "purpose":
      return { title: "Purpose changed", detail: [] };
    case "rotation_interval_days":
      return {
        title: "Rotation reminder changed",
        detail: [`${intervalText(before.rotation_interval_days)} → ${intervalText(after.rotation_interval_days)}`],
      };
    case "owner":
      return { title: "Owner changed", detail: [`${contactLabel(before.owner)} → ${contactLabel(after.owner)}`] };
    case "metadata":
      return {
        title: "Metadata changed",
        detail: [`${metadataText(before.metadata) || "none"} → ${metadataText(after.metadata) || "none"}`],
      };
    case "alerts":
      return { title: "Alerts changed", detail: [`${alertsText(before.alerts)} → ${alertsText(after.alerts)}`] };
    case "requests_per_minute":
      return {
        title: "Limits changed",
        detail: [
          `requests per minute ${limitText(before.requests_per_minute)} → ${limitText(after.requests_per_minute)}`,
        ],
      };
    default:
      return {
        title: "Limits changed",
        detail: [`tokens per minute ${limitText(before.tokens_per_minute)} → ${limitText(after.tokens_per_minute)}`],
      };
  }
}

function signInText(signIn: SignIn | undefined): string {
  if (!signIn) return "?";
  return signIn.name ? `${signIn.name} (${signIn.subject})` : signIn.subject;
}

function intervalText(days: number | null | undefined): string {
  return days ? `every ${days} days` : "none";
}

const ACTIONS: Record<string, string> = {
  created: "Created",
  updated: "Updated",
  rotated: "Rotated",
  previous_revoked: "Previous key revoked",
  rotation_due: "Rotation due",
  owner_bound: "Owner bound",
  owner_unbound: "Owner unbound",
  owner_ambiguous: "Owner ambiguous",
  revoked: "Revoked",
  expired: "Expired",
  removed: "Removed",
  refused: "Refused",
  failed: "Failed",
  amount_set: "Amount set",
  amount_removed: "Amount removed",
  budget_requested: "More budget requested",
  request_declined: "Request declined",
  budget_raised: "Budget raised",
  budget_carried_over: "Use carried over",
};

const BUDGET_ACTIONS = [
  "amount_set",
  "amount_removed",
  "budget_requested",
  "request_declined",
  "budget_raised",
  "budget_carried_over",
];

export const AUDIT_ACTIONS = Object.keys(ACTIONS).filter((a) => !BUDGET_ACTIONS.includes(a));

export function actionLabel(action: string): string {
  return ACTIONS[action] ?? action;
}

export function describe(rev: Revision): Described {
  const before = rev.change?.before ?? {};
  const after = rev.change?.after ?? {};
  switch (rev.action) {
    case "created":
      return { title: "Created", detail: summary(after) };
    case "updated": {
      const fields = changedFields(before, after);
      if (fields.length === 1) return fieldChange(fields[0], before, after);
      const changes = fields.map((f) => fieldChange(f, before, after));
      return {
        title: "Updated",
        detail: joinSegments(
          changes.map((c) => (c.detail.length ? c.detail : [c.title.replace(/ changed$/, "").toLowerCase()])),
          " · ",
        ),
      };
    }
    case "rotated": {
      const until = after.old_key_expires;
      const overlap = until && Date.parse(until) > Date.parse(rev.time);
      return {
        title: "Rotated",
        detail: [overlap ? `old key valid until ${formatDate(until)}` : "old key off at once"],
      };
    }
    case "previous_revoked": {
      const until = before.old_key_expires;
      return {
        title: "Previous key revoked",
        detail: [until ? `old key off, was valid until ${formatDate(until)}` : "old key off"],
      };
    }
    case "rotation_due":
      return {
        title: "Rotation due",
        detail: [
          [
            after.generation ? `generation ${after.generation}` : "",
            after.rotation_interval_days ? `every ${after.rotation_interval_days} days` : "",
          ]
            .filter(Boolean)
            .join(", "),
        ].filter(Boolean),
      };
    case "owner_bound":
      return {
        title: "Owner bound",
        detail: after.owner
          ? [`${contactLabel(after.owner)} to the sign-in of ${signInText(after.sign_ins?.[0])}`]
          : [],
      };
    case "owner_unbound":
      return {
        title: "Owner unbound",
        detail: before.owner ? [`${contactLabel(before.owner)} matches by e-mail address again`] : [],
      };
    case "owner_ambiguous":
      return {
        title: "Owner ambiguous",
        detail: after.owner
          ? [
              `${after.owner.email ?? contactLabel(after.owner)} signed in as ${(after.sign_ins ?? []).map(signInText).join(", ")}`,
            ]
          : [],
      };
    case "removed":
      return {
        title: before.generation ? "Old key removed" : "Removed",
        detail: before.generation ? [`generation ${before.generation}`] : [],
      };
    default:
      return { title: actionLabel(rev.action), detail: [] };
  }
}

export function issuedAt(revisions: Revision[]): string | null {
  const issued = revisions
    .filter((r) => (r.action === "created" || r.action === "rotated") && r.result === "done")
    .sort((a, b) => b.revision - a.revision);
  return issued[0]?.time ?? null;
}

export function createdBy(revisions: Revision[]): Revision | null {
  return revisions.find((r) => r.action === "created" && r.result === "done") ?? null;
}

export function actorName(row: { actor: string }): string {
  return personName(row.actor) || "name removed";
}

export function repeats(rev: Revision): number {
  return Math.max(rev.count ?? 1, 1);
}

export function maskSecret(secret: string): string {
  return secret.length > 12 ? `${secret.slice(0, 7)}…${secret.slice(-3)}` : "…";
}

type TokenCounts = Pick<Usage, "tokens_in" | "tokens_out" | "cache_read" | "cache_write">;

export function tokenTotal(usage: TokenCounts): number {
  return usage.tokens_in + usage.tokens_out;
}

export function tokenParts(usage: TokenCounts): string {
  const cached = usage.cache_read + usage.cache_write;
  const parts: [string, number][] = [
    [cached > 0 ? "uncached input" : "input", Math.max(usage.tokens_in - cached, 0)],
    ["output", usage.tokens_out],
    ["cache read", usage.cache_read],
    ["cache write", usage.cache_write],
  ];
  return parts
    .filter(([, n]) => n > 0)
    .map(([label, n]) => `${label} ${formatTokens(n)}`)
    .join(" · ");
}
