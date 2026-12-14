import { describe, expect, it } from "vitest";
import { amountOrder, compareAmounts, formatEuro, parseBudget, sumAmounts } from "./money";

describe("formatEuro", () => {
  it("formats decimal strings as euro with two decimals", () => {
    expect(formatEuro("20")).toBe("€20.00");
    expect(formatEuro("18.2")).toBe("€18.20");
    expect(formatEuro("1234.5")).toBe("€1,234.50");
    expect(formatEuro("0")).toBe("€0.00");
  });

  it("rounds exactly from the string, without float errors", () => {
    expect(formatEuro("0.125")).toBe("€0.13");
    expect(formatEuro("9007199254740993.10")).toBe("€9,007,199,254,740,993.10");
  });

  it("keeps the digits of amounts below one cent", () => {
    expect(formatEuro("0.0002")).toBe("€0.0002");
    expect(formatEuro("0.00001")).toBe("€0.00001");
  });

  it("shows a dash for a missing amount and passes other text through", () => {
    expect(formatEuro(null)).toBe("–");
    expect(formatEuro(undefined)).toBe("–");
    expect(formatEuro("n/a")).toBe("n/a");
  });
});

describe("sumAmounts", () => {
  it("adds decimal strings exactly", () => {
    expect(sumAmounts(["0.1", "0.2"])).toBe("0.3");
    expect(sumAmounts(["18.20", "3.00", "0.16", "20.5"])).toBe("41.86");
    expect(sumAmounts(["0.00001", "0.00002"])).toBe("0.00003");
    expect(sumAmounts([])).toBe("0");
  });
});

describe("compareAmounts", () => {
  it("compares across scales", () => {
    expect(compareAmounts("50", "50.00")).toBe(0);
    expect(compareAmounts("50.01", "50")).toBe(1);
    expect(compareAmounts("3", "80.00")).toBe(-1);
  });
});

describe("parseBudget", () => {
  it("accepts euro amounts with a dot or comma", () => {
    expect(parseBudget("15")).toBe("15.00");
    expect(parseBudget(" 15.5 ")).toBe("15.50");
    expect(parseBudget("15,25")).toBe("15.25");
    expect(parseBudget("€ 007.1")).toBe("7.10");
    expect(parseBudget("0.00001")).toBe("0.00001");
  });

  it("refuses zero, negatives, too many decimals and text", () => {
    expect(parseBudget("0")).toBeNull();
    expect(parseBudget("-1")).toBeNull();
    expect(parseBudget("1.000001")).toBeNull();
    expect(parseBudget("ten")).toBeNull();
    expect(parseBudget("")).toBeNull();
  });
});

describe("amountOrder", () => {
  it("orders amounts of any scale exactly", () => {
    expect(amountOrder("2.5") > amountOrder("2.05")).toBe(true);
    expect(amountOrder("15") > amountOrder("9.99999")).toBe(true);
    expect(amountOrder("0.00001") > amountOrder("0")).toBe(true);
    expect(amountOrder("-1") < amountOrder("0")).toBe(true);
    expect(amountOrder("9007199254740993.1")).toBeGreaterThan(amountOrder("9007199254740993"));
  });
});
