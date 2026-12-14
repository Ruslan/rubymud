import { describe, expect, it } from 'vitest';
import { eventToShortcut, LEGACY_KEY_NAMES, matchHotkey, MODIFIER_ALIASES, MODIFIER_ORDER, normalizeShortcut } from './hotkeys';
import type { Hotkey } from './types';
import shared from '../../go/internal/hotkeyname/testdata/shortcuts.json';

// The same file checks the Go table (go/internal/hotkeyname), so the two
// canonicalisers cannot drift apart.
describe('shortcut canonicalisation shared with Go', () => {
  it('has the same legacy key table and modifier order as the fixture', () => {
    expect(LEGACY_KEY_NAMES).toEqual(shared.legacy_keys);
    expect(MODIFIER_ORDER).toEqual(shared.modifier_order);
    expect(MODIFIER_ALIASES).toEqual(shared.modifier_aliases);
  });

  for (const [input, output] of shared.cases as [string, string][]) {
    it(`${JSON.stringify(input)} -> ${JSON.stringify(output)}`, () => {
      expect(normalizeShortcut(input)).toBe(output);
      expect(normalizeShortcut(output)).toBe(output);
    });
  }
});

function press(init: KeyboardEventInit): KeyboardEvent {
  return new KeyboardEvent('keydown', init);
}

function bound(...shortcuts: string[]): Hotkey[] {
  return shortcuts.map((shortcut, i) => ({ shortcut, command: `cmd${i}` }));
}

describe('hotkeys imported with JMC key names fire without re-import', () => {
  it('a stored NUM8 fires on Numpad8', () => {
    expect(matchHotkey(press({ key: '8', code: 'Numpad8' }), bound('NUM8'))?.shortcut).toBe('NUM8');
  });

  it('every JMC numpad name fires on its key', () => {
    const keys: [string, KeyboardEventInit][] = [
      ['NUM0', { key: '0', code: 'Numpad0' }], ['NUM1', { key: '1', code: 'Numpad1' }],
      ['NUM5', { key: '5', code: 'Numpad5' }], ['NUM9', { key: '9', code: 'Numpad9' }],
      ['ADD', { key: '+', code: 'NumpadAdd' }], ['MIN', { key: '-', code: 'NumpadSubtract' }],
      ['MUL', { key: '*', code: 'NumpadMultiply' }], ['DIV', { key: '/', code: 'NumpadDivide' }],
    ];
    const items = bound(...keys.map(([name]) => name));
    for (const [name, init] of keys) {
      expect(matchHotkey(press(init), items)?.shortcut).toBe(name);
    }
  });

  it('modifier order and case do not matter', () => {
    const items = bound('SHIFT+CTRL+F1', 'alt+ctrl+PGDN', 'Shift+DEL');
    expect(matchHotkey(press({ key: 'F1', code: 'F1', ctrlKey: true, shiftKey: true }), items)?.shortcut).toBe('SHIFT+CTRL+F1');
    expect(matchHotkey(press({ key: 'PageDown', code: 'PageDown', ctrlKey: true, altKey: true }), items)?.shortcut).toBe('alt+ctrl+PGDN');
    expect(matchHotkey(press({ key: 'Delete', code: 'Delete', shiftKey: true }), items)?.shortcut).toBe('Shift+DEL');
  });

  it('ESC, BACK, RETURN, INS, PGUP, SPACE fire on their keys', () => {
    const items = bound('ESC', 'BACK', 'RETURN', 'INS', 'PGUP', 'ctrl+SPACE');
    expect(matchHotkey(press({ key: 'Escape', code: 'Escape' }), items)?.shortcut).toBe('ESC');
    expect(matchHotkey(press({ key: 'Backspace', code: 'Backspace' }), items)?.shortcut).toBe('BACK');
    expect(matchHotkey(press({ key: 'Enter', code: 'Enter' }), items)?.shortcut).toBe('RETURN');
    expect(matchHotkey(press({ key: 'Insert', code: 'Insert' }), items)?.shortcut).toBe('INS');
    expect(matchHotkey(press({ key: 'PageUp', code: 'PageUp' }), items)?.shortcut).toBe('PGUP');
    expect(matchHotkey(press({ key: ' ', code: 'Space', ctrlKey: true }), items)?.shortcut).toBe('ctrl+SPACE');
  });

  it('a top-row 8 does not fire NUM8', () => {
    expect(matchHotkey(press({ key: '8', code: 'Digit8' }), bound('NUM8'))).toBeUndefined();
  });
});

