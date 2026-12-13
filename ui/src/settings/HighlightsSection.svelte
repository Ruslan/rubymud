<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { inlineEditKeys } from './inline-edit-keys';
  import PatternInput from './PatternInput.svelte';
  import { syntaxOf } from './patternSyntax';
  import type { Highlight, NamedColor, Profile } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let highlights: Highlight[] = [];
  export let highlightEditor: Highlight;
  export let editingHighlightID: number | null = null;
  export let editingHighlightDraft: Highlight;
  export let inlineHighlightError = '';

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);
  export let namedColorList: NamedColor[] = [];

  export let namedColorSelectValue: (value: string) => string;
  export let colorValueToHex: (value: string) => string;
  export let colorValueToCss: (value: string, fallback: string) => string;
  export let setHighlightColor: (field: 'fg' | 'bg', hex: string) => void;
  export let addHighlight: () => void | Promise<void>;
  export let moveHighlight: (highlight: Highlight, direction: -1 | 1) => void | Promise<void>;
  export let toggleHighlight: (highlight: Highlight, enabled: boolean) => void | Promise<void>;
  export let startInlineHighlightEdit: (highlight: Highlight) => void;
  export let deleteHighlight: (id: number) => void | Promise<void>;
  export let saveInlineHighlightEdit: () => void | Promise<void>;
  export let cancelInlineHighlightEdit: () => void;
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabHighlights')}</h2><p class="description">{i18n.t('highlightsDescription', { profile: currentProfile?.name ?? '' })}</p></header>
<div class="editor-box">
  {#if formError}<div class="form-error">{formError}</div>{/if}
  <div class="form-grid">
    <div class="form-row pattern-row">
      <PatternInput bind:pattern={highlightEditor.pattern} bind:syntax={highlightEditor.pattern_syntax} placeholder={i18n.t('patternPlaceholder')} {locale} />
      <input type="text" bind:value={highlightEditor.group_name} placeholder={i18n.t('groupName')} />
    </div>
    <div class="form-row color-controls">
      <label class="color-field">
        <span>{i18n.t('fgShort')}</span>
        <select
          value={namedColorSelectValue(highlightEditor.fg)}
          on:change={(e) => {
            const v = (e.currentTarget as HTMLSelectElement).value;
            if (v !== '__custom__') highlightEditor = { ...highlightEditor, fg: v };
          }}
        >
          <option value="">{i18n.t('colorDefault')}</option>
          {#each namedColorList as c}
            <option value={c.name}>{c.name}</option>
          {/each}
          {#if namedColorSelectValue(highlightEditor.fg) === '__custom__'}
            <option value="__custom__">{i18n.t('colorCustom')}</option>
          {/if}
        </select>
        <input type="color" value={colorValueToHex(highlightEditor.fg)} on:input={(event) => setHighlightColor('fg', (event.currentTarget as HTMLInputElement).value)} />
        <button type="button" class="btn-icon reset-btn" aria-label={i18n.t('resetForeground')} title={i18n.t('resetForeground')} on:click={() => highlightEditor = { ...highlightEditor, fg: '' }}>✕</button>
        <code>{highlightEditor.fg || i18n.t('colorDefault')}</code>
      </label>
      <label class="color-field">
        <span>{i18n.t('bgShort')}</span>
        <select
          value={namedColorSelectValue(highlightEditor.bg)}
          on:change={(e) => {
            const v = (e.currentTarget as HTMLSelectElement).value;
            if (v !== '__custom__') highlightEditor = { ...highlightEditor, bg: v };
          }}
        >
          <option value="">{i18n.t('colorDefault')}</option>
          {#each namedColorList as c}
            <option value={c.name}>{c.name}</option>
          {/each}
          {#if namedColorSelectValue(highlightEditor.bg) === '__custom__'}
            <option value="__custom__">{i18n.t('colorCustom')}</option>
          {/if}
        </select>
        <input type="color" value={colorValueToHex(highlightEditor.bg)} on:input={(event) => setHighlightColor('bg', (event.currentTarget as HTMLInputElement).value)} />
        <button type="button" class="btn-icon reset-btn" aria-label={i18n.t('resetBackground')} title={i18n.t('resetBackground')} on:click={() => highlightEditor = { ...highlightEditor, bg: '' }}>✕</button>
        <code>{highlightEditor.bg || i18n.t('colorDefault')}</code>
      </label>
    </div>
    <div class="form-row options-row">
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.enabled} /> {i18n.t('enabled')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.bold} /> {i18n.t('bold')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.faint} /> {i18n.t('faint')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.italic} /> {i18n.t('italic')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.underline} /> {i18n.t('underline')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.strikethrough} /> {i18n.t('strikethrough')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.blink} /> {i18n.t('blink')}</label>
      <label class="checkbox-label"><input type="checkbox" bind:checked={highlightEditor.reverse} /> {i18n.t('reverse')}</label>
      <button class="btn-primary" on:click={addHighlight}>
        {i18n.t('add')}
      </button>
    </div>
  </div>
</div>
<table class="data-table">
  <thead><tr><th style="width: 60px">{i18n.t('order')}</th><th style="width: 72px">{i18n.t('status')}</th><th>{i18n.t('pattern')}</th><th>{i18n.t('colors')}</th><th>{i18n.t('group')}</th><th>{i18n.t('preview')}</th><th style="width: 140px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each highlights as h, i}
      <tr>
        <td class="order-cell">
           <button class="btn-icon" disabled={editingHighlightID === h.id || i === 0} on:click={() => moveHighlight(h, -1)} title={i18n.t('moveUp')} aria-label={i18n.t('moveUp')}>▲</button>
           <button class="btn-icon" disabled={editingHighlightID === h.id || i === highlights.length - 1} on:click={() => moveHighlight(h, 1)} title={i18n.t('moveDown')} aria-label={i18n.t('moveDown')}>▼</button>
        </td>
        <td>
          <label class="toggle-label">
            <input type="checkbox" checked={h.enabled} disabled={editingHighlightID === h.id} on:change={(event) => toggleHighlight(h, (event.currentTarget as HTMLInputElement).checked)} />
            <span class="status-dot {h.enabled ? 'on' : 'off'}" title={h.enabled ? i18n.t('enabled') : i18n.t('disabled')}></span>
          </label>
        </td>
        <td><div class="key-cell">{h.pattern}</div><span class="syntax-badge" data-syntax={syntaxOf(h)}>{syntaxOf(h) === 'pattern' ? i18n.t('syntaxPattern') : i18n.t('syntaxRegex')}</span></td>
        <td class="dim-cell">
          <div class="color-preview">
            <span class="color-chip" style="background: {colorValueToCss(h.fg, '#cccccc')}"></span> {h.fg || i18n.t('colorDefaultShort')}
            <span class="color-chip" style="background: {colorValueToCss(h.bg, '#333333')}"></span> {h.bg || i18n.t('colorDefaultShort')}
          </div>
        </td>
        <td class="dim-cell">{h.group_name || '-'}</td>
        <td class="value-cell">
          <span style="
            color: {h.reverse ? colorValueToCss(h.bg, '#111111') : colorValueToCss(h.fg, '#eeeeee')};
            background: {h.reverse ? colorValueToCss(h.fg, '#eeeeee') : colorValueToCss(h.bg, 'transparent')};
            font-weight: {h.bold ? 'bold' : 'normal'};
            opacity: {h.faint ? '0.6' : '1'};
            font-style: {h.italic ? 'italic' : 'normal'};
            text-decoration: {h.underline ? (h.strikethrough ? 'underline line-through' : 'underline') : (h.strikethrough ? 'line-through' : 'none')};
            animation: {h.blink ? 'blink 1s infinite' : 'none'}
          ">
            {i18n.t('sampleText')}
          </span>
        </td>
        <td class="actions-cell">
          {#if editingHighlightID === h.id}
            <span class="editing-indicator">{i18n.t('editing')}</span>
          {:else}
            <button class="btn-link" on:click={() => startInlineHighlightEdit(h)}>{i18n.t('edit')}</button>
            <button class="btn-link btn-danger" on:click={() => deleteHighlight(h.id!)}>{i18n.t('delete')}</button>
          {/if}
        </td>
      </tr>
      {#if editingHighlightID === h.id}
        <tr class="inline-edit-row">
          <td colspan="7">
            <div class="inline-edit-panel" use:inlineEditKeys={{ save: saveInlineHighlightEdit, cancel: cancelInlineHighlightEdit }}>
              <div class="inline-edit-grid">
                <label>{i18n.t('position')} <input class="inline-position-input" type="number" bind:value={editingHighlightDraft.position} aria-label={i18n.t('highlightPositionAria')} /></label>
                <div class="inline-field-wide inline-pattern-field">{i18n.t('pattern')} <PatternInput bind:pattern={editingHighlightDraft.pattern} bind:syntax={editingHighlightDraft.pattern_syntax} ariaLabel={i18n.t('highlightPatternAria')} {locale} /></div>
                <label>{i18n.t('foreground')} <input type="text" bind:value={editingHighlightDraft.fg} aria-label={i18n.t('highlightForegroundAria')} placeholder={i18n.t('fgShort')} /></label>
                <label>{i18n.t('background')} <input type="text" bind:value={editingHighlightDraft.bg} aria-label={i18n.t('highlightBackgroundAria')} placeholder={i18n.t('bgShort')} /></label>
                <label>{i18n.t('group')} <input type="text" bind:value={editingHighlightDraft.group_name} aria-label={i18n.t('highlightGroupAria')} /></label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.enabled} /> {i18n.t('enabled')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.bold} /> {i18n.t('bold')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.faint} /> {i18n.t('faint')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.italic} /> {i18n.t('italic')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.underline} /> {i18n.t('underline')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.strikethrough} /> {i18n.t('strike')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.blink} /> {i18n.t('blink')}</label>
                <label class="checkbox-label inline-checkbox"><input type="checkbox" bind:checked={editingHighlightDraft.reverse} /> {i18n.t('reverse')}</label>
              </div>
              <div class="inline-edit-actions">
                <button class="btn-primary" on:click={saveInlineHighlightEdit}>{i18n.t('save')}</button>
                <button class="btn-link" on:click={cancelInlineHighlightEdit}>{i18n.t('cancel')}</button>
              </div>
              {#if inlineHighlightError}<div class="form-error inline-error">{inlineHighlightError}</div>{/if}
            </div>
          </td>
        </tr>
      {/if}
    {/each}
  </tbody>
</table>
</section>

<style>
  @keyframes -global-blink { 0% { opacity: 1; } 50% { opacity: 0.2; } 100% { opacity: 1; } }
  .color-field { display: flex; align-items: center; gap: 8px; color: #9ba3af; min-width: 0; }
  .color-field span { font-size: 0.85rem; min-width: 20px; }
  .color-field select { background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 4px 6px; border-radius: 6px; font-size: 0.85rem; }
  .color-field code { color: #e8edf2; background: #0d1117; border: 1px solid #30363d; border-radius: 6px; padding: 6px 8px; min-width: 72px; font-size: 0.85rem; }
  .reset-btn { color: #ff7b72; padding: 4px; border-radius: 50%; width: 24px; height: 24px; display: flex; align-items: center; justify-content: center; font-size: 14px; }
  .reset-btn:hover { background: rgba(248, 81, 73, 0.15); color: #f85149; }
  .color-controls { flex-wrap: wrap; }
  input[type="color"] { width: 36px; height: 32px; background: none; border: none; padding: 0; cursor: pointer; }
  .status-dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; vertical-align: middle; }
  .status-dot.on { background: #2ecc71; box-shadow: 0 0 5px #2ecc71; }
  .status-dot.off { background: #95a5a6; }
  .color-preview { display: flex; align-items: center; gap: 4px; }
  .color-chip { width: 12px; height: 12px; border-radius: 2px; border: 1px solid #444; }
</style>
