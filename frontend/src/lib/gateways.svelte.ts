import { api } from "./api";
import { GATEWAY_PARAM, gatewayHref, gatewayLabel } from "./gateways";
import type { Params } from "./links";
import { router } from "./router.svelte";
import type { GatewayInfo } from "./types";

class Gateways {
  list = $state.raw<GatewayInfo[]>([]);

  load() {
    api.gateways().then(
      (data) => (this.list = data.gateways ?? []),
      () => (this.list = []),
    );
  }

  get several(): boolean {
    return this.list.length > 1;
  }

  get selected(): string {
    return router.param(GATEWAY_PARAM);
  }

  get label(): string {
    return gatewayLabel(this.list, this.selected);
  }

  href(path: string, params: Params = {}): string {
    return gatewayHref(path, this.selected, params);
  }
}

export const gateways = new Gateways();
