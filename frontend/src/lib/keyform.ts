import { addDays, addMonths, formatDate, isoDay } from "./format";
import { nameError } from "./keys";
import { compareAmounts, formatEuro, parseBudget } from "./money";
import type { Key, KeyLimits, KeyPatch, NewKey } from "./types";

export interface KeyForm {
  name: string;
  purpose: string;
  costCenter: string;
  budget: string;
  expires: string;
  models: string[];
  rpm: string;
  tpm: string;
}

export type KeyFormErrors = Partial<Record<keyof KeyForm, string>>;

export function emptyForm(now: Date, limits: KeyLimits): KeyForm {
  return {
    name: "",
    purpose: "",
    costCenter: "",
    budget: limits.default_monthly_budget,
    expires: defaultExpiry(now, limits),
    models: [],
    rpm: "",
    tpm: "",
  };
}

export function formOf(key: Key): KeyForm {
  return {
    name: key.name,
    purpose: key.purpose ?? "",
    costCenter: key.cost_center ?? "",
    budget: key.monthly_budget ?? "",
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
  return errors;
}

function limitValue(text: string): number | null {
  return text.trim() === "" ? null : Number(text.trim());
}

export function toNewKey(form: KeyForm): NewKey {
  const rpm = limitValue(form.rpm);
  const tpm = limitValue(form.tpm);
  return {
    name: form.name,
    purpose: form.purpose.trim(),
    cost_center: form.costCenter.trim(),
    models: form.models,
    monthly_budget: parseBudget(form.budget) ?? form.budget,
    expires: form.expires,
    ...(rpm === null ? {} : { requests_per_minute: rpm }),
    ...(tpm === null ? {} : { tokens_per_minute: tpm }),
  };
}

const sameSet = (a: string[], b: string[]) => a.length === b.length && a.every((v) => b.includes(v));

export function toPatch(form: KeyForm, key: Key, reason: string): KeyPatch | null {
  const patch: KeyPatch = { reason: reason.trim() };
  const before = formOf(key);
  if (form.purpose.trim() !== before.purpose) patch.purpose = form.purpose.trim();
  if (form.costCenter.trim() !== before.costCenter) patch.cost_center = form.costCenter.trim();
  const budget = parseBudget(form.budget);
  if (budget && (!key.monthly_budget || compareAmounts(budget, key.monthly_budget) !== 0))
    patch.monthly_budget = budget;
  if (form.expires !== before.expires) patch.expires = form.expires;
  if (!sameSet(form.models, key.models)) patch.models = form.models;
  const rpm = limitValue(form.rpm);
  const tpm = limitValue(form.tpm);
  if (rpm !== (key.requests_per_minute ?? null) || tpm !== (key.tokens_per_minute ?? null)) {
    patch.limits = { requests_per_minute: rpm, tokens_per_minute: tpm };
  }
  return Object.keys(patch).length > 1 ? patch : null;
}
