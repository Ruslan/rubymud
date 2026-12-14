import type { Hotkey } from './types';

// JMC/Tortilla key names, lower case, and the names key presses are matched
// by. Mirror of LegacyKeys in go/internal/hotkeyname; both are checked against
// go/internal/hotkeyname/testdata/shortcuts.json.
export const LEGACY_KEY_NAMES: Readonly<Record<string, string>> = {
  num0: 'num_0', num1: 'num_1', num2: 'num_2', num3: 'num_3', num4: 'num_4',
  num5: 'num_5', num6: 'num_6', num7: 'num_7', num8: 'num_8', num9: 'num_9',
  add: 'num_+', min: 'num_-', mul: 'num_*', div: 'num_/',
  pgup: 'pageup', pgdn: 'pagedown',
  ins: 'insert', del: 'delete',
  esc: 'escape', back: 'backspace', return: 'enter',
};

// The order eventToShortcut writes modifiers in.
export const MODIFIER_ORDER: readonly string[] = ['ctrl', 'alt', 'command', 'shift'];

// Other spellings of a modifier. Mirror of ModifierAliases in Go.
export const MODIFIER_ALIASES: Readonly<Record<string, string>> = {
  cmd: 'command', meta: 'command', control: 'ctrl', option: 'alt',
};

// normalizeShortcut is the one canonical spelling of a shortcut, used wherever
// shortcuts are compared: lower case, modifiers in MODIFIER_ORDER, the key
// last, JMC key names (NUM8, ADD, PGUP...) replaced by the browser's
// (num_8, num_+, pageup...). Mirror of hotkeyname.Canonical in Go.
export function normalizeShortcut(shortcut: string): string {
  const raw = shortcut.split('+');
  let parts = raw.map((part) => part.trim().toLowerCase());
  const n = parts.length;
  let key: string;
  let mods: string[];
  if (n >= 2 && parts[n - 1] === '' && parts[n - 2] === '') {
    // "+" or "ctrl++": the key is the plus sign itself.
    key = '+';
    mods = parts.slice(0, n - 2);
  } else if (n >= 2 && parts[n - 1] === '' && parts[n - 2] === 'num_') {
    key = 'num_+';
    mods = parts.slice(0, n - 2);
  } else if (raw[n - 1] !== '' && raw[n - 1]!.trim() === '') {
    // "ctrl+ ": the space bar as older captures wrote it.
    key = 'space';
    mods = parts.slice(0, n - 1);
  } else {
    parts = parts.filter(Boolean);
    if (parts.length === 0) return '';
    key = parts[parts.length - 1]!;
    mods = parts.slice(0, -1);
  }
  key = LEGACY_KEY_NAMES[key] ?? key;
  // Each modifier spelled canonically, once.
  mods = [...new Set(mods.filter(Boolean).map((mod) => MODIFIER_ALIASES[mod] ?? mod))];
  const rank = (mod: string) => {
    const i = MODIFIER_ORDER.indexOf(mod);
    return i < 0 ? MODIFIER_ORDER.length : i;
  };
  mods.sort((a, b) => rank(a) - rank(b));
  return [...mods, key].join('+');
}

export type ShortcutEvent = Pick<KeyboardEvent, 'key' | 'code' | 'ctrlKey' | 'altKey' | 'shiftKey' | 'metaKey'> & { location?: number };

export function eventToShortcut(event: ShortcutEvent): string {
  return withModifiers(event, normalizeEventKey(event));
}

function withModifiers(event: ShortcutEvent, key: string): string {
  if (!key) return '';
  const parts = [];
  if (event.ctrlKey) parts.push('ctrl');
  if (event.altKey) parts.push('alt');
  if (event.metaKey) parts.push('command');
  if (event.shiftKey) parts.push('shift');
  parts.push(key);
  return parts.join('+');
}

// Each hotkey list is indexed by canonical shortcut once, the first row of a
// shortcut winning, so a key press does not canonicalise every stored row.
// The lists are replaced, never changed in place, when hotkeys reload.
const hotkeyIndexes = new WeakMap<Hotkey[], Map<string, Hotkey>>();

