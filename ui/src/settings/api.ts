import type { LanguageSetting, Locale } from '../i18n';
import type { HistoryListResponse, LogEntry, MapperProfile, MapperSpec, PatternPreview, PatternSyntax } from './types';

export type ProfileRuleDomain = 'aliases' | 'triggers' | 'subs' | 'highlights' | 'hotkeys' | 'declared_variables';

export type AppSettings = {
  api_token: string;
  allow_exec_command: boolean;
  allow_webfetch_command: boolean;
  /** The stored choice; auto follows the system. */
  language: LanguageSetting;
  /** What `language` resolves to now (the page's locale). */
  language_effective?: Locale;
  /** What auto resolves to on this machine. */
  language_system?: Locale;
  check_updates: boolean;
};

export type MutableAppSettingKey = 'allow_exec_command' | 'allow_webfetch_command' | 'language' | 'check_updates';

// The new-version check (go/internal/updatecheck).
export type UpdateStatus = {
  enabled: boolean;
  current_version: string;
  development_build: boolean;
  latest_version?: string;
  release_url?: string;
  checked_at?: string;
  update_available: boolean;
  dismissed: boolean;
  last_check_failed: boolean;
};

export type MCPSettings = {
  enabled: boolean;
  requested_enabled: boolean;
  effective_enabled: boolean;
  token_configured: boolean;
  externally_managed: boolean;
  externally_managed_reason?: string;
  enabled_externally_managed: boolean;
  token_externally_managed: boolean;
  listener_exposure: 'loopback' | 'network';
};

export type MCPSettingsWriteResponse = MCPSettings & { token?: string };

export type WebAuthSettings = {
  enabled: boolean;
  requested_enabled: boolean;
  effective_enabled: boolean;
  username: string;
  credential_configured: boolean;
  externally_managed: boolean;
  externally_managed_reason?: string;
  current_listener: string;
  current_exposure: 'loopback' | 'network';
  configured_listener: string;
  configured_exposure: 'loopback' | 'network';
  listener_externally_managed: boolean;
  restart_required: boolean;
  // Desktop app: local-only, Web Access cannot be changed (reason is localized).
  desktop_mode?: boolean;
  desktop_mode_reason?: string;
};

export type WebAuthSettingsUpdate = {
  enabled: boolean;
  username?: string;
  password?: string;
  listen_addr?: string;
};

function apiToken(): string {
  // @ts-ignore injected by settings.html
  return window.API_TOKEN || '';
}

export function apiHeaders(json = false): Record<string, string> {
  const headers: Record<string, string> = { 'X-Session-Token': apiToken() };
  if (json) headers['Content-Type'] = 'application/json';
  return headers;
}

export function setAPIToken(token: string) {
  // @ts-ignore injected by settings.html
  window.API_TOKEN = token;
}

export async function getJSON<T = any>(url: string): Promise<T> {
  const res = await fetch(url, { headers: apiHeaders() });
  return await res.json();
}

function postJSON(url: string, body: any): Promise<Response> {
  return fetch(url, { method: 'POST', headers: apiHeaders(true), body: JSON.stringify(body) });
}

function putJSON(url: string, body: any): Promise<Response> {
  return fetch(url, { method: 'PUT', headers: apiHeaders(true), body: JSON.stringify(body) });
}

function postNoBody(url: string): Promise<Response> {
  return fetch(url, { method: 'POST', headers: apiHeaders() });
}

function deleteNoBody(url: string): Promise<Response> {
  return fetch(url, { method: 'DELETE', headers: apiHeaders() });
}

export const fetchSessions = () => getJSON('/api/sessions');
export const fetchProfiles = () => getJSON('/api/profiles');
export async function fetchColors() {
  const res = await fetch('/api/colors', { headers: apiHeaders() });
  if (!res.ok) return [];
  return await res.json();
}
export const fetchAppSettings = () => getJSON<AppSettings>('/api/app/settings');

export interface PatternPreviewBody {
  syntax: PatternSyntax;
  pattern: string;
  sample?: string;
  replacement?: string;
  is_gag?: boolean;
  session_id?: number | undefined;
}

