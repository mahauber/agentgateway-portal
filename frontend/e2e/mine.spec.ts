import { EMPLOYEE } from "./fixtures/data.ts";
import { expect, nav, test } from "./helpers.ts";

test.describe("for a person without the admin role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("the start page is Mine with the month's usage and no admin navigation", async ({ page, api }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { level: 1, name: "Mine" })).toBeVisible();
    await expect(nav(page).getByRole("link")).toHaveText(["Mine"]);
    await expect(nav(page).getByRole("link", { name: "Mine" })).toHaveAttribute("aria-current", "page");

    await expect(page.getByRole("region", { name: "Spend in December" })).toContainText("€0.66");
    const calls = page.getByRole("region", { name: "Calls in December" });
    await expect(calls).toContainText("36");
    await expect(calls).toContainText("2 without a price, recorded at €0");
    await expect(page.getByRole("region", { name: "Tokens in December" })).toContainText("91.6 k");

    const byModel = page.getByRole("region", { name: "Spend by model" }).locator("tbody tr");
    await expect(byModel).toHaveCount(3);
    await expect(byModel.nth(0)).toContainText("medium");
    await expect(byModel.nth(0)).toContainText("€0.38");
    await expect(byModel.nth(2)).toContainText("local-test");
    await expect(byModel.nth(2)).toContainText("no price");

    const byDay = page.getByRole("region", { name: "By day and model" });
    await expect(byDay.getByRole("rowheader")).toHaveCount(10);
    await expect(byDay.getByRole("rowheader").first()).toContainText("11 Dec");
    await expect(byDay.locator("tbody tr").first()).toContainText("medium");

    const paths = [...new Set(api.calls.map((c) => c.path))].sort();
    expect(paths).toEqual(["/me", "/me/keys", "/me/usage"]);
  });

  test("the month selector reads earlier months and keeps the month in the address", async ({ page, api }) => {
    await page.goto("/mine");
    const month = page.getByRole("combobox", { name: "Month" });
    await expect(month.locator("option")).toHaveCount(13);
    await expect(month.locator("option").last()).toHaveText("December 2025");

    await month.selectOption("2026-11");
    await expect(page).toHaveURL("/mine?month=2026-11");
    await expect(page.getByRole("region", { name: "Spend in November" })).toBeVisible();
    await expect(page.getByRole("region", { name: "By day and model" }).getByRole("rowheader").first()).toContainText(
      "30 Nov",
    );

    await month.selectOption("2025-12");
    await expect(page.getByText("No calls in December 2025.").first()).toBeVisible();
    await expect(page.getByRole("region", { name: "Spend in December" })).toContainText("€0.00");

    await month.selectOption("2026-12");
    await expect(page).toHaveURL("/mine");

    for (const c of api.calls.filter((c) => c.path === "/me/usage")) {
      expect([...c.query.keys()].every((k) => k === "month")).toBe(true);
    }
    expect(
      api.calls
        .filter((c) => c.path === "/me/usage")
        .map((c) => c.query.get("month") ?? "")
        .sort(),
    ).toEqual(["", "", "2025-12", "2026-11"]);
  });

  test("My keys lists the keys of the person's groups, read-only", async ({ page }) => {
    await page.goto("/mine");
    const keys = page.getByRole("region", { name: "My keys" });
    const rows = keys.locator("tbody tr");
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("opencode-team-alpha");
    await expect(rows.first()).toContainText("Team Alpha");
    await expect(rows.first()).toContainText("€18.20 in");
    await expect(rows.first().getByRole("img", { name: "91 percent of the budget used" })).toBeVisible();
    await expect(keys.getByRole("link")).toHaveCount(0);
    await expect(keys.getByRole("button")).toHaveCount(0);
    await expect(keys.getByRole("columnheader", { name: "Gateway" })).toHaveCount(0);
  });

  test("an address of an admin page outside the navigation keeps the admin page closed", async ({ page, api }) => {
    for (const path of ["/costs", "/calls", "/audit", "/alerts"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1, name: "Admins only" })).toBeVisible();
    }
    expect(api.calls.filter((c) => !["/me", "/me/usage", "/me/keys"].includes(c.path))).toEqual([]);
  });
});

test.describe("when the journal cannot be read", () => {
  test.use({ scenario: { me: EMPLOYEE, journalDown: true } });

  test("Mine says so and still lists the keys", async ({ page }) => {
    await page.goto("/mine");
    await expect(page.getByRole("alert")).toContainText("Your usage could not be loaded.");
    await expect(page.getByRole("region", { name: "My keys" })).toContainText("not available");
  });
});

test.describe("with several gateways", () => {
  test.use({ scenario: { me: EMPLOYEE, gateways: true } });

  test("My keys names the gateway of each key", async ({ page }) => {
    await page.goto("/mine");
    const keys = page.getByRole("region", { name: "My keys" });
    await expect(keys.getByRole("columnheader", { name: "Gateway" })).toBeVisible();
    await expect(keys.locator("tbody tr")).toHaveCount(2);
    await expect(keys.locator("tbody tr").first()).toContainText("opencode-team-alpha");
    await expect(keys.locator("tbody tr").first()).toContainText("default");
    await expect(keys.locator("tbody tr").nth(1)).toContainText("staging-smoke");
    await expect(keys.locator("tbody tr").nth(1)).toContainText("staging");
  });
});

test("an admin finds Mine in the navigation, with links to the own keys", async ({ page }) => {
  await page.goto("/mine");
  await expect(nav(page).getByRole("link")).toHaveText([
    "Keys",
    "Calls",
    "Usage",
    "Audit log",
    "Cost data",
    "Alerts",
    "Mine",
  ]);
  await expect(page.getByRole("heading", { level: 1, name: "Mine" })).toBeVisible();
  const keys = page.getByRole("region", { name: "My keys" });
  await expect(keys.getByRole("link", { name: "ci-report-generator" })).toHaveAttribute(
    "href",
    "/keys/ci-report-generator",
  );
  await expect(keys.getByText("opencode-team-alpha")).toHaveCount(0);
  await keys.getByRole("link", { name: "ci-report-generator" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "ci-report-generator" })).toBeVisible();
});
