import type { Access } from "./access";

export type NavKey =
  | "keys"
  | "budgets"
  | "models"
  | "usage"
  | "calls"
  | "costs"
  | "alerts"
  | "audit"
  | "personalData"
  | "myUsage";

export type NavLink = { key: NavKey; label: string; href: string };

export type NavGroup = { label: string; links: NavLink[] };

export const NAV: NavGroup[] = [
  {
    label: "Access",
    links: [
      { key: "keys", label: "Keys", href: "/" },
      { key: "budgets", label: "Budgets", href: "/budgets" },
      { key: "models", label: "Models", href: "/models" },
    ],
  },
  {
    label: "Usage and costs",
    links: [
      { key: "usage", label: "Usage", href: "/usage" },
      { key: "calls", label: "Calls", href: "/calls" },
      { key: "costs", label: "Cost data", href: "/costs" },
    ],
  },
  {
    label: "Governance",
    links: [
      { key: "alerts", label: "Alerts", href: "/alerts" },
      { key: "audit", label: "Audit log", href: "/audit" },
      { key: "personalData", label: "Personal data", href: "/personal-data" },
    ],
  },
  { label: "Personal", links: [{ key: "myUsage", label: "My usage", href: "/my-usage" }] },
];

export function visibleNav(access: Access): NavGroup[] {
  return NAV.map((group) => ({ ...group, links: group.links.filter((link) => access.opens(link.key)) })).filter(
    (group) => group.links.length > 0,
  );
}
