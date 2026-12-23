import { EMPLOYEE } from "./fixtures/data.ts";
import { expect, test } from "./helpers.ts";

test.describe("for a person without the admin role", () => {
  test.use({ scenario: { me: EMPLOYEE } });

  test("a person asks for more on the own tier and sees the request and earlier answers", async ({ page, api }) => {
    await page.goto("/my-usage");
    const requests = page.getByRole("region", { name: "My requests for more budget" });
    const declined = requests.getByRole("row", { name: /Key opencode-team-alpha/ });
    await expect(declined).toContainText("Declined");
    await expect(declined).toContainText("“Use the team budget from January” · admin1");

    const budgets = page.getByRole("region", { name: "My budgets this month" });
    await budgets.getByRole("button", { name: "Request more of Tier small" }).click();
    const dialog = page.getByRole("dialog", { name: "Request more: Tier small" });
    await dialog.getByRole("button", { name: "Send request" }).click();
    await expect(dialog.getByText("Enter an amount in EUR with at most five decimals.")).toBeVisible();
    await expect(dialog.getByText("Say what you need it for.")).toBeVisible();
    expect(api.writes()).toEqual([]);

    await dialog.getByLabel("Amount (EUR)").fill("10");
    await dialog.getByLabel("Reason").fill("Customer demo on Friday");
    await dialog.getByRole("button", { name: "Send request" }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);

    const [write] = api.writes();
    expect(write.path).toBe("/me/budget-requests");
    expect(write.query.get("gateway")).toBe("default");
    expect(write.body).toEqual({
      target: { kind: "budget", dimension: "tier/user", values: ["small", "me"] },
      amount: "10.00",
      reason: "Customer demo on Friday",
    });

    const open = requests.getByRole("row", { name: /Tier small/ });
    await expect(open).toContainText("Open");
    await expect(open).toContainText("€10.00");
    await expect(budgets.getByText("Requested")).toBeVisible();
    await expect(budgets.getByRole("button", { name: /Request more/ })).toHaveCount(0);
  });

  test("a person asks for more on an own key", async ({ page, api }) => {
    await page.goto("/my-usage");
    const keys = page.getByRole("region", { name: "My keys" });
    await keys
      .getByRole("group", { name: "Actions on opencode-team-alpha" })
      .getByRole("button", { name: "Request more" })
      .click();
    const dialog = page.getByRole("dialog", { name: "Request more: Key opencode-team-alpha" });
    await dialog.getByLabel("Amount (EUR)").fill("12.5");
    await dialog.getByLabel("Reason").fill("Release week");
    await dialog.getByRole("button", { name: "Send request" }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);

    expect(api.writes()[0].body).toEqual({
      target: { kind: "key", key: "opencode-team-alpha" },
      amount: "12.50",
      reason: "Release week",
    });
    await expect(keys.getByRole("group", { name: "Actions on opencode-team-alpha" })).toContainText("More requested");
  });
});

test("the Budgets page counts open requests, and an admin grants one in part with a reason", async ({ page, api }) => {
  await page.goto("/budgets");
  const section = page.getByRole("region", { name: "Requests" });
  await expect(section.getByLabel("1 open")).toBeVisible();
  const ada = section.getByRole("row", { name: /Ada Brenner/ });
  await expect(ada).toContainText("Tier small");
  await expect(ada).toContainText("€15.00");
  await expect(ada).toContainText("Quarter-end report runs");
  await expect(section.getByRole("row", { name: /employee1/ })).toContainText("Declined");
  await expect(section.getByRole("button", { name: "Grant request 11" })).toHaveCount(0);

  await ada.getByRole("button", { name: "Grant request 12" }).click();
  const dialog = page.getByRole("dialog", { name: "Grant: Tier small" });
  await expect(dialog.getByLabel("Amount (EUR)")).toHaveValue("15.00");
  await dialog.getByLabel("Amount (EUR)").fill("20");
  await dialog.getByRole("button", { name: "Grant" }).click();
  await expect(dialog.getByText("Grant at most the €15.00 requested.")).toBeVisible();
  await dialog.getByLabel("Amount (EUR)").fill("8");
  await dialog.getByRole("button", { name: "Grant" }).click();
  await expect(dialog.getByText("Say why you grant less than requested.")).toBeVisible();
  expect(api.writes()).toEqual([]);

  await dialog.getByLabel("Reason").fill("Half now, the rest after review");
  await dialog.getByRole("button", { name: "Grant" }).click();
  await expect(dialog.getByRole("status")).toContainText("Credited €8.00 for the rest of 2026-12.");
  await dialog.getByRole("button", { name: "Done" }).click();

  expect(api.writes()[0]).toMatchObject({
    path: "/raises",
    body: { request_id: 12, amount: "8.00", reason: "Half now, the rest after review" },
  });
  await expect(section.getByLabel("0 open")).toBeVisible();
  await expect(ada).toContainText("Granted");
  await expect(ada).toContainText("€8.00 credited");
});

