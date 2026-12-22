import { test as base, expect, type Page } from "@playwright/test";
import { MockApi, type Scenario } from "./fixtures/api.ts";
import { NOW } from "./fixtures/data.ts";

export const test = base.extend<{ scenario: Scenario; api: MockApi; problems: string[] }>({
  scenario: [{}, { option: true }],
  api: [
    async ({ page, scenario }, use) => {
      const api = new MockApi(structuredClone(scenario));
      await api.install(page);
      await use(api);
      expect(api.refused, "requests the person's roles do not allow").toEqual([]);
    },
    { auto: true },
  ],
  problems: [
    async ({ page }, use) => {
      await page.clock.setFixedTime(new Date(NOW));
      const problems: string[] = [];
      page.on("pageerror", (error) => problems.push(error.message));
      page.on("console", (message) => {
        if (message.type() === "error" && !message.text().startsWith("Failed to load resource")) {
          problems.push(message.text());
        }
      });
      await use(problems);
      expect(problems, "console errors and page errors").toEqual([]);
    },
    { auto: true },
  ],
});

export { expect };

export function nav(page: Page) {
  return page.getByRole("navigation", { name: "Main navigation" });
}

export async function openKeys(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Virtual keys" })).toBeAttached();
  await expect(page.getByText("Loading…")).toHaveCount(0);
}
