import { describe, expect, it, vi } from 'vitest';

import { applyAppLanguageMessage } from './liveLocale';

describe('live application language messages', () => {
  it('updates the boot locale and active renderer for a supported locale only', () => {
    window.APP_LANGUAGE = 'en';
    const renderer = { setLocale: vi.fn(() => 'ru' as const) };
    expect(applyAppLanguageMessage({ type: 'app_language_changed', app_language: 'ru' }, renderer)).toBe(true);
    expect(window.APP_LANGUAGE).toBe('ru');
    expect(renderer.setLocale).toHaveBeenCalledWith('ru');

    renderer.setLocale.mockClear();
    expect(applyAppLanguageMessage({ type: 'app_language_changed', app_language: 'xx' }, renderer)).toBe(false);
    expect(window.APP_LANGUAGE).toBe('ru');
    expect(renderer.setLocale).not.toHaveBeenCalled();
  });
});
