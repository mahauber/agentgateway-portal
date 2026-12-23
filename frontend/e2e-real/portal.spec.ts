import { expect, lastMonth, signIn, signOut, test } from "./helpers.ts";

const KEY = /^vk-[A-Za-z0-9_-]{43}$/;

test("a person without the admin role sees My usage only and can sign out", async ({ page }) => {
  await signIn(page, "employee1");
  await expect(page.getByRole("heading", { level: 1, name: "My usage" })).toBeVisible();
  await expect(page.getByRole("region", { name: "My keys" })).toContainText("You own no keys.");
  const month = lastMonth().from.slice(0, 7);
  const usage = await page.request.get(`/api/v1/me/usage?month=${month}&caller=employee-sub&caller_kind=person`);
  expect(usage.status()).toBe(200);
  expect(await usage.json()).toMatchObject({ month, calls: 0, by_day: [] });
  expect((await page.request.get("/api/v1/me/keys")).status()).toBe(200);
  await page.goto("/costs");
  await expect(page.getByRole("heading", { level: 1, name: "No access" })).toBeVisible();
  const me = await page.request.get("/api/v1/me");
  expect(await me.json()).toEqual({
    name: "employee1",
    admin: false,
    roles: [],
    contact: { kind: "person", email: "employee1@example.org", name: "employee1" },
    currency: "USD",
  });
  expect((await page.request.get("/api/v1/keys")).status()).toBe(403);
  await signOut(page);
  expect((await page.request.get("/api/v1/me")).status()).toBe(401);
});

const days = `from=${lastMonth().from}&to=${lastMonth().to}`;

for (const { user, role, start, token, allowed, refused } of [
  {
    user: "reader1",
    role: "reader",
    start: "Virtual keys",
    token: "E2E_READER_TOKEN",
    allowed: ["/keys", "/audit", "/usage", "/calls", `/costs/summary?${days}`, `/focus?${days}`],
    refused: [],
  },
  {
    user: "costreader1",
    role: "cost_reader",
    start: "My usage",
    token: "E2E_COST_READER_TOKEN",
    allowed: ["/gateways", `/costs/summary?${days}`, `/focus?${days}`, `/focus/preview?${days}`],
    refused: ["/keys", "/audit", "/usage", "/calls"],
  },
]) {
  test(`${user} reads what the role ${role} allows and writes nothing`, async ({ page, playwright }) => {
    await signIn(page, user);
    await expect(page.getByRole("heading", { level: 1, name: start })).toBeAttached();
    expect(await (await page.request.get("/api/v1/me")).json()).toMatchObject({
      name: user,
      admin: false,
      roles: [role],
    });

    const tool = await playwright.request.newContext({
      baseURL: process.env.PORTAL_URL,
      extraHTTPHeaders: { Authorization: `Bearer ${process.env[token]}` },
    });
    for (const request of [page.request, tool]) {
      for (const [routes, status] of [
        [allowed, 200],
        [refused, 403],
      ] as const) {
        for (const route of routes) {
          expect((await request.get(`/api/v1${route}`)).status(), route).toBe(status);
        }
      }
    }
    await tool.dispose();

    const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
    expect((await page.request.post("/api/v1/keys", { headers: write, data: {} })).status()).toBe(403);
    expect((await page.request.put("/api/v1/budgets/amounts", { headers: write, data: {} })).status()).toBe(403);
    await signOut(page);
  });
}

