<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import type { Alias, Profile } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let aliases: Alias[] = [];
  export let aliasEditor: Alias;
  export let editingAliasID: number | null = null;
  export let editingAliasDraft: Alias;
  export let inlineAliasError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addAlias: () => void | Promise<void>;
  export let moveAlias: (alias: Alias, direction: -1 | 1) => void | Promise<void>;
  export let toggleAlias: (alias: Alias, enabled: boolean) => void | Promise<void>;
  export let startInlineAliasEdit: (alias: Alias) => void;
  export let deleteAlias: (id: number) => void | Promise<void>;
  export let saveInlineAliasEdit: () => void | Promise<void>;
  export let cancelInlineAliasEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabAliases')}</h2><p class="description">{i18n.t('aliasesDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
    <input type="text" bind:value={aliasEditor.name} placeholder={i18n.t('aliasNamePlaceholder')} required />
    <input type="text" bind:value={aliasEditor.template} placeholder={i18n.t('template')} required />
    <input type="text" bind:value={aliasEditor.group_name} placeholder={i18n.t('groupName')} />
    <label class="checkbox-label"><input type="checkbox" bind:checked={aliasEditor.enabled} /> {i18n.t('enabled')}</label>
    <button class="btn-primary" on:click={addAlias}>
      {i18n.t('add')}
    </button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th style="width: 72px">{i18n.t('status')}</th><th>{i18n.t('name')}</th><th>{i18n.t('template')}</th><th>{i18n.t('group')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each aliases as a, i}
      <tr>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingAliasID === a.id || i === 0} on:click={() => moveAlias(a, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingAliasID === a.id || i === aliases.length - 1} on:click={() => moveAlias(a, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
        </td>
        <td>
          <label class="toggle-label">
            <input type="checkbox" checked={a.enabled} disabled={editingAliasID === a.id} on:change={(event) => toggleAlias(a, (event.currentTarget as HTMLInputElement).checked)} />
            <span class="status-dot {a.enabled ? 'on' : 'off'}" title={a.enabled ? i18n.t('enabled') : i18n.t('disabled')}></span>
          </label>
        </td>
        <td class="key-cell">{a.name}</td><td class="value-cell">{a.template}</td>
        <td class="dim-cell">{a.group_name || '-'}</td>
        <td class="actions-cell">
          {#if editingAliasID === a.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineAliasEdit(a)}>{i18n.t('edit')}</button>
            {#if a.id !== undefined}
              <button class="btn-link btn-danger" on:click={() => deleteAlias(a.id!)}>{i18n.t('delete')}</button>
            {/if}
          {/if}
        </td>
      </tr>
      {#if editingAliasID === a.id}
        <tr class="inline-edit-row">
          <td colspan="6">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineAliasEdit, cancel: cancelInlineAliasEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('position')} <input class="inline-position-input" type="number" bind:value={editingAliasDraft.position} aria-label={i18n.t('aliasPositionAria')} /></label>
                <label>{i18n.t('name')} <input type="text" bind:value={editingAliasDraft.name} aria-label={i18n.t('aliasNameAria')} /></label>
                <label class="inline-field-wide">{i18n.t('template')} <input type="text" bind:value={editingAliasDraft.template} aria-label={i18n.t('aliasTemplateAria')} /></label>
                <label>{i18n.t('group')} <input type="text" bind:value={editingAliasDraft.group_name} aria-label={i18n.t('aliasGroupAria')} /></label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingAliasDraft.enabled} /> {i18n.t('enabled')}</label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineAliasEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineAliasEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineAliasError}<div class="form-error inline-error">{inlineAliasError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>

<style>
  .status-dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; vertical-align: middle; }
  .status-dot.on { background: #2ecc71; box-shadow: 0 0 5px #2ecc71; }
  .status-dot.off { background: #95a5a6; }
</style>
