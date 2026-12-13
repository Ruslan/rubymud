<script lang="ts">
  // A rule pattern with its syntax: a simple %1 pattern or a Go regexp. The
  // syntax is part of the rule and shown as stored; switching it is the user's
  // choice and never rewrites the text. For a simple pattern the regexp it
  // compiles to is shown, asked of the server so it is exactly what the game
  // uses (the browser's RegExp is not Go's).
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import { previewPatternRequest } from './api';
  import type { PatternPreview, PatternSyntax } from './types';

  export let pattern = '';
  export let syntax: PatternSyntax = 'pattern';
  export let placeholder = '';
  export let ariaLabel = '';
  export let locale: Locale = readBootLocale();
  export let previewDelay = 150;

  $: i18n = createSettingsI18n(locale);

  let preview: PatternPreview | null = null;
  let previewFailed = false;
  let sequence = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;

  $: schedulePreview(pattern, syntax);

  function schedulePreview(text: string, mode: PatternSyntax) {
    const current = ++sequence;
    if (timer) clearTimeout(timer);
    if (!text.trim()) {
      preview = null;
      previewFailed = false;
      return;
    }
    timer = setTimeout(async () => {
      try {
        const result = await previewPatternRequest({ syntax: mode, pattern: text });
        if (current !== sequence) return;
        preview = result;
        previewFailed = false;
      } catch (_e) {
        if (current !== sequence) return;
        preview = null;
        previewFailed = true;
      }
    }, previewDelay);
  }
</script>

<div class="pattern-input">
  <div class="pattern-input-row">
    <select class="pattern-syntax" bind:value={syntax} aria-label={i18n.t('patternSyntaxAria')} title={i18n.t('patternSyntaxHelp')}>
      <option value="pattern">{i18n.t('syntaxPattern')}</option>
      <option value="regex">{i18n.t('syntaxRegex')}</option>
    </select>
    <input type="text" bind:value={pattern} {placeholder} aria-label={ariaLabel || placeholder} required />
  </div>
  {#if pattern.trim()}
    <div class="pattern-preview" data-testid="pattern-preview">
      {#if previewFailed}
        <span class="pattern-preview-muted">{i18n.t('patternPreviewUnavailable')}</span>
      {:else if preview && preview.error}
        <span class="pattern-preview-error">{i18n.t('patternPreviewError', { error: preview.error })}</span>
      {:else if preview && preview.syntax === 'pattern' && preview.syntax === syntax}
        <span class="pattern-preview-muted">{i18n.t('patternPreviewRegex')}</span> <code>{preview.regex}</code>
      {:else if syntax === 'pattern'}
        <span class="pattern-preview-muted">…</span>
      {/if}
    </div>
  {/if}
</div>

<style>
  .pattern-input { display: flex; flex-direction: column; gap: 4px; flex: 1; min-width: 0; }
  .pattern-input-row { display: flex; gap: 6px; align-items: center; }
  .pattern-syntax { background: #0d1117; border: 1px solid #30363d; color: #e8edf2; padding: 7px 6px; border-radius: 6px; flex: none; }
  .pattern-input-row input { width: 100%; box-sizing: border-box; }
  .pattern-preview { font-size: 0.8rem; min-height: 1em; word-break: break-all; }
  .pattern-preview code { font-family: monospace; color: #9ecbff; }
  .pattern-preview-muted { color: #8e96a3; }
  .pattern-preview-error { color: #ff7b72; }
</style>
