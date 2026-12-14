import { describe, expect, it } from "vitest";
import { amountOrder } from "./money";
import { ariaSort, nextSort, parseSort, type SortKeys, sortParams, sortRows } from "./sort";

interface Row {
  name: string;
  calls: number | null;
  cost: string;
}

const rows: Row[] = [
  { name: "key-10", calls: 3, cost: "15.00" },
  { name: "Key-2", calls: null, cost: "2.5" },
  { name: "key-1", calls: 12, cost: "0.00001" },
  { name: "", calls: 0, cost: "100" },
];

const keys: SortKeys<Row> = {
  name: (r) => r.name,
  calls: (r) => r.calls,
  cost: (r) => amountOrder(r.cost),
};

const names = (list: Row[]) => list.map((r) => r.name);

describe("parseSort", () => {
  it("reads a known column and the direction from the address", () => {
    expect(parseSort("calls", "desc", ["name", "calls"])).toEqual({ column: "calls", direction: "desc" });
    expect(parseSort("calls", "sideways", ["name", "calls"])).toEqual({ column: "calls", direction: "asc" });
  });

  it("ignores an unknown or empty column", () => {
    expect(parseSort("secret", "asc", ["name"])).toBeNull();
    expect(parseSort("", "", ["name"])).toBeNull();
  });
});

describe("nextSort", () => {
  it("goes from ascending to descending to the original order", () => {
    const asc = nextSort(null, "name");
    expect(asc).toEqual({ column: "name", direction: "asc" });
    const desc = nextSort(asc, "name");
    expect(desc).toEqual({ column: "name", direction: "desc" });
    expect(nextSort(desc, "name")).toBeNull();
  });

  it("starts ascending on another column", () => {
    expect(nextSort({ column: "name", direction: "desc" }, "calls")).toEqual({ column: "calls", direction: "asc" });
  });
});

describe("sortParams and ariaSort", () => {
  it("writes only a chosen column and a descending direction", () => {
    expect(sortParams(null)).toEqual({ sort: "", dir: "" });
    expect(sortParams({ column: "name", direction: "asc" })).toEqual({ sort: "name", dir: "" });
    expect(sortParams({ column: "name", direction: "desc" })).toEqual({ sort: "name", dir: "desc" });
  });

  it("names the direction on the sorted column only", () => {
    const sort = { column: "name", direction: "desc" } as const;
    expect(ariaSort(sort, "name")).toBe("descending");
    expect(ariaSort({ column: "name", direction: "asc" }, "name")).toBe("ascending");
    expect(ariaSort(sort, "calls")).toBeUndefined();
    expect(ariaSort(null, "name")).toBeUndefined();
  });
});

describe("sortRows", () => {
  it("keeps the order without a sort or with an unknown column", () => {
    expect(names(sortRows(rows, null, keys))).toEqual(names(rows));
    expect(names(sortRows(rows, { column: "other", direction: "asc" }, keys))).toEqual(names(rows));
  });

  it("orders text regardless of case and numbers within it by value", () => {
    expect(names(sortRows(rows, { column: "name", direction: "asc" }, keys))).toEqual(["key-1", "Key-2", "key-10", ""]);
    expect(names(sortRows(rows, { column: "name", direction: "desc" }, keys))).toEqual([
      "key-10",
      "Key-2",
      "key-1",
      "",
    ]);
  });

  it("orders numbers and puts missing values last in both directions", () => {
    expect(names(sortRows(rows, { column: "calls", direction: "asc" }, keys))).toEqual([
      "",
      "key-10",
      "key-1",
      "Key-2",
    ]);
    expect(names(sortRows(rows, { column: "calls", direction: "desc" }, keys))).toEqual([
      "key-1",
      "key-10",
      "",
      "Key-2",
    ]);
  });

  it("orders amounts exactly", () => {
    expect(names(sortRows(rows, { column: "cost", direction: "asc" }, keys))).toEqual(["key-1", "Key-2", "key-10", ""]);
  });

  it("does not change the rows it was given", () => {
    const copy = [...rows];
    sortRows(rows, { column: "name", direction: "asc" }, keys);
    expect(rows).toEqual(copy);
  });
});