describe('the plus key', () => {
  it('ctrl++ is the plus key with ctrl, not ctrl alone', () => {
    expect(normalizeShortcut('ctrl++')).toBe('ctrl++');
    expect(normalizeShortcut('ctrl++')).not.toBe(normalizeShortcut('ctrl'));
  });

  it('num_+ and + stay apart', () => {
    expect(normalizeShortcut('num_+')).not.toBe(normalizeShortcut('+'));
    expect(normalizeShortcut('num_+')).not.toBe(normalizeShortcut('num_-'));
  });

  it('a stored shift++ fires on Shift+= that types +', () => {
    expect(matchHotkey(press({ key: '+', code: 'Equal', shiftKey: true }), bound('shift++'))?.shortcut).toBe('shift++');
  });
});

describe('numpad keys canonicalise by code, whatever NumLock says', () => {
  const numLockOff: [KeyboardEventInit, string][] = [
    [{ key: 'ArrowUp', code: 'Numpad8' }, 'num_8'],
    [{ key: 'ArrowDown', code: 'Numpad2' }, 'num_2'],
    [{ key: 'ArrowLeft', code: 'Numpad4' }, 'num_4'],
    [{ key: 'ArrowRight', code: 'Numpad6' }, 'num_6'],
    [{ key: 'Home', code: 'Numpad7' }, 'num_7'],
    [{ key: 'End', code: 'Numpad1' }, 'num_1'],
    [{ key: 'PageUp', code: 'Numpad9' }, 'num_9'],
    [{ key: 'PageDown', code: 'Numpad3' }, 'num_3'],
    [{ key: 'Insert', code: 'Numpad0' }, 'num_0'],
    [{ key: 'Clear', code: 'Numpad5' }, 'num_5'],
    [{ key: 'Delete', code: 'NumpadDecimal' }, 'num_.'],
  ];
  const numLockOn: [KeyboardEventInit, string][] = [
    [{ key: '8', code: 'Numpad8' }, 'num_8'],
    [{ key: '7', code: 'Numpad7' }, 'num_7'],
    [{ key: '3', code: 'Numpad3' }, 'num_3'],
    [{ key: '0', code: 'Numpad0' }, 'num_0'],
    [{ key: '.', code: 'NumpadDecimal' }, 'num_.'],
    [{ key: ',', code: 'NumpadDecimal' }, 'num_.'],
  ];
  for (const [init, want] of [...numLockOff, ...numLockOn]) {
    it(`key=${init.key} code=${init.code} -> ${want}`, () => {
      expect(eventToShortcut(press(init))).toBe(want);
    });
  }

  it('NumpadEnter stays enter', () => {
    expect(eventToShortcut(press({ key: 'Enter', code: 'NumpadEnter' }))).toBe('enter');
  });

  it('modifiers come along', () => {
    expect(eventToShortcut(press({ key: 'ArrowUp', code: 'Numpad8', shiftKey: true }))).toBe('shift+num_8');
    expect(eventToShortcut(press({ key: '8', code: 'Numpad8', ctrlKey: true, altKey: true }))).toBe('ctrl+alt+num_8');
  });

  it('the dedicated arrow and navigation keys keep their names', () => {
    expect(eventToShortcut(press({ key: 'ArrowUp', code: 'ArrowUp' }))).toBe('up');
    expect(eventToShortcut(press({ key: 'Home', code: 'Home' }))).toBe('home');
    expect(eventToShortcut(press({ key: 'PageDown', code: 'PageDown' }))).toBe('pagedown');
    expect(eventToShortcut(press({ key: 'Delete', code: 'Delete' }))).toBe('delete');
  });

  it('without a code, a numpad location still says which key it was', () => {
    const numpad = 3;
    expect(eventToShortcut(press({ key: '8', code: '', location: numpad }))).toBe('num_8');
    expect(eventToShortcut(press({ key: 'ArrowUp', code: '', location: numpad }))).toBe('num_8');
    expect(eventToShortcut(press({ key: 'Home', code: '', location: numpad }))).toBe('num_7');
    expect(eventToShortcut(press({ key: 'Delete', code: '', location: numpad }))).toBe('num_.');
    expect(eventToShortcut(press({ key: '+', code: '', location: numpad }))).toBe('num_+');
    expect(eventToShortcut(press({ key: 'Enter', code: '', location: numpad }))).toBe('enter');
  });

  it('a numpad location wins over a Digit code (a laptop Fn-numpad)', () => {
    expect(eventToShortcut(press({ key: '8', code: 'Digit8', location: 3 }))).toBe('num_8');
  });

  it('without a code or a numpad location the key name is used', () => {
    expect(eventToShortcut(press({ key: '8', code: '' }))).toBe('8');
    expect(eventToShortcut(press({ key: 'ArrowUp', code: '' }))).toBe('up');
    expect(eventToShortcut(press({ key: 'F5', code: '' }))).toBe('f5');
  });

  it('the space bar is "space"', () => {
    expect(eventToShortcut(press({ key: ' ', code: 'Space', ctrlKey: true }))).toBe('ctrl+space');
  });
});

