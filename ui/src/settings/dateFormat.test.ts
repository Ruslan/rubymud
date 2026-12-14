import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

import { formatDateTime, formatLongDate, formatTime } from './dateFormat';
import { createSettingsI18n } from './settingsI18n';

const sample = new Date(2026, 11, 14, 9, 5, 7);

function sourceFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return sourceFiles(path);
    return /\.(ts|svelte)$/.test(name) && !/\.test\.ts$/.test(name) ? [path] : [];
  });
}

describe('Settings dates follow the interface language', () => {
  it('formats dates and times with the given locale, not the browser one', () => {
    expect(formatLongDate(sample, 'ru')).toBe(sample.toLocaleDateString('ru', {
      weekday: 'long', year: 'numeric', month: 'long', day: 'numeric',
    }));
    expect(formatLongDate(sample, 'ru')).toContain('декабря');
    expect(formatLongDate(sample, 'en')).toContain('December');
    expect(formatDateTime(sample.toISOString(), 'ru')).toBe(sample.toLocaleString('ru'));
    expect(formatDateTime(sample.toISOString(), 'en')).toBe(sample.toLocaleString('en'));
    expect(formatTime(sample, 'ru')).toBe('09:05:07');
    expect(formatTime(sample, 'en')).toMatch(/^9:05:07\sAM$/u);
  });

  it('leaves no date formatting in the UI without an explicit locale', () => {
    const root = resolve(process.cwd(), 'src');
    const offenders = sourceFiles(root).flatMap((path) => {
      const source = readFileSync(path, 'utf8');
      return /\.toLocale(?:Date|Time)?String\(\s*(?:\)|undefined\b)/.test(source) ? [path.slice(root.length + 1)] : [];
    });
    expect(offenders).toEqual([]);
  });

  it('names the Settings tab in the interface language', () => {
    expect(createSettingsI18n('en').t('pageTitle')).toBe('RubyMUD Settings');
    expect(createSettingsI18n('ru').t('pageTitle')).toBe('Настройки RubyMUD');
  });
});
