import { describe, expect, it } from "vitest";
import { accessOf } from "./access";
import { NAV, visibleNav } from "./nav";
import { matchRoute, navSection, visiblePage } from "./routes";
import type { Role } from "./types";

const holding = (...roles: Role[]) => accessOf({ admin: roles.includes("admin"), roles });
const outline = (...roles: Role[]) =>
  visibleNav(holding(...roles)).map((group) => [group.label, group.links.map((link) => link.label)]);

describe("visibleNav", () => {
  it("shows an admin and a reader every section in order, My usage last", () => {
    const every = [
      ["Access", ["Keys", "Budgets", "Models"]],
      ["Usage and costs", ["Usage", "Calls", "Cost data"]],
      ["Governance", ["Alerts", "Audit log", "Personal data"]],
      ["Personal", ["My usage"]],
    ];
    expect(outline("admin")).toEqual(every);
    expect(outline("reader")).toEqual(every);
    expect(outline("reader", "cost_reader")).toEqual(every);
  });

  it("shows a cost reader Budgets, Cost data and My usage", () => {
    expect(outline("cost_reader")).toEqual([
      ["Access", ["Budgets"]],
      ["Usage and costs", ["Cost data"]],
      ["Personal", ["My usage"]],
    ]);
  });

  it("shows a person without a role My usage alone", () => {
    expect(outline()).toEqual([["Personal", ["My usage"]]]);
  });

  it("links every entry to the page it marks", () => {
    for (const link of NAV.flatMap((group) => group.links)) {
      const route = matchRoute(link.href);
      expect(navSection(route)).toBe(link.key);
      expect(visiblePage(route, holding("admin"))).toBe(link.key);
    }
  });
});
