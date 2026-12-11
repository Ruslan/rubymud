import { describe, expect, it } from 'vitest';
import { markWebKitEngine } from './engine';

const agents = {
  webkitgtk: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15',
  wkwebviewMac: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)',
  safari: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15',
  chrome: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
  edge: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0',
  firefox: 'Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0',
};

// WebKit (the desktop app's window, Safari) draws a native <select> that
// ignores our dark background; Chrome and Firefox keep their current look.
describe('markWebKitEngine', () => {
  for (const [name, ua] of Object.entries(agents)) {
    const webkit = ['webkitgtk', 'wkwebviewMac', 'safari'].includes(name);
    it(`${webkit ? 'marks' : 'leaves'} ${name}`, () => {
      const root = document.createElement('html');
      markWebKitEngine(root, ua);
      expect(root.classList.contains('engine-webkit')).toBe(webkit);
    });
  }
});
