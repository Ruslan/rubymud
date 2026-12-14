import { describe, expect, it } from 'vitest';
import { eventToShortcut } from '../hotkeys';
import { fieldShortcut, formatKeyboardShortcut, type ShortcutKeyboardEvent } from './shortcut';

function shortcut(event: ShortcutKeyboardEvent): string {
  return formatKeyboardShortcut(event);
}

describe('formatKeyboardShortcut', () => {
  it('uses runtime-compatible canonical shortcuts', () => {
    const event: ShortcutKeyboardEvent = { key: 'k', code: 'KeyK', ctrlKey: true, altKey: false, shiftKey: true, metaKey: false };
    expect(shortcut(event)).toBe('ctrl+shift+k');
    expect(shortcut(event)).toBe(eventToShortcut(event as KeyboardEvent));
  });

  it('maps arrow keys to runtime names', () => {
    expect(shortcut({ key: 'ArrowUp', code: 'ArrowUp', ctrlKey: false, altKey: true, shiftKey: false, metaKey: false })).toBe('alt+up');
  });

  it('maps Meta/Cmd to command', () => {
    expect(shortcut({ key: 'k', code: 'KeyK', ctrlKey: false, altKey: false, shiftKey: false, metaKey: true })).toBe('command+k');
  });

  it('maps numpad digits distinctly', () => {
    expect(shortcut({ key: '1', code: 'Numpad1', ctrlKey: false, altKey: false, shiftKey: false, metaKey: false })).toBe('num_1');
  });

  it('uses physical digit for shifted symbols', () => {
    expect(shortcut({ key: '!', code: 'Digit1', ctrlKey: false, altKey: false, shiftKey: true, metaKey: false })).toBe('shift+1');
  });

  it('maps physical Ctrl+R to ctrl+r in Russian layout', () => {
    expect(eventToShortcut({ key: 'к', code: 'KeyR', ctrlKey: true, altKey: false, shiftKey: false, metaKey: false } as KeyboardEvent)).toBe('ctrl+r');
  });

  it('ignores bare modifier-only presses', () => {
    expect(shortcut({ key: 'Shift', code: 'ShiftLeft', ctrlKey: false, altKey: false, shiftKey: true, metaKey: false })).toBe('');
  });
});

type Init = Partial<ShortcutKeyboardEvent> & { key: string; code: string; altGraph?: boolean };

function key(init: Init): ShortcutKeyboardEvent {
  const { altGraph, ...rest } = init;
  return {
    ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, ...rest,
    getModifierState: (name: string) => name === 'AltGraph' && altGraph === true,
  };
}

// Both field states: empty or all selected (replacing), and text with a caret.
const BOTH = [true, false];

