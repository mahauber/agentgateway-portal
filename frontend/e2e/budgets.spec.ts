import { EMPLOYEE } from "./fixtures/data.ts";
import { expect, nav, test } from "./helpers.ts";

async function openBudgets(page: import("@playwright/test").Page) {
  await page.goto("/budgets");
  await expect(page.getByRole("heading", { level: 1, name: "Budgets" })).toBeVisible();
  await expect(page.getByText("Loading…")).toHaveCount(0);
}

test("the budgets page lists each budget with its amounts, their source and state", async ({ page }) => {
  await openBudgets(page);
  await expect(nav(page).getByRole("link", { name: "Budgets" })).toHaveAttribute("aria-current", "page");

  const tier = page.getByRole("region", { name: "Tier, per person" });
  await expect(tier.getByRole("row", { name: /small/ })).toContainText("€25.00");
  await expect(tier.getByRole("row", { name: /small/ })).toContainText("overrides Git's €20.00");
  await expect(tier.getByRole("row", { name: /large/ })).toContainText("Git");

  const cc = page.getByRole("region", { name: "Cost centre" });
  await expect(cc.getByRole("row", { name: /CC-1001/ })).toContainText("Saved");
  await expect(cc.getByRole("row", { name: /CC-1001/ })).toContainText("not yet loaded by 1 of 2 rate limit replicas");
  await expect(cc.getByRole("row", { name: /CC-1001/ })).not.toContainText("10.244.0.7");
  await expect(cc.getByTitle(/10\.244\.0\.7:8081 answers no limit/)).toHaveCount(1);
  await expect(page.getByText(/at most €42,949\.67 a counter and month/)).toBeVisible();
  await expect(cc.getByRole("row", { name: /CC-1001/ })).toContainText("€61.30");
  await expect(cc.getByRole("row", { name: /Every other cost centre/ })).toContainText("€200.00");
  await expect(cc.getByText("Alerts to billing at 90 %, 100 % of each amount")).toBeVisible();

  const org = page.getByRole("region", { name: "Organisation" });
  await expect(org.getByRole("row", { name: /Every call/ })).toContainText("Not confirmed");
  await expect(org.getByText("Alerts to platform-admins at 80 %, 100 % of the amount")).toBeVisible();
  await expect(tier.getByText(/Alerts to|No alerts/)).toHaveCount(0);
});

test("an admin sets an amount for a cost centre with a reason", async ({ page, api }) => {
  await openBudgets(page);
  const cc = page.getByRole("region", { name: "Cost centre" });
  await cc.getByRole("button", { name: "Set amount" }).click();

  const dialog = page.getByRole("dialog", { name: "Set an amount: Cost centre" });
  await dialog.getByLabel("Cost centre").fill("CC-2001");
  await dialog.getByLabel("Amount a month (EUR)").fill("50000");
  await dialog.getByRole("button", { name: "Save amount" }).click();
  await expect(dialog.getByText("The amount may be at most €42,949.67")).toBeVisible();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Amount a month (EUR)").fill("300");
  await dialog.getByLabel("Reason").fill("Plan for the search team");
  await dialog.getByRole("button", { name: "Save amount" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(cc.getByRole("row", { name: /CC-2001/ })).toContainText("€300.00");

  const [write] = api.writes();
  expect(write.path).toBe("/budgets/amounts");
  expect(write.body).toEqual({
    dimension: "cost_center",
    values: ["CC-2001"],
    amount: "300.00",
    seen: null,
    reason: "Plan for the search team",
  });

  await page.goto("/audit?kind=amount");
  const row = page.getByRole("row", { name: /cost_center: CC-2001/ });
  await expect(row).toContainText("Amount set");
  await expect(row).toContainText("none → €300.00");
});

test("removing an amount set in the portal brings back the amount from Git", async ({ page, api }) => {
  await openBudgets(page);
  const tier = page.getByRole("region", { name: "Tier, per person" });
  await tier.getByRole("button", { name: "Remove the amount of small" }).click();

  const dialog = page.getByRole("dialog", { name: "Remove the amount of small?" });
  await expect(dialog.getByText("The amount from Git, €20.00, applies again.")).toBeVisible();
  await dialog.getByLabel("Reason").fill("Back to the plan");
  await dialog.getByRole("button", { name: "Remove amount" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const row = tier.getByRole("row", { name: /small/ });
  await expect(row).toContainText("€20.00");
  await expect(row).toContainText("Git");
  await expect(row.getByRole("button", { name: /Remove/ })).toHaveCount(0);
  expect(api.writes()[0].body).toMatchObject({ amount: null, seen: "25.00" });
});

test("Usage shows an opened person's budgets and My usage the own ones of the current month", async ({ page }) => {
  await page.goto("/usage");
  await expect(page.getByRole("region", { name: "Organisation budget" })).toContainText("€812.40 of €10,000.00");
  await expect(page.getByRole("region", { name: "Budgets this month" })).toHaveCount(0);

  await page.getByRole("link", { name: "admin1@example.org" }).click();
  const opened = page.getByRole("region", { name: "Budgets this month" });
  const tier = opened.getByRole("row", { name: /Tier small, per person/ });
  await expect(tier).toContainText("€25.00");
  await expect(tier).toContainText("Used up");
  await expect(opened).toContainText("can differ by cents from the sum of the calls");

  await page.goto("/my-usage");
  const mine = page.getByRole("region", { name: "My budgets this month" });
  await expect(mine.getByRole("row", { name: /Tier small, per person/ })).toContainText("€25.00");
  await expect(mine).toContainText("can differ by cents from the sum of your calls");
});

test.describe("on a gateway without budget policies", () => {
  test.use({ scenario: { budgetsOff: true } });

  test("the page Budgets says that budgets are not set up, without an error", async ({ page }) => {
    await openBudgets(page);
    await expect(page.getByText("Budgets are not set up for this gateway.")).toBeVisible();
    await expect(page.getByRole("link", { name: "How to set them up" })).toHaveAttribute("href", /budgets/);
    await expect(page.getByRole("alert")).toHaveCount(0);
    await expect(page.getByRole("heading", { name: "Requests" })).toHaveCount(0);
  });
});

test.describe("with the rate limit service down", () => {
  test.use({ scenario: { budgetsDown: true } });

  test("Usage and My usage show the journal's costs and say the budget is not available", async ({ page }) => {
    await page.goto("/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1");
    await expect(page.getByRole("region", { name: "Budgets this month" })).toContainText(
      "Budget not available right now.",
    );
    await expect(page.getByRole("table").last()).toBeVisible();

    await page.goto("/my-usage");
    await expect(page.getByRole("region", { name: "My budgets this month" })).toContainText(
      "Budget not available right now.",
    );
    await expect(page.getByRole("region", { name: /^Spend in / })).toBeVisible();
  });

  test("the list of people and the page Budgets say the use is not available", async ({ page }) => {
    await page.goto("/usage");
    const admin1 = page.getByRole("row", { name: /admin1@example\.org/ });
    await expect(admin1).toContainText("€6.30");
    await expect(admin1).toContainText("Not available right now");

    await openBudgets(page);
    const pot = page.getByRole("row", { name: /CC-1001/ });
    await expect(pot).toContainText("Not available right now");
    await expect(page.getByRole("row", { name: /Every other cost centre/ })).toContainText("–");
  });
});

test.describe("as a person who is not an admin", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("the budgets page is for admins only", async ({ page }) => {
    await page.goto("/budgets");
    await expect(page.getByRole("heading", { name: "Admins only" })).toBeVisible();
    await expect(nav(page).getByRole("link", { name: "Budgets" })).toHaveCount(0);
  });
});
