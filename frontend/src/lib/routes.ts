export const PRODUCT = "Portal for agentgateway";

export type Route =
  | { page: "keys" }
  | { page: "key"; name: string }
  | { page: "calls" }
  | { page: "audit" }
  | { page: "costs" }
  | { page: "usage" }
  | { page: "alerts" }
  | { page: "notFound" };

export const TITLES: Record<Route["page"], string> = {
  keys: "Keys",
  key: "Key",
  calls: "Calls",
  audit: "Audit log",
  costs: "Cost data",
  usage: "Usage",
  alerts: "Alerts",
  notFound: "Not found",
};

const SIMPLE: Record<string, Route> = {
  "/": { page: "keys" },
  "/calls": { page: "calls" },
  "/audit": { page: "audit" },
  "/costs": { page: "costs" },
  "/usage": { page: "usage" },
  "/alerts": { page: "alerts" },
};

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

export function documentTitle(page: string): string {
  return `${page} · ${PRODUCT}`;
}
