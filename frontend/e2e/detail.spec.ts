import { ROTATED_KEY } from "./fixtures/data.ts";
import { expect, openKeys, test } from "./helpers.ts";

test("a key's page shows its spend, details, models and revisions", async ({ page }) => {
  await openKeys(page);
  await page.getByRole("link", { name: "opencode-team-alpha" }).click();
  await expect(page).toHaveURL("/keys/opencode-team-alpha");
  await expect(page.getByRole("heading", { level: 1, name: "opencode-team-alpha" })).toBeVisible();
  await expect(page.getByText("· CC-1001 · created by admin1 on 1 Sep 2026")).toBeVisible();

  const spend = page.getByRole("region", { name: "Spend in December" });
  await expect(spend).toContainText("€18.20");
  await expect(spend).toContainText("91 %");
  await expect(spend).toContainText("of €20.00 · resets 1 Jan, 00:00 UTC");
  const calls = page.getByRole("region", { name: "Calls in December" });
  await expect(calls).toContainText("1,284");
  await expect(calls).toContainText("last call 11 Dec, 14:02 · opencode 1.18");
  const tokens = page.getByRole("region", { name: "Tokens in December" });
  await expect(tokens).toContainText("9.6 M");
  await expect(tokens).toContainText("uncached input 8.1 M · output 0.9 M · cache read 0.6 M");

  const details = page.getByRole("region", { name: "Details" });
  await expect(details).toHaveText(/Issued \/ expires\s*12 Nov 2026 \/ 1 Mar 2027/);
  await expect(details).toContainText("generation 2 since 12 Nov 2026");
  await expect(details).toContainText("ai-gateway-keys/vk-opencode-team-alpha-2");
  await expect(details).toContainText("Loaded");
  await expect(details).not.toContainText("admits every model");
  await expect(details).toHaveText(/Owner\s*Team Alpha\s·\sgroup\s·\steam-alpha@example.org/);
  await expect(details.getByRole("link", { name: "project: checkout" })).toHaveAttribute(
    "href",
    "/calls?range=30d&metadata.project=checkout",
  );
  await expect(details.getByRole("link", { name: "environment: production" })).toBeVisible();

  const byModel = page.getByRole("region", { name: "Spend by model" });
  await expect(byModel.getByRole("row").nth(1)).toHaveText(/medium\s*spark-base\s*902\s*6.4 M\s*€11.90/);
  await expect(byModel.getByRole("row").nth(1)).not.toContainText("no price");
  await expect(byModel.getByRole("row").nth(4)).toHaveText(/local-test\s*no price\s*local-test\s*12\s*40 k\s*€0.00/);
  const cost = byModel.getByRole("columnheader", { name: "Cost" });
  await cost.getByRole("button").click();
  await expect(cost).toHaveAttribute("aria-sort", "ascending");
  await expect(byModel.getByRole("row").nth(1)).toContainText("local-test");
  await expect(byModel.getByRole("row").nth(2)).toContainText("€0.55");
  await expect(byModel.getByRole("row").nth(4)).toContainText("€11.90");
  await expect(page).toHaveURL("/keys/opencode-team-alpha?sort=cost");

  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions).toHaveCount(5);
  await expect(revisions.nth(0)).toContainText("v5 Budget raised €15.00 → €20.00 · admin2 · 2 Dec 2026, 09:14");
  await expect(revisions.nth(0)).toContainText("“Release month, agreed with the cost centre owner.”");
  await expect(revisions.nth(1)).toContainText("Old key removed");
  await expect(revisions.nth(2)).toContainText("Rotated old key valid until 19 Nov 2026");
  await expect(revisions.nth(3)).toContainText("Model added + high");
  await expect(revisions.nth(4)).toContainText("Created low, medium · €15.00 · until 1 Mar 2027");
});

test("a key's page has no price warning while its models keep their prices", async ({ page }) => {
  await page.goto("/keys/opencode-team-alpha");
  await expect(page.getByRole("region", { name: "Spend by model" })).toContainText("local-test");
  await expect(page.getByRole("region", { name: /lost (its|their) price/ })).toHaveCount(0);
});

