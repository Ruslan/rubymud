import { describe, expect, it } from 'vitest';
import { defaultLayout } from './defaultLayout';

function ids() {
  let n = 0;
  return (prefix: string) => `${prefix}-${++n}`;
}

describe('defaultLayout', () => {
  it('is a single game pane in the browser', () => {
    const layout = defaultLayout(false, ids());
    expect(layout.colSizes).toEqual([100]);
    expect(layout.columns.map((c) => c.panes.map((p) => p.buffer))).toEqual([['main']]);
  });

  it('puts the game on the left and a narrow map column on the right in the desktop app', () => {
    const layout = defaultLayout(true, ids());
    expect(layout.columns.map((c) => c.panes.map((p) => p.buffer))).toEqual([['main'], ['~map']]);
    const [game, map] = layout.colSizes;
    expect(game! + map!).toBe(100);
    expect(map).toBeGreaterThanOrEqual(28);
    expect(map).toBeLessThanOrEqual(32);
    const allIds = layout.columns.flatMap((c) => [c.id, ...c.panes.map((p) => p.id)]);
    expect(new Set(allIds).size).toBe(allIds.length);
  });
});
