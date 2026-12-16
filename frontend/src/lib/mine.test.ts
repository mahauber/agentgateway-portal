import { describe, expect, it } from "vitest";
import { channelOptions, dayRows, gatewayOf, ownerActions, severalGateways } from "./mine";
import { matchRoute, visiblePage } from "./routes";
import type { MyKey, MyKeys } from "./types";

describe("dayRows", () => {
  it("lists the newest day first, each model in a row and the day only on the first", () => {
    const rows = dayRows([
      {
        day: "2026-12-02",
        calls: 3,
        tokens: 300,
        cost: "0.30",
        unpriced_calls: 0,
        by_model: [
          { model: "high", calls: 1, tokens: 200, cost: "0.25", unpriced_calls: 0 },
          { model: "low", calls: 2, tokens: 100, cost: "0.05", unpriced_calls: 0 },
        ],
      },
      {
        day: "2026-12-05",
        calls: 1,
        tokens: 10,
        cost: "0.00",
        unpriced_calls: 1,
        by_model: [{ model: "preview", calls: 1, tokens: 10, cost: "0.00", unpriced_calls: 1 }],
      },
    ]);

    expect(rows.map((r) => [r.day, r.first, r.model, r.cost, r.dayCost])).toEqual([
      ["2026-12-05", true, "preview", "0.00", "0.00"],
      ["2026-12-02", true, "high", "0.25", "0.30"],
      ["2026-12-02", false, "low", "0.05", "0.30"],
    ]);
    expect(rows[0].unpricedCalls).toBe(1);
  });

  it("gives no rows for a month without calls", () => {
    expect(dayRows([])).toEqual([]);
  });
});

describe("severalGateways", () => {
  const key = (gateway: string) => ({ gateway }) as MyKey;

  it("shows the gateway once a key is not on the default one", () => {
    expect(severalGateways([])).toBe(false);
    expect(severalGateways([key("default"), key("default")])).toBe(false);
    expect(severalGateways([key("default"), key("staging")])).toBe(true);
  });
});

describe("ownerActions", () => {
  const now = new Date("2026-12-11T14:10:00Z");
  const key = (over: Partial<MyKey>) =>
    ({ managed: true, expires: "2027-03-01T00:00:00Z", previous_expires: null, ...over }) as MyKey;

  it("offers the actions on a key from the portal that has not expired", () => {
    expect(ownerActions(key({}), now)).toEqual({ any: true, revokePrevious: false });
    expect(ownerActions(key({ previous_expires: "2026-12-12T00:00:00Z" }), now)).toEqual({
      any: true,
      revokePrevious: true,
    });
  });

  it("offers nothing on an expired key or one not from the portal, and no previous key that stopped", () => {
    expect(ownerActions(key({ expires: "2026-12-11T14:10:00Z" }), now).any).toBe(false);
    expect(ownerActions(key({ expires: null }), now).any).toBe(false);
    expect(ownerActions(key({ managed: false }), now).any).toBe(false);
    expect(ownerActions(key({ previous_expires: "2026-12-11T14:00:00Z" }), now).revokePrevious).toBe(false);
    expect(
      ownerActions(key({ expires: "2026-12-01T00:00:00Z", previous_expires: "2026-12-12T00:00:00Z" }), now),
    ).toEqual({ any: false, revokePrevious: false });
  });
});

describe("gatewayOf and channelOptions", () => {
  const list: MyKeys = {
    keys: [],
    gateways: [{ name: "default", rotation_overlaps: [0, 7], alert_channels: ["team"] }],
  };

  it("takes a gateway's overlaps and channels, and none for a gateway it does not list", () => {
    expect(gatewayOf(list, "default").rotation_overlaps).toEqual([0, 7]);
    expect(gatewayOf(list, "remote")).toEqual({ name: "remote", rotation_overlaps: [], alert_channels: [] });
  });

  it("keeps a key's channel that is no longer offered", () => {
    expect(channelOptions(["team"], "")).toEqual(["team"]);
    expect(channelOptions(["team"], "team")).toEqual(["team"]);
    expect(channelOptions(["team"], "old")).toEqual(["team", "old"]);
  });
});

describe("visiblePage", () => {
  it("shows a person who is not an admin the page My usage, and no admin page", () => {
    expect(visiblePage(matchRoute("/"), false)).toBe("myUsage");
    expect(visiblePage(matchRoute("/my-usage"), false)).toBe("myUsage");
    for (const path of ["/calls", "/audit", "/costs", "/alerts", "/keys/opencode-team-alpha", "/mine", "/nope"]) {
      expect(visiblePage(matchRoute(path), false)).toBe("notAllowed");
    }
  });

  it("shows an admin every page, My usage included", () => {
    expect(visiblePage(matchRoute("/"), true)).toBe("keys");
    expect(visiblePage(matchRoute("/my-usage"), true)).toBe("myUsage");
    expect(visiblePage(matchRoute("/costs"), true)).toBe("costs");
    expect(visiblePage(matchRoute("/mine"), true)).toBe("notFound");
    expect(visiblePage(matchRoute("/nope"), true)).toBe("notFound");
  });
});
