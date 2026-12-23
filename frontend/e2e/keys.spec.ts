import { INTAKE_UNCHECKED, TOKEN_REFERENCE } from "./fixtures/api.ts";
import { NEW_KEY } from "./fixtures/data.ts";
import { expect, nav, openKeys, test } from "./helpers.ts";

test("the key list shows every key with its budget, the attention box and the gateway", async ({ page }) => {
  await openKeys(page);
  await expect(nav(page).getByRole("link", { name: "Keys" })).toHaveAttribute("aria-current", "page");
  await expect(
    page.getByText("7 keys in ai-gateway-keys · December 2026 · spend €24.66, of it €0.08 by revoked keys"),
  ).toBeVisible();
  await expect(page.getByText("admin1 · admin")).toBeVisible();

  const attention = page.getByRole("region", { name: "Needs attention · 4" });
  await expect(attention).toContainText(
    "jira-summaries has used its budget for December; calls get 429 until 1 Jan or until the budget is raised.",
  );
  await expect(attention).toContainText(
    "opencode-team-alpha has spent 91 % of its budget for December; at 100 % calls slow down to 2 requests per minute.",
  );
  await expect(attention).toContainText(
    "grafana-assistant is being rotated; the old key stops working on 18 Dec 2026.",
  );
  await expect(attention).toContainText("manual-test was not created in the portal.");

  const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
  await expect(table.getByRole("row")).toHaveCount(8);
  const alpha = table.getByRole("row", { name: /opencode-team-alpha/ });
  await expect(alpha).toContainText("Active");
  await expect(alpha).toContainText("CC-1001");
  await expect(alpha).toContainText("91 %");
  await expect(alpha).toContainText("€20.00");
  await expect(alpha).toContainText("then 2/min");
  await expect(table.getByRole("row", { name: /ci-report-generator/ })).toContainText("soft");
  await expect(alpha).toContainText("1 Mar 2027");
  await expect(alpha).toContainText("11 Dec, 14:02");
  await expect(alpha.getByRole("img", { name: "91 percent of the budget used" })).toBeVisible();
  await expect(alpha.locator("rect.fill")).toHaveClass(/bad/);
  await expect(table.getByRole("row", { name: /ci-report-generator/ }).locator("rect.fill")).toHaveClass(/ok/);
  await expect(table.getByRole("row", { name: /jira-summaries/ })).toContainText("Budget used");
  const rotating = table.getByRole("row", { name: /grafana-assistant/ });
  await expect(rotating).toContainText("Rotating");
  await expect(rotating).toContainText("old 18 Dec 2026");
  await expect(rotating).toContainText("new 11 Dec 2027");
  const foreign = table.getByRole("row", { name: /manual-test/ });
  await expect(foreign).toContainText("Not from portal");
  await expect(foreign).toContainText("never");
  await expect(table.getByRole("row", { name: /legacy-batch/ })).toContainText("removed 31 Dec");

  await expect(page.getByText("Bars: purple below 75 %, amber from 75 %, red from 90 %")).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "Gateway:" })).toContainText(
    "Gateway: policy portal-keys accepted on ai-gateway/agentgateway listener direct · 8 key entries loaded · checked 11 Dec, 14:05",
  );
});

test.describe("at 1440 pixels", () => {
  test.use({ viewport: { width: 1440, height: 900 }, scenario: { ambiguousOwner: true } });

  test("the key table fits its card with every kind of owner line", async ({ page, api }) => {
    const longOwner = "customer-analytics-leads@example.org";
    const legacy = api.keys.find((k) => k.name === "legacy-batch");
    if (legacy) legacy.owner = { kind: "person", email: longOwner };
    await openKeys(page);
    const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
    await expect(table).toContainText("bound to a sign-in on 2 Dec 2026");
    await expect(table).toContainText("not yet bound");
    await expect(table).toContainText("owner ambiguous");

    const overflow = (el: HTMLElement) => el.scrollWidth - el.clientWidth;
    expect(await table.locator("..").evaluate(overflow)).toBe(0);
    expect(await table.getByText(longOwner).evaluate(overflow)).toBe(0);
  });
});

