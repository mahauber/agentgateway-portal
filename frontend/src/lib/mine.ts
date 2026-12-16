import { DEFAULT_GATEWAY } from "./gateways";
import type { MyDay, MyKey } from "./types";

export interface DayRow {
  day: string;
  first: boolean;
  dayCost: string;
  model: string;
  calls: number;
  tokens: number;
  cost: string;
  unpricedCalls: number;
}

export function dayRows(days: MyDay[]): DayRow[] {
  return [...days]
    .sort((a, b) => b.day.localeCompare(a.day))
    .flatMap((d) =>
      d.by_model.map((m, i) => ({
        day: d.day,
        first: i === 0,
        dayCost: d.cost,
        model: m.model,
        calls: m.calls,
        tokens: m.tokens,
        cost: m.cost,
        unpricedCalls: m.unpriced_calls,
      })),
    );
}

export function severalGateways(keys: MyKey[]): boolean {
  return keys.some((k) => k.gateway !== DEFAULT_GATEWAY);
}