function hotkeyIndex(items: Hotkey[]): Map<string, Hotkey> {
  let index = hotkeyIndexes.get(items);
  if (!index) {
    index = new Map();
    for (const item of items) {
      const shortcut = normalizeShortcut(item.shortcut || '');
      if (shortcut && !index.has(shortcut)) index.set(shortcut, item);
    }
    hotkeyIndexes.set(items, index);
  }
  return index;
}

// What the numpad keys act as with NumLock off.
const NUMPAD_NAVIGATION_KEYS = new Set(['up', 'down', 'left', 'right', 'home', 'end', 'pageup', 'pagedown', 'insert', 'delete']);

// matchHotkey finds the hotkey a key press fires. A numpad key is matched by
// its numpad name first (num_8, as JMC's NUM8). With NumLock off it then
// falls back to the navigation key it acts as (up, home, pageup...), so rows
// captured or written under those names keep working.
export function matchHotkey(event: KeyboardEvent, items: Hotkey[]): Hotkey | undefined {
  const shortcut = normalizeShortcut(eventToShortcut(event));
  if (!shortcut) return undefined;
  const index = hotkeyIndex(items);
  const hit = index.get(shortcut);
  if (hit || !isNumpadEvent(event)) return hit;
  const key = (event.key || '').toLowerCase();
  const navigation = NAMED_KEYS[key] ?? key;
  if (!NUMPAD_NAVIGATION_KEYS.has(navigation)) return undefined;
  return index.get(normalizeShortcut(withModifiers(event, navigation)));
}

const NUMPAD_CODES: Readonly<Record<string, string>> = {
  add: 'num_+', subtract: 'num_-', multiply: 'num_*', divide: 'num_/', decimal: 'num_.', enter: 'enter',
};

// What a numpad key reports in `key` when the browser gives no `code`, with
// NumLock on (digits, operators) or off (navigation names).
const NUMPAD_KEYS: Readonly<Record<string, string>> = {
  '+': 'num_+', '-': 'num_-', '*': 'num_*', '/': 'num_/', '.': 'num_.', ',': 'num_.', enter: 'enter',
  insert: 'num_0', end: 'num_1', arrowdown: 'num_2', pagedown: 'num_3', arrowleft: 'num_4',
  clear: 'num_5', arrowright: 'num_6', home: 'num_7', arrowup: 'num_8', pageup: 'num_9', delete: 'num_.',
};

const NAMED_KEYS: Readonly<Record<string, string>> = {
  arrowup: 'up', arrowdown: 'down', arrowleft: 'left', arrowright: 'right',
  ' ': 'space', spacebar: 'space', esc: 'escape', del: 'delete',
};

const DOM_KEY_LOCATION_NUMPAD = 3;

// isNumpadEvent: the key press came from the numpad, by its `code`, or by its
// numpad `location` when the browser sends no code or a Digit code (a laptop's
// Fn-numpad). Not the Mac numpad's Clear key, whose code is NumLock.
function isNumpadEvent(event: ShortcutEvent): boolean {
  const code = event.code || '';
  if (code.startsWith('Numpad')) return true;
  return event.location === DOM_KEY_LOCATION_NUMPAD && (code === '' || /^Digit[0-9]$/.test(code));
}

// normalizeEventKey names the key of a key press. A numpad key is named by its
// physical position (`code`, else the numpad `location`), whatever NumLock
// says, as JMC's NUM8 is the key, not the character it types.
export function normalizeEventKey(event: ShortcutEvent): string {
  const key = (event.key || '').toLowerCase();
  const code = event.code || '';

  if (code.startsWith('Numpad')) {
    const suffix = code.slice('Numpad'.length).toLowerCase();
    if (/^[0-9]$/.test(suffix)) return `num_${suffix}`;
    const named = NUMPAD_CODES[suffix];
    if (named) return named;
  } else if (isNumpadEvent(event)) {
    if (/^[0-9]$/.test(key)) return `num_${key}`;
    const named = NUMPAD_KEYS[key];
    if (named) return named;
  }
  if (/^Key[A-Z]$/.test(code)) return code.slice(3).toLowerCase();
  if (/^Digit[0-9]$/.test(code)) return code.slice(5);
  if (/^f\d{1,2}$/.test(key)) return key;
  return NAMED_KEYS[key] ?? key;
}
