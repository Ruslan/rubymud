import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { installDesktopLinkRouting } from './desktopOpen';
import { applyUiLocale, setUiLocale } from './uiI18n';
import { createUpdateNotice, dismissUpdateRequest, displayVersion, parseUpdateRelease } from './updateNotice';

type BootWindow = Window & { APP_DESKTOP?: boolean; API_TOKEN?: string };

const release = { version: 'v0.3.1', url: 'https://github.com/Ruslan/rubymud/releases/tag/v0.3.1' };

function mountRow() {
  // The status row of index.html: timers, ticker, connection pill.
  document.body.innerHTML = `<div class="bottom-toolbar__meta"><div id="secondary-timers"></div><span id="ticker"></span><span id="connection-status"></span></div>`;
  return document.querySelector<HTMLElement>('.bottom-toolbar__meta')!;
}

function click(el: Element): MouseEvent {
  const event = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 });
  el.dispatchEvent(event);
  return event;
}

describe('parseUpdateRelease', () => {
  it('accepts only a release tag with its RubyMUD release page on github.com', () => {
    expect(parseUpdateRelease(release)).toEqual(release);
    expect(parseUpdateRelease({ version: '0.4.0', url: 'https://github.com/Ruslan/rubymud/releases/latest' })).not.toBeNull();
    for (const bad of [
      null, undefined, 'v0.3.1', {},
      { version: 'v0.3.1-rc.1', url: release.url },
      { version: '<b>1</b>', url: release.url },
      { version: 'v0.3.1', url: 'https://evil.example/Ruslan/rubymud/releases/tag/v0.3.1' },
      { version: 'v0.3.1', url: 'http://github.com/Ruslan/rubymud/releases/tag/v0.3.1' },
      { version: 'v0.3.1', url: 'javascript:alert(1)' },
      { version: 'v0.3.1', url: 'https://github.com/Ruslan/rubymud/releases/../../x' },
      { version: 'v0.3.1', url: 'https://github.com/Ruslan/rubymud/releases/tag/v1?x=1' },
      { version: 1, url: release.url },
    ]) {
      expect(parseUpdateRelease(bad), JSON.stringify(bad)).toBeNull();
    }
  });

  it('shows versions without the tag prefix', () => {
    expect(displayVersion('v0.3.1')).toBe('0.3.1');
    expect(displayVersion('1.0.0')).toBe('1.0.0');
  });
});

describe('update notice', () => {
  let fetchMock: ReturnType<typeof vi.fn>;
  let open: ReturnType<typeof vi.fn>;
  const cleanup: Array<() => void> = [];

  beforeEach(() => {
    fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    open = vi.fn();
    vi.stubGlobal('fetch', fetchMock);
    vi.stubGlobal('open', open);
    (window as BootWindow).API_TOKEN = 'tok';
  });

  afterEach(() => {
    while (cleanup.length) cleanup.pop()!();
    setUiLocale('en');
    delete (window as BootWindow).APP_DESKTOP;
    delete (window as BootWindow).API_TOKEN;
    document.body.innerHTML = '';
    vi.unstubAllGlobals();
  });

  it('is a pill first in the status row with a release link and ×, and nothing without a release', () => {
    const row = mountRow();
    const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss: vi.fn() });
    notice.set(null);
    expect(row.querySelector('.update-notice')).toBeNull();

    notice.set(release);
    const pill = row.firstElementChild!;
    expect(pill.className).toBe('update-notice');
    const link = pill.querySelector<HTMLAnchorElement>('a')!;
    expect(link.textContent).toBe('Version 0.3.1 is out — download');
    expect(link.href).toBe(release.url);
    expect(link.target).toBe('_blank');
    expect(link.rel).toBe('noopener noreferrer');
    expect(pill.querySelector('button')?.getAttribute('aria-label')).toBe('Hide this version');

    notice.set({ version: 'v0.3.2', url: 'https://github.com/Ruslan/rubymud/releases/tag/v0.3.2' });
    expect(row.querySelectorAll('.update-notice')).toHaveLength(1);
    expect(link.textContent).toBe('Version 0.3.2 is out — download');

    notice.set(null);
    expect(row.querySelector('.update-notice')).toBeNull();
  });

  it('stays hidden while suppressed (the first-run wizard) and keeps the release for later', () => {
    const row = mountRow();
    let wizard = true;
    const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss: vi.fn(), suppressed: () => wizard });
    notice.set(release);
    expect(row.querySelector('.update-notice')).toBeNull();
    notice.set({ version: 'v0.3.2', url: 'https://github.com/Ruslan/rubymud/releases/tag/v0.3.2' });
    expect(row.querySelector('.update-notice')).toBeNull();
    wizard = false;
    notice.refresh();
    expect(row.querySelector('.update-notice a')?.textContent).toBe('Version 0.3.2 is out — download');
  });

  it('follows a live language switch', () => {
    const row = mountRow();
    const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss: vi.fn() });
    notice.set(release);
    applyUiLocale(document, setUiLocale('ru'));
    notice.refresh();
    expect(row.querySelector('a')?.textContent).toBe('Вышла версия 0.3.1 — скачать');
    expect(row.querySelector('a')?.getAttribute('title')).toBe('Открыть страницу выпуска');
    expect(row.querySelector('button')?.getAttribute('title')).toBe('Скрыть эту версию');
  });

  it('× hides it at once and tells the server which version', async () => {
    const row = mountRow();
    const dismiss = dismissUpdateRequest((url, init) => fetch(url, init));
    const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss });
    notice.set(release);
    click(row.querySelector('.update-notice__close')!);
    expect(row.querySelector('.update-notice')).toBeNull();
    await Promise.resolve();
    expect(fetchMock).toHaveBeenCalledWith('/api/app/update/dismiss', expect.objectContaining({
      method: 'POST', body: JSON.stringify({ version: 'v0.3.1' }),
    }));
  });

  it('in a browser leaves the link to the browser (a new tab)', () => {
    const row = mountRow();
    const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss: vi.fn() });
    notice.set(release);
    const event = new MouseEvent('click', { bubbles: true, cancelable: true, button: 0 });
    const link = row.querySelector('a')!;
    // jsdom would try to navigate; only check that nothing intercepted it.
    let preventedBeforeUs: boolean | null = null;
    link.addEventListener('click', (e) => { preventedBeforeUs = e.defaultPrevented; e.preventDefault(); });
    link.dispatchEvent(event);
    expect(preventedBeforeUs).toBe(false);
    expect(fetchMock).not.toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
  });

  it('in the desktop app opens the release page in the system browser exactly once', () => {
    (window as BootWindow).APP_DESKTOP = true;
    for (const routed of [false, true]) {
      fetchMock.mockClear();
      if (routed) cleanup.push(installDesktopLinkRouting(document));
      const row = mountRow();
      const notice = createUpdateNotice({ container: row, before: row.firstChild, dismiss: vi.fn() });
      notice.set(release);
      const event = click(row.querySelector('a')!);
      expect(event.defaultPrevented).toBe(true);
      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(fetchMock.mock.calls[0]![0]).toBe('/api/desktop/open');
      expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual({ url: release.url, name: '', target: 'browser' });
    }
  });
});
