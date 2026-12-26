<script lang="ts">
  import './settings-section.css';
  import {
    createEmptyMapSet,
    deleteMapSet,
    fetchMapSets,
    importMapSet,
  } from './api';
  import type {
    MapImportFailure,
    MapImportSummary,
    MapSet,
  } from './api';
  import { formatMapImportConflict, formatMapImportWarning, importFailureMessage, isMapImportWarningSevere, mapArchiveFileError, MapSetListRevision } from './mapSets';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsMapperI18n } from './mapperI18n';

  export let locale: Locale = readBootLocale();
  // Sessions a new set (imported or empty) can be made active for, and the one
  // Settings is configuring (the game window it was opened from): the target
  // starts there and is chosen explicitly next to the box. No sessions: the
  // option is hidden.
  export let sessions: { id: number; name: string }[] = [];
  export let sessionID: number | null = null;
  $: i18n = createSettingsMapperI18n(locale);

  let mapSets: MapSet[] = [];
  let selectedFile: File | null = null;
  let fileInput: HTMLInputElement;
  let loading = true;
  let uploading = false;
  let deletingID: number | null = null;
  let error = '';
  let cleanupWarning = '';
  let summary: MapImportSummary | null = null;
  let importFailure: MapImportFailure | null = null;
  let activateForSession = true;
  let targetSessionID: number | null = null;
  $: if (!sessions.some((s) => s.id === targetSessionID))
    targetSessionID = sessions.find((s) => s.id === sessionID)?.id ?? sessions[0]?.id ?? null;
  $: session = sessions.find((s) => s.id === targetSessionID) ?? null;
  // The session the last successful import was asked to activate for.
  let summarySession: { id: number; name: string } | null = null;
  const listRevision = new MapSetListRevision();
  let emptyName = '';
  let creating = false;
  let createError = '';
  let createNotice = '';
  let createActivationError = '';

  async function load() {
    const request = listRevision.begin();
    loading = true;
    try {
      const next = await fetchMapSets() || [];
      if (!listRevision.isCurrent(request)) return;
      mapSets = next;
      error = '';
    } catch (err) {
      if (!listRevision.isCurrent(request)) return;
      error = err instanceof Error ? err.message : String(err);
    } finally {
      if (listRevision.isCurrent(request)) loading = false;
    }
  }

  void load();

  function onFileChange(event: Event) {
    selectedFile = (event.currentTarget as HTMLInputElement).files?.[0] ?? null;
    error = mapArchiveFileError(selectedFile, i18n);
    summary = null;
    importFailure = null;
  }

  async function upload() {
    const validationError = mapArchiveFileError(selectedFile, i18n);
    if (validationError || !selectedFile) {
      error = validationError;
      return;
    }
    uploading = true;
    error = '';
    summary = null;
    importFailure = null;
    const target = activateForSession && session ? { id: session.id, name: session.name } : null;
    try {
      const response = await importMapSet(selectedFile, target?.id ?? null);
      const payload = await response.json().catch(() => ({}));
      if (!response.ok) {
        importFailure = {
          error: importFailureMessage(payload, i18n.t('uploadFailed', { status: response.status })),
          conflicts: Array.isArray(payload?.conflicts) ? payload.conflicts : [],
          conflicts_truncated: payload?.conflicts_truncated === true,
          warnings: Array.isArray(payload?.warnings) ? payload.warnings : [],
          warnings_truncated: payload?.warnings_truncated === true,
        };
        return;
      }
      summary = payload as MapImportSummary;
      summarySession = target;
      selectedFile = null;
      fileInput.value = '';
      await load();
      window.dispatchEvent(new CustomEvent('map-sets-changed'));
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      uploading = false;
    }
  }

  async function createEmpty() {
    const name = emptyName.trim();
    createError = '';
    createNotice = '';
    createActivationError = '';
    if (!name) {
      createError = i18n.t('emptyMapSetNameRequired');
      return;
    }
    creating = true;
    const target = activateForSession && session ? { id: session.id, name: session.name } : null;
    try {
      const response = await createEmptyMapSet(name, target?.id ?? null);
      const payload = await response.json().catch(() => ({}));
      if (!response.ok) {
        createError = importFailureMessage(payload, i18n.t('createFailed', { status: response.status }));
        return;
      }
      createNotice = i18n.t('emptyMapSetCreated', { name: payload?.name ?? name });
      if (target && payload?.active_session_id === target.id) {
        createNotice += ' ' + i18n.t('activeForSession', { session: target.name });
      } else if (target && typeof payload?.activation_error === 'string' && payload.activation_error) {
        createActivationError = i18n.t('createdActivationFailed', { session: target.name, error: payload.activation_error });
      }
      emptyName = '';
      await load();
      window.dispatchEvent(new CustomEvent('map-sets-changed'));
    } catch (err) {
      createError = err instanceof Error ? err.message : String(err);
    } finally {
      creating = false;
    }
  }

  async function remove(set: MapSet) {
    if (!window.confirm(i18n.t('deleteMapSetConfirm', { name: set.name }))) return;
    deletingID = set.id;
    error = '';
    cleanupWarning = '';
    try {
      const response = await deleteMapSet(set.id);
      const payload = await response.json().catch(() => ({}));
      if (!response.ok) {
        throw new Error(importFailureMessage(payload, i18n.t('deleteFailed', { status: response.status })));
      }
      if (typeof payload?.image_cleanup_error === 'string' && payload.image_cleanup_error) {
        cleanupWarning = i18n.t('cleanupWarning', { error: payload.image_cleanup_error });
      }
      mapSets = mapSets.filter((item) => item.id !== set.id);
      window.dispatchEvent(new CustomEvent('map-sets-changed'));
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      deletingID = null;
    }
  }
