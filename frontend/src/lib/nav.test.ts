import { describe, expect, it } from "vitest";
import { NAV, visibleNav } from "./nav";
import { matchRoute, navSection, visiblePage } from "./routes";

const outline = (admin: boolean) =>
  visibleNav(admin).map((group) => [group.label, group.links.map((link) => link.label)]);

describe("visibleNav", () => {
  it("shows an admin every section in order, My usage last", () => {
    expect(outline(true)).toEqual([
      ["Access", ["Keys", "Budgets"]],
      ["Usage and costs", ["Usage", "Calls", "Cost data"]],
      ["Governance", ["Alerts", "Audit log"]],
      ["Personal", ["My usage"]],
    ]);
  });

  it("shows a person who is not an admin My usage alone", () => {
    expect(outline(false)).toEqual([["Personal", ["My usage"]]]);
  });

  it("links every entry to the page it marks", () => {
    for (const link of NAV.flatMap((group) => group.links)) {
      const route = matchRoute(link.href);
      expect(navSection(route)).toBe(link.key);
      expect(visiblePage(route, true)).toBe(link.key);
    }
  });
});