test("the filters narrow the list and stay in the address", async ({ page }) => {
  await openKeys(page);
  const rows = page.getByRole("region", { name: "Keys" }).getByRole("row");

  await page.getByLabel("Status").selectOption({ label: "Budget used" });
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("jira-summaries");
  await expect(page).toHaveURL(/status=budget_used/);

  await page.getByLabel("Status").selectOption({ label: "All statuses" });
  await page.getByLabel("Cost centre").selectOption("CC-1001");
  await expect(rows).toHaveCount(3);
  await page.getByLabel("Model").selectOption("high");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("opencode-team-alpha");

  await page.getByLabel("Cost centre").selectOption({ label: "All cost centres" });
  await page.getByLabel("Model").selectOption({ label: "All models" });
  await page.getByLabel("Search").fill("nightly");
  await expect(rows).toHaveCount(3);
  await page.getByLabel("Search").fill("nothing-like-this");
  await expect(page.getByText("No key matches the filters.")).toBeVisible();

  await page.reload();
  await expect(page.getByLabel("Search")).toHaveValue("nothing-like-this");

  await page.getByLabel("Search").fill("admin2");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("jira-summaries");
});

test("revoked keys show behind a filter, and the total is the journal's either way", async ({ page, api }) => {
  await openKeys(page);
  expect(api.calls.find((c) => c.path === "/keys")?.query.get("revoked")).toBe("true");
  const header = page.getByText(
    "7 keys in ai-gateway-keys · December 2026 · spend €24.66, of it €0.08 by revoked keys",
  );
  const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
  const filter = page.getByRole("checkbox", { name: "Revoked keys" });
  await expect(filter).not.toBeChecked();
  await expect(table.getByRole("row", { name: /demo-old/ })).toHaveCount(0);
  await expect(page.getByText("7 of 7 keys")).toBeVisible();
  await expect(page.getByLabel("Status").getByRole("option", { name: "Revoked" })).toHaveCount(0);

  await filter.check();
  await expect(page).toHaveURL(/revoked=1/);
  await expect(header).toBeVisible();
  await expect(page.getByText("8 of 8 keys")).toBeVisible();
  await expect(page.getByRole("region", { name: "Needs attention · 4" })).toBeVisible();
  const revoked = table.getByRole("row", { name: /demo-old/ });
  await expect(revoked).toContainText("Revoked");
  await expect(revoked).toContainText("CC-1001");
  await expect(revoked).toContainText("€0.08 spent");
  await expect(revoked).toContainText("revoked 4 Dec 2026");
  await expect(revoked).toContainText("4 Dec, 10:58");
  await expect(revoked.getByRole("img")).toHaveCount(0);

  await page.getByLabel("Status").selectOption({ label: "Revoked" });
  await expect(table.getByRole("row")).toHaveCount(2);
  await page.getByLabel("Status").selectOption({ label: "All statuses" });
  await page.getByLabel("Cost centre").selectOption("CC-1001");
  await expect(table.getByRole("row")).toHaveCount(4);

  await page.reload();
  await expect(filter).toBeChecked();
  await revoked.getByRole("link", { name: "demo-old" }).click();
  await expect(page).toHaveURL("/keys/demo-old");
  expect(api.calls.find((c) => c.path === "/keys/demo-old")?.query.get("revoked")).toBe("true");
  await expect(page.getByRole("heading", { level: 1, name: "demo-old" })).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "Revoked on" })).toContainText(
    "Revoked on 4 Dec 2026, 11:15. This key no longer works at the gateway. What it spent in December stays in the journal and in the total of the key list.",
  );
  await expect(page.getByRole("region", { name: "Spend in December" })).toContainText("€0.08");
  await expect(page.getByRole("region", { name: "Details" })).toContainText("No longer loaded");
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Revoked");
  for (const action of ["Edit", "Rotate", "Revoke"]) {
    await expect(page.getByRole("button", { name: action })).toHaveCount(0);
  }
});

