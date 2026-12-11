<script lang="ts">
  import './settings-section.css';
  import { readBootLocale, type Locale } from '../i18n';
  import { createSettingsI18n } from './settingsI18n';
  import type { Profile, RuleGroupSummary } from './types';

  export let currentProfile: Profile | undefined;
  export let formError = '';
  export let groups: RuleGroupSummary[] = [];
  export let toggleGroup: (groupName: string, enabled: boolean) => void | Promise<void>;

  export let locale: Locale = readBootLocale();
  $: i18n = createSettingsI18n(locale);
</script>

<section class="settings-section">
<header class="content-header"><h2>{i18n.t('tabGroups')}</h2><p class="description">{i18n.t('groupsDescription', { profile: currentProfile?.name ?? '' })}</p></header>
{#if formError}<div class="form-error">{formError}</div>{/if}
<table class="data-table">
  <thead><tr><th>{i18n.t('group')}</th><th>{i18n.t('rules')}</th><th>{i18n.t('enabled')}</th><th>{i18n.t('disabled')}</th><th style="width: 180px">{i18n.t('actions')}</th></tr></thead>
  <tbody>
    {#each groups as group}
      <tr>
        <td class="value-cell">{group.group_name || i18n.t('defaultGroup')}</td>
        <td class="dim-cell">{i18n.t('groupTotal', { count: group.total_count })}</td>
        <td class="dim-cell">{i18n.t('groupOn', { count: group.enabled_count })}</td>
        <td class="dim-cell">{i18n.t('groupOff', { count: group.disabled_count })}</td>
        <td class="actions-cell">
          <button class="btn-link" on:click={() => toggleGroup(group.group_name, true)}>{i18n.t('enable')}</button>
          <button class="btn-link btn-danger" on:click={() => toggleGroup(group.group_name, false)}>{i18n.t('disable')}</button>
        </td>
      </tr>
    {/each}
  </tbody>
</table>
</section>
