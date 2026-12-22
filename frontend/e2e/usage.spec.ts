import { expect, nav, test } from "./helpers.ts";

function table(page: import("@playwright/test").Page) {
  return page.getByRole("region", { name: /^Usage by / }).getByRole("table");
}

function bodyRows(page: import("@playwright/test").Page) {
  return table(page).locator("tbody tr");
}

test("ranks the people of the month with totals, change, top model and a top 10", async ({ page, api }) => {
  await page.goto("/");
  await nav(page).getByRole("link", { name: "Usage", exact: true }).click();
  await expect(page).toHaveURL(/\/usage$/);
  await expect(page.getByRole("heading", { level: 1, name: "Usage" })).toBeVisible();
  await expect(page).toHaveTitle("Usage · Portal for agentgateway");
  await expect(
    page.getByRole("navigation", { name: "Usage by" }).getByRole("link", { name: "People" }),
  ).toHaveAttribute("aria-current", "page");

  await expect(bodyRows(page)).toHaveCount(4);
  await expect(bodyRows(page).nth(0)).toHaveText(
    /admin1@example\.org\s*0b6f3c1e-admin1\s*€6\.30\s*\+110 %\s*61 k\s*132\s*medium\s*11 Dec, 13:55\s*100 %\s*€25\.00 of €25\.00 · Tier small, per person\s*Used up/,
  );
  await expect(bodyRows(page).nth(1)).toHaveText(/Ada Brenner.*€1\.30\s*−19 %.*low/);
  await expect(bodyRows(page).nth(2)).toHaveText(/9e2f41b7-bob\s*€0\.90\s*\+350 %/);
  await expect(bodyRows(page).nth(3)).toHaveText(/Cy.*€0\.15\s*new/);
  await expect(page.getByText("4 people · €8.65 · 0.1 M tokens · 262 requests")).toBeVisible();

  const chart = page.getByRole("region", { name: /^Top 4 by cost · December 2026/ });
  await expect(chart.getByRole("img")).toHaveCount(4);
  await expect(chart.getByRole("img").first()).toHaveAccessibleName("admin1@example.org: €6.30");

  const query = api.calls.findLast((c) => c.path === "/usage")?.query;
  expect(Object.fromEntries(query ?? [])).toEqual({ by: "person", from: "2026-12", to: "2026-12", limit: "50" });
  await expect(page.getByRole("link", { name: "Download CSV" })).toHaveAttribute(
    "href",
    "/api/v1/usage.csv?by=person&from=2026-12&to=2026-12",
  );
});

test("drills from a cost centre to its people and a person's models and keys", async ({ page }) => {
  await page.goto("/usage");
  await page.getByRole("navigation", { name: "Usage by" }).getByRole("link", { name: "Cost centres" }).click();
  await expect(page).toHaveURL(/\/usage\?by=cost_center$/);
  await expect(bodyRows(page)).toHaveCount(4);
  await expect(bodyRows(page).nth(0)).toHaveText(/^CC-1001\s*€20\.00/);
  await expect(bodyRows(page).getByRole("link", { name: "Without cost centre" })).toBeVisible();
  await expect(page.getByText("4 cost centres · €28.35")).toBeVisible();

  await bodyRows(page).getByRole("link", { name: "CC-1001" }).click();
  await expect(page).toHaveURL(/\/usage\?cost_center=CC-1001$/);
  const crumbs = page.getByRole("navigation", { name: "Drill-down" });
  await expect(crumbs.getByRole("listitem")).toHaveText(["All", "CC-1001"]);
  await expect(bodyRows(page)).toHaveCount(2);

  await bodyRows(page).getByRole("link", { name: "Ada Brenner" }).click();
  await expect(page).toHaveURL(/\/usage\?by=model&cost_center=CC-1001&caller_kind=person&caller=7c1d0a52-ada$/);
  await expect(crumbs.getByRole("listitem")).toHaveText(["All", "CC-1001", "Ada Brenner"]);
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(bodyRows(page).first()).toHaveText(/^low\s*€1\.30/);

  await crumbs.getByRole("link", { name: "CC-1001" }).click();
  await expect(page).toHaveURL(/\/usage\?cost_center=CC-1001$/);
  await page.goBack();
  await expect(page).toHaveURL(/\/usage\?by=model&cost_center=CC-1001&caller_kind=person&caller=7c1d0a52-ada$/);
  await crumbs.getByRole("link", { name: "All" }).click();
  await expect(page).toHaveURL(/\/usage\?by=model$/);
  await expect(crumbs).toHaveCount(0);
});

test("ranks applications by name and drills to their models", async ({ page }) => {
  await page.goto("/usage");
  await page.getByRole("navigation", { name: "Usage by" }).getByRole("link", { name: "Applications" }).click();
  await expect(page).toHaveURL(/\/usage\?by=machine$/);
  await expect(page.getByLabel("Search applications")).toHaveAttribute("placeholder", "Name or subject");
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(bodyRows(page).first()).toHaveText(/^batch-exporter\s*svc-batch-7f3a\s*€0\.40\s*new\s*12 k\s*30\s*low/);
  await bodyRows(page).getByRole("link", { name: "batch-exporter" }).click();
  await expect(page).toHaveURL(/\/usage\?by=model&caller_kind=machine&caller=svc-batch-7f3a$/);
  await expect(page.getByRole("navigation", { name: "Drill-down" }).getByRole("listitem")).toHaveText([
    "All",
    "batch-exporter",
  ]);
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(bodyRows(page).first()).toHaveText(/^low\s*€0\.40/);
});