test("a new key is shown once and is gone after Done", async ({ page, api, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await openKeys(page);
  await page.getByRole("button", { name: "Switch to dark theme" }).click();
  const opener = page.getByRole("button", { name: "New key" });
  await opener.click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Name")).toBeFocused();
  await expect(dialog.getByText("At most €50.00 per key")).toBeVisible();
  await expect(dialog.getByText("At most one year: 11 Dec 2027")).toBeVisible();
  await expect(dialog.getByLabel("Expires")).toHaveValue("2027-06-11");
  await expect(dialog.getByRole("checkbox")).toHaveCount(4);

  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("A name is required.")).toBeVisible();
  await expect(dialog.getByText("A cost centre is required.")).toBeVisible();
  await expect(dialog.getByText("Choose at least one model.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Name").fill("Team_Beta");
  await dialog.getByLabel("Purpose").fill("opencode for the five developers of team Beta.");
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByLabel("Monthly budget (EUR)").fill("80");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("checkbox", { name: "medium" }).check();
  await dialog.getByLabel("Tokens per minute").fill("200000");
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("Use lowercase letters, digits and dashes")).toBeVisible();
  await expect(dialog.getByText("At most €50.00.")).toBeVisible();

  await dialog.getByLabel("Name").fill("opencode-team-beta");
  await dialog.getByLabel("Monthly budget (EUR)").fill("15");
  await expect(dialog.getByLabel("E-mail address of the owner")).toHaveValue("admin1@example.org");
  await expect(dialog.getByLabel("Owner shown as")).toHaveValue("admin1");
  await dialog.getByLabel("project").fill(" beta rollout ");
  await dialog.getByRole("button", { name: "Create key" }).click();

  const created = page.getByRole("dialog", { name: "Key created: opencode-team-beta" });
  await expect(created).toBeVisible();
  await expect(created.getByLabel("Key", { exact: true })).toHaveText(NEW_KEY);
  await expect(created.getByText("export OPENAI_BASE_URL=https://ai.example.com/v1")).toBeVisible();
  await expect(created.getByText("export OPENAI_API_KEY=vk-Qm9x…YzQ")).toBeVisible();
  await expect(created).toContainText("models low, medium · €15.00 per month · until 11 Jun 2027");

  const [write] = api.writes();
  expect(write.path).toBe("/keys");
  expect(write.headers["x-portal-request"]).toBe("1");
  expect(write.body).toEqual({
    owner: { kind: "person", email: "admin1@example.org", name: "admin1" },
    metadata: { project: "beta rollout" },
    name: "opencode-team-beta",
    purpose: "opencode for the five developers of team Beta.",
    cost_center: "CC-1002",
    models: ["low", "medium"],
    monthly_budget: "15.00",
    budget_mode: "hard",
    expires: "2027-06-11",
    tokens_per_minute: 200000,
  });

  await created.getByRole("button", { name: "Copy" }).click();
  await expect(created.getByText("Copied.")).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(NEW_KEY);

  const done = created.getByRole("button", { name: "Done" });
  await expect(done).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(created).toBeVisible();
  await created.getByLabel("I have stored the key").check();
  await done.click();
  await expect(created).toHaveCount(0);
  await expect(opener).toBeFocused();

  expect(await page.content()).not.toContain(NEW_KEY);
  expect(page.url()).not.toContain(NEW_KEY);
  const [local, session] = await page.evaluate(() => [{ ...localStorage }, { ...sessionStorage }]);
  expect(local).toEqual({ theme: "dark" });
  expect(session).toEqual({});
  await expect(
    page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /opencode-team-beta/ }),
  ).toContainText("admin1");

  await opener.click();
  await expect(page.getByRole("dialog", { name: "New virtual key" }).getByLabel("Name")).toHaveValue("");
});

