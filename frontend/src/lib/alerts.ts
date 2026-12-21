import { DEFAULT_GATEWAY, keyHref } from "./gateways";
import { keyPath } from "./links";
import type { AlertEntry, AlertRule, ChannelType, KeyAlerts } from "./types";

const RULES: Record<AlertRule, string> = {
  budget: "Budget threshold",
  expiry: "Key expires",
  rotation_overlap: "Previous key stops",
  rotation_due: "Rotation due",
  price_loss: "Price lost",
  organisation_budget: "Organisation budget",
  cost_center_budget: "Cost centre budget",
  model_budget: "Model budget",
  budget_request: "Budget request",
  test: "Test message",
};

const TYPES: Record<ChannelType, string> = {
  webhook: "Signed webhook",
  slack: "Slack",
  teams: "Microsoft Teams",
  email: "E-mail",
};

export const MAX_THRESHOLDS = 10;

export function ruleLabel(rule: string): string {
  return RULES[rule as AlertRule] ?? rule;
}

export function channelTypeLabel(type: string): string {
  return TYPES[type as ChannelType] ?? type;
}

export function percentList(values: number[]): string {
  return values.map((v) => `${v} %`).join(", ");
}

export function subjectOf(a: AlertEntry): string {
  if (a.key) return a.key;
  if (a.model) return a.real_model && a.real_model !== a.model ? `${a.model} → ${a.real_model}` : a.model;
  if (a.budget) return a.value === null ? a.budget : `${a.budget} · ${a.value}`;
  if (a.request_id !== null) return `Request ${a.request_id}`;
  return a.channel;
}

export function subjectHref(a: AlertEntry): string | null {
  if (a.key) return keyHref(keyPath(a.key), a.gateway ?? DEFAULT_GATEWAY);
  if (a.model) return "/costs";
  if (a.budget || a.request_id !== null) return keyHref("/budgets", a.gateway ?? DEFAULT_GATEWAY);
  return null;
}

export function thresholdOf(a: AlertEntry): number | null {
  return a.rule === "budget" || a.budget ? a.threshold : null;
}

export function thresholdsText(values: number[] | null | undefined): string {
  return values?.length ? values.join(", ") : "";
}

export function parseThresholds(text: string): number[] | null {
  const parts = text
    .split(/[\s,;]+/)
    .map((p) => p.replace(/%$/, ""))
    .filter((p) => p !== "");
  if (!parts.length) return [];
  if (parts.length > MAX_THRESHOLDS || !parts.every((p) => /^[1-9]\d{0,3}$/.test(p))) return null;
  const values = parts.map(Number);
  if (values.some((v) => v > 1000) || values.some((v, i) => i > 0 && v <= values[i - 1])) return null;
  return values;
}

export function thresholdsError(text: string): string {
  return parseThresholds(text) === null
    ? `Up to ${MAX_THRESHOLDS} whole percentages from 1 to 1000, ascending, such as 50, 90.`
    : "";
}

export function alertsSummary(alerts: KeyAlerts | null | undefined, defaults: number[]): string {
  if (!alerts?.channel) return "None";
  const thresholds = alerts.budget_thresholds?.length ? alerts.budget_thresholds : defaults;
  return `To ${alerts.channel}, at ${percentList(thresholds)} of the budget`;
}
