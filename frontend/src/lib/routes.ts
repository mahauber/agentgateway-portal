import type { Access } from "./access";

export const PRODUCT = "Portal for agentgateway";

export type Route =
  | { page: "keys" }
  | { page: "key"; name: string }
  | { page: "budgets" }
  | { page: "models" }
  | { page: "calls" }
  | { page: "audit" }
  | { page: "costs" }
  | { page: "usage" }
  | { page: "alerts" }
  | { page: "personalData" }
  | { page: "myUsage" }
  | { page: "notFound" };

export const TITLES: Record<Route["page"], string> = {
  keys: "Keys",
  key: "Key",
  budgets: "Budgets",
  models: "Models",
  calls: "Calls",
  audit: "Audit log",
  costs: "Cost data",
  usage: "Usage",
  alerts: "Alerts",
  personalData: "Personal data",
  myUsage: "My usage",
  notFound: "Not found",
};

const SIMPLE: Record<string, Route> = {
  "/": { page: "keys" },
  "/budgets": { page: "budgets" },
  "/models": { page: "models" },
  "/calls": { page: "calls" },
  "/audit": { page: "audit" },
  "/costs": { page: "costs" },
  "/usage": { page: "usage" },
  "/alerts": { page: "alerts" },
  "/personal-data": { page: "personalData" },
  "/my-usage": { page: "myUsage" },
};

export const PATHS = Object.keys(SIMPLE);

export function matchRoute(path: string): Route {
  const trimmed = path.length > 1 ? path.replace(/\/+$/, "") : path;
  const simple = SIMPLE[trimmed];
  if (simple) return simple;
  const key = /^\/keys\/([^/]+)$/.exec(trimmed);
  if (key) {
    try {
      return { page: "key", name: decodeURIComponent(key[1]) };
    } catch {
      return { page: "notFound" };
    }
  }
  return { page: "notFound" };
}

export function navSection(route: Route): string {
  return route.page === "key" ? "keys" : route.page;
}

export function visiblePage(route: Route, access: Access): Route["page"] | "notAllowed" {
  if (access.opens(route.page)) return route.page;
  return route.page === "keys" ? "myUsage" : "notAllowed";
}

export function documentTitle(page: string): string {
  return `${page} · ${PRODUCT}`;
}