test("an admin issues, rotates and revokes a key and finds it in the audit log", async ({ page }) => {
  await signIn(page, "admin1");
  await expect(page.getByRole("heading", { name: "Issue the first key" })).toBeVisible();
  const check = page.getByRole("region", { name: "Gateway check" });
  await expect(check).toContainText("Policy virtual-keys found and accepted");
  await expect(check).toHaveText(/3\s+models offered:\s*high\s*low\s*medium/);

  await page.getByRole("region", { name: "Issue the first key" }).getByRole("button", { name: "New key" }).click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await expect(dialog.getByLabel("Monthly budget (USD)")).toHaveValue("500.00");
  await expect(dialog.getByText(/At most \$/)).toHaveCount(0);
  await dialog.getByLabel("Name").fill("e2e-alpha");
  await dialog.getByLabel("Purpose").fill("End-to-end test against the real binary.");
  await dialog.getByLabel("Cost centre").fill("CC-1001");
  await dialog.getByLabel("Monthly budget (USD)").fill("20");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("checkbox", { name: "high" }).check();
  await dialog.getByRole("button", { name: "Create key" }).click();

  const created = page.getByRole("dialog", { name: "Key created: e2e-alpha" });
  const value = (await created.getByLabel("Key", { exact: true }).textContent()) ?? "";
  expect(value).toMatch(KEY);
  await expect(created.getByText("export OPENAI_BASE_URL=https://ai.example.org/v1")).toBeVisible();
  await created.getByLabel("I have stored the key").check();
  await created.getByRole("button", { name: "Done" }).click();
  await expect(created).toHaveCount(0);
  expect(await page.content()).not.toContain(value);

  const row = page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /e2e-alpha/ });
  await expect(row).toContainText("Active");
  await expect(row).toContainText("$20.00");
  await expect(row).toContainText("2 %");
  await page.getByLabel("Search").fill("admin1");
  await expect(row).toBeVisible();
  await page.getByLabel("Search").fill("admin2");
  await expect(page.getByText("No key matches the filters.")).toBeVisible();
  await page.getByLabel("Search").fill("");

  await row.getByRole("link", { name: "e2e-alpha" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "e2e-alpha" })).toBeVisible();
  await expect(page.getByText("created by admin1")).toBeVisible();
  await expect(page.getByRole("region", { name: /^Spend in / })).toContainText("$0.40");
  await expect(page.getByRole("region", { name: /^Calls in / })).toContainText("opencode");

  await page.getByRole("button", { name: "Rotate" }).click();
  const rotate = page.getByRole("dialog", { name: "Rotate e2e-alpha" });
  await rotate.getByRole("button", { name: "1 day" }).click();
  await rotate.getByLabel("Reason").fill("End-to-end rotation");
  await rotate.getByRole("button", { name: "Rotate" }).click();
  const rotated = page.getByRole("dialog", { name: "Key rotated: e2e-alpha" });
  const second = (await rotated.getByLabel("Key", { exact: true }).textContent()) ?? "";
  expect(second).toMatch(KEY);
  expect(second).not.toBe(value);
  await rotated.getByLabel("I have stored the key").check();
  await rotated.getByRole("button", { name: "Done" }).click();
  await expect(page.getByRole("region", { name: "Details" })).toContainText("vk-e2e-alpha-2");
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Rotated old key valid until");

  await page.getByRole("button", { name: "Edit" }).click();
  const edit = page.getByRole("dialog", { name: "Edit e2e-alpha" });
  await edit.getByLabel("Monthly budget (USD)").fill("25");
  await edit.getByLabel("Reason").fill("More room");
  await edit.getByRole("button", { name: "Save" }).click();
  await expect(edit).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Details" })).toContainText("$25.00");

  await page.getByRole("button", { name: "Revoke", exact: true }).click();
  const revoke = page.getByRole("dialog", { name: "Revoke e2e-alpha?" });
  await revoke.getByLabel("Reason").fill("End of the test");
  await revoke.getByLabel("Type the name to confirm").fill("e2e-alpha");
  await revoke.getByRole("button", { name: "Revoke key" }).click();
  await expect(page).toHaveURL("/");
  await expect(page.getByRole("heading", { name: "Issue the first key" })).toBeVisible();
  await expect(page.getByText(/^\s*No keys in .+ · spend \$0\.40, of it \$0\.40 by revoked keys$/)).toBeVisible();
  const listed = await page.request.get("/api/v1/keys?revoked=true");
  expect(await listed.json()).toMatchObject({
    spend_month: "0.40",
    revoked_spend_month: "0.40",
    keys: [{ name: "e2e-alpha", status: "revoked", cost_center: "CC-1001", spend_month: "0.40" }],
  });

  await page.goto("/keys/e2e-alpha");
  await expect(page.getByRole("status").filter({ hasText: "Revoked on" })).toBeVisible();
  await expect(page.getByRole("region", { name: /^Spend in / })).toContainText("$0.40");
  await expect(page.getByRole("button", { name: "Revoke" })).toHaveCount(0);

  await page.goto("/audit?key=e2e-alpha");
  const rows = page.getByRole("region", { name: "Audit log" }).getByRole("row");
  await expect(rows).toHaveCount(5);
  await expect(rows.nth(1)).toContainText("Revoked");
  await expect(rows.nth(2)).toContainText("Budget raised");
  await expect(rows.nth(3)).toContainText("Rotated");
  await expect(rows.nth(4)).toContainText("Created");
  const csv = await page.request.get("/api/v1/audit.csv?key=e2e-alpha");
  expect(await csv.text()).toContain("End-to-end rotation");

  const createAgain = () =>
    page.request.post("/api/v1/keys", {
      headers: { "X-Portal-Request": "1", Origin: new URL(page.url()).origin },
      data: {
        name: "e2e-alpha",
        purpose: "x",
        cost_center: "CC-1",
        models: ["low"],
        monthly_budget: "1",
        expires: new Date(Date.now() + 90 * 86_400_000).toISOString().slice(0, 10),
      },
    });
  expect((await createAgain()).status()).toBe(409);
  expect((await createAgain()).status()).toBe(409);
  const refusals = await (await page.request.get("/api/v1/audit?key=e2e-alpha&action=refused")).json();
  expect(refusals).toHaveLength(1);
  expect(refusals[0]).toMatchObject({ actor: "admin1", actor_subject: "0b6f3c1e-admin1", count: 2 });
  expect(refusals[0].actor_issuer).toMatch(/^http:\/\/127\.0\.0\.1:\d+/);
  await page.goto("/audit?key=e2e-alpha&action=refused");
  await expect(page.getByRole("region", { name: "Audit log" }).getByRole("row").nth(1)).toContainText(
    "the name is taken · 2 times",
  );
  const forged = await page.request.post("/api/v1/keys", {
    headers: { "X-Portal-Request": "1", Origin: "https://evil.example" },
    data: {},
  });
  expect(forged.status()).toBe(403);
});

