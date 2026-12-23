import type { Page } from "@playwright/test";
import { READER } from "./fixtures/data.ts";
import { PEOPLE } from "./fixtures/people.ts";
import { expect, test } from "./helpers.ts";

const [MARA, NAMESAKE] = PEOPLE.journal_ids.map((j) => j.id);
const ISSUER = "https://id.example.org";
const EMAIL = "mara.linden@example.org";

async function search(page: Page, text = "linden") {
  await page.goto("/personal-data");
  await page.getByLabel("Name, e-mail address or id").fill(text);
  await page.getByLabel("Name, e-mail address or id").press("Enter");
}

const groups = (page: Page) => page.getByRole("region", { name: "Find the person" }).locator("fieldset");
const confirmed = (page: Page) => page.getByRole("region", { name: "Confirmed ids" });
const erasures = (page: Page) => page.getByRole("region", { name: "Erasures" }).locator("tbody tr");

async function confirmMara(page: Page) {
  await search(page);
  const group = groups(page).first();
  await group.getByRole("checkbox", { name: /Journal id/ }).check();
  await group.getByRole("checkbox", { name: /Sign-in/ }).check();
  await group.getByRole("checkbox", { name: /E-mail address/ }).check();
}

async function nowhereElse(page: Page) {
  const kept = await page.evaluate(() => [
    location.href,
    document.title,
    JSON.stringify(history.state),
    JSON.stringify({ ...localStorage }),
    JSON.stringify({ ...sessionStorage }),
  ]);
  expect(kept.join(" ").toLowerCase()).not.toMatch(/linden|9b1d4c52|case 2026/);
  expect(kept[0]).toMatch(/\/personal-data$/);
}

test("a search shows what belongs together and an admin confirms ids and names", async ({ page, api }) => {
  await search(page);
  await expect(groups(page)).toHaveCount(2);
  await expect(groups(page).first()).toContainText("Same name as another group");
  await expect(groups(page).first().locator(".candidate")).toHaveText([
    /Journal id\s*9b1d4c52.*“Mara Linden” · 1,843 calls · 2026-01 to 2026-12/,
    /Sign-in\s*kT3xq0-linden\s*“Mara Linden” · at https:\/\/id\.example\.org/,
    /E-mail address\s*mara\.linden@example\.org\s*“Linden, Mara” · of a sign-in · owner of release-notes-bot, docs-assistant/,
  ]);
  await expect(page.getByText("Two people can share a name.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Download data" })).toBeDisabled();
  await expect(page.getByRole("button", { name: "Erase…" })).toBeDisabled();

  await groups(page)
    .first()
    .getByRole("checkbox", { name: /Journal id/ })
    .check();
  await groups(page).first().getByRole("checkbox", { name: "Linden, Mara", exact: true }).check();
  await page.getByLabel("Add by hand").selectOption({ label: "Sign-in" });
  await page.getByLabel("Subject").fill("old-subject");
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await expect(page.getByText("Enter the issuer, the URL of the identity provider.")).toBeVisible();
  await page.getByLabel("Issuer").fill(ISSUER);
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await page.getByLabel("Add by hand").selectOption({ label: "Spelling of the name" });
  await page.getByLabel("Spelling", { exact: true }).fill("M. Linden");
  await page.getByRole("button", { name: "Add", exact: true }).click();
  await expect(confirmed(page).getByRole("listitem")).toHaveText([
    /Journal id\s*9b1d4c52/,
    /Sign-in\s*old-subject at https:\/\/id\.example\.org/,
    /Name\s*Linden, Mara/,
    /Name\s*M\. Linden/,
  ]);
  await confirmed(page).getByRole("button", { name: "Remove old-subject" }).click();
  await groups(page)
    .first()
    .getByRole("checkbox", { name: /Journal id/ })
    .uncheck();
  await expect(confirmed(page).getByRole("listitem")).toHaveCount(2);
  await expect(page.getByRole("button", { name: "Erase…" })).toBeDisabled();

  await nowhereElse(page);
  expect(api.writes().map((w) => [w.path, w.body])).toEqual([["/people/search", { text: "linden" }]]);

  await page.getByLabel("Name, e-mail address or id").fill("nobody here");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("Nothing found.")).toBeVisible();
  await page.getByLabel("Name, e-mail address or id").fill("x");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(page.getByText("Enter at least 2 characters.")).toBeVisible();
});

