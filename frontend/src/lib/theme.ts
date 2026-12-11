export interface ThemeQuery {
  readonly matches: boolean;
  addEventListener(type: "change", listener: () => void): void;
}

export function followSystemTheme(root: { dataset: DOMStringMap }, query: ThemeQuery): void {
  const apply = () => {
    root.dataset.theme = query.matches ? "dark" : "light";
  };
  apply();
  query.addEventListener("change", apply);
}
