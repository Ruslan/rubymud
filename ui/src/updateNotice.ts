// "A new version is out". The server asks GitHub for the latest release
// (go/internal/updatecheck, Settings → App → Check for updates) and passes a
// newer one to the page in its boot data (window.APP_UPDATE) and, while the
// page is open, in update_notice events. The notice is a slim pill at the
// start of the toolbar's status row, away from the first-run hint above the
// input and the first-connect bubble next to the status pill. Its link opens
// the release page (in the desktop app: the system browser); × hides that
// version on the server, so it stays hidden across reloads and restarts until
// a newer release comes out.

import { isDesktopApp, openInNewTab } from './desktopOpen';
import { bindUiText, uiI18n, type UiI18n } from './uiI18n';

export interface UpdateRelease {
  version: string;
  url: string;
}

declare global {
  interface Window { APP_UPDATE?: unknown }
}

// The server only ever sends these; anything else is ignored rather than
// turned into a link.
const releaseTag = /^v?\d{1,9}\.\d{1,9}\.\d{1,9}$/;
const releasePage = /^https:\/\/github\.com\/Ruslan\/rubymud\/releases\/[A-Za-z0-9._\-/]+$/;

export function parseUpdateRelease(value: unknown): UpdateRelease | null {
  if (!value || typeof value !== 'object') return null;
  const { version, url } = value as { version?: unknown; url?: unknown };
  if (typeof version !== 'string' || !releaseTag.test(version)) return null;
  if (typeof url !== 'string' || !releasePage.test(url) || url.includes('..')) return null;
  return { version, url };
}

/** v0.3.1 → 0.3.1, the way people say versions. */
export function displayVersion(tag: string): string {
  return tag.replace(/^v/, '');
}

export interface UpdateNoticeOptions {
  container: HTMLElement;
  before: Node | null;
  /** Remember on the server that the user hid this version. */
  dismiss: (version: string) => Promise<unknown> | void;
  i18n?: () => UiI18n;
  /**
   * While true nothing is shown, e.g. under the desktop first-run wizard,
   * whose backdrop the pill must not show through. The release is kept;
   * refresh() shows it once this turns false.
   */
  suppressed?: () => boolean;
}

export interface UpdateNotice {
  /** Show this release, or nothing (null). */
  set(release: UpdateRelease | null): void;
  /** Relabel after a live language switch. */
  refresh(): void;
}

export function createUpdateNotice(opts: UpdateNoticeOptions): UpdateNotice {
  const i18n = opts.i18n ?? uiI18n;
  let release: UpdateRelease | null = null;
  let el: HTMLElement | null = null;
  let link: HTMLAnchorElement | null = null;

  function build(): HTMLElement {
    const box = document.createElement('span');
    box.className = 'update-notice';
    box.setAttribute('role', 'status');

    // A real link, so a browser opens it like any other (new tab, no opener).
    // The desktop WebView mishandles target=_blank: send it to the system browser.
    link = document.createElement('a');
    link.className = 'update-notice__link';
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    bindUiText(link, { title: 'updateNoticeTitle' }, i18n());
    link.addEventListener('click', (event) => {
      // installDesktopLinkRouting may already have sent it (defaultPrevented).
      if (!release || !isDesktopApp() || event.defaultPrevented) return;
      event.preventDefault();
      openInNewTab(release.url);
    });

    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'update-notice__close';
    close.textContent = '×';
    bindUiText(close, { title: 'updateNoticeHide', ariaLabel: 'updateNoticeHide' }, i18n());
    close.addEventListener('click', () => {
      const version = release?.version;
      if (!version) return;
      release = null;
      render();
      void Promise.resolve(opts.dismiss(version)).catch((err) => console.error('could not hide the update notice', err));
    });

    box.append(link, close);
    opts.container.insertBefore(box, opts.before);
    return box;
  }

  function render() {
    if (!release || opts.suppressed?.()) {
      el?.remove();
      el = null;
      link = null;
      return;
    }
    if (!el) el = build();
    link!.href = release!.url;
    link!.textContent = i18n().t('updateNotice', { version: displayVersion(release.version) });
  }

  return {
    set(next) {
      release = next;
      render();
    },
    refresh() {
      render();
    },
  };
}

/** POST /api/app/update/dismiss for the main window's ×. */
export function dismissUpdateRequest(fetcher: (url: string, init: RequestInit) => Promise<Response>) {
  return async (version: string): Promise<void> => {
    const res = await fetcher('/api/app/update/dismiss', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ version }),
    });
    if (!res.ok) throw new Error(`dismiss ${version}: HTTP ${res.status}`);
  };
}
