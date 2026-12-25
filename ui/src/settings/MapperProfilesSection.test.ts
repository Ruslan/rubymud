import { afterEach, describe, expect, it, vi } from 'vitest';
import { mount, tick, unmount } from 'svelte';

import MapperProfilesSection from './MapperProfilesSection.svelte';
import { emptyMapperProfileForm } from './mapperProfileForm';
import { readResponseError } from './responseError';

describe('MapperProfilesSection', () => {
  let target: HTMLDivElement;
  let component: ReturnType<typeof mount>;

  afterEach(() => {
    if (component) unmount(component);
    target?.remove();
  });

  it('stops adding alternatives at the backend cap and explains why', async () => {
    const form = emptyMapperProfileForm();
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapperProfilesSection, {
      target,
      props: {
        mapperForm: form,
        saveMapperProfile: vi.fn(),
        validateMapperProfileDraft: vi.fn(),
        startMapperProfileEdit: vi.fn(),
        copyMapperProfile: vi.fn(),
        cancelMapperProfileEdit: vi.fn(),
        deleteMapperProfileRow: vi.fn(),
        replayMapperProfileDraft: vi.fn(),
        replayMapperProfileChanged: vi.fn(),
      },
    });

    const add = Array.from(target.querySelectorAll('button')).find((button) =>
      button.textContent?.includes('Alternative exits wording'),
    )!;
    for (let i = 0; i < 8; i += 1) {
      add.click();
      await tick();
    }

    expect(form.exits_alt).toHaveLength(8);
    expect(add.disabled).toBe(true);
    expect(target.textContent).toContain('Maximum 8 alternative exits wordings reached.');
  });

  it('invalidates replay state as soon as a draft field changes', async () => {
    const form = emptyMapperProfileForm();
    const replayMapperProfileChanged = vi.fn();
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapperProfilesSection, {
      target,
      props: {
        mapperForm: form,
        saveMapperProfile: vi.fn(),
        validateMapperProfileDraft: vi.fn(),
        startMapperProfileEdit: vi.fn(),
        copyMapperProfile: vi.fn(),
        cancelMapperProfileEdit: vi.fn(),
        deleteMapperProfileRow: vi.fn(),
        replayMapperProfileDraft: vi.fn(),
        replayMapperProfileChanged,
      },
    });
    replayMapperProfileChanged.mockClear();

    const guard = target.querySelector<HTMLInputElement>('[aria-label="Exits guard"]')!;
    guard.value = 'Changed:';
    guard.dispatchEvent(new Event('input', { bubbles: true }));
    await tick();

    expect(replayMapperProfileChanged).toHaveBeenCalledTimes(1);
  });

  it('renders Russian labels and aria copy while leaving patterns and commands untouched', async () => {
    const form = emptyMapperProfileForm();
    form.pattern = '^\\[ Exits:\\s*(.*?)\\s*\\]$';
    form.door_open = 'open door {dir_en}';
    form.scan_command = 'scan';
    form.scan_prefix_u = 'Наверху:';
    form.scan_hint_pattern = '^-\\s*(.*)$';
    form.obscured_lines = 'Здесь кромешная тьма.';
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapperProfilesSection, {
      target,
      props: {
        locale: 'ru', mapperForm: form,
        saveMapperProfile: vi.fn(), validateMapperProfileDraft: vi.fn(),
        startMapperProfileEdit: vi.fn(), copyMapperProfile: vi.fn(), cancelMapperProfileEdit: vi.fn(),
        deleteMapperProfileRow: vi.fn(), replayMapperProfileDraft: vi.fn(), replayMapperProfileChanged: vi.fn(),
      },
    });
    await tick();

    expect(target.textContent).toContain('Форматы комнат');
    expect(target.querySelector('em')?.textContent).toBe('внесённый в проект Go-детектор');
    expect(target.querySelector('[aria-label="Шаблон выходов"]')).not.toBeNull();
    expect(target.querySelector<HTMLInputElement>('[name="not-present"]')).toBeNull();
    expect(target.querySelector<HTMLInputElement>('[aria-label="Шаблон выходов"]')?.value).toBe(form.pattern);
    expect(target.querySelector<HTMLInputElement>('[aria-label="Команда открытия двери"]')?.value).toBe('open door {dir_en}');
    expect(target.querySelector<HTMLInputElement>('[aria-label="Команда обзора окрестностей"]')?.value).toBe('scan');
    expect(target.querySelector<HTMLInputElement>('[aria-label="Префикс обзора U"]')?.value).toBe('Наверху:');
    expect(target.querySelector<HTMLInputElement>('[aria-label="Шаблон подсказки обзора"]')?.value).toBe('^-\\s*(.*)$');
    expect(target.querySelector<HTMLTextAreaElement>('[aria-label="Строки невидимой комнаты"]')?.value).toBe('Здесь кромешная тьма.');
  });

  it.each([
    ['en', 'exits pattern must contain exactly one capture group'],
    ['ru', 'шаблон выходов должен содержать ровно одну группу захвата'],
  ] as const)('shows the replay validation envelope error in %s', async (locale, error) => {
    const mapperReplayError = await readResponseError(
      new Response(JSON.stringify({ ok: false, error }), { status: 400 }),
      'fallback',
    );
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapperProfilesSection, {
      target,
      props: {
        locale, mapperForm: emptyMapperProfileForm(), mapperReplayError,
        saveMapperProfile: vi.fn(), validateMapperProfileDraft: vi.fn(),
        startMapperProfileEdit: vi.fn(), copyMapperProfile: vi.fn(), cancelMapperProfileEdit: vi.fn(),
        deleteMapperProfileRow: vi.fn(), replayMapperProfileDraft: vi.fn(), replayMapperProfileChanged: vi.fn(),
      },
    });
    await tick();

    expect(target.querySelector('.replay-status')?.textContent).toBe(error);
  });

  function mountSection(props: Record<string, unknown>) {
    target = document.createElement('div');
    document.body.append(target);
    component = mount(MapperProfilesSection, {
      target,
      props: {
        mapperForm: emptyMapperProfileForm(),
        saveMapperProfile: vi.fn(), validateMapperProfileDraft: vi.fn(),
        startMapperProfileEdit: vi.fn(), copyMapperProfile: vi.fn(), cancelMapperProfileEdit: vi.fn(),
        deleteMapperProfileRow: vi.fn(), replayMapperProfileDraft: vi.fn(), replayMapperProfileChanged: vi.fn(),
        ...props,
      },
    });
  }

  it('edits movement refusals as one pattern per line and validates on blur', async () => {
    const form = emptyMapperProfileForm();
    form.refusals = '^Проход завален\\.$';
    const validateMapperProfileDraft = vi.fn();
    mountSection({ mapperForm: form, validateMapperProfileDraft });
    await tick();

    const area = target.querySelector<HTMLTextAreaElement>('[aria-label="Movement refusal patterns"]')!;
    expect(area.value).toBe('^Проход завален\\.$');
    expect(target.querySelector('[data-testid="refusals-legacy"]')).toBeNull();
    area.value = '^Проход завален\\.$\n^Вы слишком устали\\.$';
    area.dispatchEvent(new Event('input', { bubbles: true }));
    area.dispatchEvent(new Event('blur'));
    await tick();

    expect(form.refusals).toBe('^Проход завален\\.$\n^Вы слишком устали\\.$');
    expect(validateMapperProfileDraft).toHaveBeenCalled();
  });

  it('shows a legacy format\'s implicit rule and converts it on request', async () => {
    const form = { ...emptyMapperProfileForm(), refusals_legacy: true };
    const validateMapperProfileDraft = vi.fn();
    mountSection({ mapperForm: form, validateMapperProfileDraft });
    await tick();

    expect(target.querySelector('[data-testid="refusals-legacy"]')?.textContent).toContain('saved before refusal patterns existed');
    expect(target.querySelector('[aria-label="Movement refusal patterns"]')).toBeNull();
    const convert = Array.from(target.querySelectorAll('button')).find((b) => b.textContent === 'Edit as an explicit list')!;
    convert.click();
    await tick();

    const area = target.querySelector<HTMLTextAreaElement>('[aria-label="Movement refusal patterns"]')!;
    expect(area.value).toBe('(?i)не можете идти\n(?i)дверь закрыта\n(?i)ворота закрыты');
    expect(validateMapperProfileDraft).toHaveBeenCalled();
  });

  it('surfaces a refusal validation error and localizes the editor in Russian', async () => {
    const error = 'mapper: profile "x": refusal pattern "^.*$" matches an empty line: every blank line would cancel a queued move';
    mountSection({ locale: 'ru', mapperProfileError: error });
    await tick();

    expect(target.querySelector('.form-error')?.textContent).toBe(error);
    expect(target.textContent).toContain('Отказы в движении');
    expect(target.textContent).toContain('не завершает приглашение переводом строки или GA');
    expect(target.querySelector('[aria-label="Шаблоны отказов в движении"]')).not.toBeNull();
  });
});
