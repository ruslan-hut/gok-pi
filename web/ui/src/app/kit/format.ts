// Number, money and time formatting shared by every screen. kW and kWh carry
// one decimal; values are always given in W / Wh, as the API sends them.

const nf = new Map<string, Intl.NumberFormat>();

function numberFormat(locale: string, digits: number, style?: 'percent'): Intl.NumberFormat {
  const key = `${locale}|${digits}|${style ?? ''}`;
  let f = nf.get(key);
  if (!f) {
    f = new Intl.NumberFormat(locale, {
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
      style,
    });
    nf.set(key, f);
  }
  return f;
}

/** NO_VALUE stands in for a reading that is not available. */
export const NO_VALUE = '—';

function finite(v: number | null | undefined): v is number {
  return typeof v === 'number' && Number.isFinite(v);
}

export function fmtNumber(locale: string, v: number | null | undefined, digits = 0): string {
  return finite(v) ? numberFormat(locale, digits).format(v) : NO_VALUE;
}

/** fmtSigned renders a number with an explicit + or −, for columns whose unit is in the header. */
export function fmtSigned(locale: string, v: number | null | undefined, digits = 2): string {
  if (!finite(v)) return NO_VALUE;
  const abs = numberFormat(locale, digits).format(Math.abs(v));
  const zero = Number(v.toFixed(digits)) === 0;
  return zero ? abs : `${v > 0 ? '+' : '−'}${abs}`;
}

/** fmtKw renders watts as kW with one decimal. */
export function fmtKw(locale: string, watts: number | null | undefined, digits = 1): string {
  return finite(watts) ? `${numberFormat(locale, digits).format(watts / 1000)} kW` : NO_VALUE;
}

/** fmtKwh renders watt-hours as kWh with one decimal. */
export function fmtKwh(locale: string, wh: number | null | undefined, digits = 1): string {
  return finite(wh) ? `${numberFormat(locale, digits).format(wh / 1000)} kWh` : NO_VALUE;
}

const cf = new Map<string, Intl.NumberFormat>();

/** fmtEur renders euros; signed adds an explicit + for positive amounts. */
export function fmtEur(
  locale: string,
  eur: number | null | undefined,
  digits = 2,
  signed = false,
): string {
  if (!finite(eur)) return NO_VALUE;
  const key = `${locale}|${digits}|${signed}`;
  let f = cf.get(key);
  if (!f) {
    f = new Intl.NumberFormat(locale, {
      style: 'currency',
      currency: 'EUR',
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
      signDisplay: signed ? 'exceptZero' : 'auto',
    });
    cf.set(key, f);
  }
  return f.format(eur);
}

/** fmtPct renders a 0–100 value as a percentage. */
export function fmtPct(locale: string, v: number | null | undefined, digits = 0): string {
  return finite(v) ? numberFormat(locale, digits, 'percent').format(v / 100) : NO_VALUE;
}

export function fmtBytes(locale: string, bytes: number): string {
  if (bytes < 1024) return `${fmtNumber(locale, bytes)} B`;
  if (bytes < 1024 * 1024) return `${fmtNumber(locale, bytes / 1024, 1)} KB`;
  return `${fmtNumber(locale, bytes / (1024 * 1024), 1)} MB`;
}

export function fmtDuration(seconds: number | null | undefined): string {
  if (!finite(seconds)) return NO_VALUE;
  if (seconds < 60) return `${Math.round(seconds)}s`;
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`;
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  return `${h}h ${m}m`;
}

const df = new Map<string, Intl.DateTimeFormat>();

export type DateStyle = 'date' | 'datetime' | 'time' | 'time-seconds' | 'day-month' | 'weekday';

const DATE_OPTIONS: Record<DateStyle, Intl.DateTimeFormatOptions> = {
  date: { day: 'numeric', month: 'short', year: 'numeric' },
  datetime: { day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' },
  time: { hour: '2-digit', minute: '2-digit' },
  'time-seconds': { hour: '2-digit', minute: '2-digit', second: '2-digit' },
  'day-month': { day: 'numeric', month: 'short' },
  weekday: { weekday: 'short', day: 'numeric', month: 'short' },
};

function toDate(v: string | number | Date | null | undefined): Date | null {
  if (v === null || v === undefined || v === '') return null;
  const d = v instanceof Date ? v : new Date(v);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** fmtDate is the one date format: "9 Dec 2026", "9 Dec 2026, 14:05", "14:05". */
export function fmtDate(
  locale: string,
  v: string | number | Date | null | undefined,
  style: DateStyle = 'datetime',
  timeZone?: string,
): string {
  const d = toDate(v);
  if (!d) return NO_VALUE;
  const key = `${locale}|${style}|${timeZone ?? ''}`;
  let f = df.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat(locale, { ...DATE_OPTIONS[style], timeZone });
    df.set(key, f);
  }
  return f.format(d);
}

const rf = new Map<string, Intl.RelativeTimeFormat>();

/**
 * fmtRelative answers "how fresh is this": seconds, minutes, hours ago; past a
 * day it falls back to the date, where freshness stops being the question.
 */
export function fmtRelative(
  locale: string,
  v: string | number | Date | null | undefined,
  now: number,
  justNow = 'just now',
): string {
  const d = toDate(v);
  if (!d) return NO_VALUE;
  const seconds = Math.round((now - d.getTime()) / 1000);
  const future = seconds < 0;
  const abs = Math.abs(seconds);
  if (abs < 10) return justNow;
  let f = rf.get(locale);
  if (!f) {
    f = new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' });
    rf.set(locale, f);
  }
  const sign = future ? 1 : -1;
  if (abs < 60) return f.format(sign * abs, 'second');
  const minutes = Math.round(abs / 60);
  if (minutes < 60) return f.format(sign * minutes, 'minute');
  const hours = Math.round(minutes / 60);
  if (hours < 24) return f.format(sign * hours, 'hour');
  return fmtDate(locale, d, 'datetime');
}
