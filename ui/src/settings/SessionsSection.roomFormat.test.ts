import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';

import SessionsSection from './SessionsSection.svelte';

const api = vi.hoisted(() => ({
  fetchMapSets: vi.fn(), fetchActiveMapSet: vi.fn(), saveActiveMapSet: vi.fn(),
  fetchMapperProfiles: vi.fn(), fetchSessionMapperProfile: vi.fn(), saveSessionMapperProfile: vi.fn(),
}));
vi.mock('./api', () => api);

async function settle() {
  for (let i = 0; i < 3; i += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await tick();
  }
}

describe('SessionsSection room format after a session edit', () => {
  let target: HTMLDivElement;
  let component: ReturnType<typeof mount>;

  afterEach(() => {
    if (component) unmount(component);
    target?.remove();
    vi.restoreAllMocks();
  });

  // The server picks a host's room format when a save moves the session onto
  // it (go/internal/mapref); the selector must show that without a reload.
  it('reloads the stored format once the edit is saved', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.fetchActiveMapSet.mockResolvedValue({ active_map_set_id: null });
    api.fetchMapperProfiles.mockResolvedValue([
      { ref: 'builtin:rmud', id: 0, name: 'rmud', title: 'RMUD', builtin: true, provenance: 'verified', spec: null },
      { ref: 'builtin:alter-aeon', id: 0, name: 'alter-aeon', title: 'Alter Aeon', builtin: true, provenance: 'starter', spec: null, hosts: ['alteraeon.com'] },
    ]);
    api.fetchSessionMapperProfile
      .mockResolvedValueOnce({ mapper_format: '', active_name: 'RMUD', error: '' })
      .mockResolvedValue({ mapper_format: 'builtin:alter-aeon', active_name: 'Alter Aeon', error: '' });
    const session = { id: 11, name: 'Test Location', status: 'disconnected', mud_host: 'alteraeon.com', mud_port: 3000 } as never;
    const saveInlineSessionEdit = vi.fn(async () => {});
    target = document.createElement('div');
    document.body.append(target);
    component = mount(SessionsSection, {
      target,
      props: {
        locale: 'en', sessions: [session], currentSession: session,
        editingSessionID: 11, editingSessionDraft: { id: 11, name: 'Test Location', mud_host: 'alteraeon.com', mud_port: 3000 },
        sessionEditor: {}, sessionProfiles: [], profiles: [],
        addSession: vi.fn(), sessionAction: vi.fn(), viewSession: vi.fn(), startInlineSessionEdit: vi.fn(),
        deleteSession: vi.fn(), saveInlineSessionEdit, cancelInlineSessionEdit: vi.fn(),
        moveSessionProfile: vi.fn(), removeProfileFromSession: vi.fn(), addProfileToSession: vi.fn(),
      },
    });
    await settle();
    const select = target.querySelector<HTMLSelectElement>('[aria-label="Room format"]')!;
    expect(select.value).toBe('');

    const save = [...target.querySelectorAll<HTMLButtonElement>('.inline-edit-actions .btn-primary')][0]!;
    save.click();
    await settle();
    expect(saveInlineSessionEdit).toHaveBeenCalledTimes(1);
    expect(api.fetchSessionMapperProfile).toHaveBeenCalledTimes(2);
    expect(select.value).toBe('builtin:alter-aeon');
    expect(target.textContent).toContain('Currently using: Alter Aeon');
  });
});
