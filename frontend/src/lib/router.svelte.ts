import { type Params, shouldIntercept, withQuery } from "./links";

class Router {
  path = $state(location.pathname);
  query = $state.raw(new URLSearchParams(location.search));

  constructor() {
    addEventListener("popstate", () => this.sync());
  }

  private sync() {
    this.path = location.pathname;
    this.query = new URLSearchParams(location.search);
  }

  param(name: string): string {
    return this.query.get(name) ?? "";
  }

  go(href: string) {
    history.pushState(null, "", href);
    this.sync();
    scrollTo(0, 0);
  }

  update(params: Params) {
    const merged: Params = Object.fromEntries(this.query);
    Object.assign(merged, params);
    history.replaceState(null, "", withQuery(this.path, merged));
    this.sync();
  }
}

export const router = new Router();

export function interceptLinks(event: MouseEvent) {
  if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
    return;
  const anchor = (event.target as Element | null)?.closest("a");
  if (!anchor || anchor.target || anchor.hasAttribute("download")) return;
  if (!shouldIntercept(anchor.href, location)) return;
  event.preventDefault();
  const url = new URL(anchor.href);
  router.go(url.pathname + url.search);
}
