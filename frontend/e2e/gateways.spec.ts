import { NEW_KEY } from "./fixtures/data.ts";
import { expect, nav, openKeys, test } from "./helpers.ts";

test("with one gateway there is no switch and no gateway parameter", async ({ page, api }) => {
  await openKeys(page);
  await expect(page.getByLabel("Gateway", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Gateway / })).toHaveCount(0);
  await expect(nav(page).getByRole("link", { name: "Audit log" })).toHaveAttribute("href", "/audit");
  await page.goto("/costs");
  await expect(page.getByRole("region", { name: "Total" })).toBeVisible();
  await expect(page.getByLabel("Gateway", { exact: true })).toHaveCount(0);
  await expect(page.getByLabel("Gateway of the costs")).toHaveCount(0);
  await expect(page.getByRole("region", { name: "By gateway" })).toHaveCount(0);
  await page.goto("/calls");
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.getByLabel("Gateway of the calls")).toHaveCount(0);
  await expect(page.getByRole("columnheader", { name: "Gateway" })).toHaveCount(0);
  expect(api.calls.filter((c) => c.query.has("gateway"))).toEqual([]);
});

test.describe("with two gateways", () => {
  test.use({ scenario: { gateways: true } });

  test("the sidebar switches the key list to another gateway and keeps it in the address", async ({ page, api }) => {
    await openKeys(page);
    const gateway = page.getByLabel("Gateway", { exact: true });
    await expect(gateway).toHaveValue("default");
    await expect(page.getByText("Production · 7 keys in ai-gateway-keys")).toBeVisible();

    await gateway.selectOption({ label: "Staging" });
    await expect(page).toHaveURL(/\/\?gateway=staging$/);
    await expect(page.getByText("Staging · 1 key in ai-staging-keys")).toBeVisible();
    await expect(page.getByRole("link", { name: "staging-smoke" })).toHaveAttribute(
      "href",
      "/keys/staging-smoke?gateway=staging",
    );
    await expect(page.getByText("on ai-staging/agentgateway")).toBeVisible();
    await expect(nav(page).getByRole("link", { name: "Audit log" })).toHaveAttribute("href", "/audit?gateway=staging");
    expect(api.calls.some((c) => c.path === "/keys" && c.query.get("gateway") === "staging")).toBe(true);
    expect(api.calls.some((c) => c.path === "/gateway" && c.query.get("gateway") === "staging")).toBe(true);

    await page.getByRole("link", { name: "staging-smoke" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "staging-smoke" })).toBeVisible();
    await expect(page.getByText("gateway Staging")).toBeVisible();

    await gateway.selectOption({ label: "Production" });
    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByText("Production · 7 keys in ai-gateway-keys")).toBeVisible();

    expect(await page.evaluate(() => Object.keys(localStorage).filter((k) => k !== "theme"))).toEqual([]);
    expect(await page.evaluate(() => sessionStorage.length)).toBe(0);
  });

  test("a key created on another gateway goes to that gateway", async ({ page, api }) => {
    await page.goto("/?gateway=staging");
    await expect(page.getByText("Staging · 1 key in ai-staging-keys")).toBeVisible();
    await page.getByRole("button", { name: "New key" }).click();
    const dialog = page.getByRole("dialog", { name: "New virtual key" });
    await dialog.getByLabel("Name").fill("staging-load");
    await dialog.getByLabel("Cost centre").fill("CC-2001");
    await dialog.getByLabel("Monthly budget (EUR)").fill("5");
    await dialog.getByRole("checkbox", { name: "low" }).check();
    await dialog.getByRole("button", { name: "Create key" }).click();
    const created = page.getByRole("dialog", { name: "Key created: staging-load" });
    await expect(created.getByLabel("Key", { exact: true })).toHaveText(NEW_KEY);
    await expect(created.getByText("export OPENAI_BASE_URL=https://ai-staging.example.com/v1")).toBeVisible();

    const [write] = api.writes();
    expect(write.path).toBe("/keys");
    expect(write.query.get("gateway")).toBe("staging");
    expect(api.calls.some((c) => c.path === "/models" && c.query.get("gateway") === "staging")).toBe(true);
  });

  test("the audit log reads the selected gateway", async ({ page, api }) => {
    await page.goto("/audit?gateway=staging");
    await expect(page.getByText("Staging · Every write to a key")).toBeVisible();
    await expect(page.getByRole("link", { name: "Download CSV" })).toHaveAttribute("href", /gateway=staging/);
    expect(api.calls.some((c) => c.path === "/audit" && c.query.get("gateway") === "staging")).toBe(true);
  });

  test("an unknown gateway in the address is reported", async ({ page }) => {
    await page.goto("/?gateway=nowhere");
    await expect(page.getByText("no such gateway").first()).toBeVisible();
  });

  test("the cost data page shows all gateways and filters by one", async ({ page, api }) => {
    await page.goto("/costs");
    await expect(page.getByRole("region", { name: "By gateway" })).toContainText(
      "By gateway Production €411.16 · Staging €1.20",
    );
    const filter = page.getByLabel("Gateway of the costs");
    await expect(filter).toHaveValue("");
    await expect(page.getByLabel("Gateway", { exact: true })).toHaveValue("");
    await expect(
      page.getByRole("columnheader", { name: "Tags (gateway · cost_center · caller_kind · caller)" }),
    ).toBeVisible();
    const preview = page.getByRole("region", { name: "Preview" }).getByRole("row");
    await expect(preview.nth(1)).toContainText("default · CC-1001 · virtual_key · opencode-team-alpha");

    await filter.selectOption({ label: "Staging" });
    await expect(page).toHaveURL(/\/costs\?gateway=staging$/);
    await expect(page.getByLabel("Gateway", { exact: true })).toHaveValue("staging");
    await expect(page.getByRole("link", { name: "Download" })).toHaveAttribute(
      "href",
      "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=csv&gateway=staging",
    );
    await expect(page.locator("pre")).toContainText("&gateway=staging");
    await expect(page.getByRole("region", { name: "By gateway" })).toHaveCount(0);
    await expect(preview).toHaveCount(2);
    await expect(preview.nth(1)).toContainText("staging · CC-2001 · virtual_key · staging-smoke");
    expect(api.calls.some((c) => c.path === "/costs/summary" && c.query.get("gateway") === "staging")).toBe(true);
    expect(api.calls.some((c) => c.path === "/focus/preview" && c.query.get("gateway") === "staging")).toBe(true);

    await nav(page).getByRole("link", { name: "Keys" }).click();
    await expect(page).toHaveURL(/\/\?gateway=staging$/);
    await expect(page.getByText("Staging · 1 key in ai-staging-keys")).toBeVisible();
  });

  test("the call log shows the gateway of each call and filters by one", async ({ page, api }) => {
    await page.goto("/calls");
    await expect(page.getByRole("columnheader", { name: "Gateway" })).toBeVisible();
    await expect(page.getByRole("cell", { name: "Production" }).first()).toBeVisible();
    await page.getByLabel("Gateway of the calls").selectOption({ label: "Staging" });
    await expect(page).toHaveURL(/\/calls\?gateway=staging$/);
    await expect(page.getByText("match the filters")).toBeVisible();
    await expect(page.getByRole("columnheader", { name: "Gateway" })).toHaveCount(0);
    expect(api.calls.some((c) => c.path === "/calls" && c.query.get("gateway") === "staging")).toBe(true);
  });

  test("the collapsed sidebar shows the gateway and expands to switch", async ({ page }) => {
    await page.setViewportSize({ width: 900, height: 800 });
    await page.goto("/?gateway=staging");
    const button = page.getByRole("button", { name: "Gateway Staging, expand the sidebar to switch" });
    await expect(button).toBeVisible();
    await button.click();
    await expect(page.getByLabel("Gateway", { exact: true })).toHaveValue("staging");
  });
});
