import { describe, expect, it } from "vitest";
import { createTheme, storedTheme, type ThemeStorage } from "./theme";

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

function fakeStorage(entries: Record<string, string> = {}) {
  const data = new Map(Object.entries(entries));
  return {
    data,
    getItem: (key: string) => data.get(key) ?? null,
    setItem: (key: string, value: string) => void data.set(key, value),
  };
}

const root = () => ({ dataset: {} as DOMStringMap });

describe("createTheme", () => {
  it("follows the system without a stored choice", () => {
    const el = root();
    const query = fakeQuery(true);
    const theme = createTheme(el, query, fakeStorage());
    expect(el.dataset.theme).toBe("dark");
    query.change(false);
    expect(el.dataset.theme).toBe("light");
    expect(theme.mode()).toBe("light");
  });

  it("keeps a stored choice over the system", () => {
    const el = root();
    const query = fakeQuery(true);
    createTheme(el, query, fakeStorage({ theme: "light" }));
    expect(el.dataset.theme).toBe("light");
    query.change(false);
    query.change(true);
    expect(el.dataset.theme).toBe("light");
  });

  it("toggles, stores only the choice under theme and tells its listeners", () => {
    const el = root();
    const storage = fakeStorage();
    const theme = createTheme(el, fakeQuery(false), storage);
    const seen: string[] = [];
    const stop = theme.subscribe((mode) => seen.push(mode));
    theme.toggle();
    expect(el.dataset.theme).toBe("dark");
    expect([...storage.data]).toEqual([["theme", "dark"]]);
    stop();
    theme.toggle();
    expect(storage.data.get("theme")).toBe("light");
    expect(seen).toEqual(["dark"]);
  });

  it("still toggles when the storage refuses writes", () => {
    const el = root();
    const storage: ThemeStorage = {
      getItem: () => null,
      setItem: () => {
        throw new Error("quota");
      },
    };
    const theme = createTheme(el, fakeQuery(false), storage);
    theme.toggle();
    expect(el.dataset.theme).toBe("dark");
  });
});

describe("storedTheme", () => {
  it("accepts only light and dark", () => {
    expect(storedTheme(fakeStorage({ theme: "dark" }))).toBe("dark");
    expect(storedTheme(fakeStorage({ theme: "sepia" }))).toBeUndefined();
    expect(storedTheme(fakeStorage())).toBeUndefined();
  });

  it("reads nothing when the storage throws", () => {
    const storage: ThemeStorage = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {},
    };
    expect(storedTheme(storage)).toBeUndefined();
  });
});
