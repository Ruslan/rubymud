<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import PatternInput from './PatternInput.svelte';
  import { syntaxOf } from './patternSyntax';
  import type { Profile, Substitute } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let subs: Substitute[] = [];
  export let subEditor: Substitute;
  export let subPreviewText = 'foo bar';
  export let editingSubID: number | null = null;
  export let editingSubDraft: Substitute;
  export let inlineSubError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let previewSubstitution: (sub: Substitute) => string;
  export let addSubstitution: () => void | Promise<void>;
  export let moveSubstitution: (sub: Substitute, direction: -1 | 1) => void | Promise<void>;
  export let toggleSubstitution: (sub: Substitute, enabled: boolean) => void | Promise<void>;
  export let startInlineSubEdit: (sub: Substitute) => void;
  export let deleteSubstitution: (id: number) => void | Promise<void>;
  export let saveInlineSubEdit: () => void | Promise<void>;
  export let cancelInlineSubEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabSubstitutions')}</h2><p class="description">{i18n.t('substitutionsDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-grid">
    <div class="form-row pattern-row">
      <PatternInput bind:pattern={subEditor.pattern} bind:syntax={subEditor.pattern_syntax} placeholder={i18n.t('patternPlaceholder')} {locale} />
      <input type="text" bind:value={subEditor.replacement} placeholder={i18n.t('replacementPlaceholder')} disabled={subEditor.is_gag} />
    </div>
    <div class="form-row">
      <input type="text" bind:value={subEditor.group_name} placeholder={i18n.t('groupName')} />
      <input type="text" bind:value={subPreviewText} placeholder={i18n.t('previewSample')} />
    </div>
    <div class="form-row options-row">
      <label class="checkbox-label"><input type="checkbox" bind:checked={subEditor.enabled} /> {i18n.t('enabled')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={subEditor.is_gag} /> {i18n.t('gag')}</label>
      <span class="sub-preview">{i18n.t('previewValue', { preview: previewSubstitution(subEditor) })}</span>
      <button class="btn-primary" on:click={addSubstitution}>
        {i18n.t('add')}
      </button>
    </div>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th style="width: 92px">{i18n.t('status')}</th><th>{i18n.t('pattern')}</th><th>{i18n.t('replacement')}</th><th>{i18n.t('group')}</th><th>{i18n.t('preview')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each subs as sub, i}
      <tr class:gag-row={sub.is_gag}>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingSubID === sub.id || i === 0} on:click={() => moveSubstitution(sub, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingSubID === sub.id || i === subs.length - 1} on:click={() => moveSubstitution(sub, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
        </td>
        <td class="flags-cell">
          <div class="flags-wrapper">
            <label class="toggle-label" title={i18n.t('enabled')}>
              <input type="checkbox" checked={sub.enabled} disabled={editingSubID === sub.id} on:change={(event) => toggleSubstitution(sub, (event.currentTarget as HTMLInputElement).checked)} />
              <span class={sub.enabled ? 'flag-on' : 'flag-off'}>●</span>
            </label>
            {#if sub.is_gag}<span class="flag-icon" title={i18n.t('gag')}>{i18n.t('gagBadge')}</span>{/if}
          </div>
        </td>
        <td><div class="key-cell">{sub.pattern}</div><span class="syntax-badge" data-syntax={syntaxOf(sub)}>{syntaxOf(sub) === 'pattern' ? i18n.t('syntaxPattern') : i18n.t('syntaxRegex')}</span></td>
        <td class="value-cell">{sub.is_gag ? i18n.t('hidden') : sub.replacement}</td>
        <td class="dim-cell">{sub.group_name || '-'}</td>
        <td class="value-cell">{previewSubstitution(sub)}</td>
        <td class="actions-cell">
          {#if editingSubID === sub.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineSubEdit(sub)}>{i18n.t('edit')}</button>
            {#if sub.id !== undefined}
              <button class="btn-link btn-danger" on:click={() => deleteSubstitution(sub.id!)}>{i18n.t('delete')}</button>
            {/if}
          {/if}
        </td>
      </tr>
      {#if editingSubID === sub.id}
        <tr class="inline-edit-row">
          <td colspan="7">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineSubEdit, cancel: cancelInlineSubEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('position')} <input class="inline-position-input" type="number" bind:value={editingSubDraft.position} aria-label={i18n.t('substitutionPositionAria')} /></label>
                <div class="inline-field-wide inline-pattern-field">{i18n.t('pattern')} <PatternInput bind:pattern={editingSubDraft.pattern} bind:syntax={editingSubDraft.pattern_syntax} ariaLabel={i18n.t('substitutionPatternAria')} {locale} /></div>
                <label class="inline-field-wide">{i18n.t('replacement')} <input type="text" bind:value={editingSubDraft.replacement} aria-label={i18n.t('substitutionReplacementAria')} disabled={editingSubDraft.is_gag} /></label>
                <label>{i18n.t('group')} <input type="text" bind:value={editingSubDraft.group_name} aria-label={i18n.t('substitutionGroupAria')} /></label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingSubDraft.enabled} /> {i18n.t('enabled')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingSubDraft.is_gag} /> {i18n.t('gag')}</label>
                <div class="inline-field-wide sub-preview">{i18n.t('previewValue', { preview: previewSubstitution(editingSubDraft) })}</div>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineSubEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineSubEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineSubError}<div class="form-error inline-error">{inlineSubError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>

<style>
  .sub-preview { color: #9ba3af; font-family: monospace; font-size: 0.85rem; flex: 1; min-width: 180px; }
  .gag-row { background: rgba(231, 76, 60, 0.06); }
</style>
