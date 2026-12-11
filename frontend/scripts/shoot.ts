import { spawn } from "node:child_process";
import { mkdirSync } from "node:fs";
import { resolve } from "node:path";
import { type Browser, chromium, type Page } from "@playwright/test";
import { MockApi, type Scenario } from "../e2e/fixtures/api.ts";
import { NOW } from "../e2e/fixtures/data.ts";

const base = "http://127.0.0.1:4173";
const [outArg, ...names] = process.argv.slice(2);
if (!outArg || names.length === 0) {
  console.error("usage: node scripts/shoot.ts <folder> <shot>[:dark] …");
  process.exit(2);
}
const out = resolve(outArg);

interface Shot {
  path: string;
  scenario?: Scenario;
  before?: (page: Page) => Promise<void>;
}

async function newKey(page: Page) {
  await page.getByRole("button", { name: "+ New key" }).first().click();
  const dialog = page.getByRole("dialog", { name: "New virtual key" });
  await dialog.getByLabel("Name").fill("opencode-team-beta");
  await dialog
    .getByLabel("Purpose")
    .fill(
      "opencode for the five developers of team Beta while their IdP sign-in is not available on the build machines.",
    );
  await dialog.getByLabel("Cost centre").fill("CC-1002");
  await dialog.getByLabel("Monthly budget (EUR)").fill("15.00");
  await dialog.getByRole("checkbox", { name: "low" }).check();
  await dialog.getByRole("checkbox", { name: "medium" }).check();
}

const SHOTS: Record<string, Shot> = {
  "d-keys": { path: "/" },
  "d-keys-empty": { path: "/", scenario: { empty: true } },
  "d-new": { path: "/", before: newKey },
  "d-created": {
    path: "/",
    before: async (page) => {
      await newKey(page);
      await page.getByRole("button", { name: "Create key" }).click();
      await page.getByLabel("I have stored the key").check();
    },
  },
  "d-key": { path: "/keys/opencode-team-alpha" },
  "d-rotate": {
    path: "/keys/opencode-team-alpha",
    before: async (page) => {
      await page.getByRole("button", { name: "Rotate" }).click();
      await page.getByRole("dialog").getByLabel("Reason").fill("Quarterly rotation");
    },
  },
  "d-revoke": {
    path: "/keys/opencode-team-alpha",
    before: async (page) => {
      await page.getByRole("button", { name: "Revoke" }).click();
      await page.getByRole("dialog").getByLabel("Reason").fill("Team Alpha moved to IdP sign-in");
      await page.getByRole("dialog").getByLabel("Type the name to confirm").fill("opencode-team-al");
    },
  },
  "d-audit": { path: "/audit" },
  "d-export": { path: "/costs" },
  "m-keys": { path: "/" },
};

async function waitForServer() {
  for (let i = 0; i < 100; i++) {
    if (
      await fetch(base).then(
        (r) => r.ok,
        () => false,
      )
    )
      return;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`nothing answers at ${base}`);
}

async function shoot(browser: Browser, spec: string): Promise<string[]> {
  const [name, variant] = spec.split(":");
  const shot = SHOTS[name];
  if (!shot) return [`unknown shot ${name}`];
  const phone = name.startsWith("m-");
  const context = await browser.newContext({
    baseURL: base,
    viewport: phone ? { width: 412, height: 892 } : { width: 1440, height: 900 },
    deviceScaleFactor: phone ? 2 : 1.5,
    isMobile: phone,
    hasTouch: phone,
    colorScheme: variant === "dark" ? "dark" : "light",
    locale: "en-GB",
    timezoneId: "UTC",
  });
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("pageerror", (e) => problems.push(e.message));
  page.on("console", (m) => {
    if (m.type() === "error") problems.push(m.text());
  });
  await page.clock.setFixedTime(new Date(NOW));
  await new MockApi(shot.scenario).install(page);
  try {
    await page.goto(shot.path);
    await page.getByRole("heading", { level: 1 }).first().waitFor({ state: "attached" });
    await page.getByText("Loading…").first().waitFor({ state: "detached" });
    await page.evaluate(() => document.fonts.ready);
    await shot.before?.(page);
    await page.mouse.move(0, 0);
    const file = `${out}/${name}${variant ? `-${variant}` : ""}.png`;
    await page.screenshot({ path: file });
    console.log(problems.length ? `failed ${file}\n  ${problems.join("\n  ")}` : file);
  } catch (error) {
    problems.push(String(error));
    console.log(`failed ${spec}: ${error}`);
  }
  await context.close();
  return problems;
}

const server = spawn("npx", ["vite", "preview"], { stdio: "ignore", detached: true });
let failed = false;
try {
  await waitForServer();
  mkdirSync(out, { recursive: true });
  const browser = await chromium.launch();
  for (const name of names) failed = (await shoot(browser, name)).length > 0 || failed;
  await browser.close();
} finally {
  if (server.pid) process.kill(-server.pid);
}
process.exit(failed ? 1 : 0);
