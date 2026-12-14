const DECIMAL = /^(-?)(\d+)(?:\.(\d+))?$/;

const euro = new Intl.NumberFormat("en-GB", {
  style: "currency",
  currency: "EUR",
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});

const smallEuro = new Intl.NumberFormat("en-GB", {
  style: "currency",
  currency: "EUR",
  minimumFractionDigits: 2,
  maximumFractionDigits: 5,
});

export function isAmount(text: string): boolean {
  return DECIMAL.test(text);
}

function isBelowOneCent(amount: string): boolean {
  const match = DECIMAL.exec(amount);
  if (!match) return false;
  return /^0+$/.test(match[2]) && (match[3] ?? "").startsWith("00") && !/^0*$/.test(match[3] ?? "");
}

export function formatEuro(amount: string | null | undefined): string {
  if (amount === null || amount === undefined || amount === "") return "–";
  if (!isAmount(amount)) return amount;
  const format = isBelowOneCent(amount) ? smallEuro : euro;
  return format.format(amount as Intl.StringNumericLiteral);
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
  const text = input.trim().replace(/^€\s*/, "").replace(",", ".");
  const match = /^(\d+)(?:\.(\d{1,5}))?$/.exec(text);
  if (!match) return null;
  const whole = match[1].replace(/^0+(?=\d)/, "");
  const fraction = (match[2] ?? "").padEnd(2, "0");
  const amount = `${whole}.${fraction}`;
  return compareAmounts(amount, "0") > 0 ? amount : null;
}
