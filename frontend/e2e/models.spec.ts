import { expect, nav, test } from "./helpers.ts";

async function openModels(page: import("@playwright/test").Page, path = "/models") {
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1, name: "Models" })).toBeAttached();
  await expect(page.getByText("Loading…")).toHaveCount(0);
}

const group = (page: import("@playwright/test").Page, name: string) =>
  page.getByRole("rowgroup", { name, exact: true });

test("the page lists virtual models with their targets in order and what calls were charged at", async ({
  page,
  api,
}) => {
  await openModels(page);
  await expect(nav(page).getByRole("link", { name: "Models" })).toHaveAttribute("aria-current", "page");

  const high = group(page, "high").getByRole("row");
  await expect(high).toHaveCount(4);
  await expect(high.nth(0)).toContainText("high Failover tried in this order");
  await expect(high.nth(1).getByRole("cell")).toHaveText([
    /1 big-model Internal/,
    "Anthropic",
    "€3.00",
    "€15.00",
    "€0.30",
    /€3\.75\s*9 Dec/,
    "11 Dec",
    "",
  ]);
  await expect(high.nth(2)).toContainText(/2 big-model-backup.*Azure.*ai-example\.openai\.azure\.com.*€3\.30/);
  await expect(high.nth(3)).toContainText(/3 base-model.*eu\.base-model-v2.*€0\.80.*in input/);

  const low = group(page, "low").getByRole("row");
  await expect(low.nth(1)).toContainText('llmRequest.max_tokens > 8000 && "team-search" in jwt.groups');
  await expect(low.nth(1)).toContainText("No calls since 14 Nov");
  await expect(low.nth(2)).toContainText("otherwise");
  await expect(low.nth(2)).toContainText("newest call without a price");

  const medium = group(page, "medium").getByRole("row");
  await expect(medium.nth(1)).toContainText("90 %");
  await expect(medium.nth(2)).toContainText(/10 % open\/coder-30b through open\/\*.*€0\.075/);

  await expect(group(page, "chat-preview")).toContainText("No price");
  await expect(group(page, "bge-m3")).toContainText("€0.00");
  await expect(group(page, "open/*").getByRole("row")).toHaveCount(3);
  await expect(page.getByText(/^Prices are EUR per 1 million tokens/)).toBeVisible();
  await expect(page.getByRole("main").getByRole("button")).toHaveCount(0);
  expect(api.writes()).toEqual([]);
});

test.describe("while the journal cannot be read", () => {
  test.use({ scenario: { journalDown: true } });

  test("the models show and the prices say so", async ({ page }) => {
    await openModels(page);
    await expect(page.getByRole("status")).toHaveText(
      "The journal cannot be read right now, so the prices are missing.",
    );
    await expect(group(page, "high").getByRole("row").nth(1)).toContainText("Price not available right now");
    await expect(group(page, "bge-m3")).toContainText("Price not available right now");
  });
});

test.describe("with two gateways", () => {
  test.use({ scenario: { gateways: true } });

  test("the switch shows the models of the other gateway", async ({ page, api }) => {
    await openModels(page);
    await page.getByLabel("Gateway", { exact: true }).selectOption("staging");
    await expect(page).toHaveURL("/models?gateway=staging");
    await expect(group(page, "low")).toContainText("Not accepted");
    await expect(group(page, "low")).toContainText("Accepted: NotAllowedByListeners");
    await expect(group(page, "high")).toHaveCount(0);
    expect(api.calls.filter((c) => c.path === "/models/overview").map((c) => c.query.get("gateway"))).toEqual([
      null,
      "staging",
    ]);
  });
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 412, height: 892 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });

  test("the table scrolls inside its card", async ({ page }) => {
    await openModels(page);
    await expect(group(page, "high").getByRole("row").nth(1)).toContainText("big-model");
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(412);
  });
});
