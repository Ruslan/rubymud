import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

// ui/public/rmud-keys-mac.svg is shipped with the UI so the first-run hint can
// open it; docs/images/rmud-keys-mac.svg (shown in the Readme) is the source.
// Edit the docs file and copy it over.
describe('rmud key map asset', () => {
  it('is an exact copy of docs/images/rmud-keys-mac.svg', () => {
    const read = (path: string) => readFileSync(resolve(process.cwd(), path), 'utf8');
    expect(read('public/rmud-keys-mac.svg')).toBe(read('../docs/images/rmud-keys-mac.svg'));
  });
});