</script>

<section class="settings-section map-sets-section">
  <header class="content-header">
    <h2>{i18n.t('mapSetsTitle')}</h2>
    <p class="description">{i18n.t('mapSetsDescription')}</p>
  </header>

  <!-- One choice for both ways of adding a set: import a ZIP or create an empty one. -->
  {#if sessions.length > 0}
    <div class="map-set-activate map-set-activate-shared">
      <label>
        <input type="checkbox" bind:checked={activateForSession} disabled={uploading || creating || deletingID !== null} />
        {i18n.t('activateForSession')}
      </label>
      <select bind:value={targetSessionID} aria-label={i18n.t('activateSessionAria')} disabled={!activateForSession || uploading || creating || deletingID !== null}>
        {#each sessions as s (s.id)}
          <option value={s.id}>{s.name}</option>
        {/each}
      </select>
    </div>
  {/if}

  <div class="editor-box map-set-upload">
    <div class="form-row map-set-upload-row">
      <input bind:this={fileInput} type="file" accept=".zip,application/zip" aria-label={i18n.t('mapZipAria')} on:change={onFileChange} disabled={uploading || deletingID !== null} />
      <button class="btn-primary" on:click={upload} disabled={uploading || deletingID !== null || !selectedFile}>
        {uploading ? i18n.t('importing') : i18n.t('importZip')}
      </button>
    </div>
    {#if error}<p class="form-error">{error}</p>{/if}
    {#if cleanupWarning}<p class="map-set-warning">{cleanupWarning}</p>{/if}
  </div>

  <div class="editor-box map-set-create">
    <h3>{i18n.t('emptyMapSetHeading')}</h3>
    <p class="description">{i18n.t('emptyMapSetHelp')}</p>
    <form class="form-row map-set-upload-row" on:submit|preventDefault={createEmpty}>
      <input type="text" maxlength="256" bind:value={emptyName} placeholder={i18n.t('emptyMapSetPlaceholder')} aria-label={i18n.t('emptyMapSetAria')} disabled={creating || uploading || deletingID !== null} />
      <button type="submit" class="btn-primary" disabled={creating || uploading || deletingID !== null || !emptyName.trim()}>
        {creating ? i18n.t('creatingMapSet') : i18n.t('createEmptyMapSet')}
      </button>
    </form>
    {#if createError}<p class="form-error">{createError}</p>{/if}
    {#if createNotice}<p class="map-import-active" aria-live="polite">{createNotice}</p>{/if}
    {#if createActivationError}<p class="map-set-warning">{createActivationError}</p>{/if}
  </div>

  {#if summary}
    <section class="map-import-result" aria-live="polite">
      <strong>{summary.name}</strong>
      <span>{i18n.plural('zone', summary.zone_count)}</span>
      <span>{i18n.plural('room', summary.room_count)}</span>
      <span>{i18n.plural('seam', summary.seam_count)}</span>
      {#if summarySession && summary.active_session_id === summarySession.id}
        <span class="map-import-active">{i18n.t('activeForSession', { session: summarySession.name })}</span>
      {/if}
      {#if summarySession && summary.activation_error}
        <p class="map-import-activation-error">{i18n.t('activationFailed', { session: summarySession.name, error: summary.activation_error })}</p>
      {/if}
      {#if summary.unresolved.length}<p>{i18n.t('unresolvedSeams', { seams: summary.unresolved.join('; ') })}</p>{/if}
      {#if summary.conflicts.length}
        <p>{i18n.t('conflicts', { conflicts: summary.conflicts.map((conflict) => formatMapImportConflict(conflict, i18n)).join('; ') })}</p>
      {/if}
      {#if summary.conflicts_truncated}<p>{i18n.t('conflictTruncated')}</p>{/if}
      {#if summary.warnings?.length}
        <p class="map-import-warnings-title">{i18n.t('importWarnings')}</p>
        <ul class="map-import-warnings">
          {#each summary.warnings as warning}
            <li class:map-import-skip-warning={isMapImportWarningSevere(warning)}>{formatMapImportWarning(warning, i18n)}</li>
          {/each}
        </ul>
      {/if}
      {#if summary.warnings_truncated}<p>{i18n.t('warningsTruncated')}</p>{/if}
    </section>
  {/if}

  {#if importFailure}
    <section class="map-import-result map-import-failure" aria-live="assertive">
      <p>{importFailure.error}</p>
      {#if importFailure.conflicts.length}
        <ul>
          {#each importFailure.conflicts as conflict}
            <li>{formatMapImportConflict(conflict, i18n)}</li>
          {/each}
        </ul>
      {/if}
      {#if importFailure.conflicts_truncated}<p>{i18n.t('conflictTruncated')}</p>{/if}
      {#if importFailure.warnings?.length}
        <p class="map-import-warnings-title">{i18n.t('importWarnings')}</p>
        <ul class="map-import-warnings">
          {#each importFailure.warnings as warning}
            <li class:map-import-skip-warning={isMapImportWarningSevere(warning)}>{formatMapImportWarning(warning, i18n)}</li>
          {/each}
        </ul>
      {/if}
      {#if importFailure.warnings_truncated}<p>{i18n.t('warningsTruncated')}</p>{/if}
    </section>
  {/if}

  <table class="data-table map-sets-table">
    <thead><tr><th>{i18n.t('name')}</th><th>{i18n.t('map')}</th><th>{i18n.t('import')}</th><th>{i18n.t('actions')}</th></tr></thead>
    <tbody>
      {#each mapSets as set}
        <tr>
          <td class="key-cell">{set.name}</td>
          <td>{i18n.plural('zone', set.zone_count)}, {i18n.plural('room', set.room_count)}, {i18n.plural('seam', set.seam_count)}</td>
          <td class="dim-cell">{set.source_archive || i18n.t('manual')}{set.imported_at ? `\n${new Date(set.imported_at).toLocaleString(i18n.locale)}` : ''}</td>
          <td class="actions-cell"><button class="btn-link btn-danger" on:click={() => remove(set)} disabled={uploading || deletingID !== null}>{deletingID === set.id ? i18n.t('deleting') : i18n.t('delete')}</button></td>
        </tr>
      {/each}
      {#if !loading && mapSets.length === 0}
        <tr><td colspan="4" class="dim-cell">{i18n.t('noMapSets')}</td></tr>
      {/if}
      {#if loading}
        <tr><td colspan="4" class="dim-cell">{i18n.t('loadingMapSets')}</td></tr>
      {/if}
    </tbody>
  </table>
</section>

<style>
  .map-set-upload-row { flex-wrap: wrap; }
  .map-set-upload-row input { flex: 1 1 260px; }
  .map-import-result { border-top: 1px solid #30363d; border-bottom: 1px solid #30363d; padding: 12px 0; margin: 0 0 20px; display: flex; flex-wrap: wrap; gap: 8px 16px; color: #c9d1d9; }
  .map-import-result p { flex-basis: 100%; margin: 0; color: #9ba3af; }
  .map-import-result ul { flex-basis: 100%; margin: 0; padding-left: 20px; color: #ffb86c; }
  .map-import-failure { color: #ff7b72; }
  .map-set-warning { color: #ffb86c; margin: 12px 0 0; }
  .map-set-create h3 { margin: 0 0 4px; font-size: 14px; color: #c9d1d9; }
  .map-set-create .description { margin: 0 0 8px; }
  .map-set-create p.map-import-active { margin: 8px 0 0; }
  .map-set-activate-shared { margin: 0 0 12px; }
  .map-set-activate { display: flex; align-items: center; gap: 8px; margin-top: 10px; color: #c9d1d9; }
  .map-set-activate label { display: flex; align-items: center; gap: 8px; }
  /* Same look as the session/profile selectors at the top of Settings. */
  .map-set-activate select { background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 6px 12px; border-radius: 6px; }
  .map-set-activate select:disabled { opacity: 0.5; cursor: not-allowed; }
  .map-import-active { color: #7ee787; }
  .map-import-result p.map-import-activation-error { color: #ffb86c; }
  /* Skipped files: identical copies and empty files are notes; a differing
     copy that was not imported is a warning and stands out. */
  .map-import-result ul.map-import-warnings { color: #9ba3af; }
  .map-import-result ul.map-import-warnings li.map-import-skip-warning { color: #ffb86c; font-weight: 600; }
  .map-sets-table td:nth-child(3) { white-space: pre-line; }
  @media (max-width: 640px) {
    .map-sets-table th:nth-child(3), .map-sets-table td:nth-child(3) { display: none; }
  }
</style>
