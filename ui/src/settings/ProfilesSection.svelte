<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import type { Profile } from './types';

  export let formError = '';
  export let profiles: Profile[] = [];
  export let profileEditor: Partial<Profile>;
  export let profileFiles: { filename: string }[] = [];
  export let editingProfileID: number | null = null;
  export let editingProfileDraft: Partial<Profile>;
  export let inlineProfileError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addProfile: () => void | Promise<void>;
  export let exportAllProfiles: () => void | Promise<void>;
  export let importAllProfiles: () => void | Promise<void>;
  export let exportProfile: (id: number) => void | Promise<void>;
  export let importProfileFromFile: (filename: string) => void | Promise<void>;
  export let startInlineProfileEdit: (profile: Profile) => void;
  export let deleteProfile: (id: number) => void | Promise<void>;
  export let saveInlineProfileEdit: () => void | Promise<void>;
  export let cancelInlineProfileEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabProfiles')}</h2><p class="description">{i18n.t('profilesDescription')}</p></header>

<div class="editor-box" style="display: flex; gap: 12px; align-items: center; margin-bottom: 24px;">
  <button class="btn-primary" on:click={exportAllProfiles}>{i18n.t('exportAll')}</button>
  <button class="btn-primary" style="background: #2ecc71" on:click={importAllProfiles}>{i18n.t('importAll')}</button>
</div>

<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
      <input type="text" bind:value={profileEditor.name} placeholder={i18n.t('profileNamePlaceholder')} required />
      <input type="text" bind:value={profileEditor.description} placeholder={i18n.t('description')} />
      <button class="btn-primary" on:click={addProfile}>
          {i18n.t('add')}
      </button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th>{i18n.t('name')}</th><th>{i18n.t('description')}</th><th>{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each profiles as p}
      <tr>
        <td class="key-cell">{p.name}</td>
        <td class="value-cell">{p.description || '-'}</td>
        <td class="actions-cell">
          {#if editingProfileID === p.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => exportProfile(p.id)}>{i18n.t('export')}</button>
            <button class="btn-link" style="margin-left: 12px" on:click={() => startInlineProfileEdit(p)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" style="margin-left: 12px" on:click={() => deleteProfile(p.id)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingProfileID === p.id}
        <tr class="inline-edit-row">
          <td colspan="3">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineProfileEdit, cancel: cancelInlineProfileEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('name')} <input type="text" bind:value={editingProfileDraft.name} aria-label={i18n.t('profileNameAria')} /></label>
                <label class="inline-field-wide">{i18n.t('description')} <input type="text" bind:value={editingProfileDraft.description} aria-label={i18n.t('profileDescriptionAria')} /></label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineProfileEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineProfileEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineProfileError}<div class="form-error inline-error">{inlineProfileError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>

<h3 style="margin-top: 40px; border-bottom: 1px solid #2d333b; padding-bottom: 8px;">{i18n.t('filesInConfig')}</h3>
<table class="data-table" style="margin-bottom: 20px;">
  <thead><tr><th>{i18n.t('filename')}</th><th style="width: 120px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
      {#each profileFiles as file}
          <tr>
              <td class="value-cell">{file.filename}</td>
              <td class="actions-cell">
                  <button class="btn-link" on:click={() => importProfileFromFile(file.filename)}>{i18n.t('import')}</button>
              </td>
          </tr>
      {/each}
      {#if profileFiles.length === 0}
          <tr><td colspan="2" class="dim-cell">{i18n.t('noTtFiles')}</td></tr>
      {/if}
  </tbody>
</table>
</section>
