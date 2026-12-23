import { formatCount } from "./format";
import type { Tone } from "./keys";
import type {
  Erasure,
  ErasureBlocker,
  ErasureCounts,
  FoundJournalId,
  FoundOwner,
  FoundSignIn,
  NamedId,
  PeopleFound,
  PersonIds,
  PersonSignIn,
} from "./types";

export const MIN_SEARCH = 2;
export const MAX_SEARCH = 254;
export const CONFIRM_WORD = "erase";

const ERASED = "erased";
const RANDOM_ID = /^erased-[0-9a-f]{32}$/;
export const ERASED_PERSON = "Erased person";

export function isErased(id: string | undefined): boolean {
  return id === ERASED || RANDOM_ID.test(id ?? "");
}

export function personName(name: string): string {
  return isErased(name) ? ERASED_PERSON : name;
}

export type IdKind = "journal_id" | "sign_in" | "email";

export interface Candidate {
  kind: IdKind;
  value: string;
  issuer: string;
  names: string[];
  detail: string;
}

export interface Group {
  names: string[];
  candidates: Candidate[];
}

const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

function distinctNames(names: (string | undefined)[]): string[] {
  const out: string[] = [];
  for (const name of names) if (name && !out.some((n) => same(n, name))) out.push(name);
  return out;
}

export function candidateKey(c: Pick<Candidate, "kind" | "value" | "issuer">): string {
  return JSON.stringify([c.kind, c.kind === "email" ? c.value.toLowerCase() : c.value, c.issuer]);
}

function journalCandidate(j: FoundJournalId): Candidate {
  const months = j.first_month === j.last_month ? j.first_month : `${j.first_month} to ${j.last_month}`;
  return {
    kind: "journal_id",
    value: j.id,
    issuer: "",
    names: distinctNames([j.name]),
    detail: `${formatCount(j.calls)} ${j.calls === 1 ? "call" : "calls"} · ${months}${j.name ? "" : " · no name recorded with them"}`,
  };
}

