import { describe, expect, it } from "vitest";
import { dayRows, severalGateways } from "./mine";
import { matchRoute, visiblePage } from "./routes";
import type { MyKey } from "./types";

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

describe("visiblePage", () => {
  it("shows a person who is not an admin the page Mine, and no admin page", () => {
    expect(visiblePage(matchRoute("/"), false)).toBe("mine");
    expect(visiblePage(matchRoute("/mine"), false)).toBe("mine");
    for (const path of ["/calls", "/audit", "/costs", "/alerts", "/keys/opencode-team-alpha", "/nope"]) {
      expect(visiblePage(matchRoute(path), false)).toBe("notAllowed");
    }
  });

  it("shows an admin every page, Mine included", () => {
    expect(visiblePage(matchRoute("/"), true)).toBe("keys");
    expect(visiblePage(matchRoute("/mine"), true)).toBe("mine");
    expect(visiblePage(matchRoute("/costs"), true)).toBe("costs");
    expect(visiblePage(matchRoute("/nope"), true)).toBe("notFound");
  });
});
