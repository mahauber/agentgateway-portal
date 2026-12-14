import { type Params, withQuery } from "./links";
import type { GatewayInfo } from "./types";

export const GATEWAY_PARAM = "gateway";

export const DEFAULT_GATEWAY = "default";

export function keyHref(path: string, gateway: string): string {
  return gatewayHref(path, gateway === DEFAULT_GATEWAY ? "" : gateway);
}

export function gatewayLabel(list: GatewayInfo[], name: string): string {
  const found = name ? list.find((g) => g.name === name) : list.find((g) => g.default);
  return found?.display_name || found?.name || name;
}

export function isDefault(list: GatewayInfo[], name: string): boolean {
  return list.find((g) => g.name === name)?.default ?? false;
}

export function gatewayHref(path: string, gateway: string, params: Params = {}): string {
  return withQuery(path, { ...params, [GATEWAY_PARAM]: gateway });
}

export function switchTarget(page: string, path: string, list: GatewayInfo[], next: string): string {
  const gateway = isDefault(list, next) ? "" : next;
  if (page === "key" || page === "notFound") return gatewayHref("/", gateway);
  return gatewayHref(path, gateway);
}
