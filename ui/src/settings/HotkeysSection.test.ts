import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import HotkeysSection from './HotkeysSection.svelte';
import type { Hotkey } from './types';

let target: HTMLDivElement | undefined;
let component: ReturnType<typeof mount> | undefined;

afterEach(() => {
  if (component) unmount(component);
  component = undefined;
  target?.remove();
  target = undefined;
});

const existing: Hotkey = { id: 7, position: 1, shortcut: 'f1', command: 'score', mobile_row: 0, mobile_order: 0 };
const blank: Hotkey = { shortcut: '', command: '', mobile_row: 0, mobile_order: 0 };

function render(editing: boolean, actions: { save?: () => void; cancel?: () => void } = {}) {
  target = document.createElement('div');
  document.body.append(target);
  component = mount(HotkeysSection, {
    target,
    props: {
      currentProfile: { id: 1, name: 'Keys' } as never,
      hotkeys: [existing],
      hotkeyEditor: { ...blank },
      editingHotkeyID: editing ? existing.id! : null,
      editingHotkeyDraft: { ...existing },
      locale: 'en',
      addHotkey: vi.fn(),
      moveHotkey: vi.fn(),
      startInlineHotkeyEdit: vi.fn(),
      deleteHotkey: vi.fn(),
      saveInlineHotkeyEdit: actions.save ?? vi.fn(),
      cancelInlineHotkeyEdit: actions.cancel ?? vi.fn(),
    },
  });
  flushSync();
  return target;
}

function press(input: HTMLInputElement, init: KeyboardEventInit): KeyboardEvent {
  input.focus();
  const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init });
  input.dispatchEvent(event);
  flushSync();
  return event;
}

describe('the shortcut text field records keys that cannot be typed', () => {
  for (const editing of [false, true]) {
    const where = editing ? 'inline edit' : 'add form';
    const field = (root: HTMLElement) => root.querySelector<HTMLInputElement>(
      editing ? 'input[aria-label="Hotkey shortcut"]' : '.shortcut-add-field input[type="text"]',
    )!;

    it(`${where}: Numpad8 records num_8 and types no digit, NumLock on or off`, () => {
      const root = render(editing);
      const input = field(root);
      expect(press(input, { key: '8', code: 'Numpad8' }).defaultPrevented).toBe(true);
      expect(input.value).toBe('num_8');
      input.value = '';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      flushSync();
      expect(press(input, { key: 'ArrowUp', code: 'Numpad8' }).defaultPrevented).toBe(true);
      expect(input.value).toBe('num_8');
    });


    it(`${where}: Ctrl+Q records ctrl+q when it replaces the whole text`, () => {
      const input = field(render(editing));
      input.select();
      expect(press(input, { key: 'q', code: 'KeyQ', ctrlKey: true }).defaultPrevented).toBe(true);
      expect(input.value).toBe('ctrl+q');
    });

    it(`${where}: a plain letter is left to be typed`, () => {
      const input = field(render(editing));
      const before = input.value;
      expect(press(input, { key: 'a', code: 'KeyA' }).defaultPrevented).toBe(false);
      expect(input.value).toBe(before);
    });

    it(`${where}: Ctrl+V pastes, Shift+Left selects`, () => {
      const input = field(render(editing));
      input.select();
      expect(press(input, { key: 'v', code: 'KeyV', ctrlKey: true }).defaultPrevented).toBe(false);
      expect(press(input, { key: 'ArrowLeft', code: 'ArrowLeft', shiftKey: true }).defaultPrevented).toBe(false);
    });
  }

  it('inline edit: with a caret in the text, Ctrl+Q and Left are left to the field; a numpad key is recorded and left selected', async () => {
    const input = render(true).querySelector<HTMLInputElement>('input[aria-label="Hotkey shortcut"]')!;
    input.focus();
    input.setSelectionRange(2, 2);
    expect(press(input, { key: 'q', code: 'KeyQ', ctrlKey: true }).defaultPrevented).toBe(false);
    expect(press(input, { key: 'ArrowLeft', code: 'ArrowLeft' }).defaultPrevented).toBe(false);
    expect(input.value).toBe('f1');
    input.setSelectionRange(2, 2);
    expect(press(input, { key: 'ArrowUp', code: 'Numpad8' }).defaultPrevented).toBe(true);
    expect(input.value).toBe('num_8');
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect([input.selectionStart, input.selectionEnd]).toEqual([0, 5]);
    // The recorded text is selected, so a combination now replaces it.
    expect(press(input, { key: 'q', code: 'KeyQ', ctrlKey: true }).defaultPrevented).toBe(true);
    expect(input.value).toBe('ctrl+q');
  });

  it('inline edit: Enter still saves and Escape still cancels from the field', () => {
    const save = vi.fn();
    const cancel = vi.fn();
    const input = render(true, { save, cancel }).querySelector<HTMLInputElement>('input[aria-label="Hotkey shortcut"]')!;
    press(input, { key: 'Enter', code: 'NumpadEnter' });
    expect(save).toHaveBeenCalledTimes(1);
    press(input, { key: 'Escape', code: 'Escape' });
    expect(cancel).toHaveBeenCalledTimes(1);
    expect(input.value).toBe('f1');
  });

  it('"Capture Shortcut" records a numpad key and leaves no digit in the field', () => {
    const root = render(false);
    const input = root.querySelector<HTMLInputElement>('.shortcut-add-field input[type="text"]')!;
    const button = root.querySelector<HTMLButtonElement>('.shortcut-add-field button')!;
    button.click();
    flushSync();
    const event = press(input, { key: 'ArrowUp', code: 'Numpad8', shiftKey: true });
    expect(event.defaultPrevented).toBe(true);
    expect(input.value).toBe('shift+num_8');
  });

  // The capture listener runs in the window's capture phase, ahead of the
  // inline panel's own keydown handler: while capturing, Escape and Enter are
  // keys to record, not cancel and save.
  it('"Capture Shortcut" in an inline edit records Escape and Enter instead of cancelling or saving', () => {
    const save = vi.fn();
    const cancel = vi.fn();
    const root = render(true, { save, cancel });
    const input = root.querySelector<HTMLInputElement>('input[aria-label="Hotkey shortcut"]')!;
    const capture = () => {
      root.querySelector<HTMLButtonElement>('.capture-panel button')!.click();
      flushSync();
    };
    capture();
    expect(press(input, { key: 'Escape', code: 'Escape' }).defaultPrevented).toBe(true);
    expect(input.value).toBe('escape');
    capture();
    press(input, { key: 'Enter', code: 'Enter' });
    expect(input.value).toBe('enter');
    capture();
    press(input, { key: 'v', code: 'KeyV', ctrlKey: true });
    expect(input.value).toBe('ctrl+v');
    expect(cancel).not.toHaveBeenCalled();
    expect(save).not.toHaveBeenCalled();
    expect(root.querySelector('.inline-edit-panel')).not.toBeNull();
  });
});
