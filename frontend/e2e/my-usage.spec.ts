import { EMPLOYEE, OWNER, ROTATED_KEY } from "./fixtures/data.ts";
import { expect, nav, test } from "./helpers.ts";

test.describe("for a person without the admin role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("the start page is My usage with the month's usage and no admin navigation", async ({ page, api }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { level: 1, name: "My usage" })).toBeVisible();
    await expect(nav(page).getByRole("link")).toHaveText(["My usage"]);
    await expect(nav(page).getByRole("list")).toHaveCount(1);
    await expect(nav(page).getByRole("list", { name: "Personal" }).getByRole("link")).toHaveText(["My usage"]);
    await expect(nav(page).getByRole("link", { name: "My usage" })).toHaveAttribute("aria-current", "page");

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
    expect(paths).toEqual(["/me", "/me/budget-requests", "/me/keys", "/me/usage"]);
  });

  test("a person downloads their own data without naming anyone", async ({ page, api }) => {
    await page.goto("/my-usage");
    const downloading = page.waitForEvent("download");
    await page.getByRole("button", { name: "Download my data" }).click();
    const download = await downloading;
    expect(download.suggestedFilename()).toBe("my-data-2026-12-11.json");
    const stream = await download.createReadStream();
    let text = "";
    for await (const chunk of stream) text += chunk;
    expect(JSON.parse(text)).toMatchObject({ format: 1, ids: { journal_ids: [EMPLOYEE.name] } });
    await expect(page.getByRole("button", { name: "Download my data" })).toBeEnabled();
    await expect(page).toHaveURL("/my-usage");
    expect(api.calls.filter((c) => c.path === "/me/export").map((c) => [c.method, c.query.size, c.body])).toEqual([
      ["GET", 0, undefined],
    ]);
  });

  test.describe("while another export runs", () => {
    test.use({ scenario: { me: EMPLOYEE, exportBusy: true } });

    test("the page says why nothing was downloaded", async ({ page }) => {
      await page.goto("/my-usage");
      await page.getByRole("button", { name: "Download my data" }).click();
      await expect(page.getByRole("alert")).toHaveText(
        /Your data was not downloaded\.\s*Another export is running, yours or someone else's\. Try again in a minute\./,
      );
      await expect(page.getByRole("button", { name: "Download my data" })).toBeEnabled();
    });
  });

  test("the month selector reads earlier months and keeps the month in the address", async ({ page, api }) => {
    await page.goto("/my-usage");
    const month = page.getByRole("combobox", { name: "Month" });
    await expect(month.locator("option")).toHaveCount(13);
    await expect(month.locator("option").last()).toHaveText("December 2025");

    await month.selectOption("2026-11");
    await expect(page).toHaveURL("/my-usage?month=2026-11");
    await expect(page.getByRole("region", { name: "Spend in November" })).toBeVisible();
    await expect(page.getByRole("region", { name: "By day and model" }).getByRole("rowheader").first()).toContainText(
      "30 Nov",
    );

    await month.selectOption("2025-12");
    await expect(page.getByText("No calls in December 2025.").first()).toBeVisible();
    await expect(page.getByRole("region", { name: "Spend in December" })).toContainText("€0.00");

    await month.selectOption("2026-12");
    await expect(page).toHaveURL("/my-usage");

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

  test("My keys lists the keys of the person's groups with the owner's actions only", async ({ page }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    const rows = keys.locator("tbody tr");
    await expect(rows).toHaveCount(1);
    await expect(rows.first()).toContainText("opencode-team-alpha");
    await expect(rows.first()).toContainText("Team Alpha");
    await expect(rows.first()).toContainText("€18.20 in");
    await expect(rows.first().getByRole("img", { name: "91 percent of the budget used" })).toBeVisible();
    await expect(keys.getByRole("link")).toHaveCount(0);
    await expect(keys.getByRole("button")).toHaveText(["Request more", "Rotate", "Alerts: none", "Revoke"]);
    await expect(keys.getByRole("columnheader", { name: "Gateway" })).toHaveCount(0);
  });

  test("a member of the owning group rotates the key, sees the new value once and revokes the previous key", async ({
    page,
    api,
  }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await keys.getByRole("button", { name: "Rotate" }).click();
    const dialog = page.getByRole("dialog", { name: "Rotate opencode-team-alpha" });
    await expect(dialog.getByRole("button", { name: "7 days" })).toHaveAttribute("aria-pressed", "true");
    await dialog.getByRole("button", { name: "1 day" }).click();
    await dialog.getByLabel("Reason").fill("Laptop lost");
    await dialog.getByRole("button", { name: "Rotate" }).click();

    const shown = page.getByRole("dialog", { name: "Key rotated: opencode-team-alpha" });
    await expect(shown.getByLabel("Key", { exact: true })).toHaveText(ROTATED_KEY);
    await expect(shown.getByText("export OPENAI_BASE_URL=https://ai.example.com/v1")).toBeVisible();
    const [rotate] = api.writes();
    expect([rotate.method, rotate.path, rotate.query.get("gateway")]).toEqual([
      "POST",
      "/me/keys/opencode-team-alpha/rotate",
      "default",
    ]);
    expect(rotate.body).toEqual({ overlap_days: 1, reason: "Laptop lost" });
    expect(rotate.headers["x-portal-request"]).toBe("1");
    await shown.getByLabel("I have stored the key").check();
    await shown.getByRole("button", { name: "Done" }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(await page.content()).not.toContain(ROTATED_KEY);
    expect(await page.evaluate(() => Object.keys(localStorage).filter((k) => k !== "theme"))).toEqual([]);
    expect(await page.evaluate(() => sessionStorage.length)).toBe(0);

    await keys.getByRole("button", { name: "Revoke previous key" }).click();
    const previous = page.getByRole("dialog", { name: "Revoke the previous key of opencode-team-alpha?" });
    await previous.getByLabel("Reason").fill("Everyone has the new key");
    await previous.getByRole("button", { name: "Revoke previous key" }).click();
    await expect(previous).toHaveCount(0);
    await expect(keys.getByRole("button", { name: "Revoke previous key" })).toHaveCount(0);
    const revoke = api.writes()[1];
    expect([revoke.path, revoke.headers["if-match"]]).toEqual([
      "/me/keys/opencode-team-alpha/revoke-previous",
      '"opencode-team-alpha-2"',
    ]);
    expect(
      api.revisions.filter((r) => r.name === "opencode-team-alpha").map((r) => [r.action, r.actor]),
    ).toContainEqual(["previous_revoked", "employee1"]);
    expect(api.calls.filter((c) => !c.path.startsWith("/me"))).toEqual([]);
  });

  test("a member chooses the key's alert channel among those offered to keys", async ({ page, api }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await keys.getByRole("button", { name: "Alerts: none" }).click();
    const dialog = page.getByRole("dialog", { name: "Alerts of opencode-team-alpha" });
    const channel = dialog.getByLabel("Alert channel");
    await expect(channel.locator("option")).toHaveText(["None", "search-team", "billing"]);
    await expect(dialog.getByRole("button", { name: "Save" })).toBeDisabled();
    await channel.selectOption("search-team");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog.getByText("A reason is required.")).toBeVisible();
    await dialog.getByLabel("Reason").fill("Alerts to our channel");
    await dialog.getByRole("button", { name: "Save" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(keys.getByRole("button", { name: "Alerts: search-team" })).toBeVisible();
    const [write] = api.writes();
    expect([write.method, write.path, write.headers["if-match"]]).toEqual([
      "PATCH",
      "/me/keys/opencode-team-alpha",
      '"opencode-team-alpha-1"',
    ]);
    expect(write.body).toEqual({ alerts: { channel: "search-team" }, reason: "Alerts to our channel" });
  });

  test("the address of a page outside the navigation keeps the page closed", async ({ page, api }) => {
    for (const path of ["/costs", "/calls", "/audit", "/alerts", "/usage", "/budgets"]) {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1, name: "No access" })).toBeVisible();
    }
    expect(api.calls.filter((c) => !["/me", "/me/usage", "/me/keys"].includes(c.path))).toEqual([]);
  });
});

