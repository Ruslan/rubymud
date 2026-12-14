import { eventToShortcut, normalizeEventKey, type ShortcutEvent } from '../hotkeys';

export type ShortcutKeyboardEvent = ShortcutEvent;

export function formatKeyboardShortcut(event: ShortcutKeyboardEvent): string {
  if (isBareModifier(event.key)) return '';
  return eventToShortcut(event);
}

// Keys that cannot be typed as part of a shortcut name, so a press in the
// shortcut text field records them instead.
const FIELD_CAPTURED_KEYS = new Set([
  'up', 'down', 'left', 'right', 'pageup', 'pagedown',
  'f1', 'f2', 'f3', 'f4', 'f5', 'f6', 'f7', 'f8', 'f9', 'f10', 'f11', 'f12',
]);

// fieldShortcut is what a key press in the shortcut text field records: the
// canonical shortcut of a numpad key (NumLock on or off), an F-key, an arrow,
// PageUp/PageDown or any Ctrl/Alt/Command combination. It is '' for a key the
// field should type or act on as usual: letters, digits, Backspace, Tab, the
// editing keys Home/End/Insert/Delete, and Enter and Escape, which save and
// cancel an inline edit.
export function fieldShortcut(event: ShortcutKeyboardEvent): string {
  if (isBareModifier(event.key)) return '';
  const key = normalizeEventKey(event);
  if (!key || key === 'enter' || key === 'escape') return '';
  const numpad = key.startsWith('num_');
  if (numpad || event.ctrlKey || event.altKey || event.metaKey || FIELD_CAPTURED_KEYS.has(key)) {
    return eventToShortcut(event);
  }
  return '';
}

function isBareModifier(key: string): boolean {
  return key === 'Control' || key === 'Alt' || key === 'Shift' || key === 'Meta';
}
