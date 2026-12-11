import { describe, expect, it } from 'vitest';
import { matchHotkey } from './hotkeys';
import type { Hotkey } from './types';
import preset from '../../go/internal/firstrun/presets/rmud.json';

// The keyboard events a Mac sends for the desktop rmud preset's hotkeys.
// fn+⇧+arrows arrive as Shift+PageUp/PageDown/Home/End (WebKit may report the
// physical arrow in `code`); ⌃I must stay "ctrl+i" even if a browser reports
// it as a Tab character, since `code` is KeyI.
const macEvents: Record<string, KeyboardEventInit[]> = {
  'shift+pageup': [{ key: 'PageUp', code: 'PageUp', shiftKey: true }, { key: 'PageUp', code: 'ArrowUp', shiftKey: true }],
  'shift+pagedown': [{ key: 'PageDown', code: 'PageDown', shiftKey: true }, { key: 'PageDown', code: 'ArrowDown', shiftKey: true }],
  'shift+home': [{ key: 'Home', code: 'Home', shiftKey: true }, { key: 'Home', code: 'ArrowLeft', shiftKey: true }],
  'shift+end': [{ key: 'End', code: 'End', shiftKey: true }, { key: 'End', code: 'ArrowRight', shiftKey: true }],
  'ctrl+o': [{ key: 'o', code: 'KeyO', ctrlKey: true }],
  'ctrl+l': [{ key: 'l', code: 'KeyL', ctrlKey: true }],
  'ctrl+i': [{ key: 'i', code: 'KeyI', ctrlKey: true }, { key: 'Tab', code: 'KeyI', ctrlKey: true }],
  'ctrl+p': [{ key: 'p', code: 'KeyP', ctrlKey: true }],
};

const hotkeys: Hotkey[] = preset.profiles[0]!.hotkeys.map((h) => ({ shortcut: h.shortcut, command: h.command }));

describe('rmud preset hotkeys on a Mac', () => {
  it('covers every preset hotkey', () => {
    expect(Object.keys(macEvents).sort()).toEqual(hotkeys.map((h) => h.shortcut).sort());
  });

  for (const [shortcut, events] of Object.entries(macEvents)) {
    for (const init of events) {
      it(`${shortcut} <- key=${init.key} code=${init.code}`, () => {
        const match = matchHotkey(new KeyboardEvent('keydown', init), hotkeys);
        expect(match?.shortcut).toBe(shortcut);
      });
    }
  }

  it('does not fire on plain keys the player types', () => {
    for (const init of [
      { key: 'Tab', code: 'Tab' }, { key: 'i', code: 'KeyI' }, { key: 'PageUp', code: 'PageUp' },
      { key: 'End', code: 'End' }, { key: 'ArrowUp', code: 'ArrowUp', shiftKey: true },
    ] as KeyboardEventInit[]) {
      expect(matchHotkey(new KeyboardEvent('keydown', init), hotkeys)).toBeUndefined();
    }
  });
});