// What a pattern compiles to (and, with a sample, what a substitution makes
// of it), through the server's own matcher.
export async function previewPatternRequest(body: PatternPreviewBody): Promise<PatternPreview> {
  const res = await postJSON('/api/patterns/preview', body);
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}
export function saveAppSettingRequest<K extends MutableAppSettingKey>(key: K, value: AppSettings[K]) {
  return putJSON('/api/app/settings', { [key]: value });
}
export const fetchUpdateStatus = () => getJSON<UpdateStatus>('/api/app/update');
/** Check now; onlyIfDue asks only when the daily check is due (just turned on). */
export const checkForUpdateRequest = (onlyIfDue = false) => postJSON('/api/app/update/check', { only_if_due: onlyIfDue });
export const fetchMCPSettings = () => getJSON<MCPSettings>('/api/mcp/settings');
export const saveMCPSettingsRequest = (enabled: boolean) => fetch('/api/mcp/settings', { method: 'PATCH', headers: apiHeaders(true), body: JSON.stringify({ enabled }) });
export const rotateMCPTokenRequest = () => postNoBody('/api/mcp/settings/token');
export const fetchWebAuthSettings = () => getJSON<WebAuthSettings>('/api/web-auth/settings');
export const saveWebAuthSettingsRequest = (settings: WebAuthSettingsUpdate) => fetch('/api/web-auth/settings', { method: 'PATCH', headers: apiHeaders(true), body: JSON.stringify(settings) });
export const fetchProfileFiles = () => getJSON('/api/profiles/files');
export const fetchSessionProfiles = (sessionID: number) => getJSON(`/api/sessions/${sessionID}/profiles`);
export const fetchSessionVariables = (sessionID: number) => getJSON(`/api/sessions/${sessionID}/variables`);
export type FetchSessionHistoryOptions = { kind?: string; query?: string; beforeID?: number | null; limit?: number };
export function fetchSessionHistory(sessionID: number, options: FetchSessionHistoryOptions = {}) {
  const params = new URLSearchParams();
  params.set('limit', String(options.limit ?? 100));
  if (options.kind) params.set('kind', options.kind);
  if (options.query) params.set('q', options.query);
  if (options.beforeID) params.set('before_id', String(options.beforeID));
  return getJSON<HistoryListResponse>(`/api/sessions/${sessionID}/history?${params}`);
}
export const fetchProfileTimers = (profileID: number) => getJSON(`/api/profiles/${profileID}/timers`);

export function profileEndpoint(domain: string): string {
  return domain === 'declared_variables' ? 'variables' : domain;
}

export function fetchProfileDomain(profileID: number, domain: string) {
  return getJSON(`/api/profiles/${profileID}/${profileEndpoint(domain)}`);
}

export function saveItemRequest(domain: string, item: any, context: { selectedSessionID: number | null; selectedProfileID: number | null; variableKey: string; variableValue: string }) {
  const isUpdate = domain !== 'variables' && !!item.id;
  let url = `/api/${domain}`;

  if (domain === 'variables' && context.selectedSessionID) {
    url = `/api/sessions/${context.selectedSessionID}/variables`;
  } else if (['aliases', 'triggers', 'subs', 'highlights', 'hotkeys', 'declared_variables'].includes(domain) && context.selectedProfileID) {
    url = `/api/profiles/${context.selectedProfileID}/${profileEndpoint(domain)}`;
    if (isUpdate) url += `/${item.id}`;
  } else if (domain === 'sessions' && isUpdate) {
    url += `/${item.id}`;
  } else if (domain === 'profiles' && isUpdate) {
    url += `/${item.id}`;
  }

  const method = isUpdate ? 'PUT' : 'POST';
  const body = domain === 'variables' ? { key: context.variableKey, value: context.variableValue } : item;
  return fetch(url, { method, headers: apiHeaders(true), body: JSON.stringify(body) });
}

