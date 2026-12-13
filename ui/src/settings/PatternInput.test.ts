import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import PatternInput from './PatternInput.svelte';
import TriggersSection from './TriggersSection.svelte';
import SubstitutionsSection from './SubstitutionsSection.svelte';
import { priorityOf, syntaxOf, withExplicitSyntax } from './patternSyntax';
import type { Substitute, Trigger } from './types';

const api = vi.hoisted(() => ({ previewPatternRequest: vi.fn() }));
vi.mock('./api', () => api);

async function settle() {
  for (let i = 0; i < 4; i += 1) {
    await new Promise((resolve) => setTimeout(resolve, 0));
    await tick();
  }
}

let target: HTMLDivElement | undefined;
let component: ReturnType<typeof mount> | undefined;

function host(): HTMLDivElement {
  target = document.createElement('div');
  document.body.append(target);
  return target;
}

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  target?.remove();
  target = undefined;
  api.previewPatternRequest.mockReset();
});

function select(root: HTMLElement): HTMLSelectElement {
  return root.querySelector<HTMLSelectElement>('select.pattern-syntax')!;
}

describe('PatternInput', () => {
  it('shows the stored mode and the regexp a simple pattern compiles to, as the server says', async () => {
    api.previewPatternRequest.mockResolvedValue({ syntax: 'pattern', regex: '(.*?) ударил (.*)', valid: true });
    const root = host();
    component = mount(PatternInput, { target: root, props: { pattern: '%1 ударил %2', syntax: 'pattern', previewDelay: 0, locale: 'en' } });
    await settle();

    expect(select(root).value).toBe('pattern');
    expect(api.previewPatternRequest).toHaveBeenLastCalledWith({ syntax: 'pattern', pattern: '%1 ударил %2' });
    const preview = root.querySelector('[data-testid=pattern-preview]')!;
    expect(preview.textContent).toContain('Regex:');
    expect(preview.querySelector('code')!.textContent).toBe('(.*?) ударил (.*)');
  });

  it('keeps a regexp in regex mode and shows no translation for it', async () => {
    api.previewPatternRequest.mockResolvedValue({ syntax: 'regex', regex: '^(\\w+) waves$', valid: true });
    const root = host();
    component = mount(PatternInput, { target: root, props: { pattern: '^(\\w+) waves$', syntax: 'regex', previewDelay: 0, locale: 'en' } });
    await settle();

    expect(select(root).value).toBe('regex');
    expect(root.querySelector('[data-testid=pattern-preview] code')).toBeNull();
    expect(root.querySelector('[data-testid=pattern-preview]')!.textContent).not.toContain('Regex:');
  });

  it('switching the mode reinterprets the same text and never rewrites it', async () => {
    api.previewPatternRequest.mockImplementation(async ({ syntax }: { syntax: string }) => (
      syntax === 'pattern'
        ? { syntax: 'pattern', regex: 'HP \\(%d\\)', valid: true }
        : { syntax: 'regex', regex: 'HP (%d)', valid: true }
    ));
    const root = host();
    component = mount(PatternInput, { target: root, props: { pattern: 'HP (%d)', syntax: 'regex', previewDelay: 0, locale: 'en' } });
    await settle();
    expect(root.querySelector('[data-testid=pattern-preview] code')).toBeNull();

    const mode = select(root);
    mode.value = 'pattern';
    mode.dispatchEvent(new Event('change', { bubbles: true }));
    flushSync();
    await settle();

    expect(api.previewPatternRequest).toHaveBeenLastCalledWith({ syntax: 'pattern', pattern: 'HP (%d)' });
    expect(root.querySelector<HTMLInputElement>('input[type=text]')!.value).toBe('HP (%d)');
    expect(root.querySelector('[data-testid=pattern-preview] code')!.textContent).toBe('HP \\(%d\\)');
  });

  it('reports a pattern the server cannot translate, and an unreachable preview as unavailable', async () => {
    api.previewPatternRequest.mockResolvedValueOnce({ syntax: 'pattern', regex: '', valid: false, error: '%1 is used twice' });
    const root = host();
    component = mount(PatternInput, { target: root, props: { pattern: '%1 и %1', syntax: 'pattern', previewDelay: 0, locale: 'en' } });
    await settle();
    expect(root.querySelector('[data-testid=pattern-preview]')!.textContent).toContain('Invalid: %1 is used twice');

    unmount(component);
    target!.remove();
    api.previewPatternRequest.mockRejectedValueOnce(new Error('offline'));
    const again = host();
    component = mount(PatternInput, { target: again, props: { pattern: '(?i)$target', syntax: 'regex', previewDelay: 0, locale: 'en' } });
    await settle();
    expect(again.querySelector('[data-testid=pattern-preview]')!.textContent).toContain('Preview unavailable');
    // Never the misleading "(invalid regex)" a browser RegExp would report.
    expect(again.textContent).not.toContain('invalid');
  });
});

