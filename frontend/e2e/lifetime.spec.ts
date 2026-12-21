import type { MockApi } from "./fixtures/api.ts";
import { expect, openKeys, test } from "./helpers.ts";

function scheduleDemo(api: MockApi) {
  const demo = api.keys.find((k) => k.name === "demo");
  const ci = api.keys.find((k) => k.name === "ci-report-generator");
  if (!demo || !ci) throw new Error("fixture keys are missing");
  Object.assign(demo, { rotation_interval_days: 90, rotation_due_at: "2026-11-30T11:20:00Z", rotation_due: true });
  Object.assign(ci, { expires: "2028-06-01T00:00:00Z", beyond_max_lifetime: true });
  api.revisions.push({
    name: "demo",
    revision: 2,
    time: "2026-11-30T11:21:00Z",
    actor: "system",
    action: "rotation_due",
    result: "done",
    change: { after: { generation: 1, rotation_interval_days: 90, rotation_due: "2026-11-30T11:20:00Z" } },
    reason: "",
  });
}

test("the key list names keys due for rotation and keys beyond the maximum lifetime", async ({ page, api }) => {
  scheduleDemo(api);
  await openKeys(page);

  const attention = page.getByRole("region", { name: "Needs attention · 6" });
  await expect(attention).toContainText("demo is due for rotation since 30 Nov 2026 (every 90 days).");
  await expect(attention).toContainText(
    "ci-report-generator expires on 1 Jun 2028, later than the maximum lifetime of 365 days allows.",
  );

  const table = page.getByRole("region", { name: "Keys" }).getByRole("table");
  await expect(table.getByRole("row", { name: /^demo/ })).toContainText("Rotation due");
  await expect(table.getByRole("row", { name: /ci-report-generator/ })).toContainText("beyond max lifetime");
  await expect(table.getByRole("row", { name: /jira-summaries/ })).not.toContainText("Rotation due");
});

test("the key page says when the rotation is due and keeps the reminder in the revisions", async ({ page, api }) => {
  scheduleDemo(api);
  await page.goto("/keys/demo");

  await expect(page.locator(".sub").getByText("Rotation due", { exact: true })).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "due for rotation" })).toContainText(
    "demo is due for rotation since 30 Nov 2026 (every 90 days). Rotate it with an overlap, give the new key to its users, then revoke the previous key.",
  );
  await expect(page.getByRole("region", { name: "Details" })).toContainText(
    "Rotation reminder every 90 days · due since 30 Nov 2026",
  );
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText(
    "Rotation due generation 1, every 90 days · system",
  );

  await page.getByRole("button", { name: "Rotate" }).click();
  const dialog = page.getByRole("dialog", { name: "Rotate demo" });
  await dialog.getByLabel("Reason").fill("Scheduled rotation");
  await dialog.getByRole("button", { name: "Rotate" }).click();
  const rotated = page.getByRole("dialog", { name: "Key rotated: demo" });
  await rotated.getByLabel("I have stored the key").check();
  await rotated.getByRole("button", { name: "Done" }).click();

  await expect(page.getByRole("status").filter({ hasText: "due for rotation" })).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Details" })).toContainText(
    "Rotation reminder every 90 days · next due 11 Mar 2027",
  );
});

test("a new key can carry a rotation reminder", async ({ page, api }) => {
  await openKeys(page);
  await page.getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  const intervals = dialog.getByRole("group", { name: "Rotation reminder" });
  await expect(intervals.getByRole("button", { name: "None" })).toHaveAttribute("aria-pressed", "true");
  await expect(dialog.getByText("No reminder; rotate when needed.")).toBeVisible();

  await intervals.getByRole("button", { name: "90 days" }).click();
  await expect(
    dialog.getByText('Marked "rotation due" 90 days after each rotation; the portal does not rotate it.'),
  ).toBeVisible();
  await dialog.getByLabel("Name").fill("scheduled");
  await dialog.getByLabel("Purpose").fill("A key rotated every quarter.");
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("button", { name: "Create key" }).click();
  await expect(page.getByRole("dialog", { name: "Key created: scheduled" })).toBeVisible();

  const [write] = api.writes();
  expect(write.body).toMatchObject({ name: "scheduled", rotation_interval_days: 90 });
});

test("an edit keeps an expiry beyond the maximum lifetime unless it is changed", async ({ page, api }) => {
  scheduleDemo(api);
  await page.goto("/keys/ci-report-generator");
  await expect(page.getByRole("status").filter({ hasText: "maximum lifetime" })).toContainText(
    "ci-report-generator expires on 1 Jun 2028, later than the maximum lifetime of 365 days allows. Edit the key and choose an expiry within the limit.",
  );

  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Edit ci-report-generator" });
  await expect(dialog.getByText("Later than the maximum lifetime allows. At most one year: 11 Dec 2027")).toBeVisible();
  await dialog.getByRole("group", { name: "Rotation reminder" }).getByRole("button", { name: "180 days" }).click();
  await dialog.getByLabel("Reason").fill("Rotate twice a year");
  await dialog.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const [write] = api.writes();
  expect(write.body).toEqual({ rotation_interval_days: 180, reason: "Rotate twice a year" });

  await page.getByRole("button", { name: "Edit", exact: true }).click();
  const again = page.getByRole("dialog", { name: "Edit ci-report-generator" });
  await again.getByLabel("Expires").fill("2028-01-01");
  await again.getByLabel("Reason").fill("Still too long");
  await again.getByRole("button", { name: "Save" }).click();
  await expect(again.getByText("At most 11 Dec 2027.")).toBeVisible();
  expect(api.writes()).toHaveLength(1);
});

test("the audit log filters by the reminder", async ({ page }) => {
  await page.goto("/audit");
  await expect(page.getByLabel("Action").getByRole("option", { name: "Rotation due" })).toBeAttached();
});

test("a key not from the portal beyond the maximum lifetime is listed and read-only", async ({ page, api }) => {
  const manual = api.keys.find((k) => k.name === "manual-test");
  if (!manual) throw new Error("fixture key manual-test is missing");
  Object.assign(manual, { expires: "2029-01-01T00:00:00Z", beyond_max_lifetime: true });
  await openKeys(page);

  const attention = page.getByRole("region", { name: "Needs attention · 5" });
  await expect(attention).toContainText("manual-test was not created in the portal.");
  await expect(attention).toContainText(
    "manual-test expires on 1 Jan 2029, later than the maximum lifetime of 365 days allows.",
  );

  await page.goto("/keys/manual-test");
  await expect(page.getByRole("status").filter({ hasText: "maximum lifetime" })).toContainText(
    "It was not created in the portal; change its expiry where it was written.",
  );
  await expect(page.getByRole("button", { name: "Edit", exact: true })).toHaveCount(0);
});