test("lists the keys a person owns", async ({ page }) => {
  await page.goto("/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1");
  await expect(bodyRows(page)).toHaveCount(2);
  await page.getByRole("navigation", { name: "Usage by" }).getByRole("link", { name: "Keys" }).click();
  await expect(page).toHaveURL(/\/usage\?by=key&caller_kind=person&caller=0b6f3c1e-admin1$/);
  await expect(page.getByRole("navigation", { name: "Drill-down" }).getByRole("listitem")).toHaveText([
    "All",
    "admin1@example.org",
  ]);
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(bodyRows(page).first()).toContainText("ci-report-generator");
});

test("shows an opened person the used-up budget of the cost centre as shared and blocking", async ({ page }) => {
  await page.goto("/usage?by=model&caller_kind=person&caller=9e2f41b7-bob");
  const opened = page.getByRole("region", { name: "Budgets this month" });
  const rows = opened.locator("tbody tr");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("Cost centre CC-2001");
  await expect(rows.first()).toContainText("Shared: counts everyone in the cost centre");
  await expect(rows.first()).toContainText("Used up · blocks calls");

  await page.goto("/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("Tier small, per person");
  await expect(rows.nth(0)).toContainText("Used up · blocks calls");
  await expect(rows.nth(0)).not.toContainText("Shared");
  await expect(rows.nth(1)).toContainText("Shared: counts everyone in the cost centre");
  await expect(rows.nth(1)).not.toContainText("Used up");

  await page.goto("/usage?by=model&caller_kind=person&caller=a1b24c90-cy");
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(opened).toHaveCount(0);
});

test.describe("when the rate limit service does not answer", () => {
  test.use({ scenario: { budgetsDown: true } });

  test("says so for an opened person without a budget to credit", async ({ page }) => {
    await page.goto("/usage?by=model&caller_kind=person&caller=9e2f41b7-bob");
    const opened = page.getByRole("region", { name: "Budgets this month" });
    await expect(opened.getByRole("status")).toHaveText("Budget not available right now.");
    await expect(page.getByRole("button", { name: /^Credit/ })).toHaveCount(0);
  });
});

test("shows the budget of keys for a single month only", async ({ page }) => {
  await page.goto("/usage?by=key");
  const alpha = bodyRows(page).filter({ hasText: "opencode-team-alpha" });
  await expect(alpha).toContainText("€12.40 of €20.00");
  await expect(alpha.getByRole("img", { name: "62 percent of the budget used" })).toBeVisible();
  await expect(alpha.getByRole("link", { name: "Key page" })).toHaveAttribute("href", "/keys/opencode-team-alpha");

  await page.getByLabel("From", { exact: true }).selectOption({ label: "November 2026" });
  await expect(page).toHaveURL(/\/usage\?by=key&from=2026-11$/);
  await expect(bodyRows(page).filter({ hasText: "opencode-team-alpha" })).toContainText("€22.40");
  await expect(bodyRows(page).filter({ hasText: "opencode-team-alpha" }).getByRole("img")).toHaveCount(0);

  await page.getByLabel("To", { exact: true }).selectOption({ label: "October 2026" });
  await expect(page.getByRole("alert")).toHaveText("Choose a From month that is not after the To month.");
  await expect(page.getByRole("link", { name: "Download CSV" })).toHaveCount(0);
});

test("sorts on the server and searches by name", async ({ page, api }) => {
  await page.goto("/usage");
  await expect(bodyRows(page)).toHaveCount(4);

  await table(page).getByRole("button", { name: "Requests" }).click();
  await expect(page).toHaveURL(/\/usage\?sort=requests$/);
  await expect(table(page).getByRole("columnheader", { name: "Requests" })).toHaveAttribute("aria-sort", "descending");
  await expect(bodyRows(page).first()).toContainText("admin1@example.org");
  await table(page).getByRole("button", { name: "Requests" }).click();
  await expect(page).toHaveURL(/\/usage\?sort=requests&dir=asc$/);
  await expect(bodyRows(page).first()).toContainText("Cy");
  expect(api.calls.findLast((c) => c.path === "/usage")?.query.get("dir")).toBe("asc");
  await expect(page.getByRole("region", { name: /^Bottom 4 by requests/ })).toBeVisible();
  await table(page).getByRole("button", { name: "Requests" }).click();
  await expect(page).toHaveURL(/\/usage$/);

  const search = page.getByLabel("Search people");
  await search.fill("brenner");
  await search.press("Enter");
  await expect(page).toHaveURL(/\/usage\?q=brenner$/);
  await expect(bodyRows(page)).toHaveCount(1);
  await expect(bodyRows(page).first()).toContainText("Ada Brenner");

  await search.fill("nobody");
  await search.press("Enter");
  await expect(bodyRows(page).first()).toHaveText("No people in December 2026 match “nobody”.");
});

test.describe("when the journal cannot be read", () => {
  test.use({ scenario: { usageDown: true } });

  test("says so", async ({ page }) => {
    await page.goto("/usage");
    await expect(page.getByText("The journal cannot be read right now.")).toBeVisible();
  });
});

test.describe("with several gateways", () => {
  test.use({ scenario: { gateways: true } });

  test("filters by gateway from the sidebar and keeps it", async ({ page, api }) => {
    await page.goto("/usage?by=key");
    await expect(page.getByLabel("Gateway of the calls")).toHaveValue("");
    await expect(table(page).getByRole("columnheader", { name: "Gateway" })).toBeVisible();
    await page.getByLabel("Gateway of the calls").selectOption({ label: "Staging" });
    await expect(page).toHaveURL(/\/usage\?by=key&gateway=staging$/);
    expect(api.calls.findLast((c) => c.path === "/usage")?.query.get("gateway")).toBe("staging");
    await expect(table(page).getByRole("columnheader", { name: "Gateway" })).toHaveCount(0);
  });
});
