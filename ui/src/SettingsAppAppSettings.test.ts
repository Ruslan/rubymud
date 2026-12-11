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
}));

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
