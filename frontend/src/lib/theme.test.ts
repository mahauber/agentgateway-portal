import { describe, expect, it } from "vitest";
import { followSystemTheme } from "./theme";

function fakeQuery(matches: boolean) {
  const listeners: (() => void)[] = [];
  return {
    matches,
    addEventListener(_type: "change", listener: () => void) {
      listeners.push(listener);
    },
    change(next: boolean) {
      this.matches = next;
      for (const listener of listeners) listener();
    },
  };
}

describe("followSystemTheme", () => {
  it("sets the theme the system prefers", () => {
    const root = { dataset: {} as DOMStringMap };
    followSystemTheme(root, fakeQuery(true));
    expect(root.dataset.theme).toBe("dark");
  });

  it("follows a change of the system preference", () => {
    const root = { dataset: {} as DOMStringMap };
    const query = fakeQuery(false);
    followSystemTheme(root, query);
    expect(root.dataset.theme).toBe("light");
    query.change(true);
    expect(root.dataset.theme).toBe("dark");
  });
});
