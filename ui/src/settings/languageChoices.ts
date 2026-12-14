import { localeNames, normalizeLocale, type LanguageSetting, type Locale } from '../i18n';
import type { SettingsI18n } from './settingsI18n';

export interface LanguageChoice {
  value: LanguageSetting;
  label: string;
  /** The option's own language, for a label written in it. */
  lang?: Locale;
}

/**
 * The interface-language options of Settings → App: System, labelled with
 * what it resolves to on this machine right now, then each language under
 * its own name.
 */
export function languageChoices(i18n: SettingsI18n, system: unknown): LanguageChoice[] {
  return [
    { value: 'auto', label: i18n.t('languageSystem', { language: localeNames[normalizeLocale(system)] }) },
    { value: 'en', label: localeNames.en, lang: 'en' },
    { value: 'ru', label: localeNames.ru, lang: 'ru' },
  ];
}