test("the cost data page sums the seeded journal and downloads FOCUS", async ({ page }) => {
  await signIn(page, "admin1");
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "Cost data" }).click();
  const { from, to } = lastMonth();
  await expect(page.getByLabel("From", { exact: true })).toHaveValue(from);
  await expect(page.getByLabel("To", { exact: true })).toHaveValue(to);
  await expect(page.getByRole("region", { name: "Total" })).toContainText("$4.50 3 calls");
  await expect(page.getByRole("region", { name: "By caller kind" })).toContainText(
    "Agents $2.50 · People $1.25 · Virtual keys $0.75",
  );
  const region = page.getByRole("region", { name: "Preview" });
  const preview = region.getByRole("row");
  await expect(preview.nth(1)).toContainText("agentgateway");

  const downloading = page.waitForEvent("download");
  await page.getByRole("link", { name: "Download" }).click();
  const callers = page.getByLabel("Callers");
  for (const label of ["People", "Agents", "Virtual keys", "Applications", "All kinds of callers", "People"]) {
    await callers.selectOption({ label });
  }
  await page.getByLabel("Cost centre").pressSequentially("CC-1002");
  await expect(preview.nth(1)).toContainText("CC-1002 · person · employee-sub");
  await expect(region.getByRole("alert")).toHaveCount(0);
  const download = await downloading;
  expect(download.suggestedFilename()).toBe(`focus-${from}-${to}.csv`);
  const stream = await download.createReadStream();
  let text = "";
  for await (const chunk of stream) text += chunk;
  expect(text.split("\r\n")[0]).toContain("BilledCost");
  expect(text).toContain("agentgateway/caller");
  expect(text).toContain(",USD,");
  expect(text).not.toContain(",EUR,");
});

test("the call log lists the seeded calls with their trace links, not without a role", async ({ page, playwright }) => {
  await signIn(page, "admin1");
  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "Calls" }).click();
  const rows = page.getByRole("region", { name: "Calls" }).locator("tbody tr");
  await expect(rows.first()).toContainText("e2e-alpha");
  await page.getByLabel("Time range").selectOption({ label: "Last 90 days" });
  await expect(rows).toHaveCount(4);
  await expect(rows.first()).toHaveText(
    /e2e-alpha\s*Key · CC-1001\s*high\s*opencode\s*800 \/ 100\s*\$0.40\s*200\s*1.23 s/,
  );
  await expect(rows.first().getByRole("link", { name: /^Trace of the call/ })).toHaveAttribute(
    "href",
    /^https:\/\/tempo\.example\.org\/trace\/[0-9a-f]{32}$/,
  );
  await page.getByLabel("Callers").selectOption({ label: "Agents" });
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("it-helpdesk");

  const request = await playwright.request.newContext({ baseURL: process.env.PORTAL_URL });
  const path = "/api/v1/calls?limit=1&from=2000-01-01T00:00:00Z";
  const admin = await request.get(path, { headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` } });
  expect(admin.status()).toBe(200);
  const first = (await admin.json()) as { calls: { duration_ms: number; cost: string }[]; next_cursor: string };
  expect(first.calls).toHaveLength(1);
  expect(first.calls[0].duration_ms).toBe(1234);
  const next = await request.get(`${path}&cursor=${first.next_cursor}`, {
    headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` },
  });
  expect(((await next.json()) as { calls: { cost: string }[] }).calls[0].cost).not.toBe(first.calls[0].cost);
  const employee = await request.get(path, { headers: { Authorization: `Bearer ${process.env.E2E_EMPLOYEE_TOKEN}` } });
  expect(employee.status()).toBe(403);
  expect((await request.get(path)).status()).toBe(401);
  await request.dispose();
});

