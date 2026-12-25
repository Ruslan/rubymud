import { describe, expect, it } from 'vitest';
import { initialSettingsSessionID, settingsURL } from './settingsLink';

describe('settingsURL', () => {
  it('carries the opening session and the tab', () => {
    expect(settingsURL(3)).toBe('/settings?session_id=3');
    expect(settingsURL(3, 'map_sets')).toBe('/settings?session_id=3#map_sets');
  });

  it('omits a missing or invalid session', () => {
    expect(settingsURL(undefined, 'hotkeys')).toBe('/settings#hotkeys');
    expect(settingsURL(null)).toBe('/settings');
    expect(settingsURL(Number.NaN)).toBe('/settings');
    expect(settingsURL(0)).toBe('/settings');
  });
});

describe('initialSettingsSessionID', () => {
  const sessions = [{ id: 1 }, { id: 3 }];

  it('picks the session named in the query', () => {
    expect(initialSettingsSessionID(sessions, '?session_id=3')).toBe(3);
    expect(initialSettingsSessionID(sessions, '?from=x&session_id=3&q=y')).toBe(3);
  });

  it('falls back to the first session', () => {
    expect(initialSettingsSessionID(sessions, '')).toBe(1);
    expect(initialSettingsSessionID(sessions, '?session_id=99')).toBe(1);
    expect(initialSettingsSessionID(sessions, '?session_id=3x')).toBe(1);
    expect(initialSettingsSessionID([], '?session_id=3')).toBeNull();
  });
});
