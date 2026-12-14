export type Direction = "asc" | "desc";

export interface Sort {
  column: string;
  direction: Direction;
}

export type SortValue = string | number | bigint | null | undefined;

export type SortKeys<T> = Record<string, (row: T) => SortValue>;

export function parseSort(column: string, direction: string, columns: readonly string[]): Sort | null {
  if (!columns.includes(column)) return null;
  return { column, direction: direction === "desc" ? "desc" : "asc" };
}

export function nextSort(current: Sort | null, column: string): Sort | null {
  if (current?.column !== column) return { column, direction: "asc" };
  return current.direction === "asc" ? { column, direction: "desc" } : null;
}

export function sortParams(sort: Sort | null): { sort: string; dir: string } {
  return { sort: sort?.column ?? "", dir: sort?.direction === "desc" ? "desc" : "" };
}

export function ariaSort(sort: Sort | null, column: string): "ascending" | "descending" | undefined {
  if (sort?.column !== column) return undefined;
  return sort.direction === "asc" ? "ascending" : "descending";
}

function missing(value: SortValue): value is null | undefined | "" {
  return value === null || value === undefined || value === "";
}

function compare(a: SortValue, b: SortValue): number {
  if (typeof a === "number" && typeof b === "number") return a - b;
  if (typeof a === "bigint" && typeof b === "bigint") return a === b ? 0 : a < b ? -1 : 1;
  return String(a).localeCompare(String(b), "en", { numeric: true, sensitivity: "base" });
}

export function sortRows<T>(rows: readonly T[], sort: Sort | null, keys: SortKeys<T>): T[] {
  const of = sort ? keys[sort.column] : undefined;
  if (!sort || !of) return [...rows];
  const sign = sort.direction === "asc" ? 1 : -1;
  return [...rows].sort((x, y) => {
    const a = of(x);
    const b = of(y);
    if (missing(a) || missing(b)) return Number(missing(a)) - Number(missing(b));
    return sign * compare(a, b);
  });
}