test("an admin ranks the previous month's usage with the names from the access log", async ({ page, playwright }) => {
  await signIn(page, "admin1");
  const month = lastMonth().from.slice(0, 7);
  await page.goto(`/usage?to=${month}`);
  const rows = page.getByRole("region", { name: "Usage by person" }).locator("tbody tr");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toHaveText(/Employee One\s*employee-sub\s*\$1\.25\s*new\s*1\.2 k\s*1\s*low/);

  await page.getByRole("navigation", { name: "Usage by" }).getByRole("link", { name: "Cost centres" }).click();
  await expect(page.getByRole("region", { name: "Usage by cost centre" }).locator("tbody tr")).toHaveText([
    /^Without cost centre\s*\$2\.50/,
    /^CC-1002\s*\$1\.25/,
    /^CC-1001\s*\$0\.75/,
  ]);

  const request = await playwright.request.newContext({ baseURL: process.env.PORTAL_URL });
  const path = `/api/v1/usage?by=key&from=${month}&to=${month}`;
  const admin = await request.get(path, { headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` } });
  expect(admin.status()).toBe(200);
  const body = (await admin.json()) as { rows: { id: string; gateway: string; cost: string }[] };
  expect(body.rows.map((r) => [r.id, r.gateway, r.cost])).toEqual([["e2e-alpha", "default", "0.75"]]);
  const csv = await request.get(`/api/v1/usage.csv?by=key&from=${month}&to=${month}`, {
    headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` },
  });
  expect((await csv.text()).split("\n")[1]).toMatch(/^e2e-alpha,default,,0\.75,2800,1,0\.00,medium,/);
  const employee = await request.get(path, { headers: { Authorization: `Bearer ${process.env.E2E_EMPLOYEE_TOKEN}` } });
  expect(employee.status()).toBe(403);
  expect((await request.get(path)).status()).toBe(401);
  await request.dispose();
});

test("a person downloads their own data and an admin exports the ids a search found", async ({ page }) => {
  interface PersonExport {
    format: number;
    ids: { journal_ids: string[]; sign_ins: { subject: string }[]; emails: string[] };
    sessions: { name: string }[];
    person_requests: { reason: string }[];
  }

  await signIn(page, "employee1");
  await page.goto("/my-usage");
  const downloading = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download my data" }).click();
  const download = await downloading;
  expect(download.suggestedFilename()).toMatch(/^my-data-\d{4}-\d{2}-\d{2}\.json$/);
  const stream = await download.createReadStream();
  let text = "";
  for await (const chunk of stream) text += chunk;
  const own = JSON.parse(text) as PersonExport;
  expect(own.format).toBe(1);
  expect(own.ids).toMatchObject({
    sign_ins: [{ subject: "9c4e1f20-employee1" }],
    emails: ["employee1@example.org"],
  });
  expect(own.sessions.map((s) => s.name)).toContain("employee1");
  for (const other of ["admin1", "employee-sub", "id_token", "e2e-alpha"]) expect(text).not.toContain(other);

  const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const refused = await page.request.post("/api/v1/people/search", { headers: write, data: { text: "admin1" } });
  expect(refused.status()).toBe(403);
  await signOut(page);

  await signIn(page, "admin1");
  const found = await page.request.post("/api/v1/people/search", { headers: write, data: { text: "employee one" } });
  expect(found.status()).toBe(200);
  expect(await found.json()).toMatchObject({
    journal_ids: [{ id: "employee-sub", name: "Employee One", calls: 1 }],
    truncated: false,
  });
  const exported = await page.request.post("/api/v1/people/export", {
    headers: write,
    data: { journal_ids: ["employee-sub"], reason: "Case 2026-114" },
  });
  expect(exported.status()).toBe(200);
  expect(await exported.json()).toMatchObject({
    monthly_sums: [{ journal_id: "employee-sub", name: "Employee One", calls: 1, cost_center: "CC-1002" }],
    calls: [{ journal_id: "employee-sub", duration_ms: 1234 }],
  });
  const admins = (await (await page.request.get("/api/v1/me/export")).json()) as PersonExport;
  expect(admins.person_requests.map((r) => r.reason)).toContain("Case 2026-114");
});

