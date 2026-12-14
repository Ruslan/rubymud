<script lang="ts">
  import './settings-section.css';
  import { tick } from 'svelte';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import { fieldShortcut, formatKeyboardShortcut } from './shortcut';
  import type { Hotkey, Profile } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let hotkeys: Hotkey[] = [];
  export let hotkeyEditor: Hotkey;
  export let editingHotkeyID: number | null = null;
  export let editingHotkeyDraft: Hotkey;
  export let inlineHotkeyError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);

  export let addHotkey: () => void | Promise<void>;
  export let moveHotkey: (hotkey: Hotkey, direction: -1 | 1) => void | Promise<void>;
  export let startInlineHotkeyEdit: (hotkey: Hotkey) => void;
  export let deleteHotkey: (id: number) => void | Promise<void>;
  export let saveInlineHotkeyEdit: () => void | Promise<void>;
  export let cancelInlineHotkeyEdit: () => void;

  const NEW_HOTKEY_CAPTURE_ID = -1;

  let capturingHotkeyID: number | null = null;
  let lastEditingHotkeyID: number | null = null;

  $: if (editingHotkeyID !== lastEditingHotkeyID) {
    capturingHotkeyID = null;
    lastEditingHotkeyID = editingHotkeyID;
  }

  function startCapture(hotkeyID: number | null) {
    if (hotkeyID === null) return;
    capturingHotkeyID = hotkeyID;
  }

  function cancelCapture() {
    capturingHotkeyID = null;
  }

  function handleCaptureKeydown(event: KeyboardEvent) {
    if (capturingHotkeyID === null) return;
    event.preventDefault();
    event.stopPropagation();
    const shortcut = formatKeyboardShortcut(event);
    if (!shortcut) return;
    if (capturingHotkeyID === NEW_HOTKEY_CAPTURE_ID) {
      hotkeyEditor = { ...hotkeyEditor, shortcut };
    } else if (capturingHotkeyID === editingHotkeyID) {
      editingHotkeyDraft = { ...editingHotkeyDraft, shortcut };
    }
    capturingHotkeyID = null;
  }

  // A key that cannot be typed as a name pressed in a shortcut field records
  // its shortcut instead (see fieldShortcut for which keys and when). The
  // recorded text is left selected, so the next key press replaces it.
  async function handleFieldKeydown(event: KeyboardEvent, field: 'new' | 'edit') {
    if (capturingHotkeyID !== null) return;
    const input = event.currentTarget as HTMLInputElement;
    const replacing = input.value === '' || (input.selectionStart === 0 && input.selectionEnd === input.value.length);
    const shortcut = fieldShortcut(event, replacing);
    if (!shortcut) return;
    event.preventDefault();
    event.stopPropagation();
    if (field === 'new') {
      hotkeyEditor = { ...hotkeyEditor, shortcut };
    } else {
      editingHotkeyDraft = { ...editingHotkeyDraft, shortcut };
    }
    await tick();
    if (document.activeElement === input) input.select();
  }
</script>

<!-- Capture phase: while "Capture Shortcut" records, every key press is its,
     before the inline edit panel sees Enter or Escape (Escape is recorded as
     "escape", not a cancel) and before the shortcut field's own handler. -->
