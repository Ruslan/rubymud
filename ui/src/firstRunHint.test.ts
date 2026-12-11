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
    const openKeyMap = vi.fn();
    const el = mountFirstRunHint({ container: app, before: input, text, keyMapURL: '/rmud-keys-mac.svg', locale: 'ru', openKeyMap });
    expect(el).not.toBeNull();
    expect(el!.nextSibling).toBe(input);
    expect(el!.textContent).toContain(text);
    const link = el!.querySelector<HTMLButtonElement>('.first-run-hint__keymap')!;
    expect(link.textContent).toBe('схема клавиш');
    link.click();
    expect(openKeyMap).toHaveBeenCalledWith('/rmud-keys-mac.svg');
  });

  it('stays dismissed once closed', () => {
    const el = mountFirstRunHint({ container: app, before: input, text, locale: 'en', openKeyMap: vi.fn() })!;
    expect(el.querySelector('.first-run-hint__keymap')).toBeNull();
    el.querySelector<HTMLButtonElement>('.first-run-hint__close')!.click();
    expect(app.querySelector('.first-run-hint')).toBeNull();
    expect(localStorage.getItem(FIRST_RUN_HINT_DISMISSED_KEY)).toBe('1');
    expect(mountFirstRunHint({ container: app, before: input, text, locale: 'en', openKeyMap: vi.fn() })).toBeNull();
  });

  it('shows nothing without a hint', () => {
    expect(mountFirstRunHint({ container: app, before: input, text: '', locale: 'en', openKeyMap: vi.fn() })).toBeNull();
    expect(app.children.length).toBe(1);
  });
});