test("a tool reads the FOCUS export and its preview with a bearer token, not without a role", async ({
  playwright,
}) => {
  const { from, to } = lastMonth();
  const request = await playwright.request.newContext({ baseURL: process.env.PORTAL_URL });
  const path = `/api/v1/focus?from=${from}&to=${to}&format=parquet`;

  const admin = await request.get(path, { headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` } });
  expect(admin.status()).toBe(200);
  expect((await admin.body()).subarray(0, 4).toString()).toBe("PAR1");

  const employee = await request.get(path, {
    headers: { Authorization: `Bearer ${process.env.E2E_EMPLOYEE_TOKEN}` },
  });
  expect(employee.status()).toBe(403);
  expect((await request.get(path, { headers: { Authorization: "Bearer forged.token.value" } })).status()).toBe(401);
  expect((await request.get(path)).status()).toBe(401);

  const preview = `/api/v1/focus/preview?from=${from}&to=${to}&version=1.4&limit=2`;
  const rows = await request.get(preview, { headers: { Authorization: `Bearer ${process.env.E2E_BEARER_TOKEN}` } });
  expect(rows.status()).toBe(200);
  const body = (await rows.json()) as { version: string; rows: { Tags: Record<string, string> }[] };
  expect(body.version).toBe("1.4");
  expect(body.rows).toHaveLength(2);
  expect(body.rows[0].Tags["agentgateway/caller_kind"]).toBeTruthy();
  const refused = await request.get(preview, {
    headers: { Authorization: `Bearer ${process.env.E2E_EMPLOYEE_TOKEN}` },
  });
  expect(refused.status()).toBe(403);
  expect((await request.get(preview)).status()).toBe(401);
  await request.dispose();
});

test("signing in from a key's page returns there, and only to the portal's own pages", async ({ page }) => {
  await signIn(page, "admin1");
  const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const created = await page.request.post("/api/v1/keys", {
    headers: write,
    data: {
      name: "e2e-return",
      purpose: "Return after sign-in",
      cost_center: "CC-1",
      models: ["low"],
      monthly_budget: "1",
      expires: new Date(Date.now() + 90 * 86_400_000).toISOString().slice(0, 10),
    },
  });
  expect(created.status()).toBe(201);

  await page.context().clearCookies();
  await page.goto("/keys/e2e-return");
  await expect(page.getByRole("heading", { name: "Test identity provider" })).toBeVisible();
  await page.getByRole("link", { name: "admin1", exact: true }).click();
  await expect(page).toHaveURL("/keys/e2e-return");
  await expect(page.getByRole("heading", { level: 1, name: "e2e-return" })).toBeVisible();

  for (const target of ["//evil.example/keys/e2e-return", "https://evil.example/", "/%2F%2Fevil.example"]) {
    await page.context().clearCookies();
    await page.goto(`/auth/login?return=${encodeURIComponent(target)}`);
    await page.getByRole("link", { name: "admin1", exact: true }).click();
    await expect(page).toHaveURL("/");
    await expect(page.getByRole("navigation", { name: "Main navigation" })).toBeVisible();
  }

  const revoked = await page.request.post("/api/v1/keys/e2e-return/revoke", {
    headers: write,
    data: { reason: "End of the test", confirm_name: "e2e-return" },
  });
  expect(revoked.status()).toBe(200);
});

test("every page of the sidebar loads by its address", async ({ page }) => {
  await signIn(page, "admin1");
  const links = page.getByRole("navigation", { name: "Main navigation" }).getByRole("link");
  const paths = (await links.evaluateAll((all) => all.map((a) => a.getAttribute("href") ?? ""))).filter((href) =>
    href.startsWith("/"),
  );
  expect(paths).toContain("/budgets");

  for (const path of paths) {
    const response = await page.goto(path);
    expect(response?.status(), path).toBe(200);
    await expect(page.getByRole("heading", { level: 1 }).first()).toBeAttached();
  }
});

test("a member of the owning group rotates and revokes the group's key on My usage, nothing else", async ({ page }) => {
  await signIn(page, "admin1");
  const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const expires = new Date(Date.now() + 90 * 86_400_000).toISOString().slice(0, 10);
  for (const [name, owner] of [
    ["e2e-team", { kind: "group", group: "employee", name: "Employees" }],
    ["e2e-admins", undefined],
  ] as const) {
    const created = await page.request.post("/api/v1/keys", {
      headers: write,
      data: {
        name,
        owner,
        purpose: "Owner actions",
        cost_center: "CC-1",
        models: ["low"],
        monthly_budget: "1",
        expires,
      },
    });
    expect(created.status()).toBe(201);
  }
  await signOut(page);

  await signIn(page, "employee1");
  const keys = page.getByRole("region", { name: "My keys" });
  await expect(keys.locator("tbody tr")).toHaveCount(1);
  const row = keys.getByRole("row", { name: /e2e-team/ });
  await expect(row.getByRole("button")).toHaveText(["Rotate", "Revoke"]);

  await row.getByRole("button", { name: "Rotate" }).click();
  const rotate = page.getByRole("dialog", { name: "Rotate e2e-team" });
  await rotate.getByRole("button", { name: "1 day" }).click();
  await rotate.getByLabel("Reason").fill("New laptop");
  await rotate.getByRole("button", { name: "Rotate" }).click();
  const rotated = page.getByRole("dialog", { name: "Key rotated: e2e-team" });
  const value = (await rotated.getByLabel("Key", { exact: true }).textContent()) ?? "";
  expect(value).toMatch(KEY);
  await expect(rotated.getByText("export OPENAI_BASE_URL=https://ai.example.org/v1")).toBeVisible();
  await rotated.getByLabel("I have stored the key").check();
  await rotated.getByRole("button", { name: "Done" }).click();
  expect(await page.content()).not.toContain(value);

  await row.getByRole("button", { name: "Revoke previous key" }).click();
  const previous = page.getByRole("dialog", { name: "Revoke the previous key of e2e-team?" });
  await previous.getByLabel("Reason").fill("Handed out");
  await previous.getByRole("button", { name: "Revoke previous key" }).click();
  await expect(row.getByRole("button", { name: "Revoke previous key" })).toHaveCount(0);

  const asEmployee = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const others = [
    page.request.post("/api/v1/me/keys/e2e-admins/rotate", { headers: asEmployee, data: { reason: "x" } }),
    page.request.post("/api/v1/me/keys/e2e-admins/revoke", {
      headers: asEmployee,
      data: { reason: "x", confirm_name: "e2e-admins" },
    }),
    page.request.post("/api/v1/keys/e2e-team/rotate", { headers: asEmployee, data: { reason: "x" } }),
    page.request.patch("/api/v1/me/keys/e2e-team", {
      headers: { "X-Portal-Request": "1" },
      data: { alerts: { channel: "" }, reason: "x" },
    }),
  ];
  expect(await Promise.all((await Promise.all(others)).map((r) => r.status()))).toEqual([404, 404, 403, 403]);

  await row.getByRole("button", { name: "Revoke", exact: true }).click();
  const revoke = page.getByRole("dialog", { name: "Revoke e2e-team?" });
  await revoke.getByLabel("Reason").fill("Project ended");
  await revoke.getByLabel("Type the name to confirm").fill("e2e-team");
  await revoke.getByRole("button", { name: "Revoke key" }).click();
  await expect(keys).toContainText("You own no keys.");
  await signOut(page);

  await signIn(page, "admin1");
  const audit = await (await page.request.get("/api/v1/audit?key=e2e-team")).json();
  expect(
    audit.map((r: { action: string; actor: string; actor_role: string }) => `${r.action} ${r.actor} ${r.actor_role}`),
  ).toEqual([
    "revoked employee1 owner",
    "previous_revoked employee1 owner",
    "rotated employee1 owner",
    "created admin1 admin",
  ]);
  expect(audit[0]).toMatchObject({ actor_subject: "9c4e1f20-employee1", reason: "Project ended" });
  const cleanup = await page.request.post("/api/v1/keys/e2e-admins/revoke", {
    headers: { "X-Portal-Request": "1", Origin: new URL(page.url()).origin },
    data: { reason: "End of the test", confirm_name: "e2e-admins" },
  });
  expect(cleanup.status()).toBe(200);
});

test("reader1 and costreader1 open the pages of their roles, without an action or a refused request", async ({
  page,
}) => {
  const forbidden: string[] = [];
  page.on("response", (response) => {
    if (response.status() === 403) forbidden.push(response.url());
  });
  const main = page.getByRole("main");
  const links = page.getByRole("navigation", { name: "Main navigation" }).getByRole("link");
  const open = async (path: string, title: string) => {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1, name: title, exact: true })).toBeAttached();
    await page.waitForLoadState("networkidle");
    await expect(page.getByText("Loading…")).toHaveCount(0);
  };
  const openBudgets = async () => {
    await links.filter({ hasText: "Budgets" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "Budgets" })).toBeVisible();
    await page.waitForLoadState("networkidle");
  };

  await signIn(page, "admin1");
  const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const created = await page.request.post("/api/v1/keys", {
    headers: write,
    data: {
      name: "e2e-read",
      purpose: "Read by the roles that only read",
      cost_center: "CC-1",
      models: ["low"],
      monthly_budget: "1",
      expires: new Date(Date.now() + 90 * 86_400_000).toISOString().slice(0, 10),
    },
  });
  expect(created.status()).toBe(201);
  await signOut(page);

  await signIn(page, "reader1");
  await expect(page.getByText("reader1 · reader", { exact: true })).toBeVisible();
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
  await open("/", "Virtual keys");
  await expect(page.getByRole("region", { name: "Keys" }).getByRole("row", { name: /e2e-read/ })).toContainText(
    "Active",
  );
  await expect(main.getByRole("button", { name: "New key" })).toHaveCount(0);
  await open("/keys/e2e-read", "e2e-read");
  await expect(page.getByRole("region", { name: "Revisions" })).toContainText("Created");
  await expect(main.getByRole("button", { name: /^(Edit|Rotate|Revoke|Unbind owner|Credit)/ })).toHaveCount(0);
  await open("/models", "Models");
  await expect(page.getByRole("rowgroup", { name: "high", exact: true })).toContainText(
    /OpenAI.*No cost per direction.*Accepted/,
  );
  const month = lastMonth().from.slice(0, 7);
  await open(`/usage?to=${month}`, "Usage");
  await expect(page.getByRole("region", { name: "Usage by person" })).toContainText("Employee One");
  await open("/calls?range=90d", "Calls");
  await expect(page.getByRole("region", { name: "Calls" }).locator("tbody tr")).toHaveCount(4);
  await open("/costs", "Cost data");
  await expect(page.getByRole("region", { name: "Total" })).toContainText("$4.50 3 calls");
  await expect(page.locator("#c-cc-list option").first()).toBeAttached();
  await open("/alerts", "Alerts");
  await expect(page.getByRole("region", { name: "Sent alerts" })).toBeVisible();
  await open("/audit?key=e2e-read", "Audit log");
  await expect(page.getByRole("region", { name: "Audit log" }).getByRole("row").nth(1)).toContainText("Created");
  await openBudgets();
  await signOut(page);

  await signIn(page, "costreader1");
  await expect(page.getByText("costreader1 · cost reader", { exact: true })).toBeVisible();
  await expect(links).toHaveText(["Budgets", "Cost data", "My usage"]);
  await open("/", "My usage");
  await open("/costs", "Cost data");
  await expect(page.getByRole("region", { name: "Total" })).toContainText("$4.50 3 calls");
  await expect(page.locator("#c-cc-list option")).toHaveCount(0);
  await page.getByLabel("Cost centre").fill("CC-1002");
  await expect(page.getByRole("region", { name: "Preview" }).getByRole("row").nth(1)).toContainText(
    "CC-1002 · person · employee-sub",
  );
  await openBudgets();
  for (const path of ["/keys/e2e-read", "/models", "/usage", "/calls", "/alerts", "/audit", "/personal-data"])
    await open(path, "No access");
  expect(forbidden).toEqual([]);
  await signOut(page);

  await signIn(page, "admin1");
  const revoked = await page.request.post("/api/v1/keys/e2e-read/revoke", {
    headers: write,
    data: { reason: "End of the test", confirm_name: "e2e-read" },
  });
  expect(revoked.status()).toBe(200);
});

test("an admin erases a person and every sum stays", async ({ page }) => {
  interface Erasure {
    state: string;
    passes: number;
    counts: Record<string, number>;
  }

  const person = { journal_ids: ["employee-sub"], actions: "keep" };
  await signIn(page, "employee1");
  const write = { "X-Portal-Request": "1", Origin: new URL(page.url()).origin };
  const refused = await page.request.post("/api/v1/erasures", { headers: write, data: { ...person, preview: true } });
  expect(refused.status()).toBe(403);
  expect((await page.request.get("/api/v1/erasures")).status()).toBe(403);
  await signOut(page);

  await signIn(page, "admin1");
  const read = async (path: string) => (await page.request.get(`/api/v1${path}`)).json();
  const summary = await read(`/costs/summary?${days}`);

  await page.getByRole("navigation", { name: "Main navigation" }).getByRole("link", { name: "Personal data" }).click();
  await expect(page.getByText("Nobody was erased yet.")).toBeVisible();
  await page.getByLabel("Name, e-mail address or id").fill("employee one");
  await page.getByRole("button", { name: "Search" }).click();
  await page.getByRole("checkbox", { name: /Journal id employee-sub/ }).check();
  await page.getByRole("checkbox", { name: "Employee One", exact: true }).check();

  await page.getByRole("button", { name: "Download data" }).click();
  await page.getByRole("dialog").getByLabel("Reason").fill("Case 2026-115");
  const downloading = page.waitForEvent("download");
  await page.getByRole("dialog").getByRole("button", { name: "Download", exact: true }).click();
  const stream = await (await downloading).createReadStream();
  let text = "";
  for await (const chunk of stream) text += chunk;
  expect(JSON.parse(text)).toMatchObject({
    ids: { journal_ids: ["employee-sub"], names: ["Employee One"] },
    calls: [{ journal_id: "employee-sub", name: "Employee One" }],
    complete: true,
  });

  await expect(page.getByText("Nothing confirmed yet.")).toBeVisible();
  await page.getByRole("checkbox", { name: /Journal id employee-sub/ }).check();
  await page.getByRole("button", { name: "Erase…" }).click();
  const dialog = page.getByRole("dialog", { name: "Erase a person" });
  await expect(dialog.getByRole("listitem").first()).toContainText("known as “Employee One”");
  await expect(dialog.getByRole("region", { name: "What changes" })).toContainText("1 call");
  expect(await read("/erasures")).toEqual({ erasures: [] });
  await dialog.getByLabel("Reason").fill("Case 2026-116");
  await dialog.getByLabel("Type “erase” to confirm").fill("erase");
  await dialog.getByRole("button", { name: "Erase for good" }).click();
  const notice = page.getByRole("status").filter({ hasText: "The erasure has started." });
  await expect(notice.locator("code")).toHaveText(/^erased-[0-9a-f]{32}$/);
  const erasedId = await notice.locator("code").innerText();
  await expect(page).toHaveURL("/personal-data");

  const newest = async () => ((await read("/erasures")) as { erasures: Erasure[] }).erasures[0];
  await expect.poll(async () => (await newest()).passes, { timeout: 40_000 }).toBe(1);
  expect(await newest()).toMatchObject({ state: "open", counts: { calls: 1 } });
  expect(await newest()).not.toHaveProperty("erased_id");
  await page.getByRole("button", { name: "Refresh the erasures" }).click();
  await expect(page.getByRole("region", { name: "Erasures" })).toContainText(/Case 2026-116\s*Running\s*Pass 1/);

  expect(await read(`/costs/summary?${days}`)).toEqual(summary);
  const month = lastMonth().from.slice(0, 7);
  const usage = (await read(`/usage?by=person&from=${month}&to=${month}`)) as { rows: { id: string; cost: string }[] };
  expect(usage.rows.map((r) => [r.id, r.cost])).toEqual([[erasedId, "1.25"]]);
  await page.goto(`/usage?to=${month}`);
  await expect(page.getByRole("region", { name: "Usage by person" })).toContainText("Erased person");
  const focus = await (await page.request.get(`/api/v1/focus?${days}`)).text();
  expect(focus).toContain(erasedId);
  expect(focus).not.toContain("employee-sub");
  await signOut(page);

  await signIn(page, "reader1");
  await page.goto("/personal-data");
  await expect(page.getByRole("region", { name: "Erasures" })).toContainText("Case 2026-116");
  await expect(page.getByRole("button", { name: "Search" })).toHaveCount(0);
  expect(JSON.stringify(await read("/erasures"))).not.toContain("employee-sub");
  const readers = await page.request.post("/api/v1/erasures", { headers: write, data: { ...person, preview: true } });
  expect(readers.status()).toBe(403);
});
