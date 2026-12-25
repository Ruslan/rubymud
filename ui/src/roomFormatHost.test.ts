import { describe, expect, it } from 'vitest';

import { formatForHost, normalizeHost } from './roomFormatHost';

const formats = [
  { ref: 'builtin:rmud' },
  { ref: 'builtin:diku-en', hosts: null },
  { ref: 'builtin:alter-aeon', hosts: ['alteraeon.com'] },
];

describe('formatForHost', () => {
  it('picks alter-aeon for alteraeon.com in any case, with or without www.', () => {
    for (const host of ['alteraeon.com', 'AlterAeon.COM', ' www.alteraeon.com ', 'WWW.AlterAeon.com.']) {
      expect(formatForHost(host, formats)).toBe('builtin:alter-aeon');
    }
  });

  it('leaves rmud.org and unknown hosts without a mapping', () => {
    for (const host of ['rmud.org', 'www.rmud.org', 'example.invalid', 'mud.alteraeon.com', 'notalteraeon.com', '']) {
      expect(formatForHost(host, formats)).toBeUndefined();
    }
  });

  it('normalizes like mapref.NormalizeHost', () => {
    expect(normalizeHost('  WWW.Example.Invalid. ')).toBe('example.invalid');
    expect(normalizeHost('wwwexample.invalid')).toBe('wwwexample.invalid');
  });
});
