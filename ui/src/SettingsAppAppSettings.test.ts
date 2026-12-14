import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

const api = vi.hoisted(() => ({
  fetchSessions: vi.fn(),
  fetchProfiles: vi.fn(),
  fetchColors: vi.fn(),
  fetchAppSettings: vi.fn(),
  fetchMCPSettings: vi.fn(),
  fetchWebAuthSettings: vi.fn(),
  saveAppSettingRequest: vi.fn(),
  fetchUpdateStatus: vi.fn(),
  checkForUpdateRequest: vi.fn(),
}));

const upToDate = {
  enabled: false, current_version: 'v0.3.0', development_build: false, update_available: false,
  dismissed: false, last_check_failed: false,
};
const newer = {
  ...upToDate, enabled: true, latest_version: 'v0.3.1', release_url: 'https://github.com/Ruslan/rubymud/releases/tag/v0.3.1',
  checked_at: '2026-12-11T10:00:00Z', update_available: true,
};

vi.mock('./settings/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./settings/api')>()),
  ...api,
}));

import SettingsApp from './SettingsApp.svelte';

async function settle() {
  for (let i = 0; i < 5; i += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await tick();
  }
}

describe('SettingsApp App tab', () => {
  let app: ReturnType<typeof mount> | null = null;
  let target: HTMLElement;

  beforeEach(() => {
    window.location.hash = '#app';
    api.fetchSessions.mockResolvedValue([]);
    api.fetchProfiles.mockResolvedValue([]);
    api.fetchColors.mockResolvedValue([]);
    api.fetchAppSettings.mockResolvedValue({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false, language: 'en',
    });
    api.fetchMCPSettings.mockResolvedValue({
      enabled: false, requested_enabled: false, effective_enabled: false, token_configured: false,
      externally_managed: false, enabled_externally_managed: false, token_externally_managed: false,
      listener_exposure: 'loopback',
    });
    api.fetchWebAuthSettings.mockResolvedValue({
      enabled: false, requested_enabled: false, effective_enabled: false, username: '',
      credential_configured: false, externally_managed: false, current_listener: '127.0.0.1:4444',
      current_exposure: 'loopback', configured_listener: '127.0.0.1:4444', configured_exposure: 'loopback',
      listener_externally_managed: false, restart_required: false,
    });
    api.saveAppSettingRequest.mockResolvedValue(new Response('settings store unavailable', { status: 500 }));
    api.fetchUpdateStatus.mockResolvedValue(upToDate);
    api.checkForUpdateRequest.mockResolvedValue(new Response(JSON.stringify(newer), { status: 200 }));
    target = document.createElement('div');
    document.body.appendChild(target);
  });

  afterEach(() => {
    if (app) unmount(app);
    app = null;
    target.remove();
    window.location.hash = '';
    vi.clearAllMocks();
  });

  it('reverts the #exec checkbox when its save fails', async () => {
    app = mount(SettingsApp, { target });
    await settle();
    const label = [...target.querySelectorAll('label')].find((el) => el.textContent?.includes('Allow #exec'))!;
    const checkbox = label.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    expect(checkbox.checked).toBe(false);

    checkbox.checked = true;
    checkbox.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();

    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('allow_exec_command', true);
    expect(target.textContent).toContain('settings store unavailable');
    expect(checkbox.checked).toBe(false);
  });

  it('keeps the #webfetch checkbox checked when its save succeeds', async () => {
    api.saveAppSettingRequest.mockResolvedValue(new Response(JSON.stringify({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: true, language: 'en',
    }), { status: 200 }));
    app = mount(SettingsApp, { target });
    await settle();
    const label = [...target.querySelectorAll('label')].find((el) => el.textContent?.includes('Allow #webfetch'))!;
    const checkbox = label.querySelector<HTMLInputElement>('input[type="checkbox"]')!;

    checkbox.checked = true;
    checkbox.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();

    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('allow_webfetch_command', true);
    expect(checkbox.checked).toBe(true);
  });

  it('reverts the language dropdown when its save fails', async () => {
    app = mount(SettingsApp, { target });
    await settle();
    const label = [...target.querySelectorAll('label')].find((el) => el.textContent?.includes('Language'))!;
    const select = label.querySelector<HTMLSelectElement>('select')!;
    expect(select.value).toBe('en');

    select.value = 'ru';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();

    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('language', 'ru');
    expect(target.textContent).toContain('settings store unavailable');
    expect(select.value).toBe('en');
  });

  function languageSelect(): HTMLSelectElement {
    const label = [...target.querySelectorAll('label')].find((el) => el.textContent?.includes('Language'))!;
    return label.querySelector<HTMLSelectElement>('select')!;
  }

  it('offers System, English and Русский, System naming the language it resolves to', async () => {
    api.fetchAppSettings.mockResolvedValue({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false,
      language: 'auto', language_effective: 'ru', language_system: 'ru', check_updates: false,
    });
    app = mount(SettingsApp, { target });
    await settle();
    flushSync();
    const select = languageSelect();
    expect([...select.options].map((option) => [option.value, option.textContent?.trim()])).toEqual([
      ['auto', 'System (Русский)'],
      ['en', 'English'],
      ['ru', 'Русский'],
    ]);
    expect(select.value).toBe('auto');

    // A failed switch to an explicit language goes back to System.
    select.value = 'en';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();
    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('language', 'en');
    expect(select.value).toBe('auto');
  });

  it('saves System as auto', async () => {
    api.fetchAppSettings.mockResolvedValue({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false,
      language: 'en', language_effective: 'en', language_system: 'en', check_updates: false,
    });
    app = mount(SettingsApp, { target });
    await settle();
    flushSync();
    const select = languageSelect();
    expect(select.options[0]!.textContent?.trim()).toBe('System (English)');
    expect(select.value).toBe('en');

    select.value = 'auto';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();
    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('language', 'auto');
    expect(select.value).toBe('en');
  });

  function updatesBox(): HTMLElement {
    return target.querySelector<HTMLElement>('.update-settings')!;
  }

  it('turning on Check for updates saves it, then checks only if due and shows the result', async () => {
    api.saveAppSettingRequest.mockResolvedValue(new Response(JSON.stringify({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false, language: 'en', check_updates: true,
    }), { status: 200 }));
    app = mount(SettingsApp, { target });
    await settle();
    const box = updatesBox();
    const checkbox = box.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    const checkNow = box.querySelector<HTMLButtonElement>('.update-check-now')!;
    expect(box.querySelector('label')?.textContent).toContain('Check for updates');
    expect(box.textContent).toContain('api.github.com');
    expect(checkbox.checked).toBe(false);
    expect(checkNow.disabled).toBe(true);
    expect(box.querySelector('.update-status')?.textContent).toContain('This version: v0.3.0');
    expect(box.querySelector('.update-status')?.textContent).toContain('Not checked yet');

    checkbox.checked = true;
    checkbox.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();

    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('check_updates', true);
    expect(api.checkForUpdateRequest).toHaveBeenCalledWith(true);
    expect(checkbox.checked).toBe(true);
    expect(checkNow.disabled).toBe(false);
    const status = box.querySelector('.update-status')!;
    expect(status.textContent).toContain('Version 0.3.1 is out');
    expect(status.querySelector('a')?.getAttribute('href')).toBe('https://github.com/Ruslan/rubymud/releases/tag/v0.3.1');
    expect(status.querySelector('a')?.getAttribute('target')).toBe('_blank');
    expect(status.textContent).toContain('Last checked:');
  });

  it('Check now asks regardless of the daily cadence and reports up to date', async () => {
    api.fetchAppSettings.mockResolvedValue({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false, language: 'en', check_updates: true,
    });
    api.checkForUpdateRequest.mockResolvedValue(new Response(JSON.stringify({
      ...upToDate, enabled: true, latest_version: 'v0.3.0', release_url: 'https://github.com/Ruslan/rubymud/releases/tag/v0.3.0',
      checked_at: '2026-12-11T10:00:00Z',
    }), { status: 200 }));
    app = mount(SettingsApp, { target });
    await settle();
    const checkNow = updatesBox().querySelector<HTMLButtonElement>('.update-check-now')!;
    expect(checkNow.disabled).toBe(false);
    checkNow.click();
    await settle();
    flushSync();
    expect(api.checkForUpdateRequest).toHaveBeenCalledWith(false);
    expect(updatesBox().querySelector('.update-status')?.textContent).toContain('Up to date (latest: 0.3.0)');
  });

  it('says when the last check failed and that a development build has nothing to compare', async () => {
    api.fetchAppSettings.mockResolvedValue({
      api_token: 'token', allow_exec_command: false, allow_webfetch_command: false, language: 'en', check_updates: true,
    });
    api.fetchUpdateStatus.mockResolvedValue({ ...newer, last_check_failed: true });
    app = mount(SettingsApp, { target });
    await settle();
    expect(updatesBox().textContent).toContain('Could not reach GitHub');
    unmount(app);
    app = null;

    api.fetchUpdateStatus.mockResolvedValue({ ...upToDate, enabled: true, current_version: 'dev', development_build: true });
    app = mount(SettingsApp, { target });
    await settle();
    expect(updatesBox().textContent).toContain('Development build');
    expect(updatesBox().querySelector<HTMLButtonElement>('.update-check-now')!.disabled).toBe(true);
  });

  it('reverts Check for updates when its save fails and makes no check', async () => {
    app = mount(SettingsApp, { target });
    await settle();
    const checkbox = updatesBox().querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    checkbox.checked = true;
    checkbox.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    flushSync();
    expect(api.saveAppSettingRequest).toHaveBeenCalledWith('check_updates', true);
    expect(checkbox.checked).toBe(false);
    expect(api.checkForUpdateRequest).not.toHaveBeenCalled();
  });

  function webAccessBox(): HTMLElement {
    return [...target.querySelectorAll<HTMLElement>('.editor-box')].find((el) => el.querySelector('h3')?.textContent === 'Web Access')!;
  }

  it('shows the Web Access controls in the server build', async () => {
    app = mount(SettingsApp, { target });
    await settle();
    const box = webAccessBox();
    expect(box.querySelector('input[type="checkbox"]')).not.toBeNull();
    expect(box.querySelector('.listener-form')).not.toBeNull();
  });

  it('replaces the Web Access controls with the server explanation in the desktop app', async () => {
    const reason = 'Web Access is not available here: the desktop app is local-only. Use the mudhost server build for network access.';
    api.fetchWebAuthSettings.mockResolvedValue({
      enabled: true, requested_enabled: true, effective_enabled: false, username: 'operator',
      credential_configured: true, externally_managed: false, current_listener: '127.0.0.1:24680',
      current_exposure: 'loopback', configured_listener: '0.0.0.0:8080', configured_exposure: 'network',
      listener_externally_managed: true, restart_required: false, desktop_mode: true, desktop_mode_reason: reason,
    });
    app = mount(SettingsApp, { target });
    await settle();
    const box = webAccessBox();
    expect(box.textContent).toContain(reason);
    expect(box.querySelector('input, button')).toBeNull();
    expect(box.querySelector('.listener-form')).toBeNull();
  });
});
