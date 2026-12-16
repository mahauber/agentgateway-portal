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
  await expect(cc.getByRole("row", { name: /CC-1001/ })).toContainText("€61.30");
  await expect(cc.getByRole("row", { name: /Every other value/ })).toContainText("€200.00");

  const org = page.getByRole("region", { name: "Organisation" });
  await expect(org.getByRole("row", { name: /Every call/ })).toContainText("Not confirmed");
});

test("an admin sets an amount for a cost centre with a reason", async ({ page, api }) => {
  await openBudgets(page);
  const cc = page.getByRole("region", { name: "Cost centre" });
  await cc.getByRole("button", { name: "Set amount" }).click();

  const dialog = page.getByRole("dialog", { name: "Set an amount: Cost centre" });
  await dialog.getByLabel("Cost centre").fill("CC-2001");
  await dialog.getByLabel("Amount a month (€)").fill("50000");
  await dialog.getByRole("button", { name: "Save amount" }).click();
  await expect(dialog.getByText("The amount may be at most €42949.67295")).toBeVisible();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Amount a month (€)").fill("300");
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

test("Usage and My usage show the budgets of the current month", async ({ page }) => {
  await page.goto("/usage");
  await expect(page.getByRole("region", { name: "Organisation budget" })).toContainText("€812.40 of €10,000.00");
  const admin1 = page.getByRole("row", { name: /admin1@example.org/ });
  await expect(admin1).toContainText("€26.10 of €25.00 · Tier small, per person");
  await expect(admin1).toContainText("Used up since");

  await page.goto("/my-usage");
  const mine = page.getByRole("region", { name: "My budgets this month" });
  await expect(mine.getByRole("row", { name: /Tier small, per person/ })).toContainText("€25.00");
});

test.describe("as a person who is not an admin", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("the budgets page is for admins only", async ({ page }) => {
    await page.goto("/budgets");
    await expect(page.getByRole("heading", { name: "Admins only" })).toBeVisible();
    await expect(nav(page).getByRole("link", { name: "Budgets" })).toHaveCount(0);
  });
});
