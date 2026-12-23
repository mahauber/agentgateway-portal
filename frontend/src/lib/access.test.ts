import { describe, expect, it } from "vitest";
import { accessOf } from "./access";
import { matchRoute, visiblePage } from "./routes";
import type { Me, Role } from "./types";

const PATHS = [
  "/",
  "/keys/demo",
  "/budgets",
  "/models",
  "/usage",
  "/calls",
  "/costs",
  "/alerts",
  "/audit",
  "/personal-data",
  "/my-usage",
  "/mine",
  "/nope",
];

const holding = (...roles: Role[]) => accessOf({ admin: roles.includes("admin"), roles });
const pages = (...roles: Role[]) => PATHS.map((path) => visiblePage(matchRoute(path), holding(...roles)));

const EVERY_PAGE = [
  "keys",
  "key",
  "budgets",
  "models",
  "usage",
  "calls",
  "costs",
  "alerts",
  "audit",
  "personalData",
  "myUsage",
  "notFound",
  "notFound",
];

describe("visiblePage", () => {
  it("shows an admin and a reader every page", () => {
    expect(pages("admin")).toEqual(EVERY_PAGE);
    expect(pages("reader")).toEqual(EVERY_PAGE);
    expect(pages("reader", "cost_reader")).toEqual(EVERY_PAGE);
  });

  it("shows a cost reader Budgets, Cost data and My usage", () => {
    expect(pages("cost_reader")).toEqual([
      "myUsage",
      "notAllowed",
      "budgets",
      "notAllowed",
      "notAllowed",
      "notAllowed",
      "costs",
      "notAllowed",
      "notAllowed",
      "notAllowed",
      "myUsage",
      "notAllowed",
      "notAllowed",
    ]);
  });

  it("shows a person without a role My usage alone", () => {
    expect(pages()).toEqual(PATHS.map((path) => (path === "/" || path === "/my-usage" ? "myUsage" : "notAllowed")));
  });
});

describe("accessOf", () => {
  const parts = (...roles: Role[]) => {
    const { write, gateways, keyList, budgetRequests } = holding(...roles);
    return { write, gateways, keyList, budgetRequests };
  };

  it("lets only an admin write, whatever other roles they hold", () => {
    expect(parts("admin")).toEqual({ write: true, gateways: true, keyList: true, budgetRequests: true });
    expect(parts("admin", "cost_reader").write).toBe(true);
    expect(parts("reader", "cost_reader").write).toBe(false);
    expect(parts().write).toBe(false);
  });

  it("keeps the key list and the budget requests from a cost reader", () => {
    expect(parts("reader")).toEqual({ write: false, gateways: true, keyList: true, budgetRequests: true });
    expect(parts("cost_reader")).toEqual({ write: false, gateways: true, keyList: false, budgetRequests: false });
    expect(parts("reader", "cost_reader").keyList).toBe(true);
    expect(parts()).toEqual({ write: false, gateways: false, keyList: false, budgetRequests: false });
  });

  it("names the roles", () => {
    expect(holding("admin").roles).toBe("admin");
    expect(holding("reader", "cost_reader").roles).toBe("reader, cost reader");
    expect(holding().roles).toBe("");
    expect(holding("reader", "auditor" as Role).roles).toBe("reader");
  });

  it("falls back to admin when a pod of the release before answers /me without roles", () => {
    const withoutRoles = (admin: boolean) => accessOf({ admin } as Me);
    expect(withoutRoles(true)).toMatchObject({ roles: "admin", write: true, keyList: true });
    expect(withoutRoles(false)).toMatchObject({ roles: "", write: false, gateways: false });
  });
});