test("an admin downloads the confirmed person's data with a reason", async ({ page, api }) => {
  await confirmMara(page);
  await groups(page).first().getByRole("checkbox", { name: "Linden, Mara", exact: true }).check();
  await page.getByRole("button", { name: "Download data" }).click();
  const dialog = page.getByRole("dialog", { name: "Download data" });
  await dialog.getByRole("button", { name: "Download", exact: true }).click();
  await expect(dialog.getByText("A reason is required.")).toBeVisible();
  await dialog.getByLabel("Reason").fill("asked by linden, mara");
  await dialog.getByRole("button", { name: "Download", exact: true }).click();
  await expect(dialog.getByText("must not name the person")).toBeVisible();
  await dialog.getByLabel("Reason").fill("Case 2026-114");
  const downloading = page.waitForEvent("download");
  await dialog.getByRole("button", { name: "Download", exact: true }).click();
  expect((await downloading).suggestedFilename()).toBe("person-export-7.json");
  await expect(page.getByRole("status")).toContainText("person-export-7.json was downloaded");
  expect(api.writes().at(-1)?.body).toEqual({
    journal_ids: [MARA],
    sign_ins: [{ subject: "kT3xq0-linden", issuer: ISSUER }],
    emails: [EMAIL],
    names: ["Linden, Mara"],
    reason: "Case 2026-114",
  });
  await expect(page.getByText("Nothing confirmed yet.")).toBeVisible();
  await expect(groups(page).first().getByRole("checkbox", { checked: true })).toHaveCount(0);
  await nowhereElse(page);
});

test("a new search says that ids are still confirmed and empties them on a click", async ({ page }) => {
  await search(page);
  const carried = page.getByText("Ids or names from before this search are still confirmed.");
  await expect(groups(page)).toHaveCount(2);
  await expect(carried).toHaveCount(0);
  await groups(page)
    .nth(1)
    .getByRole("checkbox", { name: /Journal id/ })
    .check();
  await expect(carried).toHaveCount(0);
  await page.getByLabel("Name, e-mail address or id").fill("mara");
  await page.getByRole("button", { name: "Search" }).click();
  await expect(carried).toBeVisible();
  await expect(confirmed(page)).toContainText(NAMESAKE);
  await page.getByRole("button", { name: "Empty the confirmed ids" }).click();
  await expect(carried).toHaveCount(0);
  await expect(page.getByText("Nothing confirmed yet.")).toBeVisible();
});

test("one address with two names gets a warning in the search and before an erasure", async ({ page, api }) => {
  api.people = {
    journal_ids: [],
    sign_ins: [],
    owners: [{ kind: "person", email: EMAIL, name: "Olga Alt", names: ["Olga Alt", "Oskar Alt"], keys: ["default/a"] }],
    truncated: false,
  };
  api.erasurePreview = { names: [{ kind: "email", id: EMAIL, names: ["Olga Alt", "Oskar Alt"] }] };
  await search(page);
  await expect(groups(page).first()).toContainText("Different names: one person?");
  await groups(page)
    .first()
    .getByRole("checkbox", { name: /E-mail address/ })
    .check();
  await page.getByRole("button", { name: "Erase…" }).click();
  await expect(page.getByRole("dialog").getByRole("alert")).toContainText(
    "Different names stand with these ids: “Olga Alt”, “Oskar Alt”.",
  );
});