describe('fieldShortcut: a key press in the shortcut text field', () => {
  it('always records numpad keys, NumLock on or off', () => {
    for (const replacing of BOTH) {
      expect(fieldShortcut(key({ key: '8', code: 'Numpad8' }), replacing)).toBe('num_8');
      expect(fieldShortcut(key({ key: 'ArrowUp', code: 'Numpad8' }), replacing)).toBe('num_8');
      expect(fieldShortcut(key({ key: 'Home', code: 'Numpad7' }), replacing)).toBe('num_7');
      expect(fieldShortcut(key({ key: 'Delete', code: 'NumpadDecimal' }), replacing)).toBe('num_.');
      expect(fieldShortcut(key({ key: '+', code: 'NumpadAdd' }), replacing)).toBe('num_+');
      expect(fieldShortcut(key({ key: '8', code: '', location: 3 }), replacing)).toBe('num_8');
      expect(fieldShortcut(key({ key: '8', code: 'Numpad8', ctrlKey: true }), replacing)).toBe('ctrl+num_8');
    }
  });

  it('always records F-keys', () => {
    for (const replacing of BOTH) {
      expect(fieldShortcut(key({ key: 'F1', code: 'F1' }), replacing)).toBe('f1');
      expect(fieldShortcut(key({ key: 'F12', code: 'F12', shiftKey: true }), replacing)).toBe('shift+f12');
    }
  });

  it('records arrows, PageUp/PageDown and Ctrl/Alt/Cmd combinations only when replacing the text', () => {
    const cases: [Init, string][] = [
      [{ key: 'ArrowLeft', code: 'ArrowLeft' }, 'left'],
      [{ key: 'ArrowUp', code: 'ArrowUp', altKey: true }, 'alt+up'],
      [{ key: 'PageDown', code: 'PageDown' }, 'pagedown'],
      [{ key: 'q', code: 'KeyQ', ctrlKey: true }, 'ctrl+q'],
      [{ key: 'й', code: 'KeyQ', ctrlKey: true }, 'ctrl+q'],
      [{ key: '1', code: 'Digit1', altKey: true }, 'alt+1'],
      [{ key: 'k', code: 'KeyK', metaKey: true }, 'command+k'],
      [{ key: 'Home', code: 'Home', ctrlKey: true }, 'ctrl+home'],
      [{ key: 'ArrowRight', code: 'ArrowRight', ctrlKey: true }, 'ctrl+right'],
    ];
    for (const [init, want] of cases) {
      expect(fieldShortcut(key(init), true), JSON.stringify(init)).toBe(want);
      expect(fieldShortcut(key(init), false), JSON.stringify(init)).toBe('');
    }
  });

  it('never records the text editing shortcuts', () => {
    const cases: Init[] = [];
    for (const letter of ['a', 'c', 'v', 'x', 'z', 'y']) {
      const code = `Key${letter.toUpperCase()}`;
      cases.push({ key: letter, code, ctrlKey: true }, { key: letter, code, metaKey: true });
    }
    cases.push(
      { key: 'Z', code: 'KeyZ', ctrlKey: true, shiftKey: true },
      { key: 'Backspace', code: 'Backspace', ctrlKey: true }, { key: 'Backspace', code: 'Backspace', altKey: true },
      { key: 'Backspace', code: 'Backspace', metaKey: true }, { key: 'Delete', code: 'Delete', ctrlKey: true },
      { key: 'ArrowLeft', code: 'ArrowLeft', shiftKey: true }, { key: 'ArrowRight', code: 'ArrowRight', shiftKey: true, ctrlKey: true },
      { key: 'ArrowUp', code: 'ArrowUp', shiftKey: true },
    );
    for (const init of cases) {
      for (const replacing of BOTH) expect(fieldShortcut(key(init), replacing), JSON.stringify(init)).toBe('');
    }
  });

  it('never records an AltGr character (Ctrl+Alt on German or Polish layouts)', () => {
    for (const replacing of BOTH) {
      expect(fieldShortcut(key({ key: '@', code: 'KeyQ', ctrlKey: true, altKey: true, altGraph: true }), replacing)).toBe('');
      expect(fieldShortcut(key({ key: 'ę', code: 'KeyE', ctrlKey: true, altKey: true, altGraph: true }), replacing)).toBe('');
      expect(fieldShortcut(key({ key: 'AltGraph', code: 'AltRight', altGraph: true }), replacing)).toBe('');
    }
    expect(fieldShortcut(key({ key: 'q', code: 'KeyQ', ctrlKey: true, altKey: true }), true)).toBe('ctrl+alt+q');
  });

  it('lets names be typed and edited by hand', () => {
    for (const init of [
      { key: 'a', code: 'KeyA' }, { key: 'A', code: 'KeyA', shiftKey: true }, { key: '8', code: 'Digit8' },
      { key: '_', code: 'Minus', shiftKey: true }, { key: '+', code: 'Equal', shiftKey: true },
      { key: 'Backspace', code: 'Backspace' }, { key: 'Tab', code: 'Tab' }, { key: ' ', code: 'Space' },
      { key: 'Home', code: 'Home' }, { key: 'End', code: 'End' }, { key: 'Delete', code: 'Delete' }, { key: 'Insert', code: 'Insert' },
      { key: 'Home', code: 'Home', shiftKey: true },
      { key: 'Shift', code: 'ShiftLeft', shiftKey: true }, { key: 'Control', code: 'ControlLeft', ctrlKey: true },
    ]) {
      for (const replacing of BOTH) expect(fieldShortcut(key(init), replacing), JSON.stringify(init)).toBe('');
    }
  });

  it('leaves Enter and Escape to save and cancel an inline edit', () => {
    for (const init of [
      { key: 'Enter', code: 'Enter' }, { key: 'Enter', code: 'NumpadEnter' }, { key: 'Enter', code: 'Enter', ctrlKey: true },
      { key: 'Escape', code: 'Escape' },
    ]) {
      for (const replacing of BOTH) expect(fieldShortcut(key(init), replacing), JSON.stringify(init)).toBe('');
    }
  });
});