test("a new key can keep running at a low rate once its budget is used up", async ({ page, api }) => {
  await openKeys(page);
  await page.getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  const modes = dialog.getByRole("group", { name: "Budget mode" });
  await expect(modes.getByRole("button", { name: "Hard" })).toHaveAttribute("aria-pressed", "true");
  await expect(dialog.getByText("Hard: calls get 429 once used up")).toBeVisible();
  await expect(dialog.getByLabel("Throttle rate per minute")).toHaveCount(0);

  await modes.getByRole("button", { name: "Throttle" }).click();
  await expect(dialog.getByLabel("Throttle rate per minute")).toHaveValue("2");
  await dialog.getByLabel("Throttle rate per minute").fill("0");
  await dialog.getByLabel("Name").fill("night-batch");
  await dialog.getByLabel("Purpose").fill("Nightly batch that may run slowly once its budget is used up.");
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("A whole number above zero.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Throttle rate per minute").fill("5");
  await expect(dialog.getByText("Throttle: 5 requests per minute once used up")).toBeVisible();
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByRole("dialog", { name: "Key created: night-batch" })).toBeVisible();
  const [write] = api.writes();
  expect(write.body).toMatchObject({ name: "night-batch", budget_mode: "throttle", throttle_requests_per_minute: 5 });
});

test("Escape closes the new key dialog and returns the focus", async ({ page }) => {
  await openKeys(page);
  const opener = page.getByRole("button", { name: "New key" });
  await opener.click();
  await expect(page.getByRole("dialog", { name: "New virtual key" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(opener).toBeFocused();
});

test("an error of the API is shown in the dialog", async ({ page }) => {
  await openKeys(page);
  await page.getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await dialog.getByLabel("Name").fill("demo-old");
  await dialog.getByLabel("Cost centre").fill("CC-1001");
  await dialog.getByLabel("Monthly budget (EUR)").fill("1");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("The name demo-old is taken.");
});

test.describe("without keys", () => {
  test.use({ scenario: { empty: true } });

  test("the empty state invites the first key and checks the gateway", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Issue the first key" })).toBeVisible();
    await expect(page.getByText("No keys in ai-gateway-keys yet")).toBeVisible();
    const check = page.getByRole("region", { name: "Gateway check" });
    await expect(check).toContainText(
      "Policy portal-keys found and accepted, selects Secrets with agentgateway-portal.dev/key=true",
    );
    await expect(check).toContainText(
      "Rate limit descriptor virtual_key with a budget from apiKey.monthly_budget_units",
    );
    await expect(check).toHaveText(/4\s+models offered:\s*bge-m3\s*high\s*low\s*medium/);
    await page.getByRole("region", { name: "Issue the first key" }).getByRole("button", { name: "New key" }).click();
    await expect(page.getByRole("dialog", { name: "New virtual key" })).toBeVisible();
  });
});

test.describe("when every key with spend this month was revoked", () => {
  test.use({ scenario: { revokedOnly: true } });

  test("the empty state still gives the journal's total", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByRole("heading", { name: "Issue the first key" })).toBeVisible();
    await expect(
      page.getByText("No keys in ai-gateway-keys · December 2026 · spend €0.08, of it €0.08 by revoked keys"),
    ).toBeVisible();
  });
});

test.describe("with a route policy that overrides the key policy", () => {
  test.use({ scenario: { routeOverride: true } });

  test("the key list warns below the gateway line, also about budget modes the policy cannot enforce", async ({
    page,
  }) => {
    await openKeys(page);
    await expect(page.getByText("Route override: the AgentgatewayPolicy ai-gateway/chat-limits")).toContainText(
      "on the HTTPRoute ai-gateway/chat sets traffic.rateLimit.global, which replaces the budget and per-minute limits for that route",
    );
    await expect(page.getByText("Budget modes: throttle is offered, but no rate limit descriptor reads")).toBeVisible();
  });
});

test.describe("with several gateways and an unchecked journal intake", () => {
  test.use({ scenario: { intakeUnchecked: true } });

  test("the key list warns that anything reaching the intake can write calls for every gateway", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByText(`Journal intake: ${INTAKE_UNCHECKED}`)).toBeVisible();
  });
});

test.describe("with a policy of another namespace on the intake token's backend", () => {
  test.use({ scenario: { tokenReference: true } });

  test("the key list names the policy", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByText(`Intake token: ${TOKEN_REFERENCE}`)).toBeVisible();
  });
});

test.describe("with a checked journal intake", () => {
  test("the key list shows no intake warning", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByText("Gateway: policy")).toBeVisible();
    await expect(page.getByText("Journal intake:")).toHaveCount(0);
    await expect(page.getByText("Intake token:")).toHaveCount(0);
  });
});

