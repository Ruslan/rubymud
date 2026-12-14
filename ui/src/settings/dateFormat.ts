// Dates shown in Settings follow the interface language, not the browser's:
// every formatter takes the catalog locale explicitly.

import type { Locale } from '../i18n';

const longDate: Intl.DateTimeFormatOptions = { weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' };

function toDate(value: string | number | Date): Date {
  return value instanceof Date ? value : new Date(value);
}

export function formatDateTime(value: string | number | Date, locale: Locale): string {
  return toDate(value).toLocaleString(locale);
}

export function formatLongDate(value: string | number | Date, locale: Locale): string {
  return toDate(value).toLocaleDateString(locale, longDate);
}

export function formatTime(value: string | number | Date, locale: Locale): string {
  return toDate(value).toLocaleTimeString(locale);
}
