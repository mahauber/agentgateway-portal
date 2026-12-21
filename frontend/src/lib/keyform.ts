import { parseThresholds, thresholdsError, thresholdsText } from "./alerts";
import { addDays, addMonths, formatDate, isoDay } from "./format";
import { nameError } from "./keys";
import { contactAddress, MAX_GROUP, metadataValueError, sameContact, sameMetadata } from "./metadata";
import { compareAmounts, currency, formatAmount, parseBudget } from "./money";
import type { BudgetMode, Contact, ContactKind, Key, KeyAlerts, KeyLimits, KeyPatch, Metadata, NewKey } from "./types";

export interface KeyForm {
  ownerKind: ContactKind;
  ownerAddress: string;
  ownerContact: string;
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
  interval: string;
  alertChannel: string;
  alertThresholds: string;
}

export type KeyFormErrors = Partial<Record<Exclude<keyof KeyForm, "metadata">, string>> & {
  metadata?: Record<string, string>;
};

export function ownerForm(owner: Contact | null | undefined) {
  return {
    ownerKind: owner?.kind ?? "person",
    ownerAddress: contactAddress(owner),
    ownerContact: owner?.kind === "group" ? (owner.email ?? "") : "",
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
    interval: "",
    alertChannel: "",
    alertThresholds: "",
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
    interval: key.rotation_interval_days ? String(key.rotation_interval_days) : "",
    alertChannel: key.alerts?.channel ?? "",
    alertThresholds: thresholdsText(key.alerts?.budget_thresholds),
  };
}

export function channelChoices(limits: KeyLimits, current: string): string[] {
  const channels = [...(limits.alert_channels ?? [])];
  if (current && !channels.includes(current)) channels.push(current);
  return channels;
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

export function intervalChoices(limits: KeyLimits, current: string): { value: string; label: string }[] {
  const days = limits.rotation_intervals.filter((d) => d <= limits.max_lifetime_days).map(String);
  if (current && !days.includes(current)) days.push(current);
  return [{ value: "", label: "None" }, ...days.map((d) => ({ value: d, label: `${d} days` }))];
}

export function intervalHint(interval: string): string {
  return interval
    ? `Marked "rotation due" ${interval} days after each rotation; the portal does not rotate it.`
    : "No reminder; rotate when needed.";
}

export function modeChoices(limits: KeyLimits, current?: BudgetMode): BudgetMode[] {
  return current && !limits.budget_modes.includes(current) ? [...limits.budget_modes, current] : limits.budget_modes;
}

export function budgetHint(limits: KeyLimits): string {
  return limits.max_monthly_budget ? `At most ${formatAmount(limits.max_monthly_budget)} per key` : "";
}

function limitError(text: string): string {
  if (text.trim() === "") return "";
  return /^[1-9]\d{0,8}$/.test(text.trim()) ? "" : "A whole number above zero, or empty.";
}

export function validate(form: KeyForm, now: Date, limits: KeyLimits, isNew: boolean, keptExpires = ""): KeyFormErrors {
  const errors: KeyFormErrors = {};
  if (isNew) {
    const name = nameError(form.name);
    if (name) errors.name = name;
  }
  if (!form.costCenter.trim()) errors.costCenter = "A cost centre is required.";
  const budget = parseBudget(form.budget);
  if (!budget) errors.budget = `An amount in ${currency()} above zero, such as 15.00.`;
  else if (limits.max_monthly_budget && compareAmounts(budget, limits.max_monthly_budget) > 0)
    errors.budget = `At most ${formatAmount(limits.max_monthly_budget)}.`;
  if (!/^\d{4}-\d{2}-\d{2}$/.test(form.expires)) errors.expires = "A date is required.";
  else if (form.expires !== keptExpires && form.expires < minExpiry(now))
    errors.expires = "The date must lie in the future.";
  else if (form.expires !== keptExpires && form.expires > maxExpiry(now, limits))
    errors.expires = `At most ${formatDate(maxExpiry(now, limits))}.`;
  if (form.models.length === 0) errors.models = "Choose at least one model.";
  const rpm = limitError(form.rpm);
  if (rpm) errors.rpm = rpm;
  const tpm = limitError(form.tpm);
  if (tpm) errors.tpm = tpm;
  if (form.mode === "throttle" && !/^[1-9]\d{0,8}$/.test(form.throttle.trim()))
    errors.throttle = "A whole number above zero.";
  const ownerError = ownerAddressError(form.ownerKind, form.ownerAddress.trim());
  if (ownerError) errors.ownerAddress = ownerError;
  const contact = form.ownerContact.trim();
  if (form.ownerKind === "group" && contact && !EMAIL.test(contact))
    errors.ownerContact = "An e-mail address such as team@example.org, or nothing.";
  const metadata: Record<string, string> = {};
  for (const [name, value] of Object.entries(form.metadata)) {
    const error = metadataValueError(value.trim());
    if (error) metadata[name] = error;
  }
  if (Object.keys(metadata).length) errors.metadata = metadata;
  const thresholds = form.alertChannel ? thresholdsError(form.alertThresholds) : "";
  if (thresholds) errors.alertThresholds = thresholds;
  return errors;
}

function ownerAddressError(kind: ContactKind, address: string): string {
  if (kind === "subject") return address ? "" : "A subject is required.";
  if (kind === "group") {
    if (!address) return "A group is required.";
    if ([...address].length > MAX_GROUP) return `At most ${MAX_GROUP} characters.`;
    return /\p{Cc}/u.test(address) ? "No control characters." : "";
  }
  if (!address) return "An e-mail address is required.";
  return EMAIL.test(address) ? "" : "An e-mail address such as team@example.org.";
}

const EMAIL = /^[^\s@<>]+@[^\s@<>]+$/;

export function alertsOf(form: KeyForm): KeyAlerts {
  if (!form.alertChannel) return { channel: "" };
  const thresholds = parseThresholds(form.alertThresholds) ?? [];
  return { channel: form.alertChannel, ...(thresholds.length ? { budget_thresholds: thresholds } : {}) };
}

function sameAlerts(a: KeyAlerts, b: KeyAlerts | null | undefined): boolean {
  return (
    a.channel === (b?.channel ?? "") &&
    thresholdsText(a.budget_thresholds) === (b?.channel ? thresholdsText(b.budget_thresholds) : "")
  );
}

export function contactOf(form: KeyForm): Contact {
  const address = form.ownerAddress.trim();
  const contact = form.ownerContact.trim();
  const name = form.ownerName.trim();
  return {
    kind: form.ownerKind,
    ...(form.ownerKind === "subject"
      ? { subject: address }
      : form.ownerKind === "group"
        ? { group: address }
        : { email: address }),
    ...(form.ownerKind === "group" && contact ? { email: contact } : {}),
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
    ...(form.alertChannel ? { alerts: alertsOf(form) } : {}),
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
    ...(form.interval ? { rotation_interval_days: Number(form.interval) } : {}),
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
  const alerts = alertsOf(form);
  if (!sameAlerts(alerts, key.alerts)) patch.alerts = alerts;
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
  if (form.interval !== before.interval) patch.rotation_interval_days = Number(form.interval || 0);
  const rpm = limitValue(form.rpm);
  const tpm = limitValue(form.tpm);
  if (rpm !== (key.requests_per_minute ?? null) || tpm !== (key.tokens_per_minute ?? null)) {
    patch.limits = { requests_per_minute: rpm, tokens_per_minute: tpm };
  }
  return Object.keys(patch).length > 1 ? patch : null;
}
