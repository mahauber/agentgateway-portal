const DECIMAL = /^(-?)(\d+)(?:\.(\d+))?$/;
const MAX_DIGITS = 5;
const PRICE_DIGITS = 6;

interface Formats {
  code: string;
  digits: number;
  amount: Intl.NumberFormat;
  small: Intl.NumberFormat;
  price: Intl.NumberFormat;
  zero: string;
  prefixes: string[];
}

function formatsOf(code: string): Formats {
  const options: Intl.NumberFormatOptions = { style: "currency", currency: code, currencyDisplay: "narrowSymbol" };
  const digits = new Intl.NumberFormat("en-GB", options).resolvedOptions().maximumFractionDigits ?? 2;
  const symbol = (display: "narrowSymbol" | "symbol") =>
    new Intl.NumberFormat("en-GB", { ...options, currencyDisplay: display })
      .formatToParts(0)
      .find((p) => p.type === "currency")?.value ?? code;
  return {
    code,
    digits,
    amount: new Intl.NumberFormat("en-GB", {
      ...options,
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
    }),
    small: new Intl.NumberFormat("en-GB", {
      ...options,
      minimumFractionDigits: digits,
      maximumFractionDigits: Math.max(digits, MAX_DIGITS),
    }),
    price: new Intl.NumberFormat("en-GB", {
      ...options,
      minimumFractionDigits: digits,
      maximumFractionDigits: Math.max(digits, PRICE_DIGITS),
    }),
    zero: new Intl.NumberFormat("en-GB", { ...options, minimumFractionDigits: 0, maximumFractionDigits: 0 }).format(0),
    prefixes: [...new Set([code, symbol("symbol"), symbol("narrowSymbol")])].sort((a, b) => b.length - a.length),
  };
}

let formats = formatsOf("USD");

export function setCurrency(code: string): void {
  if (code !== formats.code) formats = formatsOf(code);
}

export function currency(): string {
  return formats.code;
}

export function isAmount(text: string): boolean {
  return DECIMAL.test(text);
}

function isBelowSmallestUnit(amount: string, digits: number): boolean {
  const match = DECIMAL.exec(amount);
  if (!match) return false;
  const fraction = match[3] ?? "";
  return /^0+$/.test(match[2]) && /^0*$/.test(fraction.slice(0, digits)) && !/^0*$/.test(fraction);
}

export function formatAmount(amount: string | null | undefined): string {
  if (amount === null || amount === undefined || amount === "") return "–";
  if (!isAmount(amount)) return amount;
  const format = isBelowSmallestUnit(amount, formats.digits) ? formats.small : formats.amount;
  return format.format(amount as Intl.StringNumericLiteral);
}

export function formatPrice(amount: string): string {
  return isAmount(amount) ? formats.price.format(amount as Intl.StringNumericLiteral) : amount;
}

export function formatZero(): string {
  return formats.zero;
}

export function withoutCurrency(input: string): string {
  const text = input.trim();
  const prefix = formats.prefixes.find((p) => text.toUpperCase().startsWith(p.toUpperCase()));
  return prefix ? text.slice(prefix.length).trim() : text;
}

function scaled(amount: string, scale: number): bigint {
  const match = DECIMAL.exec(amount);
  if (!match) throw new Error(`not an amount: ${amount}`);
  const fraction = (match[3] ?? "").padEnd(scale, "0");
  const value = BigInt(match[2] + fraction);
  return match[1] ? -value : value;
}

function scaleOf(amounts: string[]): number {
  return Math.max(0, ...amounts.map((a) => DECIMAL.exec(a)?.[3]?.length ?? 0));
}

export function sumAmounts(amounts: string[]): string {
  const scale = scaleOf(amounts);
  const total = amounts.reduce((sum, a) => sum + scaled(a, scale), 0n);
  const negative = total < 0n;
  const digits = (negative ? -total : total).toString().padStart(scale + 1, "0");
  const whole = digits.slice(0, digits.length - scale);
  const fraction = digits.slice(digits.length - scale);
  return `${negative ? "-" : ""}${whole}${scale ? `.${fraction}` : ""}`;
}

export function amountOrder(amount: string): bigint {
  const match = DECIMAL.exec(amount);
  if (!match) return 0n;
  const value = BigInt(match[2] + (match[3] ?? "").slice(0, 18).padEnd(18, "0"));
  return match[1] ? -value : value;
}

export function compareAmounts(a: string, b: string): number {
  const scale = scaleOf([a, b]);
  const x = scaled(a, scale);
  const y = scaled(b, scale);
  return x === y ? 0 : x < y ? -1 : 1;
}

export function parseBudget(input: string): string | null {
  const text = withoutCurrency(input).replace(",", ".");
  const match = /^(\d+)(?:\.(\d{1,5}))?$/.exec(text);
  if (!match) return null;
  const whole = match[1].replace(/^0+(?=\d)/, "");
  const fraction = (match[2] ?? "").padEnd(2, "0");
  const amount = `${whole}.${fraction}`;
  return compareAmounts(amount, "0") > 0 ? amount : null;
}