export function deleteItemRequest(domain: string, id: string | number, context: { selectedSessionID: number | null; selectedProfileID: number | null }) {
  let url = `/api/${domain}/${id}`;
  if (domain === 'variables' && context.selectedSessionID) {
    url = `/api/sessions/${context.selectedSessionID}/variables/${encodeURIComponent(String(id))}`;
  } else if (domain === 'history' && context.selectedSessionID) {
    url = `/api/sessions/${context.selectedSessionID}/history/${id}`;
  } else if (['aliases', 'triggers', 'subs', 'highlights', 'hotkeys', 'declared_variables'].includes(domain) && context.selectedProfileID) {
    url = `/api/profiles/${context.selectedProfileID}/${profileEndpoint(domain)}/${id}`;
  }
  return deleteNoBody(url);
}

export const saveRuntimeVariable = (sessionID: number, key: string, value: string) => postJSON(`/api/sessions/${sessionID}/variables`, { key, value });
export const saveProfileRule = (profileID: number, domain: string, id: number, draft: any) => putJSON(`/api/profiles/${profileID}/${profileEndpoint(domain)}/${id}`, draft);
export const saveProfile = (profileID: number, draft: any) => putJSON(`/api/profiles/${profileID}`, draft);
export const saveSession = (sessionID: number, draft: any) => putJSON(`/api/sessions/${sessionID}`, draft);

// Mapper API types: global map sets and this session's active set.
export type MapSet = {
  id: number;
  name: string;
  source_archive: string;
  imported_at: string | null;
  zone_count: number;
  room_count: number;
  seam_count: number;
  note: string;
  editable: boolean;
  forked_from_id: number | null;
};

export type MapImportConflict = {
  kind: string;
  zone?: string;
  x: number;
  y: number;
  l: number;
  source?: string;
  other_source?: string;
};

// A .mm2 file the import skipped: empty_zone (no rooms), duplicate_zone or
// identical_zone (another file of the same zone, source, was imported).
export type MapImportWarning = {
  kind: string;
  zone?: string;
  source?: string;
  rooms?: number;
  other_source?: string;
  other_rooms?: number;
};

export type MapImportSummary = {
  id: number;
  name: string;
  zone_count: number;
  room_count: number;
  seam_count: number;
  unresolved: string[];
  conflicts: MapImportConflict[];
  conflicts_truncated?: boolean;
  warnings?: MapImportWarning[];
  warnings_truncated?: boolean;
  // Set when the import also made the set this session's active one.
  active_session_id?: number;
  // Set when that activation failed; the import itself was kept.
  activation_error?: string;
  activation_error_code?: string;
};

export type MapImportFailure = {
  error: string;
  conflicts: MapImportConflict[];
  conflicts_truncated?: boolean;
  // Files the import would have skipped had it gone ahead.
  warnings?: MapImportWarning[];
  warnings_truncated?: boolean;
};

export const fetchMapSets = () => getJSON<MapSet[]>('/api/map-sets');
// With a sessionID the server also makes the new set that session's active set.
export function importMapSet(file: File, sessionID: number | null = null): Promise<Response> {
  const body = new FormData();
  body.append('archive', file);
  if (sessionID != null) body.append('session_id', String(sessionID));
  return fetch('/api/map-sets/import', { method: 'POST', headers: apiHeaders(), body });
}
// A new EMPTY, editable map set; with a sessionID it also becomes that
// session's active set (the response then carries active_session_id or
// activation_error, as the import does).
export const createEmptyMapSet = (name: string, sessionID: number | null = null) =>
  postJSON('/api/map-sets', sessionID != null ? { name, session_id: sessionID } : { name });
export const deleteMapSet = (mapSetID: number) => deleteNoBody(`/api/map-sets/${mapSetID}`);
export const fetchActiveMapSet = (sessionID: number) =>
  getJSON<{ active_map_set_id: number | null }>(`/api/sessions/${sessionID}/active-map-set`);
export const saveActiveMapSet = (sessionID: number, mapSetID: number | null) =>
  postJSON(`/api/sessions/${sessionID}/active-map-set`, { map_set_id: mapSetID });

// Mapper ROOM FORMATS ("mapper profiles"). Distinct from /api/profiles above,
// which is the TinTin alias/trigger layering. The list always leads with the
// synthetic read-only builtin (id 0).
export const fetchMapperProfiles = () => getJSON<MapperProfile[]>('/api/mapper-profiles');
export const createMapperProfile = (name: string, spec: MapperSpec) =>
  postJSON('/api/mapper-profiles', { name, spec });