test.describe("without a budget limit", () => {
  test.use({ scenario: { noBudgetLimit: true } });

  test("the new key dialog suggests the default budget and names no limit", async ({ page, api }) => {
    await openKeys(page);
    await page.getByRole("button", { name: "New key" }).click();
    const dialog = page.getByRole("dialog", { name: "New virtual key" });
    await expect(dialog.getByLabel("Monthly budget (EUR)")).toHaveValue("500.00");
    await expect(dialog.getByText(/At most €/)).toHaveCount(0);

    await dialog.getByLabel("Name").fill("big-batch");
    await dialog.getByLabel("Cost centre").fill("CC-2001");
    await dialog.getByLabel("Monthly budget (EUR)").fill("2500");
    await dialog.getByRole("checkbox", { name: "low" }).check();
    await dialog.getByRole("button", { name: "Create key" }).click();
    await expect(page.getByRole("dialog", { name: "Key created: big-batch" })).toBeVisible();
    expect((api.writes()[0].body as { monthly_budget: string }).monthly_budget).toBe("2500.00");
  });
});

test.describe("when the journal cannot be read", () => {
  test.use({ scenario: { journalDown: true } });

  test("the list and the key say the spend is not available", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByText("7 keys in ai-gateway-keys · December 2026 · spend not available")).toBeVisible();
    await page.getByRole("checkbox", { name: "Revoked keys" }).check();
    await expect(page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /demo-old/ })).toContainText(
      "not available",
    );
    const alpha = page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /opencode-team-alpha/ });
    await expect(alpha).toContainText("not available");
    await expect(alpha.getByRole("img")).toHaveCount(0);

    await alpha.getByRole("link", { name: "opencode-team-alpha" }).click();
    await expect(page.getByRole("region", { name: "Spend in December" })).toContainText(
      "not available: the journal cannot be read",
    );
    await expect(page.getByRole("region", { name: "Spend by model" })).toContainText("Not available");
    await expect(page.getByRole("region", { name: "Details" })).toContainText("€20.00");
  });
});

test("the header names the portal and the footer says it is not affiliated", async ({ page }) => {
  await openKeys(page);
  await expect(page).toHaveTitle("Keys · Portal for agentgateway");
  await expect(page.getByRole("banner").getByRole("link", { name: "Portal for agentgateway" })).toHaveAttribute(
    "href",
    "/",
  );
  await expect(page.getByRole("contentinfo")).toHaveText(
    "Portal for agentgateway is not affiliated with or endorsed by the agentgateway or kagent projects. agentgateway™ is a trademark of LF Projects, LLC.",
  );
  await nav(page).getByRole("link", { name: "Audit log" }).click();
  await expect(page).toHaveTitle("Audit log · Portal for agentgateway");
});

test("the key table sorts by a column with the mouse and the keyboard", async ({ page }) => {
  await openKeys(page);
  const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
  const names = () => table.locator("tbody td.name a").allTextContents();
  const used = table.getByRole("columnheader", { name: "Budget used this month" });
  await expect(used).not.toHaveAttribute("aria-sort");
  const before = await names();

  await used.getByRole("button").click();
  await expect(used).toHaveAttribute("aria-sort", "ascending");
  await expect(page).toHaveURL(/sort=used/);
  const ascending = await names();
  expect(ascending.at(0)).toBe("legacy-batch");
  expect(ascending.slice(-2)).toEqual(["jira-summaries", "manual-test"]);

  await used.getByRole("button").press("Enter");
  await expect(used).toHaveAttribute("aria-sort", "descending");
  await expect(page).toHaveURL(/sort=used&dir=desc/);
  expect((await names()).at(0)).toBe("jira-summaries");
  expect((await names()).at(-1)).toBe("manual-test");

  await used.getByRole("button").press("Space");
  await expect(used).not.toHaveAttribute("aria-sort");
  expect(page.url()).not.toContain("sort=");
  expect(await names()).toEqual(before);

  const name = table.getByRole("columnheader", { name: "Name" });
  await name.getByRole("button").click();
  await name.getByRole("button").click();
  await expect(name).toHaveAttribute("aria-sort", "descending");
  await page.reload();
  await expect(table.getByRole("columnheader", { name: "Name" })).toHaveAttribute("aria-sort", "descending");
  const sorted = await names();
  expect(sorted).toEqual([...sorted].sort().reverse());
});

