import { expect, nav, openKeys, test } from "./helpers.ts";

test("a new key picks an alert channel by name and its own thresholds", async ({ page, api }) => {
  await openKeys(page);
  await page.getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  const channel = dialog.getByLabel("Alert channel");
  await expect(channel).toHaveValue("");
  await expect(channel.getByRole("option")).toHaveText(["None", "search-team", "billing"]);
  await expect(dialog.getByLabel("Alert thresholds (%)")).toHaveCount(0);
  await expect(dialog.getByText("hooks.", { exact: false })).toHaveCount(0);

  await channel.selectOption("search-team");
  const thresholds = dialog.getByLabel("Alert thresholds (%)");
  await expect(thresholds).toHaveAttribute("placeholder", "80, 100");
  await expect(dialog.getByText("Shares of the monthly budget; empty: 80 %, 100 %")).toBeVisible();
  await thresholds.fill("90, 50");
  await dialog.getByLabel("Name").fill("search-alerts");
  await dialog.getByLabel("Purpose").fill("Search ranking experiments.");
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("Up to 10 whole percentages from 1 to 1000, ascending, such as 50, 90.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await thresholds.fill("50, 90");
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByRole("dialog", { name: "Key created: search-alerts" })).toBeVisible();
  const [write] = api.writes();
  expect(write.body).toMatchObject({
    name: "search-alerts",
    alerts: { channel: "search-team", budget_thresholds: [50, 90] },
  });
});

test("an edit moves a key's alerts to another channel and stops them", async ({ page, api }) => {
  await page.goto("/keys/demo");
  const details = page.getByRole("region", { name: "Details" });
  await expect(details).toHaveText(/Alerts\s*None/);

  await page.getByRole("button", { name: "Edit", exact: true }).click();
  let dialog = page.getByRole("dialog", { name: "Edit demo" });
  await dialog.getByLabel("Alert channel").selectOption("billing");
  await dialog.getByLabel("Reason").fill("Billing watches the demo");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(details).toHaveText(/Alerts\s*To billing, at 80 %, 100 % of the budget/);

  await page.getByRole("button", { name: "Edit", exact: true }).click();
  dialog = page.getByRole("dialog", { name: "Edit demo" });
  await expect(dialog.getByLabel("Alert channel")).toHaveValue("billing");
  await dialog.getByLabel("Alert channel").selectOption("");
  await dialog.getByLabel("Reason").fill("Quiet again");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(details).toHaveText(/Alerts\s*None/);

  expect(api.writes().map((w) => w.body)).toEqual([
    { alerts: { channel: "billing" }, reason: "Billing watches the demo" },
    { alerts: { channel: "" }, reason: "Quiet again" },
  ]);
});

test.describe("without alert channels", () => {
  test.use({ scenario: { noAlertChannels: true } });

  test("the key forms offer no alert channel and the page says how to define one", async ({ page }) => {
    await openKeys(page);
    await page.getByRole("button", { name: "New key" }).click();
    await expect(page.getByRole("dialog", { name: "New virtual key" }).getByLabel("Alert channel")).toHaveCount(0);
    await page.keyboard.press("Escape");

    await page.goto("/alerts");
    await expect(page.getByText("No channels are defined.")).toBeVisible();
    await expect(page.getByRole("cell", { name: "No alerts sent yet." })).toBeVisible();
  });
});

test("the alerts page lists the channels by name and the history, newest first", async ({ page }) => {
  await openKeys(page);
  await nav(page).getByRole("link", { name: "Alerts" }).click();
  await expect(page).toHaveURL(/\/alerts$/);
  await expect(page.getByRole("heading", { level: 1, name: "Alerts" })).toBeVisible();

  const channels = page.getByRole("region", { name: "Channels" });
  await expect(channels.getByRole("row")).toHaveCount(4);
  await expect(channels.getByRole("row").nth(1)).toContainText("search-teamSlackAlerts of the keys that choose it");
  await expect(channels.getByRole("row").nth(3)).toContainText("platform-adminsSigned webhookLost prices of models");
  await expect(page.getByText("https://", { exact: false })).toHaveCount(0);

  const history = page.getByRole("region", { name: "Sent alerts" });
  const rows = history.getByRole("row");
  await expect(rows).toHaveCount(5);
  await expect(rows.nth(1)).toContainText("Budget threshold 80 %");
  await expect(rows.nth(1).getByRole("link", { name: "opencode-team-alpha" })).toHaveAttribute(
    "href",
    "/keys/opencode-team-alpha",
  );
  await expect(rows.nth(2)).toContainText("Price lost");
  await expect(rows.nth(2)).toContainText("Failed");
  await expect(rows.nth(2)).toContainText("the channel answered 404: no such hook");
  await expect(rows.nth(2)).toContainText("4 tries");
  await expect(rows.nth(3).getByRole("link", { name: "ci-nightly" })).toHaveAttribute(
    "href",
    "/keys/ci-nightly?gateway=staging",
  );
  await expect(rows.nth(4)).toContainText("Cost centre budget 90 %");
  await expect(rows.nth(4).getByRole("link", { name: "cost_center · CC-1001", exact: true })).toHaveAttribute(
    "href",
    "/budgets",
  );
});

test("a test message per channel reports whether it was sent and lands in the history", async ({ page, api }) => {
  await page.goto("/alerts");
  await page.getByRole("button", { name: "Send a test message to search-team" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Test message sent." })).toBeVisible();

  await page.getByRole("button", { name: "Send a test message to billing" }).click();
  await expect(
    page.getByRole("status").filter({ hasText: "Not sent: the channel answered 400: Invalid webhook request" }),
  ).toBeVisible();

  const writes = api.writes();
  expect(writes.map((w) => [w.method, w.path, w.headers["x-portal-request"]])).toEqual([
    ["POST", "/alerts/channels/search-team/test", "1"],
    ["POST", "/alerts/channels/billing/test", "1"],
  ]);
  const rows = page.getByRole("region", { name: "Sent alerts" }).getByRole("row");
  await expect(rows).toHaveCount(7);
  await expect(rows.nth(1)).toContainText("Test message");
  await expect(rows.nth(1)).toContainText("billing");
});
