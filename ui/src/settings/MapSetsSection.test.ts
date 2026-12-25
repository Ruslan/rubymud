import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';
import MapSetsSection from './MapSetsSection.svelte';

const api = vi.hoisted(() => ({
  fetchMapSets: vi.fn(),
  importMapSet: vi.fn(),
  deleteMapSet: vi.fn(),
  createEmptyMapSet: vi.fn(),
}));

vi.mock('./api', () => api);

const mapSet = {
  id: 7,
  name: 'World',
  source_archive: 'world.zip',
  imported_at: null,
  zone_count: 2,
  room_count: 3,
  seam_count: 1,
  note: '',
  editable: false,
  forked_from_id: null,
};

async function settle() {
  for (let i = 0; i < 3; i += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await tick();
  }
}

describe('MapSetsSection', () => {
  let target: HTMLDivElement;
  let component: ReturnType<typeof mount>;

  afterEach(() => {
    if (component) unmount(component);
    target?.remove();
    vi.restoreAllMocks();
  });

  it('shows an import conflict, keeps its source labels, and blocks the button while uploading', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    let resolveUpload!: (value: Response) => void;
    api.importMapSet.mockReturnValue(new Promise<Response>((resolve) => { resolveUpload = resolve; }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });
    await settle();

    const input = target.querySelector<HTMLInputElement>('input[type=file]')!;
    Object.defineProperty(input, 'files', { value: [new File(['zip'], 'world.zip')], configurable: true });
    input.dispatchEvent(new Event('change', { bubbles: true }));
    await tick();
    const upload = Array.from(target.querySelectorAll('button')).find((button) => button.textContent?.includes('Import ZIP'))!;
    upload.click();
    await tick();
    expect(upload.disabled).toBe(true);
    expect(target.textContent).toContain('Importing...');

    resolveUpload(new Response(JSON.stringify({
      error: 'archive conflicts',
      conflicts: [{ kind: 'duplicate_zone', zone: 'A', x: 0, y: 0, l: 0, source: 'one.mm2', other_source: 'two.mm2' }],
      conflicts_truncated: false,
    }), { status: 400 }));
    await settle();
    expect(target.textContent).toContain('archive conflicts');
    expect(target.textContent).toContain('first: one.mm2');
    expect(target.textContent).toContain('again: two.mm2');
    expect(target.textContent).not.toContain('(0, 0, 0)');
  });

  it('deletes after confirmation, refreshes the visible list, and emits a map-set change event', async () => {
    api.fetchMapSets.mockResolvedValue([mapSet]);
    api.deleteMapSet.mockResolvedValue(new Response(JSON.stringify({ deleted: true }), { status: 200 }));
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const changed = vi.fn();
    window.addEventListener('map-sets-changed', changed);
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });
    await settle();

    const remove = Array.from(target.querySelectorAll('button')).find((button) => button.textContent === 'Delete')!;
    remove.click();
    await settle();
    expect(api.deleteMapSet).toHaveBeenCalledWith(7);
    expect(target.textContent).toContain('No map sets imported yet.');
    expect(changed).toHaveBeenCalledTimes(1);
    window.removeEventListener('map-sets-changed', changed);
  });

  it('does not let an older list response overwrite the refresh after import', async () => {
    let resolveInitial!: (value: typeof mapSet[]) => void;
    api.fetchMapSets
      .mockReturnValueOnce(new Promise<typeof mapSet[]>((resolve) => { resolveInitial = resolve; }))
      .mockResolvedValueOnce([mapSet]);
    api.importMapSet.mockResolvedValue(new Response(JSON.stringify({
      id: 8, name: 'New World', zone_count: 1, room_count: 1, seam_count: 0, unresolved: [], conflicts: [],
    }), { status: 200 }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });

    const input = target.querySelector<HTMLInputElement>('input[type=file]')!;
    Object.defineProperty(input, 'files', { value: [new File(['zip'], 'world.zip')], configurable: true });
    input.dispatchEvent(new Event('change', { bubbles: true }));
    await tick();
    Array.from(target.querySelectorAll('button')).find((button) => button.textContent?.includes('Import ZIP'))!.click();
    await settle();
    resolveInitial([]);
    await settle();

    expect(target.textContent).toContain('World');
    expect(target.textContent).not.toContain('No map sets imported yet.');
  });

  function chooseArchive() {
    const input = target.querySelector<HTMLInputElement>('input[type=file]')!;
    Object.defineProperty(input, 'files', { value: [new File(['zip'], 'glade.zip')], configurable: true });
    input.dispatchEvent(new Event('change', { bubbles: true }));
  }
  const importButton = () => Array.from(target.querySelectorAll('button')).find((button) => button.textContent?.includes('Import ZIP'))!;
  const activateBox = () => target.querySelector<HTMLInputElement>('input[type=checkbox]');
  const sessionSelect = () => target.querySelector<HTMLSelectElement>('.map-set-activate select');
  const imported = (extra: Record<string, unknown> = {}) => new Response(JSON.stringify({
    id: 8, name: 'glade', zone_count: 1, room_count: 2, seam_count: 0, unresolved: [], conflicts: [], ...extra,
  }), { status: 200 });

  it('offers to make the import active for the configured session, checked by default', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported({ active_session_id: 3 }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { sessions: [{ id: 3, name: 'Test Realm' }], sessionID: 3 } });
    await settle();

    const box = activateBox()!;
    expect(box.checked).toBe(true);
    expect(box.closest('label')?.textContent?.trim()).toBe('Make it active for session');
    expect(sessionSelect()!.selectedOptions[0]?.textContent).toBe('Test Realm');

    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    expect(api.importMapSet).toHaveBeenCalledWith(expect.any(File), 3);
    expect(target.querySelector('.map-import-result')?.textContent).toContain('Active for session Test Realm');
  });

  it('starts on the configured session among several and imports for the one chosen', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported({ active_session_id: 1 }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, {
      target,
      props: { sessions: [{ id: 1, name: 'default' }, { id: 3, name: 'Test Realm' }], sessionID: 3 },
    });
    await settle();

    const select = sessionSelect()!;
    expect(select.value).toBe('3');
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['default', 'Test Realm']);
    select.value = '1';
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await tick();
    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    expect(api.importMapSet).toHaveBeenCalledWith(expect.any(File), 1);
    expect(target.querySelector('.map-import-result')?.textContent).toContain('Active for session default');
  });

  it('disables the session choice while the box is unchecked', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { sessions: [{ id: 3, name: 'Test Realm' }], sessionID: 3 } });
    await settle();
    expect(sessionSelect()!.disabled).toBe(false);
    activateBox()!.click();
    await tick();
    expect(sessionSelect()!.disabled).toBe(true);
  });

  it('sends no session when the box is unchecked', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported());
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { sessions: [{ id: 3, name: 'Test Realm' }], sessionID: 3 } });
    await settle();

    activateBox()!.click();
    await tick();
    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    expect(api.importMapSet).toHaveBeenCalledWith(expect.any(File), null);
    expect(target.querySelector('.map-import-result')?.textContent).not.toContain('Active for session');
  });

  it('hides the box when there is no session', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported());
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { sessions: [] } });
    await settle();

    expect(activateBox()).toBeNull();
    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    expect(api.importMapSet).toHaveBeenCalledWith(expect.any(File), null);
  });

  it('keeps the import and shows a failed activation', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported({
      activation_error: 'session 3 not found', activation_error_code: 'mapper.admin.session_not_found',
    }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { sessions: [{ id: 3, name: 'Test Realm' }], sessionID: 3 } });
    await settle();

    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    const result = target.querySelector('.map-import-result')?.textContent ?? '';
    expect(result).toContain('glade');
    expect(result).toContain('Imported, but not made active for session Test Realm: session 3 not found');
  });

  const partialImport = () => imported({
    zone_count: 1,
    warnings: [
      { kind: 'empty_zone', zone: 'Пустошь', source: 'Пустошь.mm2 [entry 1 aa]' },
      { kind: 'duplicate_zone', zone: 'Заводь', source: 'Заводь.mm2 [entry 3 bb]', rooms: 5, other_source: 'Заводь .mm2 [entry 2 cc]', other_rooms: 1 },
      { kind: 'identical_zone', zone: 'Овраг', source: 'Овраг.mm2 [entry 4 dd]', other_source: 'Овраг .mm2 [entry 5 ee]' },
    ],
    warnings_truncated: true,
  });

  it('lists the files an import skipped', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(partialImport());
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });
    await settle();

    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    const result = target.querySelector('.map-import-result')!;
    expect(result.textContent).toContain('Skipped files:');
    const items = Array.from(result.querySelectorAll('li'));
    expect(items.map((li) => li.textContent)).toEqual([
      'Пустошь.mm2 [entry 1 aa]: no rooms, skipped',
      'zone Заводь: imported Заводь.mm2 [entry 3 bb] (5 rooms), skipped Заводь .mm2 [entry 2 cc] (1 room); the files differ',
      'zone Овраг: Овраг .mm2 [entry 5 ee] is a copy of Овраг.mm2 [entry 4 dd]; the file was imported once',
    ]);
    // The skipped differing copy is highlighted; the notes are not.
    expect(items.map((li) => li.classList.contains('map-import-skip-warning'))).toEqual([false, true, false]);
    expect(result.textContent).toContain('The list of skipped files was truncated.');
  });

  it('lists the files a refused import would have skipped', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(new Response(JSON.stringify({
      error: 'archive conflicts',
      conflicts: [{ kind: 'duplicate_zone', zone: 'Болото', x: 0, y: 0, l: 0, source: 'Болото.mm2', other_source: 'old/Болото.mm2' }],
      conflicts_truncated: false,
      warnings: [{ kind: 'empty_zone', zone: 'Пустошь', source: 'Пустошь.mm2' }],
      warnings_truncated: false,
    }), { status: 400 }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });
    await settle();

    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    const failure = target.querySelector('.map-import-failure')!;
    expect(failure.textContent).toContain('duplicate_zone - Болото - first: Болото.mm2 - again: old/Болото.mm2');
    expect(failure.textContent).toContain('Skipped files:');
    expect(failure.textContent).toContain('Пустошь.mm2: no rooms, skipped');
  });

  it('lists the files an import skipped in Russian', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(partialImport());
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { locale: 'ru' } });
    await settle();

    chooseArchive();
    await tick();
    Array.from(target.querySelectorAll('button')).find((button) => button.textContent?.includes('Импортировать ZIP'))!.click();
    await settle();
    const result = target.querySelector('.map-import-result')!;
    expect(result.textContent).toContain('Пропущенные файлы:');
    expect(Array.from(result.querySelectorAll('li')).map((li) => li.textContent)).toEqual([
      'Пустошь.mm2 [entry 1 aa]: нет комнат, файл пропущен',
      'зона Заводь: импортирован Заводь.mm2 [entry 3 bb] (5 комнат), пропущен Заводь .mm2 [entry 2 cc] (1 комната); файлы различаются',
      'зона Овраг: Овраг .mm2 [entry 5 ee] — копия Овраг.mm2 [entry 4 dd], файл импортирован один раз',
    ]);
    expect(result.textContent).toContain('Список пропущенных файлов сокращён.');
  });

  it('shows no skipped-file list for a clean import', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    api.importMapSet.mockResolvedValue(imported({ warnings: [], warnings_truncated: false }));
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target });
    await settle();

    chooseArchive();
    await tick();
    importButton().click();
    await settle();
    const result = target.querySelector('.map-import-result')!;
    expect(result.textContent).toContain('glade');
    expect(result.textContent).not.toContain('Skipped files:');
    expect(result.querySelector('li')).toBeNull();
  });

  it('names the session in Russian', async () => {
    api.fetchMapSets.mockResolvedValue([]);
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { locale: 'ru', sessions: [{ id: 3, name: 'RMUD' }], sessionID: 3 } });
    await settle();
    expect(activateBox()!.closest('label')?.textContent?.trim()).toBe('Сделать активным для сессии');
    expect(sessionSelect()!.getAttribute('aria-label')).toBe('Сессия, для которой сделать набор активным');
    expect(sessionSelect()!.selectedOptions[0]?.textContent).toBe('RMUD');
  });

  it('renders Russian mapper administration copy without translating map or archive names', async () => {
    api.fetchMapSets.mockResolvedValue([mapSet]);
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapSetsSection, { target, props: { locale: 'ru' } });
    await settle();

    expect(target.textContent).toContain('Наборы карт');
    expect(target.textContent).toContain('2 зоны, 3 комнаты, 1 переход');
    expect(target.textContent).toContain('World');
    expect(target.textContent).toContain('world.zip');
    expect(target.querySelector('input[type=file]')?.getAttribute('aria-label')).toBe('ZIP-архив карты');
  });

  describe('new empty map set', () => {
    const createBox = () => target.querySelector<HTMLElement>('.map-set-create')!;
    const nameInput = () => createBox().querySelector<HTMLInputElement>('input[type=text]')!;
    const createButton = () => createBox().querySelector<HTMLButtonElement>('button[type=submit]')!;
    const created = (extra: Record<string, unknown> = {}) => new Response(JSON.stringify({ id: 9, name: 'Shores', editable: true, ...extra }), { status: 200 });

    async function mountWith(session: { id: number; name: string } | null) {
      api.fetchMapSets.mockResolvedValue([]);
      target = document.createElement('div');
      document.body.append(target);
      component = mount(MapSetsSection, { target, props: { sessions: session ? [session] : [], sessionID: session?.id ?? null } });
      await settle();
    }

    async function typeName(value: string) {
      nameInput().value = value;
      nameInput().dispatchEvent(new Event('input', { bubbles: true }));
      await tick();
    }

    it('creates an empty set, activates it for the session and refreshes the list', async () => {
      api.createEmptyMapSet.mockReset();
      api.createEmptyMapSet.mockResolvedValue(created({ active_session_id: 3 }));
      const changed = vi.fn();
      window.addEventListener('map-sets-changed', changed);
      await mountWith({ id: 3, name: 'Test Realm' });
      expect(createButton().disabled).toBe(true);
      await typeName('  Shores ');
      expect(createButton().disabled).toBe(false);
      api.fetchMapSets.mockResolvedValue([{ ...mapSet, id: 9, name: 'Shores', source_archive: '', editable: true, zone_count: 0, room_count: 0, seam_count: 0 }]);
      createButton().click();
      await settle();
      window.removeEventListener('map-sets-changed', changed);
      expect(api.createEmptyMapSet).toHaveBeenCalledWith('Shores', 3);
      expect(createBox().textContent).toContain('Created empty map set "Shores". Active for session Test Realm');
      expect(nameInput().value).toBe('');
      expect(changed).toHaveBeenCalled();
      expect(target.querySelector('.map-sets-table')?.textContent).toContain('Shores');
      expect(target.querySelector('.map-sets-table')?.textContent).toContain('manual');
    });

    it('does not activate when unticked or without a session', async () => {
      api.createEmptyMapSet.mockReset();
      api.createEmptyMapSet.mockResolvedValue(created());
      await mountWith({ id: 3, name: 'Test Realm' });
      const box = target.querySelector<HTMLInputElement>('input[type=checkbox]')!;
      expect(target.querySelectorAll('input[type=checkbox]').length).toBe(1);
      box.click();
      await tick();
      await typeName('Shores');
      createButton().click();
      await settle();
      expect(api.createEmptyMapSet).toHaveBeenCalledWith('Shores', null);
      unmount(component);
      target.remove();

      api.createEmptyMapSet.mockReset();
      api.createEmptyMapSet.mockResolvedValue(created());
      await mountWith(null);
      expect(target.querySelector('input[type=checkbox]')).toBeNull();
      await typeName('Shores');
      createButton().click();
      await settle();
      expect(api.createEmptyMapSet).toHaveBeenCalledWith('Shores', null);
    });

    it('shows a refused name and a failed activation', async () => {
      api.createEmptyMapSet.mockReset();
      api.createEmptyMapSet.mockResolvedValueOnce(new Response(JSON.stringify({ error: 'a map set name is required', error_code: 'mapper.admin.invalid_map_set_name' }), { status: 400 }));
      await mountWith({ id: 3, name: 'Test Realm' });
      await typeName('x');
      createButton().click();
      await settle();
      expect(createBox().querySelector('.form-error')?.textContent).toContain('a map set name is required');

      api.createEmptyMapSet.mockResolvedValueOnce(created({ activation_error: 'session 3 not found', activation_error_code: 'mapper.admin.session_not_found' }));
      await typeName('Shores');
      createButton().click();
      await settle();
      expect(createBox().textContent).toContain('Created, but not made active for session Test Realm: session 3 not found');
    });
  });
});
