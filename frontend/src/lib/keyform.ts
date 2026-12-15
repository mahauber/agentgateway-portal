import { addDays, addMonths, formatDate, isoDay } from "./format";
import { nameError } from "./keys";
import { contactAddress, metadataValueError, sameContact, sameMetadata } from "./metadata";
import { compareAmounts, formatEuro, parseBudget } from "./money";
import type { BudgetMode, Contact, ContactKind, Key, KeyLimits, KeyPatch, Metadata, NewKey } from "./types";

export interface KeyForm {
  ownerKind: ContactKind;
  ownerAddress: string;
  ownerName: string;
  ownerIssuer: string;
  metadata: Metadata;
  name: string;
  purpose: string;
  costCenter: string;
  budget: string;
  mode: BudgetMode;
  throttle: string;
  expires: string;
  models: string[];
  rpm: string;
  tpm: string;
}

export type KeyFormErrors = Partial<Record<Exclude<keyof KeyForm, "metadata">, string>> & {
  metadata?: Record<string, string>;
};

export function ownerForm(owner: Contact | null | undefined) {
  return {
    ownerKind: owner?.kind ?? "person",
    ownerAddress: contactAddress(owner),
    ownerName: owner?.name ?? "",
    ownerIssuer: owner?.kind === "subject" ? (owner.issuer ?? "") : "",
  };
}

function metadataFields(limits: KeyLimits | undefined, metadata: Metadata | undefined): Metadata {
  const out: Metadata = {};
  for (const name of limits?.metadata_names ?? []) out[name] = "";
  return { ...out, ...metadata };
}

export function metadataNames(form: KeyForm): string[] {
  return Object.keys(form.metadata);
}

export function emptyForm(now: Date, limits: KeyLimits, owner?: Contact): KeyForm {
  return {
    ...ownerForm(owner),
    metadata: metadataFields(limits, {}),
    name: "",
    purpose: "",
    costCenter: "",
    budget: limits.default_monthly_budget,
    mode: limits.budget_modes[0] ?? "hard",
    throttle: String(limits.default_throttle_requests_per_minute),
    expires: defaultExpiry(now, limits),
    models: [],
    rpm: "",
    tpm: "",
  };
}

export function formOf(key: Key, limits?: KeyLimits): KeyForm {
  return {
    ...ownerForm(key.owner),
    metadata: metadataFields(limits, key.metadata),
    name: key.name,
    purpose: key.purpose ?? "",
    costCenter: key.cost_center ?? "",
    budget: key.monthly_budget ?? "",
    mode: key.budget_mode ?? "hard",
    throttle: key.throttle_requests_per_minute
      ? String(key.throttle_requests_per_minute)
      : String(limits?.default_throttle_requests_per_minute ?? ""),
    expires: key.expires ? key.expires.slice(0, 10) : "",
    models: [...key.models],
    rpm: key.requests_per_minute ? String(key.requests_per_minute) : "",
    tpm: key.tokens_per_minute ? String(key.tokens_per_minute) : "",
  };
}

export function maxExpiry(now: Date, limits: KeyLimits): string {
  return isoDay(addDays(now, limits.max_lifetime_days));
}

export function minExpiry(now: Date): string {
  return isoDay(addDays(now, 1));
}

export function defaultExpiry(now: Date, limits: KeyLimits): string {
  const six = isoDay(addMonths(now, 6));
  const max = maxExpiry(now, limits);
  return [six, max].sort()[0];
}

function lifetimeText(days: number): string {
  if (days === 365) return "one year";
  if (days % 365 === 0) return `${days / 365} years`;
  return `${days} days`;
}

export function expiryHint(now: Date, limits: KeyLimits): string {
  return `At most ${lifetimeText(limits.max_lifetime_days)}: ${formatDate(maxExpiry(now, limits))}`;
}

export function modeChoices(limits: KeyLimits, current?: BudgetMode): BudgetMode[] {
  return current && !limits.budget_modes.includes(current) ? [...limits.budget_modes, current] : limits.budget_modes;
}

export function budgetHint(limits: KeyLimits): string {
  return limits.max_monthly_budget ? `At most ${formatEuro(limits.max_monthly_budget)} per key` : "";
}

function limitError(text: string): string {
  if (text.trim() === "") return "";
  return /^[1-9]\d{0,8}$/.test(text.trim()) ? "" : "A whole number above zero, or empty.";
}

