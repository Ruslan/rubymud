// The desktop app's window (a Wails WebView) mishandles window.open and
// target=_blank: WebKit (macOS, Linux) ignores them, WebView2 (Windows) opens
// a bare popup window of its own. When the server says so in the boot data
// (window.APP_DESKTOP), new windows are asked of the server instead:
// POST /api/desktop/open opens RubyMUD pages in a native window and other
// pages and downloads in the system browser. In a browser nothing changes.

type BootWindow = Window & { APP_DESKTOP?: boolean; API_TOKEN?: string };

function desktopMode(): boolean {
  return (window as BootWindow).APP_DESKTOP === true;
}

// isDesktopApp reports whether this page runs in the desktop app's window.
export function isDesktopApp(): boolean {
  return desktopMode();
}

function requestOpen(url: string, target: 'window' | 'browser', name: string): void {
  void fetch('/api/desktop/open', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Session-Token': (window as BootWindow).API_TOKEN || '' },
    body: JSON.stringify({ url, name, target }),
  }).then(async (res) => {
    if (!res.ok) console.error(`could not open ${url}: ${await res.text()}`);
  }).catch((err) => console.error(`could not open ${url}`, err));
}

// openAppWindow opens a RubyMUD page (e.g. /settings) in the window called
// name, reusing and focusing it when it is already open.
export function openAppWindow(url: string, name: string): void {
  if (!desktopMode()) {
    window.open(url, name);
    return;
  }
  requestOpen(url, 'window', name);
}

// openInNewTab opens a URL that is not an app page, such as a download.
export function openInNewTab(url: string): void {
  if (!desktopMode()) {
    window.open(url, '_blank');
    return;
  }
  requestOpen(url, 'browser', '');
}

// installDesktopLinkRouting sends clicks on target=_blank links (game text
// links) to the system browser in the desktop app. A middle click
// (auxclick, button 1) on a target=_blank link goes there too; on any other
// link it is only cancelled: its default action is a new tab, and WebView2
// on Windows makes that a bare popup window of its own. It returns an
// uninstall function; in a browser it installs nothing.
export function installDesktopLinkRouting(doc: Document = document): () => void {
  if (!desktopMode()) return () => {};
  const linkOf = (event: MouseEvent, selector: string) => {
    const start = event.target instanceof Element ? event.target : null;
    const anchor = start?.closest<HTMLAnchorElement>(selector);
    return anchor && anchor.href ? anchor : null;
  };
  const onClick = (event: MouseEvent) => {
    if (event.defaultPrevented || event.button !== 0) return;
    const anchor = linkOf(event, 'a[target="_blank"]');
    if (!anchor) return;
    event.preventDefault();
    requestOpen(anchor.href, 'browser', '');
  };
  const onAuxClick = (event: MouseEvent) => {
    if (event.defaultPrevented || event.button !== 1) return;
    const anchor = linkOf(event, 'a[href]');
    if (!anchor) return;
    event.preventDefault();
    if (anchor.target === '_blank') requestOpen(anchor.href, 'browser', '');
  };
  doc.addEventListener('click', onClick, true);
  doc.addEventListener('auxclick', onAuxClick, true);
  return () => {
    doc.removeEventListener('click', onClick, true);
    doc.removeEventListener('auxclick', onAuxClick, true);
  };
}