test("an erasure shows its preview and starts only after the typed word", async ({ page, api }) => {
  await confirmMara(page);
  await page.getByRole("button", { name: "Erase…" }).click();
  const dialog = page.getByRole("dialog", { name: "Erase a person" });
  const start = dialog.getByRole("button", { name: "Erase for good" });
  await expect(dialog.getByRole("listitem").first()).toContainText("known as “Mara Linden”");
  await expect(dialog.getByRole("alert")).toHaveCount(0);
  await expect(dialog.getByRole("region", { name: "What changes" }).getByRole("listitem")).toHaveText([
    "164 calls",
    "412 daily sums",
    "1 session",
    "2 budget requests",
    "3 rows of the budget audit",
    "1 alert",
    "1 key Secret",
    "9 key revisions",
  ]);
  await expect(dialog.getByRole("region", { name: "What stays" })).toContainText("4 own actions");
  await expect(
    dialog.getByRole("region", { name: "Look at these keys" }).getByRole("link", { name: "docs-assistant" }),
  ).toHaveAttribute("href", "/keys/docs-assistant");
  await expect(dialog).toContainText("This is final.");
  await expect(start).toBeDisabled();

  await dialog.getByRole("radio", { name: /Replace it there too/ }).check();
  await expect.poll(() => api.writes().at(-1)?.body).toMatchObject({ preview: true, actions: "replace" });
  await dialog.getByRole("radio", { name: /Keep the name/ }).check();
  await expect.poll(() => api.writes().at(-1)?.body).toMatchObject({ preview: true, actions: "keep" });

  await dialog.getByLabel("Reason").fill(`for ${EMAIL}`);
  await dialog.getByLabel("Reason").press("Enter");
  await dialog.getByLabel("Type “erase” to confirm").fill("eras");
  await expect(start).toBeDisabled();
  await dialog.getByLabel("Type “erase” to confirm").fill("erase");
  await start.click();
  await expect(dialog.getByText("must not name the person. Name your case instead,")).toBeVisible();
  await dialog.getByLabel("Reason").fill("Mara Linden left the company");
  await start.click();
  await expect(dialog.getByText("must not name the person. Name your case instead,")).toBeVisible();
  expect(api.writes().some((w) => (w.body as { reason?: string }).reason)).toBe(false);

  await dialog.getByLabel("Reason").fill("Case 2026-115");
  await start.click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("status")).toContainText(/it is not shown again:\s*erased-(6f1c){8}/);
  await expect(erasures(page)).toHaveCount(4);
  await expect(erasures(page).first()).toContainText(/Case 2026-115\s*Waiting/);
  await expect(page.getByText("Nothing confirmed yet.")).toBeVisible();
  await expect(groups(page)).toHaveCount(0);
  await nowhereElse(page);
  await page.reload();
  await expect(erasures(page)).toHaveCount(4);
  await expect(page.locator("body")).not.toContainText("erased-6f1c");
});

test("ids with different names get a warning, unknown ones are left out", async ({ page, api }) => {
  await search(page);
  await groups(page)
    .first()
    .getByRole("checkbox", { name: /E-mail address/ })
    .check();
  await page.getByLabel("Id in the calls").fill("marketing");
  await page.getByRole("button", { name: "Add", exact: true }).click();
  api.erasurePreview = {
    names: [
      { kind: "journal_id", id: "marketing", names: ["Bo Winter"] },
      { kind: "email", id: EMAIL, names: ["Mara Linden", "Linden, Mara"] },
    ],
    unknown: { journal_ids: ["marketing"], sign_ins: [], emails: [] },
  };
  await page.getByRole("button", { name: "Erase…" }).click();
  const dialog = page.getByRole("dialog", { name: "Erase a person" });
  await expect(dialog.getByRole("alert").first()).toContainText(
    "Different names stand with these ids: “Bo Winter”, “Mara Linden”. Are they the same person?",
  );
  await expect(dialog.getByRole("alert").nth(1)).toContainText("These ids match nothing the portal holds.");
  await expect(dialog.getByLabel("Reason")).toHaveCount(0);
  await expect(dialog.getByRole("button", { name: "Erase for good" })).toBeDisabled();

  api.erasurePreview = {};
  await dialog.getByRole("button", { name: "Leave them out" }).click();
  await expect(dialog.getByRole("alert")).toHaveCount(0);
  await expect(dialog.getByLabel("Reason")).toBeVisible();
  expect(api.writes().at(-1)?.body).toMatchObject({ journal_ids: [], emails: [EMAIL] });
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(confirmed(page).getByRole("listitem")).toHaveCount(1);
});

