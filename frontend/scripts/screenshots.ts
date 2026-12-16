import { mkdirSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { type Browser, chromium, type Page } from "@playwright/test";
import { MockApi, type Scenario } from "../e2e/fixtures/api.ts";
import { SHOWCASE, SHOWCASE_PERSON } from "../e2e/fixtures/showcase.ts";
import { base, withPreview } from "./preview.ts";

const origin = "http://portal.example.org";

const [outArg] = process.argv.slice(2);
if (!outArg) {
  console.error("usage: node scripts/screenshots.ts <folder>");
  process.exit(2);
}
const out = resolve(outArg);

interface Shot {
  name: string;
  path: string;
  scenario?: Scenario;
  fullPage?: boolean;
  before?: (page: Page) => Promise<void>;
}

async function newKey(page: Page) {
  await page.getByRole("button", { name: "New key" }).first().click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await dialog.getByLabel("Name").fill("ticket-classifier");
  await dialog
    .getByLabel("Purpose")
    .fill("Classifies incoming tickets in the nightly data pipeline of the service desk.");
  await dialog.getByLabel("Kind of owner").selectOption("group");
  await dialog.getByLabel("Group as the groups claim carries it").fill("/service-desk");
  await dialog.getByLabel("Contact e-mail").fill("service-desk@example.org");
  await dialog.getByLabel("Owner shown as").fill("Service desk");
  await dialog.getByLabel("Cost centre").fill("CC-4200");
  await dialog.getByLabel("Monthly budget (EUR)").fill("15.00");
  await dialog.getByLabel("project").fill("ticket-routing");
  await dialog.getByLabel("environment").fill("production");
  await dialog.getByLabel("Expires").fill("2027-06-30");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("checkbox", { name: "medium" }).check();
  await dialog.getByLabel("Requests per minute").fill("120");
  await dialog.getByRole("group", { name: "Rotation reminder" }).getByRole("button", { name: "90 days" }).click();
}

const SHOTS: Shot[] = [
  { name: "keys", path: "/", fullPage: true },
  { name: "new-key", path: "/", before: newKey },
  {
    name: "key-created",
    path: "/",
    before: async (page) => {
      await newKey(page);
      await page.getByRole("button", { name: "Create key" }).click();
      await page.getByLabel("I have stored the key").check();
    },
  },
  { name: "key-detail", path: "/keys/team-search", fullPage: true },
  {
    name: "rotate-key",
    path: "/keys/team-search",
    before: async (page) => {
      await page.getByRole("button", { name: "Rotate" }).click();
      await page.getByRole("dialog").getByLabel("Reason").fill("Quarterly rotation");
    },
  },
  {
    name: "costs",
    path: "/costs",
    fullPage: true,
    before: async (page) => {
      await page.getByRole("table").waitFor();
    },
  },
  { name: "calls", path: "/calls" },
  {
    name: "call-detail",
    path: "/calls",
    before: async (page) => {
      await page.getByRole("region", { name: "Calls" }).locator("tbody tr").first().getByRole("button").click();
      await page.getByRole("dialog").waitFor();
    },
  },
  { name: "usage", path: "/usage", fullPage: true },
  { name: "budgets", path: "/budgets", fullPage: true },
  { name: "audit", path: "/audit", fullPage: true },
  { name: "my-usage", path: "/my-usage", scenario: { me: SHOWCASE_PERSON }, fullPage: true },
  { name: "gateway-check", path: "/", scenario: { empty: true } },
  { name: "gateway-switch", path: "/", scenario: { gateways: true } },
];

async function shoot(browser: Browser, shot: Shot): Promise<boolean> {
  const context = await browser.newContext({
    baseURL: origin,
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 1.5,
    colorScheme: "dark",
    reducedMotion: "reduce",
    locale: "en-GB",
    timezoneId: "UTC",
  });
  await context.route(`${origin}/**`, async (route) =>
    route.fulfill({ response: await route.fetch({ url: route.request().url().replace(origin, base) }) }),
  );
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error" || m.type() === "warning") problems.push(m.text());
  });
  await page.clock.setFixedTime(new Date(SHOWCASE.now));
  await new MockApi(shot.scenario, SHOWCASE).install(page);
  const file = `${out}/${shot.name}.webp`;
  try {
    await page.goto(shot.path);
    await page.getByRole("heading", { level: 1 }).first().waitFor({ state: "attached" });
    await page.getByText("Loading…").first().waitFor({ state: "detached" });
    await page.evaluate(() => document.fonts.ready);
    await shot.before?.(page);
    await page.getByText("Loading…").first().waitFor({ state: "detached" });
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    await page.mouse.move(0, 0);
    const png = await page.screenshot({ fullPage: shot.fullPage, animations: "disabled", caret: "hide" });
    const encoded = await page.evaluate(async (base64) => {
      const binary = atob(base64);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      const bitmap = await createImageBitmap(new Blob([bytes], { type: "image/png" }));
      const canvas = new OffscreenCanvas(bitmap.width, bitmap.height);
      const ctx = canvas.getContext("2d");
      if (!ctx) throw new Error("no 2d context");
      ctx.drawImage(bitmap, 0, 0);
      const blob = await canvas.convertToBlob({ type: "image/webp", quality: 0.9 });
      return Array.from(new Uint8Array(await blob.arrayBuffer()));
    }, png.toString("base64"));
    const webp = Buffer.from(encoded);
    if (webp.toString("ascii", 0, 4) !== "RIFF" || webp.toString("ascii", 8, 12) !== "WEBP") {
      throw new Error("not a WebP file");
    }
    writeFileSync(file, webp);
  } catch (error) {
    problems.push(String(error));
  }
  await context.close();
  console.log(problems.length ? `failed ${file}\n  ${problems.join("\n  ")}` : file);
  return problems.length === 0;
}

const ok = await withPreview(async () => {
  mkdirSync(out, { recursive: true });
  const browser = await chromium.launch({ args: ["--lang=en-GB"] });
  let ok = true;
  for (const shot of SHOTS) ok = (await shoot(browser, shot)) && ok;
  await browser.close();
  return ok;
});
process.exit(ok ? 0 : 1);