test("the new key form opens in a drawer that keeps the focus", async ({ page }) => {
  await openKeys(page);
  await page.getByRole("button", { name: "New key" }).click();
  const drawer = page.getByRole("dialog", { name: "New virtual key" });
  await expect(drawer.getByLabel("Name")).toBeFocused();
  const box = await drawer.boundingBox();
  expect(box && Math.round(box.x + box.width)).toBe(page.viewportSize()?.width);
  expect(box?.y).toBe(0);

  await drawer.getByRole("button", { name: "Create key" }).focus();
  await page.keyboard.press("Tab");
  await expect(drawer.getByRole("button", { name: "Close" })).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await expect(drawer.getByRole("button", { name: "Create key" })).toBeFocused();
  for (let i = 0; i < 30; i++) {
    await page.keyboard.press("Tab");
    expect(await drawer.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  }

  await drawer.getByRole("button", { name: "Close" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "New key" })).toBeFocused();
});

test("the navigation sits in a sidebar on the left that collapses to icons", async ({ page }) => {
  await openKeys(page);
  const sidebar = nav(page);
  const box = await sidebar.boundingBox();
  expect(box && Math.round(box.x)).toBe(0);
  expect(box && Math.round(box.width)).toBe(239);
  const collapse = page.getByRole("button", { name: "Collapse sidebar" });
  await expect(collapse).toHaveAttribute("aria-expanded", "true");
  await collapse.click();
  const expand = page.getByRole("button", { name: "Expand sidebar" });
  await expect(expand).toHaveAttribute("aria-expanded", "false");
  expect((await sidebar.boundingBox())?.width).toBeLessThan(68);
  expect((await sidebar.getByText("Governance").boundingBox())?.width).toBeLessThanOrEqual(1);
  await expect(sidebar.getByRole("list", { name: "Governance" })).toBeVisible();
  await expect(sidebar.getByRole("link", { name: "Audit log" })).toHaveAttribute("title", "Audit log");
  await sidebar.getByRole("link", { name: "Audit log" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Audit log" })).toBeVisible();
  await expand.click();
  await expect(sidebar.getByText("Audit log")).toBeVisible();
  expect((await sidebar.getByText("Governance").boundingBox())?.width).toBeGreaterThan(40);
});

test("the sidebar groups the pages into sections with headings", async ({ page }) => {
  await openKeys(page);
  const sidebar = nav(page);
  const sections = {
    Access: ["Keys", "Budgets", "Models"],
    "Usage and costs": ["Usage", "Calls", "Cost data"],
    Governance: ["Alerts", "Audit log", "Personal data"],
    Personal: ["My usage"],
  };
  await expect(sidebar.getByRole("list")).toHaveCount(4);
  for (const [name, links] of Object.entries(sections)) {
    await expect(sidebar.getByText(name, { exact: true })).toBeVisible();
    await expect(sidebar.getByRole("list", { name }).getByRole("link")).toHaveText(links);
  }
  await sidebar.getByRole("link", { name: "Cost data" }).click();
  await expect(page).toHaveURL("/costs");
  await expect(
    sidebar.getByRole("list", { name: "Usage and costs" }).getByRole("link", { name: "Cost data" }),
  ).toHaveAttribute("aria-current", "page");
});

test.describe("on a window narrower than 992 pixels", () => {
  test.use({ viewport: { width: 900, height: 800 } });

  test("the sidebar starts collapsed", async ({ page }) => {
    await openKeys(page);
    await expect(page.getByRole("button", { name: "Expand sidebar" })).toBeVisible();
    await expect(nav(page).getByRole("link", { name: "Keys" })).toHaveAttribute("aria-current", "page");
  });
});

test("the sidebar runs the full height of the page, also collapsed", async ({ page }) => {
  for (const path of ["/", "/keys/opencode-team-alpha", "/audit", "/costs"]) {
    await page.goto(path);
    await expect(page.getByText("Loading…")).toHaveCount(0);
    for (const collapsed of [false, true]) {
      if (collapsed) await page.getByRole("button", { name: "Collapse sidebar" }).click();
      const height = await page.evaluate(() => document.documentElement.scrollHeight);
      const box = await page.getByRole("complementary").boundingBox();
      expect(box && Math.round(box.y + box.height), `${path} collapsed=${collapsed}`).toBe(height);
    }
  }
});

test("the theme toggle switches light and dark, stores only the choice and keeps it", async ({ page }) => {
  await openKeys(page);
  const root = page.locator("html");
  await expect(root).toHaveAttribute("data-theme", "light");
  const toggle = page.getByRole("button", { name: "Switch to dark theme" });
  await expect(toggle).toContainText("Dark theme");
  await toggle.click();
  await expect(root).toHaveAttribute("data-theme", "dark");
  await expect(page.getByRole("button", { name: "Switch to light theme" })).toContainText("Light theme");
  expect(await page.evaluate(() => ({ ...localStorage }))).toEqual({ theme: "dark" });

  await page.reload();
  await expect(root).toHaveAttribute("data-theme", "dark");
  await page.getByRole("button", { name: "Switch to light theme" }).click();
  await expect(root).toHaveAttribute("data-theme", "light");
  expect(await page.evaluate(() => ({ ...localStorage }))).toEqual({ theme: "light" });
});

test("the stored theme applies before the app's script runs", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("theme", "dark"));
  await page.route("**/assets/*.js", (route) => route.abort());
  await page.goto("/");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
});

