import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  buildChoice,
  checkCustomForm,
  mountFirstRunWizard,
  wizardLanguageSetting,
  wizardLocale,
  type FirstRunChoice,
  type FirstRunWizardOptions,
} from './firstRunWizard';
import type { Locale } from './i18n';

function jsonResponse(status: number, body?: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function setup(overrides: Partial<FirstRunWizardOptions> = {}) {
  const app = document.createElement('div');
  app.className = 'app';
  const input = document.createElement('input');
  app.appendChild(input);
  document.body.appendChild(app);
  const submit = vi.fn<(choice: FirstRunChoice) => Promise<Response>>(async () => jsonResponse(204));
  const onDone = vi.fn();
  const onLocaleChange = vi.fn<(locale: Locale) => void>();
  const wizard = mountFirstRunWizard({
    container: document.body,
    app,
    locale: 'en',
    submit,
    onDone,
    onLocaleChange,
    loadFormats: async () => [
      { ref: 'builtin:rmud', title: 'RMUD' },
      { ref: 'builtin:diku-en', title: 'Diku-family (English) — starter' },
    ],
    ...overrides,
  });
  const q = <T extends Element = HTMLElement>(selector: string) => wizard.root.querySelector<T>(selector as never)! as unknown as T;
  const dialog = q('[role="dialog"]');
  const byLabel = (text: string) => {
    const label = [...wizard.root.querySelectorAll('label')].find((l) => l.textContent === text) as HTMLLabelElement | undefined;
    if (!label) throw new Error(`no label ${text}`);
    return document.getElementById(label.htmlFor) as HTMLInputElement;
  };
  const choose = (id: string) => {
    const radio = q<HTMLInputElement>(`[data-choice="${id}"] input`);
    radio.checked = true;
    radio.dispatchEvent(new Event('change'));
  };
  const finish = () => q<HTMLButtonElement>('.first-run-wizard__finish');
  const alert = () => q('[role="alert"]');
  const title = () => wizard.root.querySelector('h1')!.textContent;
  return { wizard, app, input, submit, onDone, onLocaleChange, dialog, byLabel, choose, finish, alert, title, q };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('first-run wizard', () => {
  afterEach(() => {
    document.body.innerHTML = '';
  });

  it('starts in the system language: ru* is Russian, anything else English', () => {
    expect(wizardLocale(['ru-RU', 'en-US'])).toBe('ru');
    expect(wizardLocale(['ru'])).toBe('ru');
    expect(wizardLocale(['en-US', 'ru-RU'])).toBe('en');
    expect(wizardLocale(['de-DE'])).toBe('en');
    expect(wizardLocale([])).toBe('en');
    expect(wizardLocale(undefined)).toBe('en');
  });

  it('is a modal dialog over an inert app, and nothing is chosen yet', () => {
    const { dialog, app, finish, title, q, wizard } = setup();
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    expect(document.getElementById(dialog.getAttribute('aria-labelledby')!)?.textContent).toBe('Welcome to RubyMUD');
    expect(title()).toBe('Welcome to RubyMUD');
    expect(app.inert).toBe(true);
    expect(finish().disabled).toBe(true);
    expect(q('.first-run-wizard__form').hidden).toBe(true);
    expect([...wizard.root.querySelectorAll('.first-run-wizard__choice-title')].map((el) => el.textContent))
      .toEqual(['RMUD (rmud.org)', 'Your own server', 'Empty profile']);
    wizard.destroy();
    expect(app.inert).toBe(false);
    expect(document.querySelector('.first-run-wizard')).toBeNull();
  });

  it('switches its language live without losing what was typed', () => {
    const { q, choose, byLabel, title, onLocaleChange, wizard } = setup();
    choose('custom');
    byLabel('Host').value = 'test.invalid';
    const ru = [...wizard.root.querySelectorAll<HTMLButtonElement>('.first-run-wizard__language')].find((b) => b.lang === 'ru')!;
    expect(ru.textContent).toBe('Русский');
    expect(ru.getAttribute('aria-pressed')).toBe('false');
    ru.click();
    expect(title()).toBe('Добро пожаловать в RubyMUD');
    expect(ru.getAttribute('aria-pressed')).toBe('true');
    expect(wizard.locale()).toBe('ru');
    expect(onLocaleChange).toHaveBeenLastCalledWith('ru');
    expect(byLabel('Адрес').value).toBe('test.invalid');
    expect(q('.first-run-wizard__finish').textContent).toBe('Готово');
    expect(q('[data-choice="custom"] .first-run-wizard__choice-title').textContent).toBe('Свой сервер');
    expect(q('.first-run-wizard__note').textContent).toContain('открытым текстом');
  });

  it('applies RMUD in the chosen language and hands over to the app', async () => {
    const { choose, finish, submit, onDone, wizard } = setup({ locale: 'ru' });
    choose('rmud');
    expect(finish().disabled).toBe(false);
    finish().click();
    await flush();
    expect(submit).toHaveBeenCalledWith({ preset: 'rmud', language: 'ru' });
    expect(onDone).toHaveBeenCalledTimes(1);
    expect(wizard.root.isConnected).toBe(true);
  });

  it('saves auto when the player keeps the system language', async () => {
    const { choose, finish, submit } = setup({ locale: 'ru', systemLocale: 'ru' });
    choose('rmud');
    finish().click();
    await flush();
    expect(submit).toHaveBeenCalledWith({ preset: 'rmud', language: 'auto' });
  });

  it('pins the other language when the player switches to it', async () => {
    const { choose, finish, submit, wizard } = setup({ locale: 'ru', systemLocale: 'ru' });
    const button = (lang: string) => [...wizard.root.querySelectorAll<HTMLButtonElement>('.first-run-wizard__language')].find((b) => b.lang === lang)!;
    button('en').click();
    choose('empty');
    finish().click();
    await flush();
    expect(submit).toHaveBeenLastCalledWith({ preset: 'empty', language: 'en' });
  });

  it('saves auto again after switching away and back', async () => {
    const { choose, finish, submit, wizard } = setup({ locale: 'en', systemLocale: 'en' });
    const button = (lang: string) => [...wizard.root.querySelectorAll<HTMLButtonElement>('.first-run-wizard__language')].find((b) => b.lang === lang)!;
    button('ru').click();
    button('en').click();
    choose('empty');
    finish().click();
    await flush();
    expect(submit).toHaveBeenCalledWith({ preset: 'empty', language: 'auto' });
  });

  it('wizardLanguageSetting: auto only for the system language', () => {
    expect(wizardLanguageSetting('ru', 'ru')).toBe('auto');
    expect(wizardLanguageSetting('en', 'ru')).toBe('en');
    expect(wizardLanguageSetting('en', 'en')).toBe('auto');
    expect(wizardLanguageSetting('ru', undefined)).toBe('ru');
  });

  it('applies an empty profile', async () => {
    const { choose, finish, submit, onDone } = setup();
    choose('empty');
    finish().click();
    await flush();
    expect(submit).toHaveBeenCalledWith({ preset: 'empty', language: 'en' });
    expect(onDone).toHaveBeenCalled();
  });

  it('checks the own-server form before sending and sends it as typed', async () => {
    const { choose, finish, submit, alert, byLabel, q } = setup();
    choose('custom');
    expect(q('.first-run-wizard__form').hidden).toBe(false);
    byLabel('Name').value = '  Test Location ';
    finish().click();
    await flush();
    expect(submit).not.toHaveBeenCalled();
    expect(alert().textContent).toBe('Enter the server address.');
    expect(byLabel('Host').getAttribute('aria-invalid')).toBe('true');

    byLabel('Host').value = ' 127.0.0.1 ';
    byLabel('Port').value = '70000';
    finish().click();
    await flush();
    expect(submit).not.toHaveBeenCalled();
    expect(alert().textContent).toBe('The port is a number from 1 to 65535.');

    byLabel('Port').value = '4000';
    (byLabel('Send after connecting') as unknown as HTMLTextAreaElement).value = 'scan\nlook';
    (q('.first-run-wizard__checkbox') as HTMLInputElement).checked = false;
    const format = byLabel('Room format') as unknown as HTMLSelectElement;
    format.value = 'builtin:rmud';
    finish().click();
    await flush();
    expect(submit).toHaveBeenCalledWith({
      preset: 'custom',
      language: 'en',
      server: {
        name: 'Test Location', host: '127.0.0.1', port: 4000,
        initial_commands: 'scan\nlook', mccp: false, mapper_format: 'builtin:rmud',
      },
    });
    expect(alert().hidden).toBe(true);
  });

  it('clears a field\'s error as soon as that field changes', async () => {
    const { choose, finish, alert, byLabel } = setup();
    choose('custom');
    byLabel('Name').value = 'Test Location';
    finish().click();
    await flush();
    expect(byLabel('Host').getAttribute('aria-invalid')).toBe('true');
    expect(alert().hidden).toBe(false);

    // Another field changing leaves the host error alone.
    byLabel('Port').value = '4001';
    byLabel('Port').dispatchEvent(new Event('input', { bubbles: true }));
    expect(byLabel('Host').getAttribute('aria-invalid')).toBe('true');
    expect(alert().hidden).toBe(false);

    byLabel('Host').value = '1';
    byLabel('Host').dispatchEvent(new Event('input', { bubbles: true }));
    expect(byLabel('Host').hasAttribute('aria-invalid')).toBe(false);
    expect(alert().hidden).toBe(true);
    expect(alert().textContent).toBe('');
  });

  it('clears a server-refused field when it changes', async () => {
    const submit = vi.fn(async () => jsonResponse(400, { error: 'format_unknown', field: 'mapper_format' }));
    const { choose, finish, alert, byLabel } = setup({ submit });
    choose('custom');
    byLabel('Name').value = 'Test Location';
    byLabel('Host').value = 'test.invalid';
    await flush();
    finish().click();
    await flush();
    const format = byLabel('Room format') as unknown as HTMLSelectElement;
    expect(format.getAttribute('aria-invalid')).toBe('true');
    format.value = 'builtin:rmud';
    format.dispatchEvent(new Event('change', { bubbles: true }));
    expect(format.hasAttribute('aria-invalid')).toBe(false);
    expect(alert().hidden).toBe(true);
  });

  it('defaults an own server to the generic room format and names every format', async () => {
    const { choose, byLabel, finish, submit } = setup();
    choose('custom');
    await flush();
    const format = byLabel('Room format') as unknown as HTMLSelectElement;
    // No "Default (RMUD)": an arbitrary MUD starts with the generic Diku
    // format; RMUD's own format is offered under its name.
    expect([...format.options].map((o) => [o.value, o.textContent]))
      .toEqual([['builtin:diku-en', 'Diku-family (English) — starter'], ['builtin:rmud', 'RMUD']]);
    expect(format.value).toBe('builtin:diku-en');
    byLabel('Name').value = 'Test Location';
    byLabel('Host').value = 'test.invalid';
    finish().click();
    await flush();
    expect(submit.mock.calls[0]![0].server?.mapper_format).toBe('builtin:diku-en');
  });

  describe('room format by host', () => {
    const withAlterAeon = async () => [
      { ref: 'builtin:rmud', title: 'RMUD' },
      { ref: 'builtin:diku-en', title: 'Diku-family (English) — starter' },
      { ref: 'builtin:alter-aeon', title: 'Alter Aeon', hosts: ['alteraeon.com'] },
    ];
    const typeHost = (byLabel: (text: string) => HTMLInputElement, value: string) => {
      byLabel('Host').value = value;
      byLabel('Host').dispatchEvent(new Event('input', { bubbles: true }));
    };

    it('picks alter-aeon for alteraeon.com; rmud.org and unknown hosts keep the generic default', async () => {
      const { choose, byLabel, finish, submit } = setup({ loadFormats: withAlterAeon });
      choose('custom');
      await flush();
      const format = byLabel('Room format') as unknown as HTMLSelectElement;
      expect(format.value).toBe('builtin:diku-en');
      typeHost(byLabel, 'WWW.AlterAeon.com');
      expect(format.value).toBe('builtin:alter-aeon');
      typeHost(byLabel, 'rmud.org');
      expect(format.value).toBe('builtin:diku-en');
      typeHost(byLabel, 'test.invalid');
      expect(format.value).toBe('builtin:diku-en');
      typeHost(byLabel, 'alteraeon.com');
      byLabel('Name').value = 'Test Location';
      finish().click();
      await flush();
      expect(submit.mock.calls[0]![0].server?.mapper_format).toBe('builtin:alter-aeon');
    });

    it('never overrides a format the player picked', async () => {
      const { choose, byLabel, finish, submit } = setup({ loadFormats: withAlterAeon });
      choose('custom');
      await flush();
      const format = byLabel('Room format') as unknown as HTMLSelectElement;
      format.value = 'builtin:rmud';
      format.dispatchEvent(new Event('change', { bubbles: true }));
      typeHost(byLabel, 'alteraeon.com');
      expect(format.value).toBe('builtin:rmud');
      byLabel('Name').value = 'Test Location';
      finish().click();
      await flush();
      expect(submit.mock.calls[0]![0].server?.mapper_format).toBe('builtin:rmud');
    });

    it('applies the host typed before the formats arrived', async () => {
      let resolve: (formats: Awaited<ReturnType<typeof withAlterAeon>>) => void = () => {};
      const pending = new Promise<Awaited<ReturnType<typeof withAlterAeon>>>((r) => { resolve = r; });
      const { choose, byLabel } = setup({ loadFormats: () => pending });
      choose('custom');
      typeHost(byLabel, 'alteraeon.com');
      resolve(await withAlterAeon());
      await flush();
      expect((byLabel('Room format') as unknown as HTMLSelectElement).value).toBe('builtin:alter-aeon');
    });
  });

  it('shows a refused field in the current language and lets the player retry', async () => {
    const submit = vi.fn(async () => jsonResponse(400, { error: 'host_invalid', field: 'host' }));
    const { choose, finish, alert, byLabel, onDone, wizard } = setup({ submit, locale: 'ru' });
    choose('custom');
    byLabel('Название').value = 'Test Location';
    byLabel('Адрес').value = 'test.invalid';
    finish().click();
    await flush();
    expect(onDone).not.toHaveBeenCalled();
    expect(alert().textContent).toBe('Введите имя хоста или IP-адрес, без порта и протокола.');
    expect(byLabel('Адрес').getAttribute('aria-invalid')).toBe('true');
    expect(finish().disabled).toBe(false);
    expect(finish().textContent).toBe('Готово');
    [...wizard.root.querySelectorAll<HTMLButtonElement>('.first-run-wizard__language')].find((b) => b.lang === 'en')!.click();
    expect(alert().textContent).toBe('Enter a host name or IP address, without a port or protocol.');
  });

  it('refuses a port in the host field before asking the server', async () => {
    const { choose, finish, alert, byLabel, submit } = setup();
    choose('custom');
    byLabel('Name').value = 'Test Location';
    byLabel('Host').value = 'mud.example.org:4000';
    finish().click();
    await flush();
    expect(submit).not.toHaveBeenCalled();
    expect(alert().textContent).toBe('Put the port in the Port field; enter only the host name here, such as mud.example.org.');
    expect(byLabel('Host').getAttribute('aria-invalid')).toBe('true');
  });

  it('shows the server refusing a port in the host field', async () => {
    const submit = vi.fn(async () => jsonResponse(400, { error: 'host_has_port', field: 'host' }));
    const { choose, finish, alert, byLabel } = setup({ submit, locale: 'ru' });
    choose('custom');
    byLabel('Название').value = 'Test Location';
    byLabel('Адрес').value = 'test.invalid';
    finish().click();
    await flush();
    expect(alert().textContent).toBe('Порт укажите в поле «Порт», а здесь — только имя хоста, например mud.example.org.');
  });

  it('goes on to the app when setup was already done elsewhere (409)', async () => {
    const { choose, finish, onDone } = setup({ submit: vi.fn(async () => jsonResponse(409, { error: 'first_run_done' })) });
    choose('empty');
    finish().click();
    await flush();
    expect(onDone).toHaveBeenCalled();
  });

  it('reports a failed request', async () => {
    const { choose, finish, alert } = setup({ submit: vi.fn(async () => { throw new Error('offline'); }) });
    choose('rmud');
    finish().click();
    await flush();
    expect(alert().textContent).toBe('Setup failed: offline');
  });

  it('keeps typed keys away from the app behind it', () => {
    const { byLabel, choose } = setup();
    choose('custom');
    const seen = vi.fn();
    window.addEventListener('keydown', seen);
    try {
      byLabel('Name').dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true }));
      expect(seen).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener('keydown', seen);
    }
  });

  it('checks the form like the server does', () => {
    const base = { name: 'Test Location', host: 'test.invalid', port: '4000', commands: '', mccp: true, format: '' };
    expect(checkCustomForm(base)).toBeNull();
    expect(checkCustomForm({ ...base, name: ' ' })?.key).toBe('wizardErrorNameRequired');
    expect(checkCustomForm({ ...base, name: 'ж'.repeat(65) })?.key).toBe('wizardErrorNameTooLong');
    expect(checkCustomForm({ ...base, name: 'ж'.repeat(64) })).toBeNull();
    expect(checkCustomForm({ ...base, host: '' })?.field).toBe('host');
    for (const host of ['mud.example.org:4000', '127.0.0.1:4000', '[::1]:4000', ' test.invalid:23 ']) {
      expect(checkCustomForm({ ...base, host }), host).toEqual({ field: 'host', key: 'wizardErrorHostHasPort' });
    }
    for (const host of ['telnet://test.invalid', 'test invalid', '-test.invalid', '[test.invalid]', 'test.invalid:telnet', 'a'.repeat(256)]) {
      expect(checkCustomForm({ ...base, host }), host).toEqual({ field: 'host', key: 'wizardErrorHostInvalid' });
    }
    // IPv6 is left to the server, which knows the address syntax.
    for (const host of ['127.0.0.1', 'Test-Location.invalid', '::1', '[::1]', 'fe80::1%eth0']) expect(checkCustomForm({ ...base, host }), host).toBeNull();
    for (const port of ['0', '65536', '', '40a0', '-1']) expect(checkCustomForm({ ...base, port })?.key, port).toBe('wizardErrorPortRange');
    expect(buildChoice('rmud', 'en', base)).toEqual({ preset: 'rmud', language: 'en' });
  });
});
