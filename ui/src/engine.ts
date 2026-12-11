// WebKit proper (the desktop app's WKWebView / WebKitGTK window, Safari)
// draws a native <select> that ignores our dark background, leaving light
// text on a white box. Pages mark it with .engine-webkit so main.css can
// restyle those selects there only; Blink (Chrome, Edge, which also say
// "AppleWebKit") and Firefox keep their current look.
export function markWebKitEngine(root: HTMLElement, userAgent: string): void {
  const webkit = /AppleWebKit\//.test(userAgent) && !/(Chrome|Chromium|CriOS|Edg|OPR)\//.test(userAgent);
  root.classList.toggle('engine-webkit', webkit);
}