describe('patternSyntax helpers', () => {
  it('never guesses a mode from the text: no stored syntax means regex', () => {
    expect(syntaxOf({ pattern_syntax: 'pattern' })).toBe('pattern');
    expect(syntaxOf({ pattern_syntax: 'regex' })).toBe('regex');
    expect(syntaxOf({})).toBe('regex');
    expect(withExplicitSyntax({ pattern: '%1 hits' } as Trigger).pattern_syntax).toBe('regex');
    expect(priorityOf({})).toBe(5);
    expect(priorityOf({ priority: 0 })).toBe(0);
  });
});

const noop = () => {};
const trigger = (over: Partial<Trigger>): Trigger => ({
  name: '', pattern: '', command: 'x', enabled: true, is_button: false, stop_after_match: false, group_name: '', ...over,
});

describe('TriggersSection pattern modes', () => {
  it('shows each rule in the mode it was written in, and the inline editor opens in that mode', async () => {
    api.previewPatternRequest.mockResolvedValue({ syntax: 'regex', regex: '', valid: true });
    const triggers = [
      trigger({ id: 1, pattern: '^(\\w+) waves$', pattern_syntax: 'regex', priority: 1 }),
      trigger({ id: 2, pattern: '%1 waves', pattern_syntax: 'pattern' }),
      trigger({ id: 3, pattern: '(.+) bows' }),
      trigger({ id: 4, pattern: 'last', pattern_syntax: 'pattern' }),
    ];
    const root = host();
    component = mount(TriggersSection, {
      target: root,
      props: {
        currentProfile: { id: 1, name: 'default', description: '' }, locale: 'en', triggers,
        triggerEditor: trigger({ pattern_syntax: 'pattern', priority: 5 }),
        editingTriggerID: 3, editingTriggerDraft: withExplicitSyntax(triggers[2]!),
        addTrigger: noop, moveTrigger: noop, toggleTrigger: noop, startInlineTriggerEdit: noop,
        deleteTrigger: noop, saveInlineTriggerEdit: noop, cancelInlineTriggerEdit: noop,
      },
    });
    await settle();

    const badges = Array.from(root.querySelectorAll('tbody .syntax-badge')).map((b) => b.getAttribute('data-syntax'));
    expect(badges).toEqual(['regex', 'pattern', 'regex', 'pattern']);
    expect(root.querySelector('tbody .syntax-badge[data-syntax=pattern]')!.textContent).toBe('Pattern');

    // New rules start in the simple syntax; the stored regexp opens as a regexp.
    const editors = Array.from(root.querySelectorAll<HTMLSelectElement>('select.pattern-syntax')).map((s) => s.value);
    expect(editors).toEqual(['pattern', 'regex']);
    expect(root.querySelector<HTMLInputElement>('input[aria-label="Trigger pattern"]')!.value).toBe('(.+) bows');

    // Priority 1 sorts first and shows a badge; the arrows do not swap rules
    // of different priorities.
    const rows = root.querySelectorAll('tbody tr');
    expect(rows[0]!.querySelector('.priority-badge')!.textContent).toBe('P1');
    const down = rows[0]!.querySelectorAll<HTMLButtonElement>('.order-cell button')[1];
    expect(down!.disabled).toBe(true);
    const secondDown = rows[1]!.querySelectorAll<HTMLButtonElement>('.order-cell button')[1];
    expect(secondDown!.disabled).toBe(false);
  });
});

describe('SubstitutionsSection', () => {
  it('shows the mode of each substitution and gag', async () => {
    api.previewPatternRequest.mockResolvedValue({ syntax: 'pattern', regex: '', valid: true });
    const sub = (over: Partial<Substitute>): Substitute => ({ pattern: '', replacement: '', is_gag: false, enabled: true, group_name: '', ...over });
    const root = host();
    component = mount(SubstitutionsSection, {
      target: root,
      props: {
        currentProfile: { id: 1, name: 'default', description: '' }, locale: 'en',
        subs: [sub({ id: 1, pattern: '%1 arrives', pattern_syntax: 'pattern', replacement: '%1 comes' }), sub({ id: 2, pattern: '^A rat', is_gag: true })],
        subEditor: sub({ pattern_syntax: 'pattern' }), editingSubID: null, editingSubDraft: sub({}),
        previewSubstitution: () => 'preview', addSubstitution: noop, moveSubstitution: noop, toggleSubstitution: noop,
        startInlineSubEdit: noop, deleteSubstitution: noop, saveInlineSubEdit: noop, cancelInlineSubEdit: noop,
      },
    });
    await settle();
    const badges = Array.from(root.querySelectorAll('tbody .syntax-badge')).map((b) => b.getAttribute('data-syntax'));
    expect(badges).toEqual(['pattern', 'regex']);
    expect(Array.from(root.querySelectorAll('tbody .key-cell')).map((c) => c.textContent)).toEqual(['%1 arrives', '^A rat']);
  });
});
