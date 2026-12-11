export type Params = Record<string, string | number | undefined | null>;

export function withQuery(path: string, params: Params): string {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null && value !== "") query.set(key, String(value));
  }
  const text = query.toString();
  return text ? `${path}?${text}` : path;
}

export function keyPath(name: string): string {
  return `/keys/${encodeURIComponent(name)}`;
}

export function shouldIntercept(href: string, current: { origin: string; pathname: string; search: string }): boolean {
  const url = new URL(href, current.origin);
  if (url.origin !== current.origin) return false;
  if (/^\/(api|auth)(\/|$)/.test(url.pathname)) return false;
  if (url.hash && url.pathname === current.pathname && url.search === current.search) return false;
  return true;
}