export function validate(form: KeyForm, now: Date, limits: KeyLimits, isNew: boolean): KeyFormErrors {
  const errors: KeyFormErrors = {};
  if (isNew) {
    const name = nameError(form.name);
    if (name) errors.name = name;
  }
  if (!form.costCenter.trim()) errors.costCenter = "A cost centre is required.";
  const budget = parseBudget(form.budget);
  if (!budget) errors.budget = "An amount in euro above zero, such as 15.00.";
  else if (limits.max_monthly_budget && compareAmounts(budget, limits.max_monthly_budget) > 0)
    errors.budget = `At most ${formatEuro(limits.max_monthly_budget)}.`;
  if (!/^\d{4}-\d{2}-\d{2}$/.test(form.expires)) errors.expires = "A date is required.";
  else if (form.expires < minExpiry(now)) errors.expires = "The date must lie in the future.";
  else if (form.expires > maxExpiry(now, limits)) errors.expires = `At most ${formatDate(maxExpiry(now, limits))}.`;
  if (form.models.length === 0) errors.models = "Choose at least one model.";
  const rpm = limitError(form.rpm);
  if (rpm) errors.rpm = rpm;
  const tpm = limitError(form.tpm);
  if (tpm) errors.tpm = tpm;
  if (form.mode === "throttle" && !/^[1-9]\d{0,8}$/.test(form.throttle.trim()))
    errors.throttle = "A whole number above zero.";
  const address = form.ownerAddress.trim();
  if (!address)
    errors.ownerAddress = form.ownerKind === "subject" ? "A subject is required." : "An e-mail address is required.";
  else if (form.ownerKind !== "subject" && !/^[^\s@<>]+@[^\s@<>]+$/.test(address))
    errors.ownerAddress = "An e-mail address such as team@example.org.";
  const metadata: Record<string, string> = {};
  for (const [name, value] of Object.entries(form.metadata)) {
    const error = metadataValueError(value.trim());
    if (error) metadata[name] = error;
  }
  if (Object.keys(metadata).length) errors.metadata = metadata;
  return errors;
}

export function contactOf(form: KeyForm): Contact {
  const address = form.ownerAddress.trim();
  const name = form.ownerName.trim();
  return {
    kind: form.ownerKind,
    ...(form.ownerKind === "subject" ? { subject: address } : { email: address }),
    ...(form.ownerKind === "subject" && form.ownerIssuer ? { issuer: form.ownerIssuer } : {}),
    ...(name ? { name } : {}),
  };
}

export function metadataOf(form: KeyForm): Metadata {
  return Object.fromEntries(
    Object.entries(form.metadata)
      .map(([name, value]) => [name, value.trim()])
      .filter(([, value]) => value !== ""),
  );
}

function limitValue(text: string): number | null {
  return text.trim() === "" ? null : Number(text.trim());
}

export function toNewKey(form: KeyForm): NewKey {
  const rpm = limitValue(form.rpm);
  const tpm = limitValue(form.tpm);
  const metadata = metadataOf(form);
  return {
    owner: contactOf(form),
    ...(Object.keys(metadata).length ? { metadata } : {}),
    name: form.name,
    purpose: form.purpose.trim(),
    cost_center: form.costCenter.trim(),
    models: form.models,
    monthly_budget: parseBudget(form.budget) ?? form.budget,
    expires: form.expires,
    budget_mode: form.mode,
    ...(form.mode === "throttle" ? { throttle_requests_per_minute: Number(form.throttle.trim()) } : {}),
    ...(rpm === null ? {} : { requests_per_minute: rpm }),
    ...(tpm === null ? {} : { tokens_per_minute: tpm }),
  };
}

const sameSet = (a: string[], b: string[]) => a.length === b.length && a.every((v) => b.includes(v));

export function toPatch(form: KeyForm, key: Key, reason: string): KeyPatch | null {
  const patch: KeyPatch = { reason: reason.trim() };
  const before = formOf(key);
  const owner = contactOf(form);
  if (!sameContact(owner, key.owner)) patch.owner = owner;
  const metadata = metadataOf(form);
  if (!sameMetadata(metadata, key.metadata)) patch.metadata = metadata;
  if (form.purpose.trim() !== before.purpose) patch.purpose = form.purpose.trim();
  if (form.costCenter.trim() !== before.costCenter) patch.cost_center = form.costCenter.trim();
  const budget = parseBudget(form.budget);
  if (budget && (!key.monthly_budget || compareAmounts(budget, key.monthly_budget) !== 0))
    patch.monthly_budget = budget;
  if (form.mode !== (key.budget_mode ?? "hard")) patch.budget_mode = form.mode;
  if (form.mode === "throttle" && Number(form.throttle.trim()) !== (key.throttle_requests_per_minute ?? null))
    patch.throttle_requests_per_minute = Number(form.throttle.trim());
  if (form.expires !== before.expires) patch.expires = form.expires;
  if (!sameSet(form.models, key.models)) patch.models = form.models;
  const rpm = limitValue(form.rpm);
  const tpm = limitValue(form.tpm);
  if (rpm !== (key.requests_per_minute ?? null) || tpm !== (key.tokens_per_minute ?? null)) {
    patch.limits = { requests_per_minute: rpm, tokens_per_minute: tpm };
  }
  return Object.keys(patch).length > 1 ? patch : null;
}
