import { describe, expect, it } from 'vitest';

import { languageChoices } from './languageChoices';
import { createSettingsI18n } from './settingsI18n';

describe('languageChoices', () => {
  it('offers System, English and Русский, System showing what it resolves to', () => {
    expect(languageChoices(createSettingsI18n('en'), 'en')).toEqual([
      { value: 'auto', label: 'System (English)' },
      { value: 'en', label: 'English', lang: 'en' },
      { value: 'ru', label: 'Русский', lang: 'ru' },
    ]);
    expect(languageChoices(createSettingsI18n('en'), 'ru')[0]).toEqual({ value: 'auto', label: 'System (Русский)' });
  });

  it('labels System in the page language', () => {
    const choices = languageChoices(createSettingsI18n('ru'), 'ru');
    expect(choices.map((choice) => choice.label)).toEqual(['Как в системе (Русский)', 'English', 'Русский']);
    expect(languageChoices(createSettingsI18n('ru'), 'en')[0]!.label).toBe('Как в системе (English)');
  });

  it('falls back to English for a missing or unknown system language', () => {
    expect(languageChoices(createSettingsI18n('en'), undefined)[0]!.label).toBe('System (English)');
    expect(languageChoices(createSettingsI18n('en'), 'de')[0]!.label).toBe('System (English)');
  });
});
