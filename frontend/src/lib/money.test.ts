import { beforeEach, describe, expect, it } from "vitest";
import {
  amountOrder,
  compareAmounts,
  currency,
  formatAmount,
  formatPrice,
  formatZero,
  parseBudget,
  setCurrency,
  sumAmounts,
} from "./money";

beforeEach(() => setCurrency("USD"));

describe("formatPrice", () => {
  it("keeps up to six digits of a rate, whatever its size", () => {
    setCurrency("EUR");
    expect(formatPrice("3")).toBe("€3.00");
    expect(formatPrice("0.0375")).toBe("€0.0375");
    expect(formatPrice("12.345678")).toBe("€12.345678");
    expect(formatPrice("0")).toBe("€0.00");
    setCurrency("USD");
  });
});

describe("formatAmount", () => {
  it("formats in USD until the currency is set", () => {
    expect(currency()).toBe("USD");
    expect(formatAmount("12.5")).toBe("$12.50");
    expect(formatAmount("1234.5")).toBe("$1,234.50");
    expect(formatAmount("0.004")).toBe("$0.004");
    expect(formatZero()).toBe("$0");
  });

  it("formats decimal strings as euro with two decimals", () => {
    setCurrency("EUR");
    expect(formatAmount("20")).toBe("€20.00");
    expect(formatAmount("18.2")).toBe("€18.20");
    expect(formatAmount("1234.5")).toBe("€1,234.50");
    expect(formatAmount("0")).toBe("€0.00");
    expect(formatZero()).toBe("€0");
  });

  it("rounds exactly from the string, without float errors", () => {
    setCurrency("EUR");
    expect(formatAmount("0.125")).toBe("€0.13");
    expect(formatAmount("9007199254740993.10")).toBe("€9,007,199,254,740,993.10");
  });

  it("keeps the digits of amounts below one cent", () => {
    setCurrency("EUR");
    expect(formatAmount("0.0002")).toBe("€0.0002");
    expect(formatAmount("0.00001")).toBe("€0.00001");
  });

  it("takes the fraction digits of the currency, and up to five below one yen", () => {
    setCurrency("JPY");
    expect(formatAmount("1234.5")).toBe("¥1,235");
    expect(formatAmount("0")).toBe("¥0");
    expect(formatAmount("0.5")).toBe("¥0.5");
    expect(formatAmount("0.00001")).toBe("¥0.00001");
    expect(formatZero()).toBe("¥0");
  });

  it("shows the code of a currency without a narrow symbol", () => {
    setCurrency("CHF");
    expect(formatAmount("12.5")).toBe("CHF\u00a012.50");
  });

  it("shows a dash for a missing amount and passes other text through", () => {
    expect(formatAmount(null)).toBe("–");
    expect(formatAmount(undefined)).toBe("–");
    expect(formatAmount("n/a")).toBe("n/a");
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
  it("accepts amounts with a dot or comma", () => {
    expect(parseBudget("15")).toBe("15.00");
    expect(parseBudget(" 15.5 ")).toBe("15.50");
    expect(parseBudget("15,25")).toBe("15.25");
    expect(parseBudget("0.00001")).toBe("0.00001");
  });

  it("accepts the currency's symbol or code in front", () => {
    expect(parseBudget("$12.50")).toBe("12.50");
    expect(parseBudget("US$ 3")).toBe("3.00");
    expect(parseBudget("usd 3")).toBe("3.00");
    expect(parseBudget("€ 3")).toBeNull();
    setCurrency("EUR");
    expect(parseBudget("€ 007.1")).toBe("7.10");
    expect(parseBudget("EUR 7")).toBe("7.00");
    expect(parseBudget("$ 7")).toBeNull();
    setCurrency("JPY");
    expect(parseBudget("¥500")).toBe("500.00");
    expect(parseBudget("JPY 500")).toBe("500.00");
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
