import type { Page } from "@playwright/test";
import { ADMIN, COST_READER, EMPLOYEE, READER } from "./fixtures/data.ts";
import { expect, nav, test } from "./helpers.ts";

const WRITE =
  /^(New key|Edit|Rotate|Revoke.*|Unbind owner|Credit.*|Set amount|Change the amount.*|Remove the amount.*|Grant.*|Decline.*|Send a test message.*|Search|Add|Download data|Erase.*)$/;

const PAGES = [
  { path: "/", title: "Virtual keys", actions: ["New key"] },
  {
    path: "/keys/grafana-assistant",
    title: "grafana-assistant",
    actions: ["Edit", "Rotate", "Revoke previous key", "Unbind owner", "Revoke", "Credit"],
  },
  {
    path: "/budgets",
    title: "Budgets",
    actions: ["Grant request 12", "Decline request 12", "Set amount", "Change the amount of CC-1001"],
  },
  { path: "/models", title: "Models", actions: [] },
  { path: "/usage", title: "Usage", actions: ["Credit Organisation"] },
  { path: "/usage?by=model", title: "Usage", actions: ["Credit Organisation", "Credit Model high"] },
  {
    path: "/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1",
    title: "Usage",
    actions: ["Credit Tier small, per person"],
  },
  { path: "/calls", title: "Calls", actions: [] },
  { path: "/costs", title: "Cost data", actions: [] },
  { path: "/alerts", title: "Alerts", actions: ["Send a test message to search-team"] },
  { path: "/audit", title: "Audit log", actions: [] },
  { path: "/personal-data", title: "Personal data", actions: ["Search", "Add", "Download data", "Erase…"] },
];

const EVERY_LINK = [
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
];

async function open(page: Page, path: string, title: string) {
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1, name: title, exact: true })).toBeAttached();
  await page.waitForLoadState("networkidle");
  await expect(page.getByText("Loading…")).toHaveCount(0);
}

const writeButtons = (page: Page) => page.getByRole("main").getByRole("button", { name: WRITE });

test.describe("for an admin", () => {
  test.use({ scenario: { me: ADMIN } });

  test("every page shows its write actions", async ({ page }) => {
    for (const { path, title, actions } of PAGES) {
      await open(page, path, title);
      await expect(nav(page).getByRole("link")).toHaveText(EVERY_LINK);
      for (const name of actions) {
        await expect(
          writeButtons(page)
            .and(page.getByRole("button", { name, exact: true }))
            .first(),
        ).toBeVisible();
      }
      if (!actions.length) await expect(writeButtons(page)).toHaveCount(0);
    }
    await expect(page.getByText("admin1 · admin", { exact: true })).toBeVisible();
  });
});

for (const { roles, me, label } of [
  { roles: "a reader", me: READER, label: "reader1 · reader" },
  {
    roles: "a person who is reader and cost reader",
    me: { ...READER, roles: ["reader" as const, "cost_reader" as const] },
    label: "reader1 · reader, cost reader",
  },
]) {
  test.describe(`for ${roles}`, () => {
    test.use({ scenario: { me } });

    test("every page opens without a write action", async ({ page, api }) => {
      for (const { path, title } of PAGES) {
        await open(page, path, title);
        await expect(nav(page).getByRole("link")).toHaveText(EVERY_LINK);
        await expect(writeButtons(page)).toHaveCount(0);
        await expect(page.getByRole("columnheader", { name: /^(Actions|Test)$/ })).toHaveCount(0);
        await expect(page.getByRole("alert")).toHaveCount(0);
      }
      await expect(page.getByText(label, { exact: true })).toBeVisible();
      expect(api.writes()).toEqual([]);
    });
  });
}

