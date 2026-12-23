import type { Route } from "./routes";
import type { Me, Role } from "./types";

type Page = Route["page"];

const OPEN_TO: Record<Page, Role[] | "everyone"> = {
  keys: ["reader"],
  key: ["reader"],
  budgets: ["reader", "cost_reader"],
  models: ["reader"],
  usage: ["reader"],
  calls: ["reader"],
  costs: ["reader", "cost_reader"],
  alerts: ["reader"],
  audit: ["reader"],
  personalData: ["reader"],
  myUsage: "everyone",
  notFound: ["reader"],
};

const LABELS: Record<Role, string> = { admin: "admin", reader: "reader", cost_reader: "cost reader" };

export interface Access {
  roles: string;
  write: boolean;
  gateways: boolean;
  keyList: boolean;
  budgetRequests: boolean;
  opens: (page: Page) => boolean;
}

export function accessOf(me: Pick<Me, "admin" | "roles">): Access {
  const roles: Role[] = me.roles ?? (me.admin ? ["admin"] : []);
  const holds = (...allowed: Role[]) => roles.some((role) => role === "admin" || allowed.includes(role));
  return {
    roles: roles
      .map((role) => LABELS[role])
      .filter(Boolean)
      .join(", "),
    write: holds(),
    gateways: holds("reader", "cost_reader"),
    keyList: holds("reader"),
    budgetRequests: holds("reader"),
    opens: (page) => {
      const allowed = OPEN_TO[page];
      return allowed === "everyone" || holds(...allowed);
    },
  };
}