export const saveMapperProfile = (id: number, name: string, spec: MapperSpec) =>
  putJSON(`/api/mapper-profiles/${id}`, { name, spec });
export const deleteMapperProfile = (id: number) => deleteNoBody(`/api/mapper-profiles/${id}`);

// validateMapperProfile compile-checks a draft WITHOUT writing. mapper.Compile on
// the server is the single source of validation truth — the form shows whatever
// message comes back and never reimplements a rule.
export const validateMapperProfile = (name: string, spec: MapperSpec) =>
  postJSON('/api/mapper-profiles/validate', { name, spec });
export const replayMapperProfile = (name: string, spec: MapperSpec, sessionID: number, limit: number) =>
  postJSON('/api/mapper-profiles/replay', { name, spec, session_id: sessionID, limit });

// Per-session room format.
//
// `mapper_format` is the STORED reference — "" (= NULL = the default builtin),
// "builtin:<key>" or "db:<id>". It replaced the legacy `mapper_profile_id`, which
// could only name a DB row and so could not name a compiled-in detector at all;
// the old field is still returned (the row id, or null) purely so the list's row
// highlighting keeps working.
//
// `active_ref`/`active_name`/`error` describe what a LIVE session actually ended
// up parsing with, which differs from the stored reference exactly when the
// stored one could not be honoured — a deleted row, a detector this build does
// not carry, a spec that no longer compiles, or a Go detector that crashed.
export const fetchSessionMapperProfile = (sessionID: number) =>
  getJSON<{
    mapper_format: string;
    mapper_profile_id: number | null;
    live: boolean;
    active_ref: string;
    active_id: number | null;
    active_name: string;
    error: string;
  }>(`/api/sessions/${sessionID}/mapper-profile`);

// saveSessionMapperProfile assigns a room format by REFERENCE. Pass '' for the
// default builtin (stored as NULL).
export const saveSessionMapperProfile = (sessionID: number, ref: string) =>
  postJSON(`/api/sessions/${sessionID}/mapper-profile`, { format: ref });

export function toggleProfileRule(profileID: number, domain: 'aliases' | 'triggers' | 'subs' | 'highlights', item: any, enabled: boolean) {
  return putJSON(`/api/profiles/${profileID}/${domain}/${item.id}`, { ...item, enabled });
}

export function toggleProfileGroup(profileID: number, groupName: string, enabled: boolean) {
  return postJSON(`/api/profiles/${profileID}/groups/toggle`, { group_name: groupName, enabled });
}

export function saveProfileTimerRequest(profileID: number, timer: any) {
  return postJSON(`/api/profiles/${profileID}/timers`, {
    profile_id: profileID,
    name: timer.name,
    icon: timer.icon || '',
    cycle_ms: parseInt(String(timer.cycle_ms), 10) || 1000,
    repeat_mode: timer.repeat_mode || 'repeating'
  });
}

export const deleteProfileTimerRequest = (profileID: number, name: string) => deleteNoBody(`/api/profiles/${profileID}/timers/${encodeURIComponent(name)}`);

export function saveProfileTimerSubscriptionRequest(profileID: number, timerName: string, sub: any) {
  return postJSON(`/api/profiles/${profileID}/timers/${encodeURIComponent(timerName)}/subscriptions`, {
    profile_id: profileID,
    timer_name: timerName,
    second: parseInt(String(sub.second), 10) || 0,
    sort_order: sub.sort_order || 0,
    command: sub.command || '',
    is_removal: !!sub.is_removal,
    is_bulk: !!sub.is_bulk
  });
}

export const deleteProfileTimerSubscriptionRequest = (profileID: number, timerName: string, sub: any) =>
  deleteNoBody(`/api/profiles/${profileID}/timers/${encodeURIComponent(timerName)}/subscriptions/${sub.second}/${sub.sort_order}`);

