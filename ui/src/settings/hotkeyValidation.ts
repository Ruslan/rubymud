import { normalizeShortcut } from '../hotkeys';
import { settingsI18n, type SettingsI18n } from './settingsI18n';
import type { Hotkey } from './types';

export function duplicateHotkeyShortcutError(hotkeys: Hotkey[], candidate: Hotkey, ignoreID?: number, i18n: SettingsI18n = settingsI18n): string {
  const shortcut = normalizeShortcut(candidate.shortcut || '');
  if (!shortcut) return '';
  const duplicate = hotkeys.some((hotkey) => {
    if (ignoreID !== undefined && hotkey.id === ignoreID) return false;
    return normalizeShortcut(hotkey.shortcut || '') === shortcut;
  });
  return duplicate ? i18n.t('shortcutDuplicate') : '';
}