test.describe("for a reader", () => {
  test.use({ scenario: { me: READER } });

  test("the pages show what an admin's show", async ({ page }) => {
    await open(page, "/", "Virtual keys");
    await expect(page.getByRole("region", { name: "Keys" }).locator("tbody tr")).toHaveCount(7);
    await page.getByRole("link", { name: "opencode-team-alpha" }).click();
    await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Budget raised");

    await open(page, "/budgets", "Budgets");
    const requests = page.getByRole("region", { name: "Requests" });
    await expect(requests.getByLabel("1 open")).toBeVisible();
    await expect(requests.getByRole("row", { name: /Ada Brenner/ })).toContainText("Quarter-end report runs");
    await expect(page.getByRole("region", { name: "Cost centre" })).toContainText("€61.30");

    await open(page, "/costs", "Cost data");
    await expect(page.locator("#c-cc-list option").first()).toBeAttached();
    await expect(page.getByLabel(/^Metadata /).first()).toBeVisible();
  });

  test("an own key keeps its actions on My usage and links to its page", async ({ page, api }) => {
    await open(page, "/my-usage", "My usage");
    const row = page.getByRole("region", { name: "My keys" }).getByRole("row", { name: /opencode-team-alpha/ });
    await expect(row.getByRole("button")).toHaveText(["Request more", "Rotate", "Alerts: none", "Revoke"]);
    await expect(page.getByRole("button", { name: "Request more of Tier small" })).toBeVisible();

    await row.getByRole("button", { name: "Rotate" }).click();
    const dialog = page.getByRole("dialog", { name: "Rotate opencode-team-alpha" });
    await dialog.getByLabel("Reason").fill("New laptop");
    await dialog.getByRole("button", { name: "Rotate" }).click();
    await expect(page.getByRole("dialog", { name: "Key rotated: opencode-team-alpha" })).toBeVisible();
    expect(api.writes().map((w) => w.path)).toEqual(["/me/keys/opencode-team-alpha/rotate"]);
    await expect(row.getByRole("link", { name: "opencode-team-alpha", includeHidden: true })).toHaveAttribute(
      "href",
      "/keys/opencode-team-alpha",
    );
  });
});

test.describe("for a reader on a phone", () => {
  test.use({
    scenario: { me: READER },
    viewport: { width: 412, height: 892 },
    deviceScaleFactor: 2,
    isMobile: true,
    hasTouch: true,
  });

  test("the key cards have no floating button", async ({ page }) => {
    await open(page, "/", "Virtual keys");
    await expect(page.getByRole("list", { name: "Keys" }).getByRole("listitem")).toHaveCount(7);
    await expect(page.getByRole("button", { name: "New key", includeHidden: true })).toHaveCount(0);
  });
});

test.describe("for a reader of an installation without keys", () => {
  test.use({ scenario: { me: READER, empty: true } });

  test("the key list shows the gateway check and offers no key to issue", async ({ page }) => {
    await open(page, "/", "Virtual keys");
    await expect(page.getByRole("heading", { name: "No keys yet" })).toBeVisible();
    await expect(page.getByRole("region", { name: "Gateway check" })).toContainText("found and accepted");
    await expect(page.getByRole("button", { name: "New key", includeHidden: true })).toHaveCount(0);
  });
});

test.describe("for a reader of a key with an ambiguous owner", () => {
  test.use({ scenario: { me: READER, ambiguousOwner: true } });

  test("the notice says what is wrong without telling them to edit the key", async ({ page }) => {
    await open(page, "/keys/demo", "demo");
    const notice = page.getByRole("status").filter({ hasText: "has an ambiguous owner" });
    await expect(notice).toContainText("only admins act on it");
    await expect(notice).not.toContainText("edit the owner, for example");
  });
});

