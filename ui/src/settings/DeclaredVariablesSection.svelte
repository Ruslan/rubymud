<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import type { Profile, ProfileVariable } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let profileVariables: ProfileVariable[] = [];
  export let profileVariableEditor: ProfileVariable;
  export let editingProfileVariableID: number | null = null;
  export let editingProfileVariableDraft: ProfileVariable;
  export let inlineProfileVariableError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addProfileVariable: () => void | Promise<void>;
  export let moveProfileVariable: (variable: ProfileVariable, direction: -1 | 1) => void | Promise<void>;
  export let startInlineProfileVariableEdit: (variable: ProfileVariable) => void;
  export let deleteProfileVariable: (id: number) => void | Promise<void>;
  export let saveInlineProfileVariableEdit: () => void | Promise<void>;
  export let cancelInlineProfileVariableEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('declaredTitle')}</h2><p class="description">{i18n.t('declaredDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
    <input type="text" bind:value={profileVariableEditor.name} placeholder={i18n.t('name')} required />
    <input type="text" bind:value={profileVariableEditor.default_value} placeholder={i18n.t('defaultValue')} />
    <input type="text" bind:value={profileVariableEditor.description} placeholder={i18n.t('description')} />
    <button class="btn-primary" on:click={addProfileVariable}>
      {i18n.t('add')}
    </button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th>{i18n.t('name')}</th><th>{i18n.t('defaultValue')}</th><th>{i18n.t('description')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each profileVariables as v, i}
      <tr>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingProfileVariableID === v.id || i === 0} on:click={() => moveProfileVariable(v, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingProfileVariableID === v.id || i === profileVariables.length - 1} on:click={() => moveProfileVariable(v, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
        </td>
        <td class="key-cell">{v.name}</td><td class="value-cell">{v.default_value || '-'}</td>
        <td class="dim-cell">{v.description || '-'}</td>
        <td class="actions-cell">
          {#if editingProfileVariableID === v.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineProfileVariableEdit(v)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" on:click={() => deleteProfileVariable(v.id!)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingProfileVariableID === v.id}
        <tr class="inline-edit-row">
          <td colspan="5">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineProfileVariableEdit, cancel: cancelInlineProfileVariableEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('position')} <input class="inline-position-input" type="number" bind:value={editingProfileVariableDraft.position} aria-label={i18n.t('declaredPositionAria')} /></label>
                <label>{i18n.t('name')} <input type="text" bind:value={editingProfileVariableDraft.name} aria-label={i18n.t('declaredNameAria')} /></label>
                <label class="inline-field-wide">{i18n.t('defaultValue')} <input type="text" bind:value={editingProfileVariableDraft.default_value} aria-label={i18n.t('declaredDefaultAria')} /></label>
                <label class="inline-field-wide">{i18n.t('description')} <input type="text" bind:value={editingProfileVariableDraft.description} aria-label={i18n.t('declaredDescriptionAria')} /></label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineProfileVariableEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineProfileVariableEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineProfileVariableError}<div class="form-error inline-error">{inlineProfileVariableError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>