test("what stands in the way of an erasure links to the key and the request", async ({ page, api }) => {
  await confirmMara(page);
  api.erasurePreview = {
    blocked: [
      { code: "working_key", gateway: "default", key: "release-notes-bot" },
      { code: "open_request", gateway: "default", request: 12 },
    ],
  };
  await page.getByRole("button", { name: "Erase…" }).click();
  const dialog = page.getByRole("dialog", { name: "Erase a person" });
  await expect(dialog.getByRole("link", { name: "The key release-notes-bot still works" })).toHaveAttribute(
    "href",
    "/keys/release-notes-bot",
  );
  await expect(dialog.getByRole("link", { name: "Budget request 12 is open" })).toHaveAttribute("href", "/budgets");
  await expect(dialog.getByRole("button", { name: "Erase for good" })).toBeDisabled();
  api.erasurePreview = {};
  await dialog.getByRole("button", { name: "Check again" }).click();
  await expect(dialog.getByLabel("Reason")).toBeVisible();
});

test("an id of another person in the selection stands out by its name", async ({ page }) => {
  await search(page);
  await groups(page)
    .nth(1)
    .getByRole("checkbox", { name: /Journal id/ })
    .check();
  await expect(confirmed(page)).toContainText(NAMESAKE);
  await page.getByRole("button", { name: "Erase…" }).click();
  await expect(page.getByRole("dialog").getByRole("listitem").first()).toContainText("known as “Mara Linden”");
});

test("the list says in words how each erasure went", async ({ page }) => {
  await page.goto("/personal-data");
  await expect(erasures(page)).toHaveCount(3);
  await expect(erasures(page).first()).toContainText(/admin2\s*Case 2026-112\s*Running\s*Pass 6 · next 11 Dec, 14:20/);
  await expect(erasures(page).nth(1)).toContainText(
    /Refused\s*Nothing was changed\. Settle it and start again\.\s*The person owns a key that still works\./,
  );
  await expect(erasures(page).nth(2)).toContainText(/Done\s*25 Nov, 13:40, after 25 passes/);
  await expect(erasures(page).nth(2)).toContainText("2 keys and revisions with a doubtful address");
  await expect(page.getByText("run the export once with MONTHS_BACK=12")).toBeVisible();
});

test.describe("for a reader", () => {
  test.use({ scenario: { me: READER } });

  test("only the list is there", async ({ page, api }) => {
    await page.goto("/personal-data");
    await expect(erasures(page)).toHaveCount(3);
    await expect(page.getByRole("textbox")).toHaveCount(0);
    await expect(page.getByRole("searchbox")).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Find the person" })).toHaveCount(0);
    expect(api.calls.map((c) => c.path).filter((p) => /people|erasures/.test(p))).toEqual(["/erasures"]);
  });
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 412, height: 892 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });

  test("the page and its dialog fit the width", async ({ page }) => {
    await confirmMara(page);
    const width = () => page.evaluate(() => document.documentElement.scrollWidth);
    expect(await width()).toBe(412);
    await page.getByRole("button", { name: "Erase…" }).click();
    const dialog = page.getByRole("dialog", { name: "Erase a person" });
    await expect(dialog.getByLabel("Reason")).toBeAttached();
    expect(await width()).toBe(412);
    const [scroll, client] = await dialog.locator(".body").evaluate((e) => [e.scrollWidth, e.clientWidth]);
    expect(scroll).toBeLessThanOrEqual(client);
  });
});