test.describe("when a model lost its price", () => {
  test.use({ scenario: { priceLoss: true } });

  test("the key's page names the model, when its price stopped and the calls of this key since", async ({ page }) => {
    await page.goto("/keys/opencode-team-alpha");
    const warning = page.getByRole("region", { name: "A model lost its price" });
    await expect(warning).toContainText(
      "chat-large (chat-large-2026) had a price until 10 Dec 2026, 09:30 UTC; 9 calls of this key since then have none and were recorded at €0.",
    );
    await expect(warning).toContainText("Check the gateway's price catalog");
    await expect(warning.getByRole("link", { name: "How to check it" })).toHaveAttribute(
      "href",
      "https://github.com/mahauber/agentgateway-portal/blob/main/docs/gateway.md#a-price-catalog-that-fails-to-parse",
    );
    await expect(warning).not.toContainText("bge-m3");
    await expect(warning).not.toContainText("local-test");

    const rows = page.getByRole("region", { name: "Spend by model" }).getByRole("row");
    await expect(rows.filter({ hasText: "chat-large" })).toHaveText(/chat-large\s*no price\s*chat-large-2026\s*61/);
    await expect(rows.filter({ hasText: "bge-m3" })).toHaveText(/bge-m3\s*bge-m3\s*40\s*52 k\s*€0.00/);
    await expect(rows.filter({ hasText: "local-test" })).toContainText("no price");
  });

  test("another key's page has no warning", async ({ page }) => {
    await page.goto("/keys/demo");
    await expect(page.getByRole("heading", { level: 1, name: "demo" })).toBeVisible();
    await expect(page.getByRole("region", { name: "Spend in December" })).toBeVisible();
    await expect(page.getByRole("region", { name: /lost (its|their) price/ })).toHaveCount(0);
  });
});

