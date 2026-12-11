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

  const keyMap = opts.keyMapURL ? keyMapLink(opts.keyMapURL, label.keyMap, el) : null;
  if (keyMap) el.appendChild(keyMap.link);

  const close = document.createElement('button');
  close.type = 'button';
  close.className = 'first-run-hint__close';
  close.textContent = '×';
  close.title = label.dismiss;
  close.setAttribute('aria-label', label.dismiss);
  close.addEventListener('click', () => {
    localStorage.setItem(FIRST_RUN_HINT_DISMISSED_KEY, '1');
    keyMap?.dispose();
    el.remove();
  });
  el.appendChild(close);

  opts.container.insertBefore(el, opts.before);
  return el;
}

// The key map is an overlay above the hint, not a separate window: hovering
// the link shows it, a click pins it (touch has no hover), and Escape or a
// click elsewhere closes a pinned one. Document listeners live only while the
// overlay is pinned.
function keyMapLink(url: string, text: string, hint: HTMLElement): { link: HTMLElement; dispose: () => void } {
  const link = document.createElement('button');
  link.type = 'button';
  link.className = 'first-run-hint__keymap';
  link.textContent = text;
  link.setAttribute('aria-expanded', 'false');

  const pop = document.createElement('div');
  pop.className = 'first-run-hint__keymap-pop';
  pop.hidden = true;
  const img = document.createElement('img');
  img.src = url;
  img.alt = text;
  pop.appendChild(img);
  hint.appendChild(pop);

  let pinned = false;
  const show = (visible: boolean) => {
    pop.hidden = !visible;
    link.setAttribute('aria-expanded', String(visible && pinned));
  };
  const onKey = (event: KeyboardEvent) => {
    if (event.key === 'Escape') unpin();
  };
  const onDown = (event: MouseEvent) => {
    if (event.target instanceof Node && (pop.contains(event.target) || link.contains(event.target))) return;
    unpin();
  };
  function unpin() {
    pinned = false;
    show(false);
    document.removeEventListener('keydown', onKey);
    document.removeEventListener('mousedown', onDown);
  }

  link.addEventListener('mouseenter', () => show(true));
  link.addEventListener('focus', () => show(true));
  link.addEventListener('mouseleave', () => { if (!pinned) show(false); });
  link.addEventListener('blur', () => { if (!pinned) show(false); });
  link.addEventListener('click', () => {
    if (pinned) {
      unpin();
      return;
    }
    pinned = true;
    show(true);
    document.addEventListener('keydown', onKey);
    document.addEventListener('mousedown', onDown);
  });
  return { link, dispose: unpin };
}
