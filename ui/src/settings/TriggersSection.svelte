<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import PatternInput from './PatternInput.svelte';
  import { DEFAULT_TRIGGER_PRIORITY, priorityOf, syntaxOf } from './patternSyntax';
  import type { Profile, Trigger } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let triggers: Trigger[] = [];
  export let triggerEditor: Trigger;
  export let editingTriggerID: number | null = null;
  export let editingTriggerDraft: Trigger;
  export let inlineTriggerError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addTrigger: () => void | Promise<void>;
  export let moveTrigger: (trigger: Trigger, direction: -1 | 1) => void | Promise<void>;
  export let toggleTrigger: (trigger: Trigger, enabled: boolean) => void | Promise<void>;
  export let startInlineTriggerEdit: (trigger: Trigger) => void;
  export let deleteTrigger: (id: number) => void | Promise<void>;
  export let saveInlineTriggerEdit: () => void | Promise<void>;
  export let cancelInlineTriggerEdit: () => void;

  // buffer_action is a stored protocol value; only its label is translated.
  function routingHint(action: string, buffer: string): string {
    if (action === 'move') return i18n.t('routedMove', { buffer });
    if (action === 'copy') return i18n.t('routedCopy', { buffer });
    if (action === 'echo') return i18n.t('routedEcho', { buffer });
    return i18n.t('routedOther', { action, buffer });
  }

  // The arrows swap positions, which order rules only within one priority.
  function canMove(index: number, direction: -1 | 1): boolean {
    const other = triggers[index + direction];
    return other !== undefined && priorityOf(other) === priorityOf(triggers[index]);
  }
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabTriggers')}</h2><p class="description">{i18n.t('triggersDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-grid">
    <div class="form-row pattern-row"><input type="text" bind:value={triggerEditor.name} placeholder={i18n.t('triggerNamePlaceholder')} /><PatternInput bind:pattern={triggerEditor.pattern} bind:syntax={triggerEditor.pattern_syntax} placeholder={i18n.t('patternPlaceholder')} {locale} /></div>
    <div class="form-row"><input type="text" bind:value={triggerEditor.command} placeholder={i18n.t('command')} required /><input type="text" bind:value={triggerEditor.group_name} placeholder={i18n.t('groupName')} /><label class="priority-label" title={i18n.t('priorityTitle', { priority: priorityOf(triggerEditor) })}>{i18n.t('priority')} <input class="priority-input" type="number" min="0" bind:value={triggerEditor.priority} aria-label={i18n.t('triggerPriorityAria')} /></label></div>
    <div class="form-row" style="grid-template-columns: 120px 1fr;">
      <select bind:value={triggerEditor.buffer_action}>
        <option value="">{i18n.t('noRouting')}</option>
        <option value="move">{i18n.t('routeMove')}</option>
        <option value="copy">{i18n.t('routeCopy')}</option>
        <option value="echo">{i18n.t('routeEcho')}</option>
      </select>
      <input type="text" bind:value={triggerEditor.target_buffer} placeholder={i18n.t('targetBufferExample')} disabled={!triggerEditor.buffer_action} />
    </div>
    <div class="form-row options-row">
      <label class="checkbox-label"><input type="checkbox" bind:checked={triggerEditor.enabled} /> {i18n.t('enabled')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={triggerEditor.is_button} /> {i18n.t('isButton')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={triggerEditor.stop_after_match} /> {i18n.t('stopAfterMatchTitle')}</label>
      <button class="btn-primary" on:click={addTrigger}>
        {i18n.t('add')}
      </button>
    </div>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th style="width: 96px">{i18n.t('flags')}</th><th>{i18n.t('pattern')}</th><th>{i18n.t('command')}</th><th>{i18n.t('group')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each triggers as t, i}
      <tr>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingTriggerID === t.id || !canMove(i, -1)} on:click={() => moveTrigger(t, -1)} title={i > 0 && !canMove(i, -1) ? i18n.t('moveAcrossPriority') : i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingTriggerID === t.id || !canMove(i, 1)} on:click={() => moveTrigger(t, 1)} title={i < triggers.length - 1 && !canMove(i, 1) ? i18n.t('moveAcrossPriority') : i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
           {#if priorityOf(t) !== DEFAULT_TRIGGER_PRIORITY}<div class="priority-badge" title={i18n.t('priorityTitle', { priority: priorityOf(t) })}>P{priorityOf(t)}</div>{/if}
        </td>
        <td class="flags-cell">
          <div class="flags-wrapper">
            <label class="toggle-label" title={i18n.t('enabled')}>
              <input type="checkbox" checked={t.enabled} disabled={editingTriggerID === t.id} on:change={(event) => toggleTrigger(t, (event.currentTarget as HTMLInputElement).checked)} />
              <span class={t.enabled ? 'flag-on' : 'flag-off'}>●</span>
            </label>
            {#if t.is_button}<span class="flag-icon" title={i18n.t('isButton')}>⚡</span>{/if}
            {#if t.stop_after_match}<span class="flag-icon" title={i18n.t('stopAfterMatchTitle')}>🛑</span>{/if}
          </div>
        </td>
        <td>
          <div class="key-cell">{t.pattern}</div>
          <div class="comment-text"><span class="syntax-badge" data-syntax={syntaxOf(t)}>{syntaxOf(t) === 'pattern' ? i18n.t('syntaxPattern') : i18n.t('syntaxRegex')}</span> {t.name || i18n.t('noName')}</div>
        </td>
        <td class="value-cell">
          {t.command}
          {#if t.buffer_action && t.target_buffer}
            <div class="routing-hint" style="font-size:11px; color:#58a6ff; margin-top:2px;">{routingHint(t.buffer_action, t.target_buffer)}</div>
          {/if}
        </td>
        <td class="dim-cell">{t.group_name || '-'}</td>
        <td class="actions-cell">
          {#if editingTriggerID === t.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineTriggerEdit(t)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" on:click={() => deleteTrigger(t.id!)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingTriggerID === t.id}
        <tr class="inline-edit-row">
          <td colspan="6">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineTriggerEdit, cancel: cancelInlineTriggerEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('position')} <input class="inline-position-input" type="number" bind:value={editingTriggerDraft.position} aria-label={i18n.t('triggerPositionAria')} /></label>
                <label>{i18n.t('name')} <input type="text" bind:value={editingTriggerDraft.name} aria-label={i18n.t('triggerNameAria')} placeholder={i18n.t('name')} /></label>
                <div class="inline-field-wide inline-pattern-field">{i18n.t('pattern')} <PatternInput bind:pattern={editingTriggerDraft.pattern} bind:syntax={editingTriggerDraft.pattern_syntax} ariaLabel={i18n.t('triggerPatternAria')} {locale} /></div>
                <label>{i18n.t('priority')} <input class="inline-position-input" type="number" min="0" bind:value={editingTriggerDraft.priority} aria-label={i18n.t('triggerPriorityAria')} /></label>
                <label class="inline-field-wide">{i18n.t('command')} <input type="text" bind:value={editingTriggerDraft.command} aria-label={i18n.t('triggerCommandAria')} /></label>
                <label>{i18n.t('group')} <input type="text" bind:value={editingTriggerDraft.group_name} aria-label={i18n.t('triggerGroupAria')} /></label>
                <label>{i18n.t('routing')}
                  <select bind:value={editingTriggerDraft.buffer_action} aria-label={i18n.t('triggerBufferActionAria')}>
                    <option value="">{i18n.t('noRouting')}</option>
                    <option value="move">{i18n.t('routeMove')}</option>
                    <option value="copy">{i18n.t('routeCopy')}</option>
                    <option value="echo">{i18n.t('routeEcho')}</option>
                  </select>
                </label>
                <label>{i18n.t('targetBuffer')} <input type="text" bind:value={editingTriggerDraft.target_buffer} aria-label={i18n.t('triggerTargetBufferAria')} placeholder={i18n.t('targetBuffer')} disabled={!editingTriggerDraft.buffer_action} /></label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingTriggerDraft.enabled} /> {i18n.t('enabled')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingTriggerDraft.is_button} /> {i18n.t('button')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingTriggerDraft.stop_after_match} /> {i18n.t('stopAfterMatch')}</label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineTriggerEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineTriggerEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineTriggerError}<div class="form-error inline-error">{inlineTriggerError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>

<style>
  .comment-text { font-size: 0.75rem; color: #8e96a3; margin-top: 2px; font-style: italic; opacity: 0.8; }
  .inline-edit-grid select { width: 100%; box-sizing: border-box; }
  .pattern-row { align-items: flex-start; }
  .priority-label { display: flex; align-items: center; gap: 6px; color: #9ba3af; font-size: 0.85rem; flex: none; }
  .priority-input { max-width: 70px; }
  .priority-badge { font-size: 0.7rem; color: #9ecbff; margin-top: 2px; }
</style>
