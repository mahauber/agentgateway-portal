import { describe, expect, it } from "vitest";
import {
  formatCount,
  formatDate,
  formatDateTime,
  formatPercent,
  formatRecent,
  formatTokens,
  monthLabel,
  nextMonthStart,
  previousMonthRange,
  recentMonths,
  wholeMonth,
} from "./format";

const NOW = new Date("2026-12-11T14:10:00Z");

describe("numbers", () => {
  it("groups counts", () => {
    expect(formatCount(1284)).toBe("1,284");
    expect(formatCount(31904)).toBe("31,904");
  });

  it("shortens token counts like the mock", () => {
    expect(formatTokens(9_600_000)).toBe("9.6 M");
    expect(formatTokens(900_000)).toBe("0.9 M");
    expect(formatTokens(248_400_000)).toBe("248 M");
    expect(formatTokens(88_310)).toBe("88.3 k");
    expect(formatTokens(4000)).toBe("4 k");
    expect(formatTokens(512)).toBe("512");
  });

  it("floors percentages so that 99.6 is not shown as used up", () => {
    expect(formatPercent(91.4)).toBe("91 %");
    expect(formatPercent(99.6)).toBe("99 %");
    expect(formatPercent(100)).toBe("100 %");
    expect(formatPercent(null)).toBe("–");
  });
});

describe("dates", () => {
  it("formats dates and times in UTC", () => {
    expect(formatDate("2027-03-01T00:00:00Z")).toBe("1 Mar 2027");
    expect(formatDate("2027-03-01")).toBe("1 Mar 2027");
    expect(formatDateTime("2026-12-02T09:14:00Z")).toBe("2 Dec 2026, 09:14");
  });

  it("shows recent times without the year and old ones with it", () => {
    expect(formatRecent("2026-12-11T14:02:00Z", NOW)).toBe("11 Dec, 14:02");
    expect(formatRecent("2026-11-28T02:00:00Z", NOW)).toBe("28 Nov, 02:00");
    expect(formatRecent("2025-11-28T02:00:00Z", NOW)).toBe("28 Nov 2025");
    expect(formatRecent(null, NOW)).toBe("never");
  });

  it("knows months", () => {
    expect(monthLabel("2026-12")).toBe("December 2026");
    expect(recentMonths(NOW, 3)).toEqual(["2026-12", "2026-11", "2026-10"]);
    expect(nextMonthStart(NOW).toISOString()).toBe("2027-01-01T00:00:00.000Z");
    expect(previousMonthRange(NOW)).toEqual({ from: "2026-11-01", to: "2026-11-30" });
    expect(previousMonthRange(new Date("2027-01-05T00:00:00Z"))).toEqual({ from: "2026-12-01", to: "2026-12-31" });
  });

  it("names a range that covers one whole month", () => {
    expect(wholeMonth("2026-11-01", "2026-11-30")).toBe("November");
    expect(wholeMonth("2026-11-01", "2026-11-29")).toBeNull();
    expect(wholeMonth("2026-11-02", "2026-11-30")).toBeNull();
    expect(wholeMonth("2026-11-01", "2026-12-31")).toBeNull();
  });
});