// Rows captured or written before numpad keys were named by code: with NumLock
// off the numpad acts as the navigation keys, and bindings to those names must
// keep firing from it. A numpad name, when bound, wins.
describe('NumLock off: bindings to navigation names still fire from the numpad', () => {
  const numLockOff: [KeyboardEventInit, string, string][] = [
    [{ key: 'ArrowUp', code: 'Numpad8' }, 'up', 'NUM8'],
    [{ key: 'ArrowDown', code: 'Numpad2' }, 'down', 'NUM2'],
    [{ key: 'ArrowLeft', code: 'Numpad4' }, 'left', 'NUM4'],
    [{ key: 'ArrowRight', code: 'Numpad6' }, 'right', 'NUM6'],
    [{ key: 'Home', code: 'Numpad7' }, 'home', 'NUM7'],
    [{ key: 'End', code: 'Numpad1' }, 'end', 'NUM1'],
    [{ key: 'PageUp', code: 'Numpad9' }, 'pageup', 'NUM9'],
    [{ key: 'PageDown', code: 'Numpad3' }, 'pagedown', 'NUM3'],
    [{ key: 'Insert', code: 'Numpad0' }, 'insert', 'NUM0'],
    [{ key: 'Delete', code: 'NumpadDecimal' }, 'delete', 'num_.'],
    [{ key: 'ArrowUp', code: 'Numpad8', altKey: true }, 'alt+up', 'alt+NUM8'],
    [{ key: 'PageUp', code: 'Numpad9', ctrlKey: true, shiftKey: true }, 'shift+ctrl+pageup', 'ctrl+shift+num_9'],
    [{ key: 'ArrowUp', code: '', location: 3 }, 'up', 'NUM8'],
  ];
  for (const [init, legacy, numpad] of numLockOff) {
    const mods = ['altKey', 'ctrlKey', 'shiftKey'].filter((m) => init[m as keyof KeyboardEventInit]).join(' ');
    const label = `key=${init.key} code=${init.code} ${mods}`;
    it(`${label}: a lone ${legacy} binding fires`, () => {
      expect(matchHotkey(press(init), bound(legacy))?.shortcut).toBe(legacy);
    });
    it(`${label}: ${numpad} wins over ${legacy}`, () => {
      expect(matchHotkey(press(init), bound(legacy, numpad))?.shortcut).toBe(numpad);
      expect(matchHotkey(press(init), bound(numpad, legacy))?.shortcut).toBe(numpad);
    });
  }

  it('the fallback keeps the modifiers: plain up does not fire on Alt+Numpad8', () => {
    expect(matchHotkey(press({ key: 'ArrowUp', code: 'Numpad8', altKey: true }), bound('up'))).toBeUndefined();
  });

  it('NumLock on: Numpad8 types 8 and does not fire up', () => {
    expect(matchHotkey(press({ key: '8', code: 'Numpad8' }), bound('up'))).toBeUndefined();
  });

  it('the dedicated arrow keys never fire a numpad binding', () => {
    expect(matchHotkey(press({ key: 'ArrowUp', code: 'ArrowUp' }), bound('NUM8'))).toBeUndefined();
    expect(matchHotkey(press({ key: 'ArrowUp', code: 'ArrowUp' }), bound('NUM8', 'up'))?.shortcut).toBe('up');
  });

  it('the first row of a shortcut wins, however it is spelled', () => {
    const items = bound('NUM8', 'num_8');
    expect(matchHotkey(press({ key: '8', code: 'Numpad8' }), items)).toBe(items[0]);
  });

  it('a reloaded list is matched afresh', () => {
    expect(matchHotkey(press({ key: '8', code: 'Numpad8' }), bound('NUM7'))).toBeUndefined();
    expect(matchHotkey(press({ key: '8', code: 'Numpad8' }), bound('NUM8'))?.shortcut).toBe('NUM8');
  });
});

describe('the Mac numpad Clear key', () => {
  it('is not num_5: its code is NumLock', () => {
    expect(eventToShortcut(press({ key: 'Clear', code: 'NumLock', location: 3 }))).toBe('clear');
    expect(matchHotkey(press({ key: 'Clear', code: 'NumLock', location: 3 }), bound('NUM5'))).toBeUndefined();
  });
});
