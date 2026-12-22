import { expect, openKeys, test } from "./helpers.ts";

test.use({ viewport: { width: 412, height: 892 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });

test("on a phone the keys are cards and a floating button adds one", async ({ page }) => {
  await openKeys(page);
  await expect(page.getByRole("table")).toBeHidden();
  const cards = page.getByRole("list", { name: "Keys" }).getByRole("listitem");
  await expect(cards).toHaveCount(7);
  await expect(cards.first()).toContainText("opencode-team-alpha");
  await expect(cards.first()).toContainText("Active");
  await expect(cards.first()).toContainText("91 %");
  await expect(cards.first()).toContainText("CC-1001 · €20.00 · until 1 Mar 2027");
  await expect(cards.nth(3)).toContainText("CC-3002 · €2.00 · old key until 18 Dec");

  const attention = page.getByRole("region", { name: "Needs attention · 4" });
  await expect(attention).toContainText(
    "opencode-team-alpha 80 % of budget · jira-summaries over budget · grafana-assistant rotating · manual-test not from portal",
  );
  await expect(page.getByLabel("Status")).toBeHidden();

  await page.getByLabel("Search").fill("jira");
  await expect(cards).toHaveCount(1);

  const fab = page.getByRole("button", { name: "New key" });
  await expect(fab).toBeVisible();
  const box = await fab.boundingBox();
  expect(box && box.height >= 44 && box.x + box.width > 380).toBe(true);
  await fab.click();
  await expect(page.getByRole("dialog", { name: "New virtual key" })).toBeVisible();
  await page.keyboard.press("Escape");

  await cards.first().getByRole("link").click();
  await expect(page.getByRole("heading", { level: 1, name: "jira-summaries" })).toBeVisible();
});

test("on a phone a budget's alerts wrap below its title inside the card", async ({ page }) => {
  await page.goto("/budgets");
  const cc = page.getByRole("region", { name: "Cost centre" });
  const line = cc.getByText("Alerts to billing at 90 %, 100 % of each amount");
  await expect(line).toBeVisible();
  const card = await cc.boundingBox();
  const box = await line.boundingBox();
  expect(card && box && box.x >= card.x && box.x + box.width <= card.x + card.width).toBe(true);
});

test("on a phone the budgets of an opened person scroll inside their card", async ({ page }) => {
  await page.goto("/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1");
  await expect(page.getByRole("columnheader", { name: "Actions" })).toBeAttached();
  const widths = await page.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
  expect(widths).toEqual([412, 412]);
});