export const sessionActionRequest = (action: 'connect' | 'disconnect', id: number) => postNoBody(`/api/sessions/${id}/${action}`);
export const addProfileToSessionRequest = (sessionID: number, profileID: number, orderIndex: number) => postJSON(`/api/sessions/${sessionID}/profiles`, { profile_id: profileID, order_index: orderIndex });
export const removeProfileFromSessionRequest = (sessionID: number, profileID: number) => deleteNoBody(`/api/sessions/${sessionID}/profiles/${profileID}`);
export const reorderSessionProfilesRequest = (sessionID: number, payload: Array<{ profile_id: number; order_index: number }>) => putJSON(`/api/sessions/${sessionID}/profiles/reorder`, payload);

export const exportProfileRequest = (profileID: number) => postNoBody(`/api/profiles/${profileID}/export`);
export const exportAllProfilesRequest = () => postNoBody('/api/profiles/export/all');
export const importAllProfilesRequest = () => fetch('/api/profiles/import/all', { method: 'POST', headers: apiHeaders() });
export const importProfileFromFileRequest = (filename: string, sessionID: number | null) => postJSON('/api/profiles/import', { filename, session_id: sessionID });

export function moveProfileRulesRequest(profileID: number, domain: string, item: any, swapWith: any) {
  const endpoint = profileEndpoint(domain);
  return Promise.all([
    putJSON(`/api/profiles/${profileID}/${endpoint}/${item.id}`, item),
    putJSON(`/api/profiles/${profileID}/${endpoint}/${swapWith.id}`, swapWith),
  ]);
}

export const rotateAPITokenRequest = () => postNoBody('/api/app/settings/rotate-api-token');

export function fetchLogsRequest(sessionID: number, from: string, to: string, page: number, limit: number) {
  const params = new URLSearchParams({ from, to, page: String(page), limit: String(limit) });
  return getJSON(`/api/sessions/${sessionID}/logs?${params}`);
}

function browserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || '';
  } catch {
    return '';
  }
}

function tzQuery(): string {
  const tz = browserTimezone();
  return tz ? `&tz=${encodeURIComponent(tz)}` : '';
}

export function searchLogsRequest(sessionID: number, query: string, beforeID: number | null) {
  const url = `/api/sessions/${sessionID}/logs/search?q=${encodeURIComponent(query)}` + (beforeID ? `&before_id=${beforeID}` : '') + tzQuery();
  return getJSON(url);
}

export const fetchLogContext = (sessionID: number, entryID: number) => getJSON<LogEntry[]>(`/api/sessions/${sessionID}/logs/${entryID}/context?before=20&after=20${tzQuery()}`);
export const fetchMoreLogContext = (sessionID: number, entryID: number, direction: 'above' | 'below') => {
  const query = direction === 'above' ? 'before=50&after=0' : 'before=0&after=50';
  return getJSON<LogEntry[]>(`/api/sessions/${sessionID}/logs/${entryID}/context?${query}${tzQuery()}`);
};

export function buildLogDownloadURL(sessionID: number, from: string, to: string): string {
  const params = new URLSearchParams({ from, to, token: apiToken() });
  const tz = browserTimezone();
  if (tz) params.set('tz', tz);
  return `/api/sessions/${sessionID}/logs/download?${params}`;
}

export interface LogExportHTMLOptions {
  from: string;
  to: string;
  commands: boolean;
  theme: string;
  title?: string;
  buffer?: string;
}

// buildLogExportHTMLURL builds the server-side streaming colored-HTML export URL
// (mirrors buildLogDownloadURL). The server streams a self-contained .html file.
export function buildLogExportHTMLURL(sessionID: number, opts: LogExportHTMLOptions): string {
  const params = new URLSearchParams({ token: apiToken() });
  if (opts.from) params.set('from', opts.from);
  if (opts.to) params.set('to', opts.to);
  params.set('commands', opts.commands ? '1' : '0');
  if (opts.theme) params.set('theme', opts.theme);
  if (opts.title) params.set('title', opts.title);
  if (opts.buffer) params.set('buffer', opts.buffer);
  const tz = browserTimezone();
  if (tz) params.set('tz', tz);
  return `/api/sessions/${sessionID}/logs/export-html?${params}`;
}
