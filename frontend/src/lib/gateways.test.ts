import { describe, expect, it } from "vitest";
import { gatewayHref, gatewayLabel, isDefault, switchTarget } from "./gateways";
import type { GatewayInfo } from "./types";

const LIST: GatewayInfo[] = [
  { name: "default", display_name: "Production", default: true },
  { name: "staging", display_name: "", default: false },
];

describe("gatewayLabel", () => {
  it("names the default gateway when none is selected, and falls back to the name", () => {
    expect(gatewayLabel(LIST, "")).toBe("Production");
    expect(gatewayLabel(LIST, "default")).toBe("Production");
    expect(gatewayLabel(LIST, "staging")).toBe("staging");
    expect(gatewayLabel(LIST, "retired")).toBe("retired");
    expect(gatewayLabel([], "")).toBe("");
  });
});

describe("isDefault", () => {
  it("is true for the default gateway only", () => {
    expect(isDefault(LIST, "default")).toBe(true);
    expect(isDefault(LIST, "staging")).toBe(false);
    expect(isDefault(LIST, "")).toBe(false);
  });
});

describe("gatewayHref", () => {
  it("adds the gateway after the other parameters and leaves it out when empty", () => {
    expect(gatewayHref("/audit", "staging", { key: "alpha" })).toBe("/audit?key=alpha&gateway=staging");
    expect(gatewayHref("/keys/alpha", "")).toBe("/keys/alpha");
  });
});

describe("switchTarget", () => {
  it("keeps the page but drops its filters, and leaves a key page for the key list", () => {
    expect(switchTarget("keys", "/", LIST, "staging")).toBe("/?gateway=staging");
    expect(switchTarget("audit", "/audit", LIST, "staging")).toBe("/audit?gateway=staging");
    expect(switchTarget("key", "/keys/alpha", LIST, "staging")).toBe("/?gateway=staging");
    expect(switchTarget("audit", "/audit", LIST, "default")).toBe("/audit");
  });
});
