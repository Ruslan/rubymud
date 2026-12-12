import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { installDesktopLinkRouting, openAppWindow, openInNewTab } from './desktopOpen';

type BootWindow = Window & { APP_DESKTOP?: boolean; API_TOKEN?: string };

function clickLink(href: string, target = '_blank', type = 'click', button = 0): MouseEvent {
  const anchor = document.createElement('a');
  anchor.href = href;
  if (target) anchor.target = target;
  const inner = document.createElement('span');
  inner.textContent = href;
  anchor.appendChild(inner);
  document.body.appendChild(anchor);
  const event = new MouseEvent(type, { bubbles: true, cancelable: true, button });
  inner.dispatchEvent(event);
  anchor.remove();
  return event;
}

describe('desktopOpen', () => {
  let open: ReturnType<typeof vi.fn>;
  let fetchMock: ReturnType<typeof vi.fn>;
  const uninstall: Array<() => void> = [];

  beforeEach(() => {
    open = vi.fn();
    fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
    vi.stubGlobal('open', open);
    vi.stubGlobal('fetch', fetchMock);
    (window as BootWindow).API_TOKEN = 'tok';
  });

  afterEach(() => {
    while (uninstall.length) uninstall.pop()!();
    delete (window as BootWindow).APP_DESKTOP;
    delete (window as BootWindow).API_TOKEN;
    vi.unstubAllGlobals();
  });

  describe('in the browser', () => {
    it('keeps plain window.open for app pages and downloads', () => {
      openAppWindow('/settings', 'settings');
      openInNewTab('/api/sessions/1/logs/download?token=tok');
      expect(open.mock.calls).toEqual([
        ['/settings', 'settings'],
        ['/api/sessions/1/logs/download?token=tok', '_blank'],
      ]);
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it('leaves target=_blank links to the browser', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('https://example.com/');
      expect(event.defaultPrevented).toBe(false);
      const middle = clickLink('https://example.com/', '_blank', 'auxclick', 1);
      expect(middle.defaultPrevented).toBe(false);
      expect(fetchMock).not.toHaveBeenCalled();
    });
  });

  describe('in the desktop app', () => {
    beforeEach(() => {
      (window as BootWindow).APP_DESKTOP = true;
    });

    function openRequests() {
      return fetchMock.mock.calls.map(([url, init]) => {
        expect(url).toBe('/api/desktop/open');
        expect(init.method).toBe('POST');
        expect(init.headers['X-Session-Token']).toBe('tok');
        expect(init.headers['Content-Type']).toBe('application/json');
        return JSON.parse(init.body);
      });
    }

    it('asks the server for a named app window', () => {
      openAppWindow('/settings', 'settings');
      expect(open).not.toHaveBeenCalled();
      expect(openRequests()).toEqual([{ url: '/settings', name: 'settings', target: 'window' }]);
    });

    it('sends downloads to the system browser', () => {
      openInNewTab('/api/sessions/1/logs/export-html?token=tok');
      expect(open).not.toHaveBeenCalled();
      expect(openRequests()).toEqual([{ url: '/api/sessions/1/logs/export-html?token=tok', name: '', target: 'browser' }]);
    });

    it('routes target=_blank link clicks to the system browser', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('https://example.com/page?x=1');
      expect(event.defaultPrevented).toBe(true);
      expect(openRequests()).toEqual([{ url: 'https://example.com/page?x=1', name: '', target: 'browser' }]);
    });

    // WebView2 (Windows) opens a bare popup window of its own for a
    // middle-clicked link; the default action of auxclick is that popup.
    it('routes middle-clicked target=_blank links to the system browser', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('https://example.com/middle', '_blank', 'auxclick', 1);
      expect(event.defaultPrevented).toBe(true);
      expect(openRequests()).toEqual([{ url: 'https://example.com/middle', name: '', target: 'browser' }]);
    });

    it('opens no popup for a middle-clicked same-window link', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('#room_formats', '', 'auxclick', 1);
      expect(event.defaultPrevented).toBe(true);
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it('leaves other auxiliary buttons alone', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('https://example.com/', '_blank', 'auxclick', 2);
      expect(event.defaultPrevented).toBe(false);
      expect(fetchMock).not.toHaveBeenCalled();
    });

    it('leaves same-window links alone', () => {
      uninstall.push(installDesktopLinkRouting(document));
      const event = clickLink('#section', '');
      expect(event.defaultPrevented).toBe(false);
      expect(fetchMock).not.toHaveBeenCalled();
    });
  });
});
