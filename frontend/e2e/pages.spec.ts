import { EMPLOYEE } from "./fixtures/data.ts";
import { expect, nav, test } from "./helpers.ts";

test("the audit log lists the writes of the month and filters them", async ({ page, api }) => {
  await page.goto("/");
  await nav(page).getByRole("link", { name: "Audit log" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Audit log" })).toBeVisible();
  await expect(page.getByLabel("Month")).toHaveValue("2026-12");

  const rows = page.getByRole("region", { name: "Audit log" }).getByRole("row");
  await expect(rows).toHaveCount(8);
  await expect(rows.nth(1)).toHaveText(
    /11 Dec, 14:10\s*grafana-assistant\s*Rotated\s*admin1\s*old key valid until 18 Dec 2026\s*Done/,
  );
  await expect(rows.nth(2)).toHaveText(
    /jira-summaries\s*Budget raised\s*admin2\s*€3.00 → €80.00\s*Refused above €50.00 per key\s*· 3 times, last 11 Dec, 09:40/,
  );
  await expect(page.getByRole("row", { name: /ci-report-generator/ })).toHaveText(/Model added\s*admin1\s*\+ medium/);
  await expect(page.getByRole("row", { name: /demo-old/ })).toContainText("“Demo over”");
  await expect(page.getByRole("row", { name: /sales-bot/ })).toContainText(
    "low · €5.00 · until 1 Jun 2027Failed Kubernetes API: timeout, nothing written",
  );

  await page.getByLabel("Action").selectOption({ label: "Revoked" });
  await expect(rows).toHaveCount(2);
  await expect(page).toHaveURL(/action=revoked/);
  expect(api.calls.at(-1)?.query.get("action")).toBe("revoked");
  await expect(page.getByRole("link", { name: "Download CSV" })).toHaveAttribute(
    "href",
    "/api/v1/audit.csv?month=2026-12&action=revoked",
  );

  await page.getByLabel("Action").selectOption({ label: "All actions" });
  await page.getByLabel("By").selectOption("system");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("legacy-batch");

  await page.getByLabel("By").selectOption({ label: "Everyone" });
  await page.getByLabel("Month").selectOption({ label: "November 2026" });
  await expect(rows).toHaveCount(3);
});

test("the audit log and the key page say when a person acted as owner", async ({ page, api }) => {
  const name = "opencode-team-alpha";
  const rotated = { name, time: "2026-12-10T08:00:00Z", action: "rotated", result: "done", reason: "r" } as const;
  api.revisions.push(
    { ...rotated, revision: 6, actor: "admin1", actor_role: "owner" },
    { ...rotated, revision: 7, actor: "admin1", actor_role: "admin" },
    { ...rotated, revision: 8, actor: "admin1" },
  );

  await page.goto(`/audit?key=${name}&action=rotated`);
  const by = page.getByRole("region", { name: "Audit log" }).locator("tbody td:nth-child(4)");
  await expect(by).toHaveText(["admin1 as owner", "admin1", "admin1"]);
  await expect(page.getByLabel("By").locator("option")).toHaveText(["Everyone", "admin1"]);

  await page.goto(`/keys/${name}`);
  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions.filter({ hasText: "as owner" })).toHaveCount(1);
  await expect(revisions.filter({ hasText: "v6" })).toContainText("· admin1 as owner · 10 Dec 2026");
});

test("the audit log and the key page say that the retention removed a name", async ({ page, api }) => {
  const name = "opencode-team-alpha";
  api.revisions = [
    { name, revision: 1, time: "2026-12-02T08:00:00Z", action: "created", result: "done", reason: "", actor: "" },
    {
      name,
      revision: 2,
      time: "2026-12-10T08:00:00Z",
      action: "revoked",
      result: "done",
      reason: "",
      actor: "",
      actor_role: "owner",
    },
  ];

  await page.goto(`/audit?key=${name}`);
  const by = page.getByRole("region", { name: "Audit log" }).locator("tbody td:nth-child(4)");
  await expect(by).toHaveText(["name removed as owner", "name removed"]);
  await expect(page.getByLabel("By").locator("option")).toHaveText(["Everyone"]);

  await page.goto(`/keys/${name}`);
  await expect(page.getByText("· created on 2 Dec 2026")).toBeVisible();
  const revisions = page.getByRole("region", { name: "Revisions" }).getByRole("listitem");
  await expect(revisions.filter({ hasText: "v2" })).toContainText("Revoked · name removed as owner · 10 Dec 2026");
});

test("the audit log sorts by key and keeps the filters", async ({ page, api }) => {
  await page.goto("/audit?action=created");
  const table = page.getByRole("region", { name: "Audit log" }).getByRole("table");
  const keys = table.getByRole("columnheader", { name: "Key" });
  await keys.getByRole("button").click();
  await expect(keys).toHaveAttribute("aria-sort", "ascending");
  await expect(page).toHaveURL("/audit?action=created&sort=key");
  const names = await table.locator("tbody tr td:nth-child(2)").allTextContents();
  expect(names).toEqual([...names].sort());
  expect(api.calls.filter((c) => c.path === "/audit")).toHaveLength(1);
  await expect(table.getByRole("columnheader", { name: "Change" }).getByRole("button")).toHaveCount(0);
});

test("the cost data page exports FOCUS and previews the first rows", async ({ page }) => {
  await page.goto("/costs");
  await expect(page.getByRole("heading", { level: 1, name: "Cost data" })).toBeVisible();
  await expect(page.getByLabel("From", { exact: true })).toHaveValue("2026-11-01");
  await expect(page.getByLabel("To", { exact: true })).toHaveValue("2026-11-30");

  const download = page.getByRole("link", { name: "Download" });
  await expect(download).toHaveAttribute("href", "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=csv");
  await expect(download).toHaveAttribute("download", "focus-2026-11-01-2026-11-30.csv");
  await expect(
    page.getByText("One row per day, caller, model and token direction · 4,812 rows · €412.36 · EUR"),
  ).toBeVisible();

  const total = page.getByRole("region", { name: "Total" });
  await expect(total).toContainText("November total €412.36 31,904 calls · 248 M tokens");
  await expect(page.getByRole("region", { name: "By caller kind" })).toContainText(
    "People €244.10 · Agents €121.70 · Virtual keys €38.92 · Applications €7.64",
  );
  await expect(page.getByRole("region", { name: "Without a price" })).toContainText(
    "42 calls at €0, tagged agentgateway/unpriced · journal complete since 11 Nov 2026",
  );

  const preview = page.getByRole("region", { name: "Preview" }).getByRole("row");
  await expect(preview).toHaveCount(5);
  await expect(preview.nth(1)).toHaveText(
    /2026-11-30\s*agentgateway\s*medium\s*1,204,880\s*Tokens\s*1.2049\s*Input\s*—\s*CC-1001 · virtual_key · opencode-team-alpha/,
  );
  await expect(preview.nth(3)).toContainText("Read");
  await expect(preview.nth(1)).not.toContainText("no price");
  await expect(preview.nth(4)).toHaveText(/local-test\s*no price\s*88,310\s*Tokens\s*0\s*Input/);

  await page.getByRole("button", { name: "Parquet" }).click();
  await page.getByLabel("Callers").selectOption({ label: "Virtual keys" });
  await page.getByLabel("Cost centre").fill("CC-1001");
  await expect(download).toHaveAttribute(
    "href",
    "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet&caller_kind=virtual_key&cost_center=CC-1001",
  );
  await expect(page.locator("pre")).toContainText(
    'curl -H "Authorization: Bearer $TOKEN" \\\n  "http://127.0.0.1:4173/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet&caller_kind=virtual_key&cost_center=CC-1001" -o focus-2026-11-01-2026-11-30.parquet',
  );

  await page.getByLabel("From", { exact: true }).fill("2026-12-05");
  await expect(page.getByText("Choose a From date that is not after the To date.")).toBeVisible();
  await expect(download).toHaveCount(0);
});

test("the cost data page filters the summary, the preview and the export by key metadata", async ({ page, api }) => {
  await page.goto("/costs");
  const preview = page.getByRole("region", { name: "Preview" }).getByRole("row");
  await expect(preview).toHaveCount(5);
  await expect(page.getByRole("region", { name: "Preview" })).toContainText("local-test");

  await page.getByLabel("Metadata project").fill("checkout");
  await page.getByLabel("Metadata project").press("Enter");
  await expect(page.getByRole("link", { name: "Download" })).toHaveAttribute(
    "href",
    "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=csv&metadata.project=checkout",
  );
  await expect(page.getByRole("region", { name: "Preview" })).not.toContainText("local-test");
  for (const row of (await preview.all()).slice(1)) await expect(row).toContainText("opencode-team-alpha");
  const asked = api.calls.filter((c) => c.path === "/costs/summary" || c.path === "/focus/preview").slice(-2);
  expect(asked.map((c) => c.query.get("metadata.project"))).toEqual(["checkout", "checkout"]);
});

test("the cost data page has no price warning while every model keeps its price", async ({ page }) => {
  await page.goto("/costs");
  await expect(page.getByRole("region", { name: "Without a price" })).toBeVisible();
  await expect(page.getByRole("region", { name: /lost (its|their) price/ })).toHaveCount(0);
});

test.describe("when a model lost its price", () => {
  test.use({ scenario: { priceLoss: true } });

  test("the cost data page names the model and when its price stopped, whatever the range", async ({ page }) => {
    await page.goto("/costs");
    const warning = page.getByRole("region", { name: "A model lost its price" });
    await expect(warning).toContainText(
      "chat-large (chat-large-2026) had a price until 10 Dec 2026, 09:30 UTC; 37 calls since then have none and were recorded at €0.",
    );
    await expect(warning).toContainText(
      "Check the gateway's price catalog: when agentgateway cannot parse it, it falls back to its built-in catalog and says so only in the proxy log.",
    );
    await expect(warning).not.toContainText("of this key");

    await page.getByLabel("From", { exact: true }).fill("2026-10-01");
    await expect(page.getByRole("region", { name: "Total" })).toBeVisible();
    await expect(warning).toContainText("chat-large");
  });
});

test("the preview shows rows while the filters change quickly and every export slot is taken", async ({
  page,
  api,
}) => {
  await page.goto("/costs");
  const preview = page.getByRole("region", { name: "Preview" });
  await expect(preview.getByRole("row")).toHaveCount(5);

  const href = (await page.getByRole("link", { name: "Download" }).getAttribute("href")) ?? "";
  const release = api.holdExports();
  const exports = page.evaluate(
    (path) =>
      Promise.all(
        [fetch(path), fetch(path)].map(async (pending) => {
          const res = await pending;
          return { status: res.status, header: (await res.text()).split("\r\n")[0] };
        }),
      ),
    href,
  );
  await expect.poll(() => api.exportsRunning).toBe(2);
  expect(await page.evaluate((path) => fetch(path).then((res) => res.status), href)).toBe(429);

  const callers = page.getByLabel("Callers");
  for (const label of ["People", "Agents", "Virtual keys", "Applications", "All kinds of callers", "People"]) {
    await callers.selectOption({ label });
  }
  await page.getByLabel("Cost centre").pressSequentially("CC-1002");
  await expect(preview.getByRole("row")).toHaveCount(2);
  await expect(preview.getByRole("row").nth(1)).toContainText("CC-1002 · person · employee2");
  await expect(preview.getByRole("row").nth(1)).toContainText("no price");
  await expect(preview.getByRole("alert")).toHaveCount(0);
  expect(api.exportsRunning).toBe(2);

  release();
  for (const done of await exports) {
    expect(done.status).toBe(200);
    expect(done.header).toContain("BilledCost");
  }
  expect(api.calls.filter((c) => c.path === "/focus")).toHaveLength(3);
  expect(api.calls.filter((c) => c.path === "/focus/preview").length).toBeGreaterThan(6);
});

test.describe("for a person without the admin role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("a closed page says it is not open to them and points to My usage", async ({ page, api }) => {
    await page.goto("/keys/demo");
    await expect(page.getByRole("heading", { level: 1, name: "No access" })).toBeVisible();
    await expect(page.getByText("You are signed in as employee1, but this page is not open to you.")).toBeVisible();
    await expect(nav(page).getByRole("link")).toHaveText(["My usage"]);
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    expect(api.calls.map((c) => c.path)).toEqual(["/me"]);
    await page.getByRole("main").getByRole("link", { name: "My usage" }).click();
    await expect(page).toHaveURL("/my-usage");
    await expect(page.getByRole("heading", { level: 1, name: "My usage" })).toBeVisible();
  });
});

test.describe("without a session", () => {
  test.use({ scenario: { me: "signed-out" } });

  test("the portal sends the browser to the sign-in", async ({ page }) => {
    await page.goto("/audit?month=2026-11");
    await expect(page).toHaveURL("/auth/login?return=%2Faudit%3Fmonth%3D2026-11");
    await expect(page.getByRole("heading", { name: "Identity provider" })).toBeVisible();
  });
});

test("an unknown address shows a not-found page", async ({ page }) => {
  await page.goto("/nothing-here");
  await expect(page.getByRole("heading", { level: 1, name: "Not found" })).toBeVisible();
});
