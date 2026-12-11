<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import type { Session, Variable } from './types';

  export let currentSession: Session | undefined;
  export let formError = '';
  export let variables: Variable[] = [];
  export let newVarKey = '';
  export let newVarValue = '';
  export let editingVariableKey: string | null = null;
  export let editingVariableDraft: Variable;
  export let inlineVariableError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addVariable: () => void | Promise<void>;
  export let startInlineVariableEdit: (variable: Variable) => void;
  export let deleteVariable: (key: string) => void | Promise<void>;
  export let saveInlineVariableEdit: () => void | Promise<void>;
  export let cancelInlineVariableEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabVariables')}</h2><p class="description">{i18n.t('variablesDescription', { session: currentSession?.name || i18n.t('selectedSession') })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
    <input type="text" bind:value={newVarKey} placeholder={i18n.t('key')} required />
    <input type="text" bind:value={newVarValue} placeholder={i18n.t('value')} />
    <button class="btn-primary" on:click={addVariable}>{i18n.t('save')}</button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th>{i18n.t('key')}</th><th>{i18n.t('value')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each variables as v}
      <tr>
        <td class="key-cell">{v.key}</td><td class="value-cell">{v.value}</td>
        <td class="actions-cell">
          {#if editingVariableKey === v.key}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineVariableEdit(v)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" on:click={() => deleteVariable(v.key)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingVariableKey === v.key}
        <tr class="inline-edit-row">
          <td colspan="3">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineVariableEdit, cancel: cancelInlineVariableEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('key')} <input type="text" bind:value={editingVariableDraft.key} aria-label={i18n.t('variableKeyAria')} /></label>
                <label class="inline-field-wide">{i18n.t('value')} <input type="text" bind:value={editingVariableDraft.value} aria-label={i18n.t('variableValueAria')} /></label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineVariableEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineVariableEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineVariableError}<div class="form-error inline-error">{inlineVariableError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>
