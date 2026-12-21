import { ADMIN, EMPLOYEE } from "./fixtures/data.ts";
import { expect, openKeys, test } from "./helpers.ts";

test.describe("in an installation that prices in USD", () => {
  test.use({ scenario: { me: { ...ADMIN, currency: "USD" } } });

  test("the key list and the new-key form show amounts in USD", async ({ page, api }) => {
    await openKeys(page);
    await expect(
      page.getByText("7 keys in ai-gateway-keys · December 2026 · spend $24.66, of it $0.08 by revoked keys"),
    ).toBeVisible();
    const alpha = page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /opencode-team-alpha/ });
    await expect(alpha).toContainText("$20.00");

    await page.getByRole("button", { name: "New key" }).click();
    const dialog = page.getByRole("dialog", { name: "New virtual key" });
    await expect(dialog.getByText("At most $50.00 per key")).toBeVisible();
    await dialog.getByLabel("Name").fill("opencode-team-gamma");
    await dialog.getByLabel("Cost centre").fill("CC-1003");
    await dialog.getByRole("checkbox", { name: "low" }).check();
    await dialog.getByLabel("Monthly budget (USD)").fill("budget");
    await dialog.getByRole("button", { name: "Create key" }).click();
    await expect(dialog.getByText("An amount in USD above zero, such as 15.00.")).toBeVisible();

    await dialog.getByLabel("Monthly budget (USD)").fill("$12.50");
    await dialog.getByRole("button", { name: "Create key" }).click();
    const created = page.getByRole("dialog", { name: "Key created: opencode-team-gamma" });
    await expect(created).toContainText("$12.50 per month");
    expect(api.writes()[0].body).toMatchObject({ name: "opencode-team-gamma", monthly_budget: "12.50" });
  });
});

test.describe("a person in an installation that prices in USD", () => {
  test.use({ scenario: { me: { ...EMPLOYEE, currency: "USD" } } });

  test("My usage shows the spend and the calls without a price in USD", async ({ page }) => {
    await page.goto("/my-usage");
    await expect(page.getByRole("region", { name: "Spend in December" })).toContainText("$0.66");
    await expect(page.getByRole("region", { name: "Calls in December" })).toContainText(
      "2 without a price, recorded at $0",
    );
  });
});
