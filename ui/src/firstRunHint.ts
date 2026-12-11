// A one-line key hint for new players: the desktop app's first-run preset
// saves it (app setting first_run_hint) and the page gets it in its boot data
// (window.APP_FIRST_RUN_HINT, plus an optional key map picture,
// window.APP_FIRST_RUN_KEY_MAP). It stays until the player closes it.

import type { Locale } from './i18n';

export const FIRST_RUN_HINT_DISMISSED_KEY = 'first-run-hint-dismissed';

const labels: Record<Locale, { keyMap: string; dismiss: string; changeOrAdd: string }> = {
  en: { keyMap: 'key map', dismiss: 'Hide hint', changeOrAdd: 'change or add:' },
  ru: { keyMap: 'схема клавиш', dismiss: 'Скрыть подсказку', changeOrAdd: 'изменить или добавить:' },
};

// The Settings sidebar is not localized yet, so the link names it as shown.
const hotkeySettingsLabel = 'Settings → Hotkeys';

export interface FirstRunHintOptions {
  container: HTMLElement;
  before: Node | null;
  text: string | undefined;
  keyMapURL?: string | undefined;
  locale: Locale;
  openKeyMap: (url: string) => void;
  openHotkeySettings: () => void;
}

export function mountFirstRunHint(opts: FirstRunHintOptions): HTMLElement | null {
  if (!opts.text || localStorage.getItem(FIRST_RUN_HINT_DISMISSED_KEY) === '1') return null;
  const label = labels[opts.locale] ?? labels.en;
  const el = document.createElement('div');
  el.className = 'first-run-hint';
  el.setAttribute('role', 'note');

  const text = document.createElement('span');
  text.className = 'first-run-hint__text';
  text.append(opts.text, ` · ${label.changeOrAdd} `);
  const settings = document.createElement('button');
  settings.type = 'button';
  settings.className = 'first-run-hint__settings';
  settings.textContent = hotkeySettingsLabel;
  settings.addEventListener('click', () => opts.openHotkeySettings());
  text.appendChild(settings);
  el.appendChild(text);

  const keyMapURL = opts.keyMapURL;
  if (keyMapURL) {
    const link = document.createElement('button');
    link.type = 'button';
    link.className = 'first-run-hint__keymap';
    link.textContent = label.keyMap;
    link.addEventListener('click', () => opts.openKeyMap(keyMapURL));
    el.appendChild(link);
  }

  const close = document.createElement('button');
  close.type = 'button';
  close.className = 'first-run-hint__close';
  close.textContent = '×';
  close.title = label.dismiss;
  close.setAttribute('aria-label', label.dismiss);
  close.addEventListener('click', () => {
    localStorage.setItem(FIRST_RUN_HINT_DISMISSED_KEY, '1');
    el.remove();
  });
  el.appendChild(close);

  opts.container.insertBefore(el, opts.before);
  return el;
}