test("rotating issues a new key with the chosen overlap", async ({ page, api }) => {
  await page.goto("/keys/opencode-team-alpha");
  const opener = page.getByRole("button", { name: "Rotate" });
  await opener.click();
  const dialog = page.getByRole("dialog", { name: "Rotate opencode-team-alpha" });
  await expect(dialog.getByRole("button", { name: "7 days" })).toHaveAttribute("aria-pressed", "true");
  await expect(dialog.getByText("Until 18 Dec 2026, 14:10. “Now off” is for a leaked key.")).toBeVisible();
  await dialog.getByRole("button", { name: "now off" }).click();
  await expect(dialog.getByText("The old key stops working at once.")).toBeVisible();
  await dialog.getByRole("button", { name: "1 day" }).click();
  await expect(dialog.getByText("Until 12 Dec 2026, 14:10.")).toBeVisible();

  await dialog.getByRole("button", { name: "Rotate" }).click();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  await dialog.getByLabel("Reason").fill("Quarterly rotation");
  await dialog.getByRole("button", { name: "Rotate" }).click();

  const created = page.getByRole("dialog", { name: "Key rotated: opencode-team-alpha" });
  await expect(created.getByLabel("Key", { exact: true })).toHaveText(ROTATED_KEY);
  const [write] = api.writes();
  expect(write.path).toBe("/keys/opencode-team-alpha/rotate");
  expect(write.body).toEqual({ overlap_days: 1, reason: "Quarterly rotation" });
  expect(write.headers["x-portal-request"]).toBe("1");

  await created.getByLabel("I have stored the key").check();
  await created.getByRole("button", { name: "Done" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(opener).toBeFocused();
  await expect(page.getByText(/Rotating/).first()).toBeVisible();
  expect(await page.content()).not.toContain(ROTATED_KEY);
});

test("revoking the previous key ends the overlap and keeps the current key", async ({ page, api }) => {
  await page.goto("/keys/grafana-assistant");
  await expect(page.getByText("Rotating", { exact: true })).toBeVisible();
  const opener = page.getByRole("button", { name: "Revoke previous key" });
  await opener.click();
  const dialog = page.getByRole("dialog", { name: "Revoke the previous key of grafana-assistant?" });
  await expect(dialog).toContainText("The previous key stops working now. The current key keeps working.");
  const submit = dialog.getByRole("button", { name: "Revoke previous key" });
  await submit.click();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  expect(api.writes()).toHaveLength(0);
  await dialog.getByLabel("Reason").fill("New key is in place everywhere");
  await submit.click();

  await expect(page.getByRole("dialog")).toHaveCount(0);
  const [write] = api.writes();
  expect(write.path).toBe("/keys/grafana-assistant/revoke-previous");
  expect(write.body).toEqual({ reason: "New key is in place everywhere" });
  expect(write.headers["if-match"]).toBe('"grafana-assistant-1"');
  expect(write.headers["x-portal-request"]).toBe("1");

  await expect(opener).toHaveCount(0);
  await expect(page.getByText("Active", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Rotate" })).toBeVisible();
  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions.first()).toContainText(
    "Previous key revoked old key off, was valid until 18 Dec 2026 · admin1",
  );
  await expect(revisions.first()).toContainText("“New key is in place everywhere”");

  await page.getByRole("link", { name: "All keys" }).click();
  const attention = page.getByRole("region", { name: "Needs attention · 3" });
  await expect(attention).toBeVisible();
  await expect(attention).not.toContainText("grafana-assistant");
});

test("only a rotating key offers to revoke its previous key", async ({ page }) => {
  await page.goto("/keys/demo");
  await expect(page.getByRole("button", { name: "Rotate" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Revoke previous key" })).toHaveCount(0);
});

test("revoking needs the name typed out", async ({ page, api }) => {
  await page.goto("/keys/demo");
  await page.getByRole("button", { name: "Revoke" }).click();
  const dialog = page.getByRole("dialog", { name: "Revoke demo?" });
  const revoke = dialog.getByRole("button", { name: "Revoke key" });
  await expect(revoke).toBeDisabled();
  await dialog.getByLabel("Reason").fill("Demo over");
  await dialog.getByLabel("Type the name to confirm").fill("dem");
  await expect(revoke).toBeDisabled();
  await dialog.getByLabel("Type the name to confirm").fill("demo");
  await expect(revoke).toBeEnabled();
  await revoke.click();

  await expect(page).toHaveURL("/");
  await expect(page.getByRole("region", { name: "Keys" }).getByRole("link", { name: "demo", exact: true })).toHaveCount(
    0,
  );
  await expect(
    page.getByText("6 keys in ai-gateway-keys · December 2026 · spend €24.66, of it €0.20 by revoked keys"),
  ).toBeVisible();
  await page.getByRole("checkbox", { name: "Revoked keys" }).check();
  await expect(page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /demo / })).toContainText(
    "€0.12 spent",
  );
  const [write] = api.writes();
  expect(write.path).toBe("/keys/demo/revoke");
  expect(write.body).toEqual({ reason: "Demo over", confirm_name: "demo" });
});

test("an edit sends only the changes with If-Match", async ({ page, api }) => {
  await page.goto("/keys/demo");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit demo" });
  await expect(dialog.getByLabel("Monthly budget (EUR)")).toHaveValue("1.00");
  await dialog.getByLabel("Monthly budget (EUR)").fill("2");
  await dialog.getByRole("checkbox", { name: "high" }).check();
  await dialog.getByLabel("Requests per minute").fill("30");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  await dialog.getByLabel("Reason").fill("More demos in December");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const [write] = api.writes();
  expect(write.method).toBe("PATCH");
  expect(write.headers["if-match"]).toBe('"demo-1"');
  expect(write.body).toEqual({
    monthly_budget: "2.00",
    models: ["high", "low", "medium"],
    limits: { requests_per_minute: 30, tokens_per_minute: null },
    reason: "More demos in December",
  });
  await expect(page.getByRole("region", { name: "Details" })).toContainText("€2.00");
  await expect(page.getByRole("region", { name: "Details" })).toContainText("30 requests per minute");
});

test("an edit hands a key to another owner and changes its metadata", async ({ page, api }) => {
  await page.goto("/keys/opencode-team-alpha");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit opencode-team-alpha" });
  await expect(dialog.getByLabel("Kind of owner")).toHaveValue("group");
  await expect(dialog.getByLabel("Group as the groups claim carries it")).toHaveValue("team-alpha@example.org");
  await expect(dialog.getByLabel("Contact e-mail")).toHaveValue("team-alpha@example.org");
  await expect(dialog.getByLabel("project")).toHaveValue("checkout");
  await dialog.getByLabel("Kind of owner").selectOption("person");
  await dialog.getByLabel("E-mail address of the owner").fill("ada@example.org");
  await dialog.getByLabel("Owner shown as").fill("Ada");
  await dialog.getByLabel("environment").fill("");
  await dialog.getByLabel("Reason").fill("Ada leads team Alpha now");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const [write] = api.writes();
  expect(write.body).toEqual({
    owner: { kind: "person", email: "ada@example.org", name: "Ada" },
    metadata: { project: "checkout" },
    reason: "Ada leads team Alpha now",
  });
  const details = page.getByRole("region", { name: "Details" });
  await expect(details).toHaveText(/Owner\s*Ada\s·\sperson\s·\sada@example.org/);
  await expect(details.getByRole("link", { name: "environment: production" })).toHaveCount(0);
});

test("an edit of a key whose group owner predates the field group saves the group", async ({ page, api }) => {
  await page.goto("/keys/opencode-team-alpha");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit opencode-team-alpha" });
  await dialog.getByLabel("Group as the groups claim carries it").fill("/teams/alpha");
  await dialog.getByLabel("Reason").fill("group from the groups claim");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  expect(api.writes()[0].body).toEqual({
    owner: { kind: "group", group: "/teams/alpha", email: "team-alpha@example.org", name: "Team Alpha" },
    reason: "group from the groups claim",
  });
});

test("an edit switches the budget mode and the revision says so", async ({ page, api }) => {
  await page.goto("/keys/demo");
  await expect(page.getByRole("region", { name: "Details" })).toContainText("€1.00 · Hard: calls get 429 once used up");
  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit demo" });
  await dialog.getByRole("group", { name: "Budget mode" }).getByRole("button", { name: "Soft" }).click();
  await dialog.getByLabel("Reason").fill("Demos must not stop");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const [write] = api.writes();
  expect(write.body).toEqual({ budget_mode: "soft", reason: "Demos must not stop" });
  await expect(page.getByRole("region", { name: "Details" })).toContainText("€1.00 · Soft: warns, never refuses calls");
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Budget mode changed");
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Hard → Soft");
});

test("a key past a warning threshold says what happens at 100 %", async ({ page }) => {
  await page.goto("/keys/opencode-team-alpha");
  await expect(page.getByRole("status").filter({ hasText: "91 %" })).toContainText(
    "opencode-team-alpha has spent 91 % of its budget for December; at 100 % calls slow down to 2 requests per minute.",
  );
  await expect(page.getByRole("region", { name: "Details" })).toContainText(
    "Throttle: 2 requests per minute once used up",
  );
});

test("a key with * warns that models without a price are free for it", async ({ page, api }) => {
  const demo = api.keys.find((k) => k.name === "demo");
  if (!demo) throw new Error("fixture key demo is missing");
  demo.models = ["*"];
  await page.goto("/keys/demo");
  const warning =
    "* admits every model, also those added later; a model without a price in the gateway's catalog is free for this key.";
  await expect(page.getByRole("region", { name: "Details" })).toContainText(warning);

  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit demo" });
  await expect(dialog).toContainText(warning);
  await dialog.getByRole("checkbox", { name: "*" }).click();
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await expect(dialog).not.toContainText("admits every model");
});

test.describe("when someone else changed the key", () => {
  test.use({ scenario: { changedByOthers: true } });

  test("an edit gets 409 and offers to reload", async ({ page }) => {
    await page.goto("/keys/demo");
    await page.getByRole("button", { name: "Edit", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Edit demo" });
    await dialog.getByLabel("Monthly budget (EUR)").fill("3");
    await dialog.getByLabel("Reason").fill("More demos");
    await dialog.getByRole("button", { name: "Save" }).click();

    await expect(page.getByRole("dialog")).toHaveCount(0);
    const notice = page.getByRole("alert").filter({ hasText: "changed by someone else" });
    await expect(notice).toContainText("Your change was not saved.");
    await expect(page.getByRole("region", { name: "Details" })).toContainText("€1.00");
    await notice.getByRole("button", { name: "Reload" }).click();
    await expect(notice).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Details" })).toContainText("€25.00");
  });

  test("revoking the previous key gets 409 and offers to reload", async ({ page, api }) => {
    await page.goto("/keys/grafana-assistant");
    await page.getByRole("button", { name: "Revoke previous key" }).click();
    const dialog = page.getByRole("dialog", { name: "Revoke the previous key of grafana-assistant?" });
    await dialog.getByLabel("Reason").fill("Leaked");
    await dialog.getByRole("button", { name: "Revoke previous key" }).click();

    await expect(page.getByRole("dialog")).toHaveCount(0);
    const notice = page.getByRole("alert").filter({ hasText: "changed by someone else" });
    await expect(notice).toContainText("Your change was not saved.");
    expect(api.writes()).toHaveLength(1);
    await expect(page.getByRole("button", { name: "Revoke previous key" })).toBeVisible();
  });
});

test("a key not made in the portal is read-only", async ({ page }) => {
  await page.goto("/keys/manual-test");
  await expect(page.getByRole("heading", { level: 1, name: "manual-test" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Edit", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Revoke" })).toHaveCount(0);
  await expect(page.getByText("This key was not created in the portal and has no revisions.")).toBeVisible();
  await expect(page.getByRole("region", { name: "Details" })).toContainText(
    "* admits every model, also those added later; a model without a price in the gateway's catalog is free for this key.",
  );
});

test("an unknown key points to the audit log", async ({ page }) => {
  await page.goto("/keys/sales-bot");
  await expect(page.getByText("There is no key named sales-bot.")).toBeVisible();
  await page.getByRole("link", { name: "Look for it in the audit log." }).click();
  await expect(page).toHaveURL("/audit?key=sales-bot");
  await expect(page.getByRole("row", { name: /sales-bot/ })).toContainText("Failed");
});

test("a repeated refusal shows how often and when last", async ({ page }) => {
  await page.goto("/keys/jira-summaries");
  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions.filter({ hasText: "Refused" })).toContainText(
    "Refused above €50.00 per key · 3 times, last 11 Dec 2026, 09:40",
  );
  await expect(revisions.filter({ hasText: "Refused" })).toContainText("admin2");
});

test("a person owner shows its binding and an admin unbinds it", async ({ page, api }) => {
  await page.goto("/keys/grafana-assistant");
  const details = page.getByRole("region", { name: "Details" });
  await expect(details).toHaveText(
    /Owner\s*employee2\s·\sperson\s·\semployee2@example.org\s·\sbound to a sign-in on 2 Dec 2026/,
  );

  const opener = page.getByRole("button", { name: "Unbind owner" });
  await opener.click();
  const dialog = page.getByRole("dialog", { name: "Unbind the owner of grafana-assistant?" });
  await expect(dialog).toContainText("The owner matches by the e-mail address employee2@example.org again.");
  const submit = dialog.getByRole("button", { name: "Unbind owner" });
  await submit.click();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  expect(api.writes()).toHaveLength(0);
  await dialog.getByLabel("Reason").fill("Moved to a new identity provider");
  await submit.click();

  await expect(page.getByRole("dialog")).toHaveCount(0);
  const [write] = api.writes();
  expect(write.path).toBe("/keys/grafana-assistant/owner/unbind");
  expect(write.body).toEqual({ reason: "Moved to a new identity provider" });
  expect(write.headers["if-match"]).toBe('"grafana-assistant-1"');
  expect(write.headers["x-portal-request"]).toBe("1");

  await expect(opener).toHaveCount(0);
  await expect(details).toContainText("employee2@example.org · not yet bound");
  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions.first()).toContainText("Owner unbound employee2 matches by e-mail address again · admin1");
  await expect(revisions.first()).toContainText("“Moved to a new identity provider”");

  await page.goto("/keys/demo");
  await expect(page.getByRole("region", { name: "Details" })).toContainText("admin1@example.org · not yet bound");
  await expect(page.getByRole("button", { name: "Unbind owner" })).toHaveCount(0);
});

test.describe("an unbinding after someone else changed the key", () => {
  test.use({ scenario: { changedByOthers: true } });

  test("says so and keeps the binding", async ({ page }) => {
    await page.goto("/keys/grafana-assistant");
    await page.getByRole("button", { name: "Unbind owner" }).click();
    const dialog = page.getByRole("dialog", { name: "Unbind the owner of grafana-assistant?" });
    await dialog.getByLabel("Reason").fill("Moved");
    await dialog.getByRole("button", { name: "Unbind owner" }).click();
    await expect(page.getByRole("alert")).toContainText("This key was changed by someone else since you opened it.");
    await expect(page.getByRole("region", { name: "Details" })).toContainText("bound to a sign-in on 2 Dec 2026");
  });
});

test.describe("an ambiguous owner", () => {
  test.use({ scenario: { ambiguousOwner: true } });

  test("needs attention in the key list and on the key's page", async ({ page }) => {
    await page.goto("/");
    const attention = page.getByRole("region", { name: "Needs attention · 5" });
    await expect(attention).toContainText(
      "demo has an ambiguous owner: more than one person signed in with admin1@example.org, so no one owns the key until an admin edits the owner.",
    );
    const row = page.getByRole("row").filter({ has: page.getByRole("link", { name: "demo", exact: true }) });
    await expect(row).toContainText("owner ambiguous");
    await expect(
      page.getByRole("row").filter({ has: page.getByRole("link", { name: "grafana-assistant" }) }),
    ).toContainText("bound to a sign-in on 2 Dec 2026");

    await page.goto("/keys/demo");
    const notice = page.getByRole("status").filter({ hasText: "ambiguous owner" });
    await expect(notice).toContainText("the key is missing from My usage and only admins act on it");
    await expect(notice).toContainText("Check who owns the key and edit the owner");
  });

  test("leaves the key out of My usage", async ({ page }) => {
    await page.goto("/my-usage");
    const mine = page.getByRole("region", { name: "My keys" });
    await expect(mine.getByText("ci-report-generator", { exact: true })).toBeVisible();
    await expect(mine.getByText("demo", { exact: true })).toHaveCount(0);
  });
});

test("My usage lists a key the signed-in person owns by e-mail address", async ({ page }) => {
  await page.goto("/my-usage");
  await expect(page.getByRole("region", { name: "My keys" }).getByText("demo", { exact: true })).toBeVisible();
});
