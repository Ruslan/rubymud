import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FIRST_RUN_HINT_DISMISSED_KEY, mountFirstRunHint } from './firstRunHint';

describe('first-run key hint', () => {
  let app: HTMLElement;
  let input: HTMLElement;

  beforeEach(() => {
    localStorage.clear();
    app = document.createElement('div');
    input = document.createElement('div');
    app.appendChild(input);
    document.body.appendChild(app);
  });

  afterEach(() => {
    app.remove();
    localStorage.clear();
  });

  const text = 'Ходьба: fn+⇧+стрелки · вверх/вниз: ⌃O / ⌃L · смотреть: ⌃I · оглянуться: ⌃P';

  it('shows the hint and a key map link above the input', () => {
    const el = mountFirstRunHint({ container: app, before: input, text, keyMapURL: '/rmud-keys-mac.svg', locale: 'ru', openHotkeySettings: vi.fn() });
    expect(el).not.toBeNull();
    expect(el!.nextSibling).toBe(input);
    expect(el!.textContent).toContain(text);
    const link = el!.querySelector<HTMLButtonElement>('.first-run-hint__keymap')!;
    expect(link.textContent).toBe('схема клавиш');
  });

  // The key map opened a separate native window, which looked like a stray
  // popup. It is an overlay over the app now: hover shows it, click pins it.
  it('shows the key map as an overlay on hover, pins it on click, closes it on Escape', () => {
    const el = mountFirstRunHint({ container: app, before: input, text, keyMapURL: '/rmud-keys-mac.svg', locale: 'ru', openHotkeySettings: vi.fn() })!;
    const link = el.querySelector<HTMLButtonElement>('.first-run-hint__keymap')!;
    const pop = () => el.querySelector<HTMLElement>('.first-run-hint__keymap-pop')!;
    expect(pop().hidden).toBe(true);

    link.dispatchEvent(new MouseEvent('mouseenter'));
    expect(pop().hidden).toBe(false);
    expect(pop().querySelector('img')!.getAttribute('src')).toBe('/rmud-keys-mac.svg');
    link.dispatchEvent(new MouseEvent('mouseleave'));
    expect(pop().hidden).toBe(true);

    link.click();
    link.dispatchEvent(new MouseEvent('mouseleave'));
    expect(pop().hidden).toBe(false);
    expect(link.getAttribute('aria-expanded')).toBe('true');

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    expect(pop().hidden).toBe(true);
    expect(link.getAttribute('aria-expanded')).toBe('false');

    link.click();
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    expect(pop().hidden).toBe(true);
  });

  it('drops the pinned key map listeners when the hint is closed', () => {
    const add = vi.spyOn(document, 'addEventListener');
    const remove = vi.spyOn(document, 'removeEventListener');
    const el = mountFirstRunHint({ container: app, before: input, text, keyMapURL: '/rmud-keys-mac.svg', locale: 'ru', openHotkeySettings: vi.fn() })!;
    el.querySelector<HTMLButtonElement>('.first-run-hint__keymap')!.click();
    const added = add.mock.calls.filter(([type]) => type === 'keydown' || type === 'mousedown').map(([, fn]) => fn);
    expect(added).toHaveLength(2);
    el.querySelector<HTMLButtonElement>('.first-run-hint__close')!.click();
    const removed = remove.mock.calls.map(([, fn]) => fn);
    for (const fn of added) expect(removed).toContain(fn);
    add.mockRestore();
    remove.mockRestore();
    localStorage.removeItem(FIRST_RUN_HINT_DISMISSED_KEY);
  });

  it('says where to change or add hotkeys and links there', () => {
    const openHotkeySettings = vi.fn();
    const ru = mountFirstRunHint({ container: app, before: input, text, locale: 'ru', openHotkeySettings })!;
    expect(ru.textContent).toContain('изменить или добавить: Настройки → Горячие клавиши');
    ru.querySelector<HTMLButtonElement>('.first-run-hint__settings')!.click();
    expect(openHotkeySettings).toHaveBeenCalledTimes(1);
    ru.remove();
    const en = mountFirstRunHint({ container: app, before: input, text: 'Walk', locale: 'en', openHotkeySettings })!;
    expect(en.textContent).toContain('change or add: Settings → Hotkeys');
  });

  it('stays dismissed once closed', () => {
    const el = mountFirstRunHint({ container: app, before: input, text, locale: 'en', openHotkeySettings: vi.fn() })!;
    expect(el.querySelector('.first-run-hint__keymap')).toBeNull();
    el.querySelector<HTMLButtonElement>('.first-run-hint__close')!.click();
    expect(app.querySelector('.first-run-hint')).toBeNull();
    expect(localStorage.getItem(FIRST_RUN_HINT_DISMISSED_KEY)).toBe('1');
    expect(mountFirstRunHint({ container: app, before: input, text, locale: 'en', openHotkeySettings: vi.fn() })).toBeNull();
  });

  it('shows nothing without a hint', () => {
    expect(mountFirstRunHint({ container: app, before: input, text: '', locale: 'en', openHotkeySettings: vi.fn() })).toBeNull();
    expect(app.children.length).toBe(1);
  });
});
