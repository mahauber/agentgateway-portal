import { expect, nav, test } from "./helpers.ts";

const DAY_AGO = "2026-12-10T14:10:00.000Z";
const NOW_ISO = "2026-12-11T14:10:00.000Z";

function callRequests(api: { calls: { path: string; query: URLSearchParams }[] }) {
  return api.calls.filter((c) => c.path === "/calls");
}

test("the call log lists the newest calls of the last 24 hours and loads more", async ({ page, api }) => {
  await page.goto("/");
  const links = nav(page).getByRole("link");
  await expect(links).toHaveText([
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
  await nav(page).getByRole("link", { name: "Calls" }).click();
  await expect(page).toHaveURL("/calls");
  await expect(page.getByRole("heading", { level: 1, name: "Calls" })).toBeVisible();
  await expect(page.getByLabel("Time range")).toHaveValue("24h");

  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(rows).toHaveCount(50);
  await expect(rows.nth(0)).toHaveText(
    /^11 Dec, 14:02:00\s*opencode-team-alpha\s*Key · CC-1001\s*medium\s*opencode\s*12.4 k \/ 820\s*€0.05\s*200\s*4.21 s$/,
  );
  await expect(rows.nth(0).getByRole("link", { name: "opencode-team-alpha" })).toHaveAttribute(
    "href",
    "/keys/opencode-team-alpha",
  );
  await expect(rows.nth(0).getByRole("link", { name: "Trace of the call at 11 Dec, 14:02:00" })).toHaveAttribute(
    "href",
    /^https:\/\/grafana\.example\.org\/explore\?traceId=[0-9a-f]{32}$/,
  );
  await expect(rows.nth(2)).toHaveText(/grafana-assistant\s*Key · CC-4001\s*chat-large\s*no price.*€0.00/);
  await expect(rows.nth(3)).toHaveText(/it-helpdesk\s*Agent · no cost centre\s*low.*429\s*–\s*–$/);
  await expect(page.getByText("50 calls shown, more to load")).toBeVisible();

  const first = callRequests(api)[0].query;
  expect(first.get("from")).toBe(DAY_AGO);
  expect(first.get("to")).toBe(NOW_ISO);
  expect(first.get("limit")).toBe("50");
  expect(first.get("cursor")).toBeNull();

  await page.getByRole("button", { name: "Load more" }).click();
  await expect(rows).toHaveCount(62);
  await expect(page.getByRole("button", { name: "Load more" })).toHaveCount(0);
  await expect(page.getByText("62 calls", { exact: true })).toBeVisible();
  const second = callRequests(api).at(-1)?.query;
  expect(second?.get("cursor")).toBeTruthy();
  expect(second?.get("from")).toBe(DAY_AGO);
  expect(second?.get("to")).toBe(NOW_ISO);
});

test("the call log filters by the toolbar and keeps the filters in the address", async ({ page, api }) => {
  await page.goto("/calls");
  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(rows).toHaveCount(50);

  await page.getByLabel("Callers").selectOption({ label: "Agents" });
  await expect(page).toHaveURL("/calls?caller_kind=agent");
  await expect(rows).toHaveCount(1);
  expect(callRequests(api).at(-1)?.query.get("caller_kind")).toBe("agent");

  await page.getByLabel("Callers").selectOption({ label: "Applications" });
  await expect(rows).toHaveText(["No calls in the last 24 hours match the filters."]);
  await page.getByLabel("Time range").selectOption({ label: "Last 7 days" });
  await expect(page).toHaveURL("/calls?caller_kind=machine&range=7d");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("batch-job");
  expect(callRequests(api).at(-1)?.query.get("from")).toBe("2026-12-04T14:10:00.000Z");

  await page.goto("/calls");
  await page.getByLabel("Without a price").check();
  await expect(page).toHaveURL("/calls?unpriced=1");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("grafana-assistant");
  expect(callRequests(api).at(-1)?.query.get("unpriced")).toBe("true");

  await page.goto("/calls?cost_center=CC-3001&model=medium&client=python-requests");
  await expect(page.getByLabel("Cost centre")).toHaveValue("CC-3001");
  await expect(page.getByLabel("Model")).toHaveValue("medium");
  await expect(page.getByLabel("Client")).toHaveValue("python-requests");
  for (const row of await rows.all()) await expect(row).toContainText(/ci-report-generator\s*Key · CC-3001\s*medium/);
  const q = callRequests(api).at(-1)?.query;
  expect([q?.get("cost_center"), q?.get("model"), q?.get("client")]).toEqual(["CC-3001", "medium", "python-requests"]);

  await page.goto("/calls");
  await page.getByLabel("Caller", { exact: true }).fill("it-helpdesk");
  await page.getByLabel("Caller", { exact: true }).press("Enter");
  await expect(page).toHaveURL("/calls?caller=it-helpdesk");
  await expect(rows).toHaveCount(1);

  await page.goto("/calls?model=nothing");
  await expect(rows).toHaveText(["No calls in the last 24 hours match the filters."]);
});

test("the call log sorts by time on the server, oldest first on request", async ({ page, api }) => {
  await page.goto("/calls");
  const time = page.getByRole("columnheader", { name: "Time" });
  await expect(time).toHaveAttribute("aria-sort", "descending");
  await time.getByRole("button").click();
  await expect(page).toHaveURL("/calls?sort=time");
  await expect(time).toHaveAttribute("aria-sort", "ascending");
  expect(callRequests(api).at(-1)?.query.get("dir")).toBe("asc");
  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(rows.first()).toContainText("10 Dec, 22:53:59");
  await time.getByRole("button").click();
  await expect(page).toHaveURL("/calls");
  await expect(rows.first()).toContainText("11 Dec, 14:02:00");
});

test("the call log says how far back single calls are kept when the range starts earlier", async ({ page }) => {
  const note = page.getByRole("note");
  await page.goto("/calls?range=30d");
  await expect(page.getByRole("region", { name: "Calls" }).locator("tbody tr")).not.toHaveCount(0);
  await expect(note).toHaveCount(0);

  for (const range of ["90d", "all"]) {
    await page.goto(`/calls?range=${range}`);
    await expect(note).toHaveText(
      "Single calls are kept from 1 Nov 2026, so the call log shows none before that. The cost of older calls stays in the daily sums on Cost data.",
    );
  }
  await note.getByRole("link", { name: "Cost data" }).click();
  await expect(page).toHaveURL("/costs");
});

test("a call's details open in a drawer without any content", async ({ page }) => {
  await page.goto("/calls");
  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await rows.nth(0).getByRole("button", { name: "11 Dec, 14:02:00" }).click();
  const drawer = page.getByRole("dialog", { name: "Call at 11 Dec, 14:02:00" });
  await expect(drawer).toBeVisible();
  await expect(drawer).toContainText("2026-12-11T14:02:00.000Z");
  await expect(drawer).toContainText("12,400 in (2,400 uncached, 10,000 cache read, 0 cache write) · 820 out");
  await expect(drawer).toContainText("input 0.0496 · output 0 · cache read 0 · cache write 0");
  await expect(drawer.getByRole("link", { name: "Open in the tracing UI" })).toHaveAttribute("target", "_blank");
  await expect(drawer).toContainText("Prompts and answers are not recorded in the journal");
  await page.keyboard.press("Escape");
  await expect(drawer).toHaveCount(0);

  await rows.nth(3).getByRole("button").first().click();
  const agent = page.getByRole("dialog");
  await expect(agent).toContainText(/Status\s*429/);
  await expect(agent).toContainText(/Duration\s*not recorded/);
  await expect(agent).toContainText(/Request\s*sha256-/);
  await expect(agent).toContainText(/Trace\s*–/);
});

test("a key's page shows its newest calls and links to all of them", async ({ page, api }) => {
  await page.goto("/keys/opencode-team-alpha");
  const recent = page.getByRole("region", { name: "Recent calls" });
  const rows = recent.locator("tbody tr");
  await expect(rows).toHaveCount(10);
  await expect(rows.first()).toHaveText(/11 Dec, 14:02:00\s*medium\s*opencode/);
  const q = callRequests(api)[0].query;
  expect([q.get("caller_kind"), q.get("caller"), q.get("limit"), q.get("from")]).toEqual([
    "virtual_key",
    "opencode-team-alpha",
    "10",
    "1970-01-01T00:00:00Z",
  ]);

  await recent.getByRole("link", { name: "All calls of this key" }).click();
  await expect(page).toHaveURL("/calls?caller_kind=virtual_key&caller=opencode-team-alpha&range=all");
  await expect(page.getByLabel("Time range")).toHaveValue("all");
  await expect(page.getByLabel("Caller", { exact: true })).toHaveValue("opencode-team-alpha");
  const all = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(all).toHaveCount(30);
});

test.describe("with the journal down", () => {
  test.use({ scenario: { callsDown: true } });

  test("the call log and the key page say so", async ({ page }) => {
    await page.goto("/calls");
    await expect(page.getByRole("alert")).toContainText("The call log could not be loaded.");
    await page.goto("/keys/opencode-team-alpha");
    await expect(page.getByRole("region", { name: "Recent calls" })).toContainText(
      "Not available: The journal cannot be read right now.",
    );
  });
});

test("the call log filters by key metadata and the drawer shows it", async ({ page, api }) => {
  await page.goto("/calls");
  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(rows).toHaveCount(50);

  await page.getByLabel("Metadata project").fill("checkout");
  await page.getByLabel("Metadata project").press("Enter");
  await expect(page).toHaveURL("/calls?metadata.project=checkout");
  expect(callRequests(api).at(-1)?.query.get("metadata.project")).toBe("checkout");
  const callers = await rows.locator("td:nth-child(2)").allTextContents();
  expect(callers.length).toBeGreaterThan(0);
  expect(callers.every((c) => c.includes("opencode-team-alpha"))).toBe(true);

  await rows.nth(0).getByRole("button", { name: "11 Dec, 14:02:00" }).click();
  const drawer = page.getByRole("dialog", { name: "Call at 11 Dec, 14:02:00" });
  await expect(drawer).toContainText(/Metadata\s*environment: production\s*project: checkout/);
  await drawer.getByRole("button", { name: "Close" }).click();

  await page.goto("/calls?metadata.environment=staging");
  await expect(page.getByLabel("Metadata environment")).toHaveValue("staging");
  await expect(rows).toHaveCount(1);
  await expect(rows.nth(0)).toContainText("No calls in the last 24 hours match the filters.");
});
