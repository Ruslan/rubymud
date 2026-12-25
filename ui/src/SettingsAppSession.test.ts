import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';

const api = vi.hoisted(() => ({
  fetchSessions: vi.fn(),
  fetchProfiles: vi.fn(),
  fetchColors: vi.fn(),
  fetchSessionVariables: vi.fn(),
  fetchMapSets: vi.fn(),
  createEmptyMapSet: vi.fn(),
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

const sessions = [
  { id: 1, name: 'default', mud_host: 'first.invalid', mud_port: 4000 },
  { id: 3, name: 'Quiet Realm', mud_host: 'second.invalid', mud_port: 5000 },
];

// Settings opened from a session's game window (the SETTINGS button, the map
// pane's links) carries that window's ?session_id=. It must configure that
// session, not the first one, and the Map Sets tab must say which session a
// new set is made active for.
describe('SettingsApp opened from a session window', () => {
  let app: ReturnType<typeof mount> | null = null;
  let target: HTMLElement;

  beforeEach(() => {
    api.fetchSessions.mockResolvedValue(sessions);
    api.fetchProfiles.mockResolvedValue([]);
    api.fetchColors.mockResolvedValue([]);
    api.fetchSessionVariables.mockResolvedValue([]);
    api.fetchMapSets.mockResolvedValue([]);
    target = document.createElement('div');
    document.body.appendChild(target);
  });

  afterEach(() => {
    if (app) unmount(app);
    app = null;
    target.remove();
    history.replaceState(null, '', '/');
    vi.clearAllMocks();
  });

  it('configures the opening session', async () => {
    history.replaceState(null, '', '/settings?session_id=3#variables');
    app = mount(SettingsApp, { target });
    await settle();
    expect(target.querySelector<HTMLSelectElement>('#session-selector')!.value).toBe('3');
    expect(api.fetchSessionVariables).toHaveBeenCalledWith(3);
    expect(api.fetchSessionVariables).not.toHaveBeenCalledWith(1);
  });

  it('falls back to the first session for an unknown or missing id', async () => {
    history.replaceState(null, '', '/settings?session_id=99#variables');
    app = mount(SettingsApp, { target });
    await settle();
    expect(target.querySelector<HTMLSelectElement>('#session-selector')!.value).toBe('1');
  });

  it('makes a new map set active for the opening session', async () => {
    history.replaceState(null, '', '/settings?session_id=3#map_sets');
    api.createEmptyMapSet.mockResolvedValue(new Response(JSON.stringify({ id: 9, name: 'Shores', active_session_id: 3 }), { status: 200 }));
    app = mount(SettingsApp, { target });
    await settle();

    const select = target.querySelector<HTMLSelectElement>('.map-set-activate select')!;
    expect(select.value).toBe('3');
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['default', 'Quiet Realm']);

    const name = target.querySelector<HTMLInputElement>('.map-set-create input[type=text]')!;
    name.value = 'Shores';
    name.dispatchEvent(new Event('input', { bubbles: true }));
    await tick();
    target.querySelector<HTMLButtonElement>('.map-set-create button[type=submit]')!.click();
    await settle();
    expect(api.createEmptyMapSet).toHaveBeenCalledWith('Shores', 3);
    expect(target.querySelector('.map-set-create')!.textContent).toContain('Active for session Quiet Realm');
  });
});