<svelte:window on:keydown|capture={handleCaptureKeydown} />

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabHotkeys')}</h2><p class="description">{i18n.t('hotkeysDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-row">
    <div class="shortcut-add-field">
      <input type="text" bind:value={hotkeyEditor.shortcut} on:keydown={(event) => handleFieldKeydown(event, 'new')} placeholder={i18n.t('shortcutPlaceholder')} aria-label={i18n.t('shortcut')} required />
      <button class="btn-secondary" type="button" on:click={() => startCapture(NEW_HOTKEY_CAPTURE_ID)}>{capturingHotkeyID === NEW_HOTKEY_CAPTURE_ID ? i18n.t('capturing') : i18n.t('captureShortcut')}</button>
      {#if capturingHotkeyID === NEW_HOTKEY_CAPTURE_ID}
        <span class="capture-hint">{i18n.t('captureHint')}</span>
        <button class="btn-link" type="button" on:click={cancelCapture}>{i18n.t('cancelCapture')}</button>
      {/if}
    </div>
    <input type="text" bind:value={hotkeyEditor.command} placeholder={i18n.t('command')} required />
    <div class="form-row-group">
      <label class="compact-label">{i18n.t('mobRowLabel')} <input type="number" bind:value={hotkeyEditor.mobile_row} min="0" style="width: 60px" /></label>
      <label class="compact-label">{i18n.t('orderLabel')} <input type="number" bind:value={hotkeyEditor.mobile_order} min="0" style="width: 60px" /></label>
    </div>
    <button class="btn-primary" on:click={() => { cancelCapture(); addHotkey(); }}>
      {i18n.t('add')}
    </button>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th>{i18n.t('shortcut')}</th><th>{i18n.t('command')}</th><th style="width: 80px">{i18n.t('mobRow')}</th><th style="width: 80px">{i18n.t('mobOrder')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each hotkeys as h, i}
      <tr>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingHotkeyID === h.id || i === 0} on:click={() => moveHotkey(h, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingHotkeyID === h.id || i === hotkeys.length - 1} on:click={() => moveHotkey(h, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
        </td>
        <td class="key-cell">{h.shortcut}</td><td class="value-cell">{h.command}</td>
        <td class="dim-cell center-cell">{h.mobile_row || '-'}</td>
        <td class="dim-cell center-cell">{h.mobile_order || '-'}</td>
        <td class="actions-cell">
          {#if editingHotkeyID === h.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineHotkeyEdit(h)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" on:click={() => deleteHotkey(h.id!)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingHotkeyID === h.id}
        <tr class="inline-edit-row">
          <td colspan="6">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineHotkeyEdit, cancel: cancelInlineHotkeyEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('shortcut')} <input type="text" bind:value={editingHotkeyDraft.shortcut} on:keydown={(event) => handleFieldKeydown(event, 'edit')} placeholder={i18n.t('shortcutPlaceholder')} aria-label={i18n.t('hotkeyShortcutAria')} /></label>
                <div class="capture-panel">
                  <button class="btn-secondary" type="button" on:click={() => startCapture(editingHotkeyID)}>{capturingHotkeyID === h.id ? i18n.t('capturing') : i18n.t('captureShortcut')}</button>
                  {#if capturingHotkeyID === h.id}
                    <span class="capture-hint">{i18n.t('captureHint')}</span>
                    <button class="btn-link" type="button" on:click={cancelCapture}>{i18n.t('cancelCapture')}</button>
                  {/if}
                </div>
                <label class="inline-field-wide">{i18n.t('command')} <input type="text" bind:value={editingHotkeyDraft.command} aria-label={i18n.t('hotkeyCommandAria')} /></label>
                <label>{i18n.t('mobRow')} <input type="number" bind:value={editingHotkeyDraft.mobile_row} min="0" aria-label={i18n.t('hotkeyMobileRowAria')} /></label>
                <label>{i18n.t('order')} <input type="number" bind:value={editingHotkeyDraft.mobile_order} min="0" aria-label={i18n.t('hotkeyMobileOrderAria')} /></label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={() => { cancelCapture(); saveInlineHotkeyEdit(); }}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={() => { cancelCapture(); cancelInlineHotkeyEdit(); }}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineHotkeyError}<div class="form-error inline-error">{inlineHotkeyError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>

<style>
  .form-row-group { display: flex; gap: 12px; align-items: center; background: #111315; padding: 4px 12px; border-radius: 6px; border: 1px solid #30363d; }
  .shortcut-add-field { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .compact-label { font-size: 0.75rem; color: #9ba3af; white-space: nowrap; display: flex; align-items: center; gap: 6px; }
  .center-cell { text-align: center; }
  .capture-panel { display: flex; align-items: center; gap: 10px; min-height: 36px; flex-wrap: wrap; }
  .capture-hint { color: #9ba3af; font-size: 0.85rem; }
  .btn-secondary { background: #30363d; color: #e8edf2; border: 1px solid #30363d; padding: 8px 12px; border-radius: 6px; cursor: pointer; }
  .btn-secondary:hover { background: #3c444d; }
</style>
