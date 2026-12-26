<script lang="ts">
  import { onMount } from 'svelte';
  import './settings-section.css';
  import { inlineEditKeys } from './inline-edit-keys';
  import type { Profile, Session, SessionProfile } from './types';
  import {
    fetchMapSets,
    fetchActiveMapSet,
    saveActiveMapSet,
    fetchMapperProfiles,
    fetchSessionMapperProfile,
    saveSessionMapperProfile,
  } from './api';
  import { mapperProfileLabel, mapperProvenanceLabel, mapperProvenanceNote } from './mapperProfileForm';
  import { mapperProfileRef } from './types';
  import type { MapperProfile } from './types';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsMapperI18n } from './mapperI18n';
  import { createSettingsI18n } from './settingsI18n';

  export let formError = '';
  export let sessions: Session[] = [];
  export let sessionEditor: Partial<Session>;
  export let editingSessionID: number | null = null;
  export let editingSessionDraft: Partial<Session>;
  export let inlineSessionError = '';
  export let currentSession: Session | undefined;
  export let sessionProfiles: SessionProfile[] = [];
  export let profiles: Profile[] = [];
  export let sessionProfileToAddID: number | undefined;
  export let locale: Locale = readBootLocale();
  $: mapperI18n = createSettingsMapperI18n(locale);
  $: i18n = createSettingsI18n(locale);

  // status is a protocol value; only the two known states have a label.
  function sessionStatusLabel(status: string): string {
    if (status === 'connected') return i18n.t('sessionConnected');
    if (status === 'disconnected') return i18n.t('sessionDisconnected');
    return status;
  }

  export let addSession: () => void | Promise<void>;
  export let sessionAction: (action: 'connect' | 'disconnect', id: number) => void | Promise<void>;
  export let viewSession: (id: number) => void;
  export let startInlineSessionEdit: (session: Session) => void;
  export let deleteSession: (id: number) => void | Promise<void>;
  export let saveInlineSessionEdit: () => void | Promise<void>;
  export let cancelInlineSessionEdit: () => void;
  export let moveSessionProfile: (index: number, direction: -1 | 1) => void | Promise<void>;
  export let removeProfileFromSession: (profileID: number) => void | Promise<void>;
  export let addProfileToSession: (profileID: number) => void | Promise<void>;

  function detectBrowserTimezone(): string {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone || '';
    } catch {
      return '';
    }
  }

  const browserTimezone = detectBrowserTimezone();

  function supportedTimezones(): string[] {
    let zones: string[] = [];
    try {
      // @ts-ignore - supportedValuesOf is not yet in older TS lib defs
      if (typeof Intl.supportedValuesOf === 'function') {
        // @ts-ignore
        zones = Intl.supportedValuesOf('timeZone') as string[];
      }
    } catch {
      zones = [];
    }
    if (zones.length === 0) {
      zones = ['UTC', 'Europe/London', 'Europe/Kyiv', 'America/New_York', 'America/Los_Angeles', 'Asia/Tokyo', 'Australia/Sydney'];
    }
    return zones;
  }

  const baseTimezones = supportedTimezones();

  // Ensure the currently-selected zone, the browser zone and UTC are always
  // available as options even if not present in the platform list.
  $: timezoneOptions = Array.from(
    new Set(['UTC', browserTimezone, editingSessionDraft.timezone, ...baseTimezones].filter((z): z is string => !!z))
  );

  function selectTimezone(value: string) {
    // Choosing a specific zone pins it (stop following the browser).
    editingSessionDraft = { ...editingSessionDraft, timezone: value, tz_follow: 0 };
  }

  function toggleFollowTimezone(follow: boolean) {
    editingSessionDraft = {
      ...editingSessionDraft,
      tz_follow: follow ? 1 : 0,
      // Re-enabling follow adopts the current browser zone immediately.
      timezone: follow && browserTimezone ? browserTimezone : editingSessionDraft.timezone,
    };
  }

  // --- Map set selector ------------------------------------------------------
  // The active map set is a session column managed outside the session record
  // (see /api/sessions/{id}/active-map-set), so it has its own small state here.
  let mapSets: Array<{ id: number; name: string; zone_count: number; room_count: number }> = [];
  let activeMapSetID: number | null = null;
  let mapSetLoadedFor: number | null = null;
  let mapSetSaving = false;
  let mapSetError = '';

  async function loadMapSetState(sessionID: number) {
    mapSetError = '';
    try {
      const [sets, active] = await Promise.all([fetchMapSets(), fetchActiveMapSet(sessionID)]);
      mapSets = sets || [];
      activeMapSetID = active?.active_map_set_id ?? null;
      mapSetLoadedFor = sessionID;
    } catch (err) {
      mapSetError = err instanceof Error ? err.message : String(err);
    }
  }

  // Load whenever the viewed session changes.
  $: if (currentSession && currentSession.id !== mapSetLoadedFor) {
    void loadMapSetState(currentSession.id);
  }

  onMount(() => {
    const refresh = () => {
      if (currentSession) {
        mapSetLoadedFor = null;
        void loadMapSetState(currentSession.id);
      }
    };
    window.addEventListener('map-sets-changed', refresh);
    return () => window.removeEventListener('map-sets-changed', refresh);
  });

  async function onMapSetChange(sessionID: number, value: string) {
    const next = value === '' ? null : Number(value);
    mapSetSaving = true;
    mapSetError = '';
    try {
      const resp = await saveActiveMapSet(sessionID, next);
      if (!resp.ok) throw new Error(await resp.text());
      activeMapSetID = next;
    } catch (err) {
      mapSetError = err instanceof Error ? err.message : String(err);
    } finally {
      mapSetSaving = false;
    }
  }

  // --- Room format selector --------------------------------------------------
  // Like the map set above, `mapper_profile_id` is a session column managed
  // outside the session record, so it carries its own small state here. Applying
  // it is LIVE: the backend rebuilds the running session's room-block parser
  // without a reconnect, and without touching the tracker's position.
  //
  // `activeError` is what a broken stored format looks like from here: the
  // session fell back to the builtin and this is the reason why.
  let mapperProfiles: MapperProfile[] = [];
  // The STORED reference: '' = NULL = the default builtin. The reference replaced
  // the row id because an id could not name a compiled-in detector.
  let mapperFormat = '';
  let mapperActiveName = '';
  let mapperActiveError = '';
  let mapperLoadedFor: number | null = null;
  let mapperSaving = false;
  let mapperError = '';

  async function loadMapperProfileState(sessionID: number) {
    mapperError = '';
    try {
      const [list, current] = await Promise.all([
        fetchMapperProfiles(),
        fetchSessionMapperProfile(sessionID),
      ]);
      mapperProfiles = list || [];
      mapperFormat = current?.mapper_format ?? '';
      mapperActiveName = current?.active_name ?? '';
      mapperActiveError = current?.error ?? '';
    } catch (err) {
      mapperError = err instanceof Error ? err.message : String(err);
    } finally {
      // Marked in `finally`, NOT only on success. The reactive statement below
      // re-fires on every one of the sessions tab's 1.5s polls, so leaving this
      // unset after a failure turns a single broken response into two GETs a
      // second, forever. The error stays on screen; the user can switch sessions
      // to retry.
      //
      // (The map-set block above has this same bug at loadMapSetState — it is
      // pre-existing and left alone deliberately, not an oversight.)
      mapperLoadedFor = sessionID;
    }
  }

  // Load whenever the viewed session changes. The `loadedFor` guard is what keeps
  // this state alive through the sessions tab's 1.5s poll.
  $: if (currentSession && currentSession.id !== mapperLoadedFor) {
    void loadMapperProfileState(currentSession.id);
  }

  // Derived selector state. `builtinFormats` are the compiled-in detectors (the
  // backend already orders them default-first); `storedFormats` are the user's
  // own rows. `selectedFormat` drives the provenance/description note under the
  // select, including the "cannot be copied" note for a Go detector.
  $: builtinFormats = mapperProfiles.filter((p) => p.builtin);
  $: storedFormats = mapperProfiles.filter((p) => !p.builtin);
  $: defaultFormatLabel = builtinFormats[0] ? mapperProfileLabel(builtinFormats[0], mapperI18n) : `rmud ${mapperI18n.t('builtinSuffix')}`;
  $: selectedFormat =
    mapperProfiles.find((p) => mapperProfileRef(p) === mapperFormat) ??
    (mapperFormat === '' ? builtinFormats[0] : undefined);

  // Saving a session can change its room format too: moving it onto a server
  // with a known format (go/internal/mapref, hostFormats) picks that format when
  // the session had none. Forget the loaded state so the selector shows it.
  async function saveSessionEdit() {
    await saveInlineSessionEdit();
    mapperLoadedFor = null;
  }

  async function onMapperProfileChange(sessionID: number, value: string) {
    // The value IS the reference: '' (the default, stored NULL), 'builtin:<key>'
    // or 'db:<id>'. No translation — the same string the backend stores.
    mapperSaving = true;
    mapperError = '';
    try {
      const resp = await saveSessionMapperProfile(sessionID, value);
      if (!resp.ok) throw new Error(await resp.text());
      const out = await resp.json();
      mapperFormat = value;
      mapperActiveName = out?.active_name ?? '';
      mapperActiveError = out?.error ?? '';
    } catch (err) {
      mapperError = err instanceof Error ? err.message : String(err);
    } finally {
      mapperSaving = false;
    }
  }
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabSessions')}</h2><p class="description">{i18n.t('sessionsDescription')}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
      <input type="text" bind:value={sessionEditor.name} placeholder={i18n.t('sessionNamePlaceholder')} required />
      <input type="text" bind:value={sessionEditor.mud_host} placeholder={i18n.t('mudHost')} required />
      <input type="number" bind:value={sessionEditor.mud_port} placeholder={i18n.t('port')} required />
      <button class="btn-primary" on:click={addSession}>
          {i18n.t('add')}
      </button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 120px">{i18n.t('status')}</th><th style="width: 200px">{i18n.t('network')}</th><th>{i18n.t('name')}</th><th>{i18n.t('connection')}</th><th style="width: 240px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each sessions as s}
      <tr>
        <td>
          <span class="status-tag {s.status === 'connected' ? 'connected' : 'disconnected'}">
            {sessionStatusLabel(s.status)}
          </span>
        </td>
        <td>
          {#if s.mccp_active}
            <div class="mccp-stats">
              <span class="mccp-tag">{i18n.t('mccpActive')}</span>
              <span class="stats-text" title={i18n.t('mccpBytesTitle')}>
                {Math.round((s.mccp_compressed_bytes || 0) / 1024)}K / {Math.round((s.mccp_decompressed_bytes || 0) / 1024)}K
              </span>
              <span class="ratio-text">{i18n.t('mccpSaved', { ratio: s.mccp_compression_ratio })}</span>
            </div>
          {:else}
            <span class="dim-cell">-</span>
          {/if}
        </td>
        <td class="key-cell">{s.name}</td>
        <td class="value-cell">{s.mud_host}:{s.mud_port}</td>
        <td class="actions-cell">
          {#if editingSessionID === s.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            {#if s.status === 'connected'}
                <button class="btn-link btn-danger" on:click={() => sessionAction('disconnect', s.id)}>{i18n.t('disconnect')}</button>
            {:else}
                <button class="btn-link" on:click={() => sessionAction('connect', s.id)}>{i18n.t('connect')}</button>
            {/if}
            <button class="btn-link" style="margin-left: 12px" on:click={() => viewSession(s.id)}>{i18n.t('view')}</button>
            <button class="btn-link" style="margin-left: 12px" on:click={() => startInlineSessionEdit(s)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" style="margin-left: 12px" on:click={() => deleteSession(s.id)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingSessionID === s.id}
        <tr class="inline-edit-row">
          <td colspan="5">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveSessionEdit, cancel: cancelInlineSessionEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('name')} <input type="text" bind:value={editingSessionDraft.name} aria-label={i18n.t('sessionNameAria')} /></label>
                <label>{i18n.t('mudHost')} <input type="text" bind:value={editingSessionDraft.mud_host} aria-label={i18n.t('mudHostAria')} /></label>
                <label>{i18n.t('port')} <input type="number" bind:value={editingSessionDraft.mud_port} aria-label={i18n.t('mudPortAria')} /></label>
                <label class="inline-field-wide">{i18n.t('initialCommands')} <textarea bind:value={editingSessionDraft.initial_commands} rows="3" aria-label={i18n.t('initialCommandsAria')}></textarea></label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" checked={editingSessionDraft.mccp_enabled === 1} on:change={(e) => editingSessionDraft = { ...editingSessionDraft, mccp_enabled: (e.currentTarget as HTMLInputElement).checked ? 1 : 0 }} /> {i18n.t('enableMccp')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" checked={editingSessionDraft.show_kxwt === 1} on:change={(e) => editingSessionDraft = { ...editingSessionDraft, show_kxwt: (e.currentTarget as HTMLInputElement).checked ? 1 : 0 }} /> {i18n.t('showKxwt')}</label>
                <label>{i18n.t('ansiTheme')}
                  <select bind:value={editingSessionDraft.ansi_theme} aria-label={i18n.t('ansiTheme')}>
                      <option value="classic">{i18n.t('themeClassic')}</option>
                      <option value="high-contrast">{i18n.t('themeHighContrast')}</option>
                      <option value="tango-dark">Tango Dark</option>
                      <option value="dracula">Dracula</option>
                      <option value="gruvbox-dark">Gruvbox Dark</option>
                  </select>
                </label>
                <label class="checkbox-label inline-checkbox">
                  <input
                    type="checkbox"
                    checked={editingSessionDraft.tz_follow === 1}
                    on:change={(e) => toggleFollowTimezone((e.currentTarget as HTMLInputElement).checked)}
                  />
                  {i18n.t('followBrowserTimezone')}{browserTimezone ? ` (${browserTimezone})` : ''}
                </label>
                <label>{i18n.t('timezone')}
                  <select
                    value={editingSessionDraft.timezone || 'UTC'}
                    on:change={(e) => selectTimezone((e.currentTarget as HTMLSelectElement).value)}
                    aria-label={i18n.t('sessionTimezoneAria')}
                  >
                    {#each timezoneOptions as tz}
                      <option value={tz}>{tz}</option>
                    {/each}
                  </select>
                </label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveSessionEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineSessionEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineSessionError}<div class="form-error inline-error">{inlineSessionError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>

{#if currentSession}
  <h3 style="margin-top: 40px; border-bottom: 1px solid #2d333b; padding-bottom: 8px;">{i18n.t('activeProfilesFor', { session: currentSession.name })}</h3>
  <p class="description">{i18n.t('activeProfilesNote')}</p>
  <table class="data-table" style="margin-bottom: 20px;">
      <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th>{i18n.t('profileName')}</th><th style="width: 120px">{i18n.t('actions')}</th></tr></thead>
      <tbody>
          {#each sessionProfiles as sp, i}
              <tr>
                  <td class="order-cell">
                      <button class="btn-icon" disabled={i === 0} on:click={() => moveSessionProfile(i, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
                      <button class="btn-icon" disabled={i === sessionProfiles.length - 1} on:click={() => moveSessionProfile(i, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
                  </td>
                  <td class="value-cell">{sp.profile_name}</td>
                  <td class="actions-cell">
                      <button class="btn-link btn-danger" on:click={() => removeProfileFromSession(sp.profile_id)}>{i18n.t('remove')}</button>
                  </td>
              </tr>
          {/each}
          {#if sessionProfiles.length === 0}
              <tr><td colspan="3" class="dim-cell">{i18n.t('noActiveProfiles')}</td></tr>
          {/if}
      </tbody>
  </table>

  <div class="form-row" style="max-width: 400px">
      <select bind:value={sessionProfileToAddID} style="flex: 1; background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 8px; border-radius: 6px;">
          <option value={undefined} disabled selected>{i18n.t('selectProfileToAdd')}</option>
          {#each profiles as p}
              <option value={p.id}>{p.name}</option>
          {/each}
      </select>
      <button class="btn-primary" disabled={!sessionProfileToAddID} on:click={() => { if (sessionProfileToAddID) addProfileToSession(sessionProfileToAddID); sessionProfileToAddID = undefined; }}>{i18n.t('add')}</button>
  </div>

  <h3 style="margin-top: 40px; border-bottom: 1px solid #2d333b; padding-bottom: 8px;">{mapperI18n.t('sessionMapSetHeading', { session: currentSession.name })}</h3>
  <p class="description">{mapperI18n.t('sessionMapSetDescriptionBefore')} <code>~map</code> {mapperI18n.t('sessionMapSetDescriptionAfter')}</p>
  <div class="form-row" style="max-width: 400px">
    <select
      style="flex: 1; background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 8px; border-radius: 6px;"
      disabled={mapSetSaving}
      value={activeMapSetID === null ? '' : String(activeMapSetID)}
      on:change={(e) => currentSession && onMapSetChange(currentSession.id, (e.currentTarget as HTMLSelectElement).value)}
      aria-label={mapperI18n.t('mapSetAria')}
    >
      <option value="">{mapperI18n.t('none')}</option>
      {#each mapSets as ms}
        <option value={String(ms.id)}>{ms.name} — {mapperI18n.plural('zone', ms.zone_count)}, {mapperI18n.plural('room', ms.room_count)}</option>
      {/each}
    </select>
  </div>
  {#if mapSets.length === 0}
    <p class="description">{mapperI18n.t('noMapSets')}</p>
  {/if}
  {#if mapSetError}
    <p class="description" style="color: #e74c3c;">{mapperI18n.t('mapSetError', { error: mapSetError })}</p>
  {/if}

  <h3 style="margin-top: 40px; border-bottom: 1px solid #2d333b; padding-bottom: 8px;">{mapperI18n.t('sessionRoomFormatHeading', { session: currentSession.name })}</h3>
  <p class="description">
    {mapperI18n.t('sessionFormatDescriptionA')}
    <a href="#room_formats">{mapperI18n.t('tabRoomFormats')}</a>. {mapperI18n.t('sessionFormatDescriptionB')}
  </p>
  <div class="form-row" style="max-width: 400px">
    <select
      style="flex: 1; background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 8px; border-radius: 6px;"
      disabled={mapperSaving}
      value={mapperFormat}
      on:change={(e) => currentSession && onMapperProfileChange(currentSession.id, (e.currentTarget as HTMLSelectElement).value)}
      aria-label={mapperI18n.t('roomFormatAria')}
    >
      <!-- Grouped so a user can see at a glance which formats ship with rubymud
           and which they wrote.
           The '' option and the builtin:rmud option below LOOK identical and
           behave identically today, but they store different values: '' is NULL,
           which FOLLOWS the default, while builtin:rmud PINS this session to rmud
           even if the default ever changes. Two controls that differ only in a
           consequence nobody can see is a trap, so the difference is spelled out
           in both labels rather than left implicit. -->
      <option value="">{mapperI18n.t('defaultFormat', { format: defaultFormatLabel })}</option>
      <optgroup label={mapperI18n.t('builtInPinned')}>
        {#each builtinFormats as mp}
          <option value={mapperProfileRef(mp)}>
            {mapperProfileLabel(mp, mapperI18n)} — {mapperProvenanceLabel(mp, mapperI18n)} — {mapperProfileRef(mp)}
          </option>
        {/each}
      </optgroup>
      {#if storedFormats.length}
        <optgroup label={mapperI18n.t('yourFormats')}>
          {#each storedFormats as mp}
            <option value={mapperProfileRef(mp)}>{mapperProfileLabel(mp, mapperI18n)} — {mapperProfileRef(mp)}</option>
          {/each}
        </optgroup>
      {/if}
    </select>
  </div>
  {#if selectedFormat}
    <p class="description">{mapperProvenanceNote(selectedFormat, mapperI18n)}</p>
    {#if selectedFormat.description}
      <p class="description">{selectedFormat.description}</p>
    {/if}
    {#if selectedFormat.go_detector}
      <p class="description">
        {mapperI18n.t('sessionGoDetector')}
      </p>
    {/if}
  {/if}
  {#if mapperActiveError}
    <p class="description" style="color: #e74c3c;">{mapperI18n.t('formatNotApplied', { error: mapperActiveError })}</p>
  {:else if mapperActiveName}
    <p class="description">{mapperI18n.t('currentlyUsing')} <code>{mapperActiveName}</code></p>
  {/if}
  {#if mapperError}
    <p class="description" style="color: #e74c3c;">{mapperI18n.t('roomFormatError', { error: mapperError })}</p>
  {/if}
{/if}
</section>

<style>
  .status-tag { padding: 4px 8px; border-radius: 4px; font-size: 0.75rem; font-weight: bold; text-transform: uppercase; }
  .status-tag.connected { background: rgba(46, 204, 113, 0.2); color: #2ecc71; border: 1px solid rgba(46, 204, 113, 0.3); }
  .status-tag.disconnected { background: rgba(231, 76, 60, 0.2); color: #e74c3c; border: 1px solid rgba(231, 76, 60, 0.3); }
  .mccp-stats { display: flex; flex-direction: column; gap: 4px; }
  .mccp-tag { align-self: flex-start; padding: 2px 6px; border-radius: 4px; font-size: 0.65rem; font-weight: bold; background: rgba(52, 152, 219, 0.2); color: #3498db; border: 1px solid rgba(52, 152, 219, 0.3); text-transform: uppercase; }
  .stats-text { font-size: 0.75rem; color: #9ba3af; font-family: monospace; }
  .ratio-text { font-size: 0.7rem; color: #2ecc71; font-weight: bold; }
  .inline-edit-grid select, .inline-edit-grid textarea { width: 100%; box-sizing: border-box; background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 8px 12px; border-radius: 6px; }
  .inline-edit-grid textarea { resize: vertical; font-family: monospace; }
</style>
