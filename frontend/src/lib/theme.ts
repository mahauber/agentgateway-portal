export const THEME_KEY = "theme";

export type ThemeMode = "light" | "dark";

export interface ThemeQuery {
  readonly matches: boolean;
  addEventListener(type: "change", listener: () => void): void;
}

export interface ThemeStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

export interface Theme {
  mode(): ThemeMode;
  toggle(): void;
  subscribe(listener: (mode: ThemeMode) => void): () => void;
}

export function storedTheme(storage: ThemeStorage): ThemeMode | undefined {
  try {
    const value = storage.getItem(THEME_KEY);
    return value === "light" || value === "dark" ? value : undefined;
  } catch {
    return undefined;
  }
}

export function createTheme(root: { dataset: DOMStringMap }, query: ThemeQuery, storage: ThemeStorage): Theme {
  let chosen = storedTheme(storage);
  const listeners = new Set<(mode: ThemeMode) => void>();
  const mode = (): ThemeMode => chosen ?? (query.matches ? "dark" : "light");
  const apply = () => {
    root.dataset.theme = mode();
    for (const listener of listeners) listener(mode());
  };
  apply();
  query.addEventListener("change", apply);
  return {
    mode,
    toggle() {
      chosen = mode() === "dark" ? "light" : "dark";
      try {
        storage.setItem(THEME_KEY, chosen);
      } catch {}
      apply();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}
