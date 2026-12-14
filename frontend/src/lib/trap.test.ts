import { describe, expect, it } from "vitest";
import { wrapTarget } from "./trap";

describe("wrapTarget", () => {
  const items = ["name", "purpose", "create"];

  it("moves from the last element to the first and back", () => {
    expect(wrapTarget(items, "create", false)).toBe("name");
    expect(wrapTarget(items, "name", true)).toBe("create");
  });

  it("leaves Tab alone inside the list", () => {
    expect(wrapTarget(items, "name", false)).toBeNull();
    expect(wrapTarget(items, "purpose", true)).toBeNull();
    expect(wrapTarget(items, "create", true)).toBeNull();
  });

  it("brings the focus back from outside", () => {
    expect(wrapTarget(items, "page", false)).toBe("name");
    expect(wrapTarget(items, "page", true)).toBe("create");
  });

  it("does nothing without focusable elements", () => {
    expect(wrapTarget([], "page", false)).toBeNull();
  });
});