test.describe("with a dark system theme", () => {
  test.use({ colorScheme: "dark" });

  test("the portal starts dark and stores nothing until the toggle is used", async ({ page }) => {
    await openKeys(page);
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(await page.evaluate(() => ({ ...localStorage }))).toEqual({});
  });
});

test("the sidebar links to the documentation in a new tab", async ({ page }) => {
  await openKeys(page);
  const docs = page.getByRole("complementary").getByRole("link", { name: "Documentation" });
  await expect(docs).toHaveAttribute("href", "https://mahauber.github.io/agentgateway-portal/");
  await expect(docs).toHaveAttribute("target", "_blank");
  await expect(docs).toHaveAttribute("rel", "noopener noreferrer");
  await expect(docs).not.toHaveAttribute("title");
  await page.getByRole("button", { name: "Collapse sidebar" }).click();
  await expect(docs).toHaveAttribute("title", "Documentation");
  await expect(page.getByRole("button", { name: "Switch to dark theme" })).toHaveAttribute(
    "title",
    "Switch to dark theme",
  );
});

test("a key's owner can be a group or a subject, and the address is checked", async ({ page, api }) => {
  await openKeys(page);
  const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
  await expect(table.getByRole("row", { name: /opencode-team-alpha/ })).toContainText("Team Alpha");
  await expect(table.getByRole("row", { name: /jira-summaries/ })).toContainText("admin2");
  await page.getByRole("searchbox", { name: "Search" }).fill("team-alpha@");
  await expect(table.getByRole("row")).toHaveCount(2);
  await page.getByRole("searchbox", { name: "Search" }).fill("");

  await page.getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await dialog.getByLabel("Name").fill("search-indexer");
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByLabel("Kind of owner").selectOption("person");
  await dialog.getByLabel("E-mail address of the owner").fill("Search team <search@example.org>");
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("An e-mail address such as team@example.org.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Kind of owner").selectOption("group");
  await dialog.getByLabel("Group as the groups claim carries it").fill("/platform/search");
  await dialog.getByLabel("Contact e-mail").fill("Search team");
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(dialog.getByText("An e-mail address such as team@example.org, or nothing.")).toBeVisible();
  expect(api.writes()).toEqual([]);
  await dialog.getByLabel("Contact e-mail").fill("search@example.org");
  await dialog.getByLabel("Owner shown as").fill("Search team");
  await dialog.getByLabel("environment").fill("staging");
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByRole("dialog", { name: "Key created: search-indexer" })).toBeVisible();
  expect(api.writes()[0].body).toMatchObject({
    owner: { kind: "group", group: "/platform/search", email: "search@example.org", name: "Search team" },
    metadata: { environment: "staging" },
  });
});
