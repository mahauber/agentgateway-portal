import { DEFAULT_GATEWAY } from "./gateways";
import type { MyDay, MyGateway, MyKey, MyKeys } from "./types";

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

export interface OwnerActions {
  any: boolean;
  revokePrevious: boolean;
}

export function ownerActions(key: MyKey, now: Date): OwnerActions {
  const live = key.managed && key.expires !== null && Date.parse(key.expires) > now.getTime();
  const previous = key.previous_expires !== null && Date.parse(key.previous_expires) > now.getTime();
  return { any: live, revokePrevious: live && previous };
}

export function gatewayOf(keys: MyKeys, gateway: string): MyGateway {
  return keys.gateways.find((g) => g.name === gateway) ?? { name: gateway, rotation_overlaps: [], alert_channels: [] };
}

export function channelOptions(offered: string[], current: string): string[] {
  return current && !offered.includes(current) ? [...offered, current] : [...offered];
}
