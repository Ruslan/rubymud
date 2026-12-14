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

function key(init: Partial<ShortcutKeyboardEvent> & { key: string; code: string }): ShortcutKeyboardEvent {
  return { ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, ...init };
}

describe('fieldShortcut: a key press in the shortcut text field', () => {
  it('records numpad keys with NumLock on or off', () => {
    expect(fieldShortcut(key({ key: '8', code: 'Numpad8' }))).toBe('num_8');
    expect(fieldShortcut(key({ key: 'ArrowUp', code: 'Numpad8' }))).toBe('num_8');
    expect(fieldShortcut(key({ key: 'Home', code: 'Numpad7' }))).toBe('num_7');
    expect(fieldShortcut(key({ key: 'Delete', code: 'NumpadDecimal' }))).toBe('num_.');
    expect(fieldShortcut(key({ key: '+', code: 'NumpadAdd' }))).toBe('num_+');
    expect(fieldShortcut(key({ key: '8', code: '', location: 3 }))).toBe('num_8');
  });

  it('records F-keys, arrows, PageUp/PageDown and modifier combinations', () => {
    expect(fieldShortcut(key({ key: 'F1', code: 'F1' }))).toBe('f1');
    expect(fieldShortcut(key({ key: 'F12', code: 'F12', shiftKey: true }))).toBe('shift+f12');
    expect(fieldShortcut(key({ key: 'ArrowLeft', code: 'ArrowLeft' }))).toBe('left');
    expect(fieldShortcut(key({ key: 'PageDown', code: 'PageDown' }))).toBe('pagedown');
    expect(fieldShortcut(key({ key: 'q', code: 'KeyQ', ctrlKey: true }))).toBe('ctrl+q');
    expect(fieldShortcut(key({ key: 'й', code: 'KeyQ', ctrlKey: true }))).toBe('ctrl+q');
    expect(fieldShortcut(key({ key: '1', code: 'Digit1', altKey: true }))).toBe('alt+1');
    expect(fieldShortcut(key({ key: 'Home', code: 'Home', ctrlKey: true }))).toBe('ctrl+home');
  });

  it('lets names be typed and edited by hand', () => {
    for (const init of [
      { key: 'a', code: 'KeyA' }, { key: 'A', code: 'KeyA', shiftKey: true }, { key: '8', code: 'Digit8' },
      { key: '_', code: 'Minus', shiftKey: true }, { key: '+', code: 'Equal', shiftKey: true },
      { key: 'Backspace', code: 'Backspace' }, { key: 'Tab', code: 'Tab' }, { key: ' ', code: 'Space' },
      { key: 'Home', code: 'Home' }, { key: 'End', code: 'End' }, { key: 'Delete', code: 'Delete' }, { key: 'Insert', code: 'Insert' },
      { key: 'Shift', code: 'ShiftLeft', shiftKey: true }, { key: 'Control', code: 'ControlLeft', ctrlKey: true },
    ]) {
      expect(fieldShortcut(key(init)), JSON.stringify(init)).toBe('');
    }
  });

  it('leaves Enter and Escape to save and cancel an inline edit', () => {
    for (const init of [
      { key: 'Enter', code: 'Enter' }, { key: 'Enter', code: 'NumpadEnter' }, { key: 'Enter', code: 'Enter', ctrlKey: true },
      { key: 'Escape', code: 'Escape' },
    ]) {
      expect(fieldShortcut(key(init)), JSON.stringify(init)).toBe('');
    }
  });
});