test("an admin declines a request with a reason", async ({ page, api }) => {
  await page.goto("/budgets");
  const section = page.getByRole("region", { name: "Requests" });
  await section.getByRole("button", { name: "Decline request 12" }).click();
  const dialog = page.getByRole("dialog", { name: "Decline: Tier small" });
  await dialog.getByRole("button", { name: "Decline request" }).click();
  await expect(dialog.getByText("Tell the person why.")).toBeVisible();
  await dialog.getByLabel("Reason").fill("The tier is the plan for this quarter");
  await dialog.getByRole("button", { name: "Decline request" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);

  expect(api.writes()[0]).toMatchObject({
    path: "/budget-requests/12/decline",
    body: { reason: "The tier is the plan for this quarter" },
  });
  const row = section.getByRole("row", { name: /Ada Brenner/ });
  await expect(row).toContainText("Declined");
  await expect(row).toContainText("“The tier is the plan for this quarter” · admin1");
});

test("an admin credits an opened person's budget on Usage and is told when the counter caps it", async ({
  page,
  api,
}) => {
  await page.goto("/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1");
  const opened = page.getByRole("region", { name: "Budgets this month" });
  await opened.getByRole("button", { name: "Credit Tier small, per person" }).click();
  const dialog = page.getByRole("dialog", { name: "Credit: Tier small" });
  await expect(dialog).toContainText("now €25.00");
  await dialog.getByLabel("Amount (EUR)").fill("40");
  await dialog.getByLabel("Reason").fill("Board deck");
  await dialog.getByRole("button", { name: "Credit" }).click();
  await expect(dialog.getByRole("status")).toContainText("Credited €25.00");
  await expect(dialog.getByRole("status")).toContainText("less than the €40.00 asked for");

  expect(api.writes()[0]).toMatchObject({
    path: "/raises",
    body: {
      target: { kind: "budget", dimension: "tier/user", values: ["small", "0b6f3c1e-admin1"] },
      amount: "40.00",
      reason: "Board deck",
    },
  });
});

for (const { what, path, button, title, target } of [
  {
    what: "the shared budget of an opened person's cost centre",
    path: "/usage?by=model&caller_kind=person&caller=9e2f41b7-bob",
    button: "Credit Cost centre CC-2001",
    title: "Credit: Cost centre CC-2001",
    target: { kind: "budget", dimension: "cost_center", values: ["CC-2001"] },
  },
  {
    what: "the organisation's budget",
    path: "/usage",
    button: "Credit Organisation",
    title: "Credit: Organisation",
    target: { kind: "budget", dimension: "organisation", values: ["all"] },
  },
  {
    what: "a model's budget",
    path: "/usage?by=model",
    button: "Credit Model high",
    title: "Credit: Model high",
    target: { kind: "budget", dimension: "model", values: ["high"] },
  },
]) {
  test(`an admin credits ${what} on Usage`, async ({ page, api }) => {
    await page.goto(path);
    await page.getByRole("button", { name: button, exact: true }).click();
    const dialog = page.getByRole("dialog", { name: title });
    await expect(dialog.getByText("it counts everyone in the cost centre")).toHaveCount(
      target.dimension === "cost_center" ? 1 : 0,
    );
    await dialog.getByLabel("Amount (EUR)").fill("5");
    await dialog.getByLabel("Reason").fill("Month-end close");
    await dialog.getByRole("button", { name: "Credit" }).click();
    await expect(dialog.getByRole("status")).toContainText("Credited €5.00");

    const [write] = api.writes();
    expect(write.path).toBe("/raises");
    expect(write.query.get("gateway")).toBe("default");
    expect(write.body).toMatchObject({ target, amount: "5.00", reason: "Month-end close" });
  });
}

test("an admin credits a key on its page", async ({ page, api }) => {
  await page.goto("/keys/opencode-team-alpha");
  await page.getByRole("button", { name: "Credit" }).click();
  const dialog = page.getByRole("dialog", { name: "Credit: Key opencode-team-alpha" });
  await dialog.getByLabel("Amount (EUR)").fill("5");
  await dialog.getByLabel("Reason").fill("Release night");
  await dialog.getByRole("button", { name: "Credit" }).click();
  await expect(dialog.getByRole("status")).toContainText("Credited €5.00");
  expect(api.writes()[0]).toMatchObject({
    path: "/raises",
    body: { target: { kind: "key", key: "opencode-team-alpha" }, amount: "5.00" },
  });
  expect(api.writes()[0].headers["idempotency-key"]).toMatch(/^[0-9a-f-]{36}$/);
});

test("a key's page and the key list show what raises credited this month", async ({ page, api }) => {
  const key = api.keys.find((k) => k.name === "opencode-team-alpha");
  if (key) key.credited_month = "5.00";
  await page.goto("/keys/opencode-team-alpha");
  await expect(page.getByRole("region", { name: "Spend in December" })).toContainText(
    "€5.00 credited this month, the bar counts the rest",
  );
  await page.goto("/");
  await expect(page.getByRole("row", { name: /opencode-team-alpha/ }).first()).toContainText("€5.00 credited");
});

test.describe("when the rate limit service does not answer a credit", () => {
  test.use({ scenario: { creditUnknown: true } });

  test("the dialog says the outcome is unknown and a second try sends the same key", async ({ page, api }) => {
    await page.goto("/keys/opencode-team-alpha");
    await page.getByRole("button", { name: "Credit" }).click();
    const dialog = page.getByRole("dialog", { name: "Credit: Key opencode-team-alpha" });
    await dialog.getByLabel("Amount (EUR)").fill("5");
    await dialog.getByLabel("Reason").fill("Release night");
    await dialog.getByRole("button", { name: "Credit" }).click();
    await expect(dialog.getByRole("alert")).toContainText("may or may not have been taken");
    await dialog.getByRole("button", { name: "Credit" }).click();
    await expect.poll(() => api.writes().length).toBe(2);
    const [first, second] = api.writes();
    expect(second.headers["idempotency-key"]).toBe(first.headers["idempotency-key"]);
  });
});

test("the audit log lists requests, declines and raises by kind", async ({ page, api }) => {
  api.amountRevisions.push(
    {
      kind: "raise",
      time: "2026-12-11T10:00:00Z",
      actor: "admin1",
      action: "budget_raised",
      result: "failed",
      reason: "Release night",
      message: "deadline exceeded",
      budget: {
        dimension: "",
        values: ["opencode-team-alpha"],
        month: "2026-12",
        amount: "5.00",
        previous_amount: "18.20",
        target: "key",
        key: "opencode-team-alpha",
        raise_id: 3,
      },
    },
    {
      kind: "request",
      time: "2026-12-11T09:30:00Z",
      actor: "Ada Brenner",
      action: "budget_requested",
      result: "done",
      reason: "Quarter-end report runs",
      budget: {
        dimension: "tier/user",
        values: ["small", "7c1d0a52-ada"],
        month: "2026-12",
        amount: "15.00",
        previous_amount: null,
        target: "budget",
        request_id: 12,
      },
    },
  );
  await page.goto("/audit");
  const raise = page.getByRole("row", { name: /key opencode-team-alpha/ });
  await expect(raise).toContainText("Budget raised");
  await expect(raise).toContainText("€5.00 credited, €18.20 used before");
  await expect(raise).toContainText("deadline exceeded");
  await expect(raise.getByRole("link", { name: "key opencode-team-alpha" })).toHaveAttribute(
    "href",
    "/keys/opencode-team-alpha",
  );
  const request = page.getByRole("row", { name: /tier\/user: small/ });
  await expect(request).toContainText("More budget requested");
  await expect(request).toContainText("asks for €15.00 more");
});

test.describe("after a change of tier", () => {
  test.use({ scenario: { tierChanged: true } });

  test("the pages show one budget with what was used in the other tier, and the audit log the change", async ({
    page,
    api,
  }) => {
    for (const path of ["/my-usage", "/usage?by=model&caller_kind=person&caller=0b6f3c1e-admin1"]) {
      await page.goto(path);
      const row = page.getByRole("region", { name: /udgets this month$/ }).getByRole("row", { name: /Tier small/ });
      await expect(row).toHaveCount(1);
      await expect(row).toContainText("Tier changed: includes €30.00 used in another tier this month");
      await expect(row).toContainText("€31.50");
      await expect(row).toContainText("126 %");
      await expect(row).toContainText("Used up");
    }

    api.amountRevisions.push({
      kind: "carry_over",
      time: "2026-12-11T10:00:00Z",
      actor: "portal",
      action: "budget_carried_over",
      result: "done",
      reason: "used in tier large, counts in tier small too",
      budget: {
        dimension: "tier/user",
        values: ["small", "0b6f3c1e-admin1"],
        month: "2026-12",
        amount: "30.00",
        previous_amount: "1.50",
        target: "budget",
      },
    });
    await page.goto("/audit");
    await page.getByLabel("Kind").selectOption({ label: "Changes of tier" });
    await expect(page).toHaveURL(/kind=carry_over/);
    const change = page.getByRole("row", { name: /tier\/user: small/ });
    await expect(change).toContainText("Use carried over");
    await expect(change).toContainText("portal");
    await expect(change).toContainText(
      "€30.00 carried over, €1.50 used before · “used in tier large, counts in tier small too”",
    );
  });
});
