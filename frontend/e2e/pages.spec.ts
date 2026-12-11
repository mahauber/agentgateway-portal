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

  await page.getByLabel("Action").selectOption({ label: "All" });
  await page.getByLabel("By").selectOption("system");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1)).toContainText("legacy-batch");

  await page.getByLabel("By").selectOption({ label: "All" });
  await page.getByLabel("Month").selectOption({ label: "November 2026" });
  await expect(rows).toHaveCount(3);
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
    "People €244.10 · Agents €121.70 · Virtual keys €38.92 · Machines €7.64",
  );
  await expect(page.getByRole("region", { name: "Not in the data" })).toContainText(
    "17 calls without a price (unpriced) · journal complete since 11 Nov 2026",
  );

  const preview = page.getByRole("region", { name: "Preview" }).getByRole("row");
  await expect(preview).toHaveCount(5);
  await expect(preview.nth(1)).toHaveText(
    /2026-11-30\s*agentgateway\s*medium\s*1,204,880\s*Tokens\s*1.2049\s*Input\s*—\s*CC-1001 · virtual_key · opencode-team-alpha/,
  );
  await expect(preview.nth(3)).toContainText("Read");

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

test.describe("for a person without the admin role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("the portal says it is for admins only", async ({ page, api }) => {
    await page.goto("/keys/demo");
    await expect(page.getByRole("heading", { level: 1, name: "Admins only" })).toBeVisible();
    await expect(
      page.getByText("You are signed in as employee1, but this portal is open to admins only."),
    ).toBeVisible();
    await expect(nav(page)).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    expect(api.calls.map((c) => c.path)).toEqual(["/me"]);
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