function keyList(keys: string[]): string {
  const shown = keys.slice(0, 3).map((k) => k.replace(/^default\//, ""));
  return `${shown.join(", ")}${keys.length > 3 ? ` and ${keys.length - 3} more` : ""}`;
}

function signInCandidates(signIns: FoundSignIn[], owners: FoundOwner[]): Candidate[] {
  const out = new Map<string, Candidate>();
  const at = (subject: string, issuer: string) => {
    const c: Candidate = { kind: "sign_in", value: subject, issuer, names: [], detail: "" };
    const key = candidateKey(c);
    if (!out.has(key)) out.set(key, c);
    return out.get(key) as Candidate;
  };
  for (const s of signIns) {
    const c = at(s.subject, s.issuer);
    c.names = distinctNames([...c.names, s.name]);
  }
  for (const o of owners) {
    if (!o.subject || !o.issuer) continue;
    const c = at(o.subject, o.issuer);
    c.names = distinctNames([...c.names, ...(o.names ?? [o.name])]);
    c.detail = `owns or owned ${keyList(o.keys)}`;
  }
  return [...out.values()];
}

function emailCandidates(signIns: FoundSignIn[], owners: FoundOwner[]): Candidate[] {
  const out: Candidate[] = [];
  const at = (email: string) => {
    const known = out.find((c) => same(c.value, email));
    if (known) return known;
    const c: Candidate = { kind: "email", value: email, issuer: "", names: [], detail: "" };
    out.push(c);
    return c;
  };
  for (const s of signIns) if (s.email) at(s.email).detail = "of a sign-in";
  for (const o of owners) {
    if (!o.email) continue;
    const c = at(o.email);
    if (o.kind === "person") c.names = distinctNames([...c.names, ...(o.names ?? [o.name])]);
    const role = o.kind === "group" ? "contact of the group of" : "owner of";
    c.detail = [c.detail, `${role} ${keyList(o.keys)}`].filter(Boolean).join(" · ");
  }
  return out;
}

export function groupFound(found: PeopleFound): Group[] {
  const candidates = [
    ...found.journal_ids.map(journalCandidate),
    ...signInCandidates(found.sign_ins, found.owners),
    ...emailCandidates(found.sign_ins, found.owners),
  ];
  const parent = candidates.map((_, i) => i);
  const root = (i: number): number => (parent[i] === i ? i : root(parent[i]));
  const find = (kind: IdKind, value: string, issuer = "") => {
    const key = candidateKey({ kind, value, issuer });
    return candidates.findIndex((c) => candidateKey(c) === key);
  };
  const join = (a: number, b: number) => {
    if (a >= 0 && b >= 0) parent[Math.max(root(a), root(b))] = Math.min(root(a), root(b));
  };
  for (const s of found.sign_ins) {
    const at = find("sign_in", s.subject, s.issuer);
    join(at, find("journal_id", s.journal_id || s.subject));
    if (s.email) join(at, find("email", s.email));
  }
  for (const o of found.owners) {
    if (o.subject && o.issuer && o.email) join(find("sign_in", o.subject, o.issuer), find("email", o.email));
  }
  const groups = new Map<number, Group>();
  candidates.forEach((c, i) => {
    const group = groups.get(root(i)) ?? { names: [], candidates: [] };
    group.candidates.push(c);
    group.names = distinctNames([...group.names, ...c.names]);
    groups.set(root(i), group);
  });
  return [...groups.values()];
}

export function sharesName(group: Group, groups: Group[]): boolean {
  return groups.some((g) => g !== group && g.names.some((n) => group.names.some((m) => nameKey(n) === nameKey(m))));
}

export function noIds(): PersonIds {
  return { journal_ids: [], sign_ins: [], emails: [], names: [] };
}

export function isEmpty(ids: PersonIds): boolean {
  return ids.journal_ids.length + ids.sign_ins.length + ids.emails.length === 0;
}

type IdRef = Pick<Candidate, "kind" | "value" | "issuer">;

const isSignIn = (ref: IdRef) => (s: PersonSignIn) => s.subject === ref.value && s.issuer === ref.issuer;

export function holds(ids: PersonIds, ref: IdRef): boolean {
  if (ref.kind === "journal_id") return ids.journal_ids.includes(ref.value);
  if (ref.kind === "sign_in") return ids.sign_ins.some(isSignIn(ref));
  return ids.emails.some((e) => same(e, ref.value));
}

export function withId(ids: PersonIds, ref: IdRef): PersonIds {
  if (holds(ids, ref)) return ids;
  if (ref.kind === "journal_id") return { ...ids, journal_ids: [...ids.journal_ids, ref.value] };
  if (ref.kind === "sign_in")
    return { ...ids, sign_ins: [...ids.sign_ins, { subject: ref.value, issuer: ref.issuer }] };
  return { ...ids, emails: [...ids.emails, ref.value] };
}

export function withoutId(ids: PersonIds, ref: IdRef): PersonIds {
  if (ref.kind === "journal_id") return { ...ids, journal_ids: ids.journal_ids.filter((id) => id !== ref.value) };
  if (ref.kind === "sign_in") return { ...ids, sign_ins: ids.sign_ins.filter((s) => !isSignIn(ref)(s)) };
  return { ...ids, emails: ids.emails.filter((e) => !same(e, ref.value)) };
}

export function hasName(ids: PersonIds, name: string): boolean {
  return ids.names.some((n) => same(n, name));
}

export function withName(ids: PersonIds, name: string): PersonIds {
  return hasName(ids, name) ? ids : { ...ids, names: [...ids.names, name] };
}

export function withoutName(ids: PersonIds, name: string): PersonIds {
  return { ...ids, names: ids.names.filter((n) => !same(n, name)) };
}

export function refsOf(ids: PersonIds): IdRef[] {
  return [
    ...ids.journal_ids.map((value) => ({ kind: "journal_id" as const, value, issuer: "" })),
    ...ids.sign_ins.map((s) => ({ kind: "sign_in" as const, value: s.subject, issuer: s.issuer })),
    ...ids.emails.map((value) => ({ kind: "email" as const, value, issuer: "" })),
  ];
}

export function leaveOut(ids: PersonIds, unknown: PersonIds): PersonIds {
  return refsOf(unknown).reduce(withoutId, ids);
}

export function namesById(list: NamedId[]): Map<string, string[]> {
  return new Map(list.map((n) => [candidateKey({ kind: n.kind, value: n.id, issuer: n.issuer ?? "" }), n.names]));
}

function wordsOf(text: string): string[] {
  return text
    .toLowerCase()
    .split(/[^\p{L}\p{N}\-_.'’@]+/u)
    .map((w) => w.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, ""))
    .filter(Boolean);
}

const sortedWords = (words: string[]) => [...words].sort().join(" ");

const nameKey = (name: string) => sortedWords(wordsOf(name)) || name;

export function differentNames(names: string[]): string[] {
  const people = new Map<string, string>();
  for (const name of names) if (!people.has(nameKey(name))) people.set(nameKey(name), name);
  return people.size > 1 ? [...people.values()] : [];
}

function holdsName(text: string, name: string): boolean {
  const words = wordsOf(text);
  const wanted = wordsOf(name);
  const key = sortedWords(wanted);
  return wanted.length > 0 && words.some((_, i) => key === sortedWords(words.slice(i, i + wanted.length)));
}

export function quoted(names: string[]): string {
  return names.map((n) => `“${n}”`).join(", ");
}

export const KIND_LABELS: Record<IdKind, string> = {
  journal_id: "Journal id",
  sign_in: "Sign-in",
  email: "E-mail address",
};

export function checkId(ref: IdRef): string {
  if (!ref.value) return ref.kind === "sign_in" ? "Enter the subject." : "Enter the id.";
  if (ref.kind === "sign_in" && !ref.issuer) return "Enter the issuer, the URL of the identity provider.";
  if (ref.kind === "email" && !/^[^\s@]+@[^\s@]+$/.test(ref.value)) return "Enter an e-mail address.";
  return "";
}

export function checkReason(reason: string, ids: PersonIds, recorded: NamedId[] = []): string {
  const text = reason.trim().toLowerCase();
  if (!text) return "A reason is required.";
  const names = [...ids.names, ...recorded.flatMap((n) => n.names)];
  const named =
    refsOf(ids).some((r) => text.includes(r.value.toLowerCase())) || names.some((name) => holdsName(text, name));
  return named
    ? "The reason is kept and must not name the person. Name your case instead, for example its number."
    : "";
}

type Words = { one: string; many: string };

const CHANGES: Record<string, Words> = {
  calls: { one: "call", many: "calls" },
  daily_sums: { one: "daily sum", many: "daily sums" },
  budget_tiers: { one: "budget tier", many: "budget tiers" },
  carry_overs: { one: "carry-over between tiers", many: "carry-overs between tiers" },
  sessions: { one: "session", many: "sessions" },
  budget_requests: { one: "budget request", many: "budget requests" },
  raises: { one: "raise", many: "raises" },
  budget_actions: { one: "row of the budget audit", many: "rows of the budget audit" },
  alerts: { one: "alert", many: "alerts" },
  person_requests: { one: "record of this page", many: "records of this page" },
  keys: { one: "key Secret", many: "key Secrets" },
  key_actions: { one: "key revision", many: "key revisions" },
  calls_deleted: { one: "call deleted", many: "calls deleted" },
};

const LEFT: Record<string, Words & { why: string }> = {
  own_actions: {
    one: "own action",
    many: "own actions",
    why: "What the person did as an admin or a key's owner stays with their name until the audit log ends.",
  },
  shared_address: {
    one: "key or revision with a doubtful address",
    many: "keys and revisions with a doubtful address",
    why: "Someone else used the e-mail address too, or the owner recorded with it has another name.",
  },
  working_keys: {
    one: "working key",
    many: "working keys",
    why: "Given to the person after the start. Name another owner or revoke the key.",
  },
  foreign_keys: { one: "foreign key", many: "foreign keys", why: "Not managed by the portal." },
  missing_gateways: {
    one: "gateway",
    many: "gateways",
    why: "Taken out of the configuration meanwhile. Keys there still name the person.",
  },
  unreadable: { one: "unreadable object", many: "unreadable objects", why: "Damaged, and may name the person." },
  budget_amounts: {
    one: "budget amount",
    many: "budget amounts",
    why: "Written by hand for this person. Remove the amount where it was written.",
  },
  unknown_budget_entries: {
    one: "budget row",
    many: "budget rows",
    why: "The id stands in an entry that is not configured as a person.",
  },
  other_sign_ins: {
    one: "other sign-in",
    many: "other sign-ins",
    why: "With the same journal id, but not among the confirmed ids.",
  },
  monthly_sums: { one: "monthly sum", many: "monthly sums", why: "Without daily sums to go with them." },
};

const ERRORS: Record<string, string> = {
  working_key: "The person owns a key that still works.",
  open_request: "The person has an open budget request.",
  gateway_unavailable: "A gateway could not be read or written.",
  changed_meanwhile: "A key was changed at the same moment.",
  internal: "The portal or its database had a problem. Its log says which.",
};

const entries = (counts: ErasureCounts) => Object.entries(counts).filter(([, n]) => n > 0);
const words = (w: Words | undefined, code: string, n: number) => (n === 1 ? w?.one : w?.many) ?? code;

export function changeLines(counts: ErasureCounts): string[] {
  const known = Object.keys(CHANGES);
  return entries(counts)
    .sort(([a], [b]) => known.indexOf(a) - known.indexOf(b))
    .map(([code, n]) => `${formatCount(n)} ${words(CHANGES[code], code, n)}`);
}

export function leftLines(counts: ErasureCounts): { code: string; text: string; why: string }[] {
  return entries(counts).map(([code, n]) => ({
    code,
    text: `${formatCount(n)} ${words(LEFT[code], code, n)}`,
    why: LEFT[code]?.why ?? "",
  }));
}

export function errorLines(counts: ErasureCounts): string[] {
  return entries(counts).map(([code]) => ERRORS[code] ?? code);
}

export function blockerText(b: ErasureBlocker): string {
  return b.code === "working_key" ? `The key ${b.key} still works` : `Budget request ${b.request} is open`;
}

export function erasureState(e: Erasure): { label: string; tone: Tone } {
  if (e.state === "done") return { label: "Done", tone: "ok" };
  if (e.state === "failed") return { label: "Refused", tone: "bad" };
  if (entries(e.errors).length) return { label: "Trying again", tone: "warn" };
  return e.passes === 0 ? { label: "Waiting", tone: "off" } : { label: "Running", tone: "warn" };
}
