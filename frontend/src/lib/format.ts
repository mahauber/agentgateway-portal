const MONTHS = [
  "January",
  "February",
  "March",
  "April",
  "May",
  "June",
  "July",
  "August",
  "September",
  "October",
  "November",
  "December",
];

const count = new Intl.NumberFormat("en-GB", { maximumFractionDigits: 0 });

const pad = (n: number) => String(n).padStart(2, "0");
const short = (month: number) => MONTHS[month].slice(0, 3);

export function formatCount(n: number): string {
  return count.format(n);
}

function oneDecimal(n: number): string {
  return n.toFixed(1).replace(/\.0$/, "");
}

export function formatTokens(n: number): string {
  if (n >= 100_000_000) return `${count.format(Math.round(n / 1_000_000))} M`;
  if (n >= 100_000) return `${(n / 1_000_000).toFixed(1)} M`;
  if (n >= 1000) return `${oneDecimal(n / 1000)} k`;
  return String(n);
}

export function formatPercent(percent: number | null | undefined): string {
  if (percent === null || percent === undefined) return "–";
  return `${Math.floor(percent)} %`;
}

export function formatDate(iso: string): string {
  const d = new Date(iso);
  return `${d.getUTCDate()} ${short(d.getUTCMonth())} ${d.getUTCFullYear()}`;
}

export function formatDayMonth(iso: string): string {
  const d = new Date(iso);
  return `${d.getUTCDate()} ${short(d.getUTCMonth())}`;
}

export function formatTime(iso: string): string {
  const d = new Date(iso);
  return `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`;
}

export function formatDateTime(iso: string): string {
  return `${formatDate(iso)}, ${formatTime(iso)}`;
}

export function formatDayTime(iso: string): string {
  return `${formatDayMonth(iso)}, ${formatTime(iso)}`;
}

export function formatRecent(iso: string | null | undefined, now: Date): string {
  if (!iso) return "never";
  const d = new Date(iso);
  return d.getUTCFullYear() === now.getUTCFullYear() ? formatDayTime(iso) : formatDate(iso);
}

export function monthName(date: Date): string {
  return MONTHS[date.getUTCMonth()];
}

export function monthLabel(month: string): string {
  const [year, m] = month.split("-").map(Number);
  return `${MONTHS[m - 1]} ${year}`;
}

export function monthOf(date: Date): string {
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}`;
}

export function recentMonths(now: Date, n: number): string[] {
  return Array.from({ length: n }, (_, i) =>
    monthOf(new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - i, 1))),
  );
}

export function isoDay(date: Date): string {
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`;
}

export function addDays(date: Date, days: number): Date {
  return new Date(date.getTime() + days * 86_400_000);
}

export function addMonths(date: Date, months: number): Date {
  return new Date(
    Date.UTC(
      date.getUTCFullYear(),
      date.getUTCMonth() + months,
      date.getUTCDate(),
      date.getUTCHours(),
      date.getUTCMinutes(),
    ),
  );
}

export function nextMonthStart(now: Date): Date {
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1));
}

export function previousMonthRange(now: Date): { from: string; to: string } {
  const first = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1));
  const last = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 0));
  return { from: isoDay(first), to: isoDay(last) };
}

export function wholeMonth(from: string, to: string): string | null {
  if (from.slice(0, 7) !== to.slice(0, 7) || !from.endsWith("-01")) return null;
  const [year, month] = from.split("-").map(Number);
  const last = new Date(Date.UTC(year, month, 0)).getUTCDate();
  return Number(to.slice(8, 10)) === last ? MONTHS[month - 1] : null;
}