test.describe("for a cost reader", () => {
  test.use({ scenario: { me: COST_READER } });

  test("the start page is My usage and the sidebar shows Budgets and Cost data beside it", async ({ page }) => {
    await open(page, "/", "My usage");
    await expect(nav(page).getByRole("link")).toHaveText(["Budgets", "Cost data", "My usage"]);
    await expect(nav(page).getByRole("link", { name: "My usage" })).toHaveAttribute("aria-current", "page");
    await expect(page.getByText("costreader1 · cost reader", { exact: true })).toBeVisible();
    const row = page.getByRole("region", { name: "My keys" }).getByRole("row", { name: /opencode-team-alpha/ });
    await expect(row.getByRole("button")).toHaveText(["Request more", "Rotate", "Alerts: none", "Revoke"]);
    await expect(row.getByRole("link")).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Request more of Tier small" })).toBeVisible();
  });

  test("Budgets shows the amounts, without the requests and without an action", async ({ page, api }) => {
    await open(page, "/budgets", "Budgets");
    const costCentre = page.getByRole("region", { name: "Cost centre" });
    await expect(costCentre.getByRole("row", { name: /CC-1001/ })).toContainText("€61.30");
    await expect(page.getByRole("region", { name: "Requests" })).toHaveCount(0);
    await expect(writeButtons(page)).toHaveCount(0);
    await expect(page.getByRole("columnheader", { name: "Actions" })).toHaveCount(0);
    expect([...new Set(api.calls.map((c) => c.path))].sort()).toEqual(["/budgets", "/gateways", "/me"]);
  });

  test("Cost data works without the key list: a free cost centre and no metadata filters", async ({ page, api }) => {
    await open(page, "/costs", "Cost data");
    await expect(page.getByRole("region", { name: "Total" })).toContainText("€");
    await expect(page.getByText("Needs a token with the cost reader, reader or admin role.")).toBeVisible();
    await expect(page.locator("#c-cc-list option")).toHaveCount(0);
    await expect(page.getByLabel(/^Metadata /)).toHaveCount(0);

    await page.getByLabel("Cost centre").fill("CC-1001");
    await expect(page.getByRole("link", { name: "Download" })).toHaveAttribute("href", /cost_center=CC-1001/);
    await expect
      .poll(() => api.calls.some((c) => c.path === "/focus/preview" && c.query.get("cost_center") === "CC-1001"))
      .toBe(true);
    await expect(page.getByRole("region", { name: "Preview" }).getByRole("alert")).toHaveCount(0);
    expect([...new Set(api.calls.map((c) => c.path))].sort()).toEqual([
      "/costs/summary",
      "/focus/preview",
      "/gateways",
      "/me",
    ]);
  });

  test("every other page says it is not open to them and requests nothing", async ({ page, api }) => {
    for (const path of ["/keys/demo", "/models", "/usage", "/calls", "/alerts", "/audit", "/personal-data"]) {
      await open(page, path, "No access");
      await expect(page).toHaveTitle(/ · Portal for agentgateway$/);
      await expect(page.getByRole("main").getByRole("link", { name: "My usage" })).toHaveAttribute("href", "/my-usage");
    }
    expect([...new Set(api.calls.map((c) => c.path))].sort()).toEqual(["/gateways", "/me"]);
  });
});

test.describe("for a cost reader with several gateways", () => {
  test.use({ scenario: { me: COST_READER, gateways: true } });

  test("the gateway switch narrows the costs and changes the budgets' gateway", async ({ page, api }) => {
    await open(page, "/costs", "Cost data");
    await expect(page.getByRole("region", { name: "By gateway" })).toBeVisible();
    await page.getByLabel("Gateway", { exact: true }).selectOption("staging");
    await expect
      .poll(() => api.calls.some((c) => c.path === "/costs/summary" && c.query.get("gateway") === "staging"))
      .toBe(true);
    await nav(page).getByRole("link", { name: "Budgets" }).click();
    await expect(page).toHaveURL("/budgets?gateway=staging");
    await expect(page.getByRole("region", { name: "Cost centre" })).toBeVisible();
    expect(api.calls.filter((c) => c.path === "/budgets").map((c) => c.query.get("gateway"))).toEqual(["staging"]);
  });
});

test.describe("for a person without a role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("every page but My usage says it is not open to them and requests nothing", async ({ page, api }) => {
    for (const { path } of PAGES.filter((p) => p.path !== "/")) {
      await open(page, path, "No access");
      await expect(nav(page).getByRole("link")).toHaveText(["My usage"]);
    }
    await expect(page.getByText("employee1", { exact: true })).toBeVisible();
    expect([...new Set(api.calls.map((c) => c.path))]).toEqual(["/me"]);
  });
});
