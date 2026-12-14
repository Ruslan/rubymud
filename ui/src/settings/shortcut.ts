import { eventToShortcut, normalizeEventKey, type ShortcutEvent } from '../hotkeys';

export type ShortcutKeyboardEvent = ShortcutEvent & { getModifierState?: (key: string) => boolean };

export function formatKeyboardShortcut(event: ShortcutKeyboardEvent): string {
  if (isBareModifier(event.key)) return '';
  return eventToShortcut(event);
}

const F_KEYS = new Set(['f1', 'f2', 'f3', 'f4', 'f5', 'f6', 'f7', 'f8', 'f9', 'f10', 'f11', 'f12']);
const ARROWS = new Set(['up', 'down', 'left', 'right']);
const PAGE_KEYS = new Set(['pageup', 'pagedown']);
// Ctrl/Cmd + these select, copy, paste, cut, undo and redo in a text field.
const EDITING_LETTERS = new Set(['a', 'c', 'v', 'x', 'z', 'y']);

// fieldShortcut is what a key press in the shortcut text field records, or ''
// for a key the field should type or act on as usual.
//
// `replacing` says the press would replace the whole text: the field is empty
// or all of it is selected.
//
//   - Numpad keys (NumLock on or off) and F1-F12 are always recorded.
//   - Arrows, PageUp/PageDown and Ctrl/Alt/Cmd combinations are recorded only
//     when replacing, so they still move the caret and edit a typed name.
//   - Never recorded: Ctrl/Cmd + A/C/V/X/Z/Y, Ctrl/Alt/Cmd + Backspace/Delete,
//     Shift+arrows, AltGr characters (Ctrl+Alt on some layouts), Enter and
//     Escape (they save and cancel an inline edit), and plain typing.
export function fieldShortcut(event: ShortcutKeyboardEvent, replacing: boolean): string {
  if (isBareModifier(event.key)) return '';
  if (event.getModifierState?.('AltGraph')) return '';
  const key = normalizeEventKey(event);
  if (!key || key === 'enter' || key === 'escape') return '';
  if (key.startsWith('num_') || F_KEYS.has(key)) return eventToShortcut(event);

  const command = event.ctrlKey || event.metaKey;
  const modified = command || event.altKey;
  if (command && !event.altKey && EDITING_LETTERS.has(key)) return '';
  if (modified && (key === 'backspace' || key === 'delete')) return '';
  if (event.shiftKey && ARROWS.has(key)) return '';

  if (replacing && (modified || ARROWS.has(key) || PAGE_KEYS.has(key))) return eventToShortcut(event);
  return '';
}

function isBareModifier(key: string): boolean {
  return key === 'Control' || key === 'Alt' || key === 'Shift' || key === 'Meta' || key === 'AltGraph';
}
