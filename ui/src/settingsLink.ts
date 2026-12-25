// Settings configures one session at a time (variables, history, the session a
// new map set is made active for). Opened from a game window it starts on that
// window's session: every opener passes it as ?session_id=, and the Settings
// page reads it back.

export function settingsURL(sessionID: number | null | undefined, tab = ''): string {
  const query = sessionID != null && Number.isSafeInteger(sessionID) && sessionID > 0 ? `?session_id=${sessionID}` : '';
  return `/settings${query}${tab ? `#${tab}` : ''}`;
}

// The session Settings starts on: the one named in the page's ?session_id= when
// it exists, otherwise the first.
export function initialSettingsSessionID(sessions: readonly { id: number }[], search: string): number | null {
  const raw = new URLSearchParams(search).get('session_id');
  const wanted = raw && /^\d+$/.test(raw) ? Number(raw) : null;
  return sessions.find((session) => session.id === wanted)?.id ?? sessions[0]?.id ?? null;
}