test.describe("for the person named as a key's owner", () => {
  test.use({ scenario: { me: OWNER } });

  test("an expired key offers no actions, and a revoked key leaves the list", async ({ page, api }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await expect(keys.locator("tbody tr")).toHaveCount(2);
    const expired = keys.getByRole("row", { name: /legacy-batch/ });
    await expect(expired).toContainText("Expired");
    await expect(expired.getByRole("button")).toHaveCount(0);

    const rotating = keys.getByRole("row", { name: /grafana-assistant/ });
    await expect(rotating.getByRole("button")).toHaveText([
      "Request more",
      "Rotate",
      "Revoke previous key",
      "Alerts: billing",
      "Revoke",
    ]);
    await rotating.getByRole("button", { name: "Revoke", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Revoke grafana-assistant?" });
    await dialog.getByLabel("Reason").fill("Not needed any more");
    await expect(dialog.getByRole("button", { name: "Revoke key" })).toBeDisabled();
    await dialog.getByLabel("Type the name to confirm").fill("grafana-assistant");
    await dialog.getByRole("button", { name: "Revoke key" }).click();
    await expect(keys.locator("tbody tr")).toHaveCount(1);
    const [write] = api.writes();
    expect([write.path, write.body]).toEqual([
      "/me/keys/grafana-assistant/revoke",
      { reason: "Not needed any more", confirm_name: "grafana-assistant" },
    ]);
    expect(api.revisions.at(-1)).toMatchObject({ name: "grafana-assistant", action: "revoked", actor: "employee2" });
  });
});

test.describe("when someone else changed the key meanwhile", () => {
  test.use({ scenario: { me: OWNER, changedByOthers: true } });

  test("My usage says so and shows the key as it is now", async ({ page }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await keys.getByRole("button", { name: "Revoke previous key" }).click();
    const dialog = page.getByRole("dialog", { name: "Revoke the previous key of grafana-assistant?" });
    await dialog.getByLabel("Reason").fill("Done");
    await dialog.getByRole("button", { name: "Revoke previous key" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(keys.getByRole("alert")).toContainText("The key was changed meanwhile.");
  });
});

test.describe("when the journal cannot be read", () => {
  test.use({ scenario: { me: EMPLOYEE, journalDown: true } });

  test("My usage says so and still lists the keys", async ({ page }) => {
    await page.goto("/my-usage");
    await expect(page.getByRole("alert")).toContainText("Your usage could not be loaded.");
    await expect(page.getByRole("region", { name: "My keys" })).toContainText("not available");
  });
});

test.describe("when the sign-in carries no person id", () => {
  test.use({ scenario: { me: EMPLOYEE, noPersonId: true } });

  test("My usage says the person id is missing instead of an empty month, and still lists the keys", async ({
    page,
  }) => {
    await page.goto("/my-usage");
    await expect(page.getByRole("alert")).toContainText("Your calls cannot be found.");
    await expect(page.getByRole("alert")).toContainText("Your sign-in carries no person id");
    await expect(page.getByRole("region", { name: "Spend in December" })).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Spend by model" })).toHaveCount(0);
    await expect(page.getByText("No calls in December.")).toHaveCount(0);
    await expect(page.getByRole("combobox", { name: "Month" })).toHaveCount(0);
    await expect(page.getByRole("region", { name: "My keys" }).locator("tbody tr").first()).toBeVisible();
  });
});

test.describe("with several gateways", () => {
  test.use({ scenario: { me: EMPLOYEE, gateways: true } });

  test("My keys names the gateway of each key", async ({ page }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await expect(keys.getByRole("columnheader", { name: "Gateway" })).toBeVisible();
    await expect(keys.locator("tbody tr")).toHaveCount(2);
    await expect(keys.locator("tbody tr").first()).toContainText("opencode-team-alpha");
    await expect(keys.locator("tbody tr").first()).toContainText("default");
    await expect(keys.locator("tbody tr").nth(1)).toContainText("staging-smoke");
    await expect(keys.locator("tbody tr").nth(1)).toContainText("staging");
  });
});

test("an admin finds My usage in the navigation, with links to the own keys", async ({ page }) => {
  await page.goto("/my-usage");
  await expect(nav(page).getByRole("link")).toHaveText([
    "Keys",
    "Budgets",
    "Models",
    "Usage",
    "Calls",
    "Cost data",
    "Alerts",
    "Audit log",
    "Personal data",
    "My usage",
  ]);
  await expect(nav(page).getByRole("list", { name: "Personal" }).getByRole("link")).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(page.getByRole("heading", { level: 1, name: "My usage" })).toBeVisible();
  const keys = page.getByRole("region", { name: "My keys" });
  await expect(keys.getByRole("link", { name: "ci-report-generator" })).toHaveAttribute(
    "href",
    "/keys/ci-report-generator",
  );
  await expect(keys.getByText("opencode-team-alpha")).toHaveCount(0);
  await keys.getByRole("link", { name: "ci-report-generator" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "ci-report-generator" })).toBeVisible();
});

test("the old address /mine is gone", async ({ page }) => {
  await page.goto("/mine");
  await expect(page).toHaveURL("/mine");
  await expect(page.getByRole("heading", { level: 1, name: "Not found" })).toBeVisible();
});
