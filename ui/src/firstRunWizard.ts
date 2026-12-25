// The desktop app's first-run wizard. On a fresh database (no sessions, no
// profiles, no first-run marker) the server sets window.APP_FIRST_RUN_WIZARD
// and the main page shows this dialog over the app: a language switch and a
// choice of how to start. Finishing is one POST /api/first-run (applied in
// one transaction on the server); the page then reloads into the app.
//
// Adding a preset is a JSON file in go/internal/firstrun/presets plus an
// entry in `presetChoices` below (and its two catalog lines).

import { normalizeLocale, supportedLocale, type LanguageSetting, type Locale } from './i18n';
import { applyUiLocale, bindUiText, createUiI18n, type UiI18n, type UiMessageKey } from './uiI18n';
import { formatForHost } from './roomFormatHost';

declare global {
  // APP_SYSTEM_LANGUAGE: what the "auto" language resolves to on the
  // machine RubyMUD runs on (go/internal/i18n), set with the wizard flag.
  interface Window { APP_FIRST_RUN_WIZARD?: boolean; APP_SYSTEM_LANGUAGE?: string }
}

/** What POST /api/first-run takes (go/internal/firstrun.Choice). */
export interface FirstRunChoice {
  preset: string;
  /** auto when the player kept the system language. */
  language: LanguageSetting;
  server?: {
    name: string;
    host: string;
    port: number;
    initial_commands: string;
    mccp: boolean;
    mapper_format: string;
  };
}

/** A room format the own-server form can pick (GET /api/mapper-profiles). */
export interface WizardFormat {
  ref: string;
  title: string;
  /** Hosts whose sessions default to this format (mapref's host table). */
  hosts?: string[] | null;
}

export interface FirstRunWizardOptions {
  container: HTMLElement;
  /** The app behind the dialog; made inert while the dialog is open. */
  app?: HTMLElement | null;
  locale: Locale;
  /**
   * The system language. Finishing in it saves "auto", so the app keeps
   * following the system; finishing in the other language pins that one.
   */
  systemLocale?: Locale;
  /** Sends the choice; resolves to the HTTP response. */
  submit: (choice: FirstRunChoice) => Promise<Response>;
  /**
   * Room formats for the own-server form. The generic format is the default;
   * a host listed in a format's `hosts` selects that one instead, until the
   * player picks a format by hand.
   */
  loadFormats?: () => Promise<WizardFormat[]>;
  onLocaleChange?: (locale: Locale) => void;
  /** Called once setup is applied (or found already done). */
  onDone: () => void;
}

export interface FirstRunWizard {
  root: HTMLElement;
  locale(): Locale;
  destroy(): void;
}

// Must match go/internal/firstrun (MaxNameRunes); the server checks again.
export const MAX_NAME_CHARS = 64;
// go/internal/firstrun.MaxHostBytes (a DNS name; the host is ASCII).
const MAX_HOST_CHARS = 253;
const HOST_NAME = /^[A-Za-z0-9][A-Za-z0-9.-]*$/;
// Looks like an IPv6 address (hex digits, colons, dots, an optional %zone),
// bare or in brackets; the server parses it for real.
const IPV6_LIKE = /^(?=[^:]*:)[0-9A-Fa-f:.]+(%[^\]\s]+)?$|^\[(?=[^:]*:)[0-9A-Fa-f:.]+(%[^\]\s]+)?\]$/;
const IPV6_LIKE_BRACKETED = /^\[(?=[^:]*:)[0-9A-Fa-f:.]+(%[^\]\s]+)?\]$/;
// The room format an own server starts with. A session cannot go without one
// (an empty reference means RMUD's, mapref.DefaultDetectorKey), so an
// arbitrary MUD gets the generic Diku-family builtin rather than RMUD's.
export const GENERIC_FORMAT_REF = 'builtin:diku-en';
export const CUSTOM_CHOICE = 'custom';

interface ChoiceEntry {
  id: string;
  title: UiMessageKey;
  text: UiMessageKey;
}

const presetChoices: readonly ChoiceEntry[] = [
  { id: 'rmud', title: 'wizardRmudTitle', text: 'wizardRmudText' },
  { id: CUSTOM_CHOICE, title: 'wizardCustomTitle', text: 'wizardCustomText' },
  { id: 'empty', title: 'wizardEmptyTitle', text: 'wizardEmptyText' },
];

// Server error codes (go/internal/firstrun.InputError) → catalog keys.
const errorKeys: Readonly<Record<string, UiMessageKey>> = {
  name_required: 'wizardErrorNameRequired',
  name_too_long: 'wizardErrorNameTooLong',
  name_invalid: 'wizardErrorNameInvalid',
  host_required: 'wizardErrorHostRequired',
  host_invalid: 'wizardErrorHostInvalid',
  host_has_port: 'wizardErrorHostHasPort',
  port_range: 'wizardErrorPortRange',
  commands_too_long: 'wizardErrorCommandsTooLong',
  format_unknown: 'wizardErrorFormatUnknown',
};

/** The wizard's starting language: the system's (ru* → ru, anything else → en). */
export function wizardLocale(languages: readonly string[] | undefined): Locale {
  const first = languages?.find((value) => typeof value === 'string' && value.trim() !== '');
  return supportedLocale(first) === 'ru' ? 'ru' : 'en';
}

export interface CustomFormValues {
  name: string;
  host: string;
  port: string;
  commands: string;
  mccp: boolean;
  format: string;
}

export interface FormProblem {
  field: 'name' | 'host' | 'port';
  key: UiMessageKey;
}

/** Client-side checks of the own-server form; the server repeats them. */
export function checkCustomForm(values: CustomFormValues): FormProblem | null {
  const name = values.name.trim();
  if (!name) return { field: 'name', key: 'wizardErrorNameRequired' };
  if ([...name].length > MAX_NAME_CHARS) return { field: 'name', key: 'wizardErrorNameTooLong' };
  const host = values.host.trim();
  if (!host) return { field: 'host', key: 'wizardErrorHostRequired' };
  const hostKey = hostProblem(host);
  if (hostKey) return { field: 'host', key: hostKey };
  const port = values.port.trim();
  if (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535) return { field: 'port', key: 'wizardErrorPortRange' };
  return null;
}

// hostProblem mirrors go/internal/firstrun's checkHost for what it can tell
// without parsing IPv6: a host name or IPv4 address (letters, digits, dots,
// hyphens), or "name:port" / "[address]:port", which gets its own message
// since the port has a field of its own. A host with a colon or brackets
// that is neither goes to the server, which accepts an IPv6 address.
function hostProblem(host: string): UiMessageKey | null {
  if (host.length > MAX_HOST_CHARS) return 'wizardErrorHostInvalid';
  if (!/[:[\]]/.test(host)) return HOST_NAME.test(host) ? null : 'wizardErrorHostInvalid';
  const port = /^(.*):\d+$/.exec(host);
  if (port && (HOST_NAME.test(port[1]!) || IPV6_LIKE_BRACKETED.test(port[1]!))) return 'wizardErrorHostHasPort';
  return IPV6_LIKE.test(host) ? null : 'wizardErrorHostInvalid';
}

/**
 * The language setting the wizard saves: auto when the player finishes in the
 * system language (the one it started in), else the language they picked.
 */
export function wizardLanguageSetting(locale: Locale, systemLocale: Locale | undefined): LanguageSetting {
  return systemLocale !== undefined && locale === systemLocale ? 'auto' : locale;
}

export function buildChoice(preset: string, language: LanguageSetting, values?: CustomFormValues): FirstRunChoice {
  if (preset !== CUSTOM_CHOICE || !values) return { preset, language };
  return {
    preset,
    language,
    server: {
      name: values.name.trim(),
      host: values.host.trim(),
      port: Number(values.port.trim()),
      initial_commands: values.commands,
      mccp: values.mccp,
      mapper_format: values.format,
    },
  };
}

let idCounter = 0;
function uid(prefix: string): string {
  idCounter += 1;
  return `first-run-${prefix}-${idCounter}`;
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, className: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  node.className = className;
  return node;
}

function labelled(text: UiMessageKey, control: HTMLElement, i18n: UiI18n, hint?: HTMLElement): HTMLElement {
  const field = el('div', 'first-run-wizard__field');
  const label = bindUiText(el('label', 'first-run-wizard__label'), { text }, i18n);
  control.id ||= uid('field');
  label.htmlFor = control.id;
  field.append(label, control);
  if (hint) {
    hint.id ||= uid('hint');
    control.setAttribute('aria-describedby', hint.id);
    field.appendChild(hint);
  }
  return field;
}

export function mountFirstRunWizard(opts: FirstRunWizardOptions): FirstRunWizard {
  let locale = normalizeLocale(opts.locale);
  let i18n = createUiI18n(locale);
  let selected = '';
  let busy = false;
  let errorKey: UiMessageKey | null = null;
  let errorValues: Record<string, string | number> = {};

  const root = el('div', 'first-run-wizard');
  const dialog = el('div', 'first-run-wizard__dialog');
  const titleID = uid('title');
  dialog.setAttribute('role', 'dialog');
  dialog.setAttribute('aria-modal', 'true');
  dialog.setAttribute('aria-labelledby', titleID);
  root.appendChild(dialog);
  // The app's global key handlers (hotkeys, type-to-focus the command
  // input) must not see what is typed here.
  root.addEventListener('keydown', (event) => event.stopPropagation());
  root.addEventListener('click', (event) => event.stopPropagation());

  // Header: title and the language switch.
  const header = el('div', 'first-run-wizard__header');
  const title = bindUiText(el('h1', 'first-run-wizard__title'), { text: 'wizardTitle' }, i18n);
  title.id = titleID;
  const languages = el('div', 'first-run-wizard__languages');
  languages.setAttribute('role', 'group');
  bindUiText(languages, { ariaLabel: 'wizardLanguage' }, i18n);
  const languageButtons = new Map<Locale, HTMLButtonElement>();
  for (const [code, key] of [['ru', 'wizardLanguageRu'], ['en', 'wizardLanguageEn']] as const) {
    const button = bindUiText(el('button', 'first-run-wizard__language'), { text: key }, i18n);
    button.type = 'button';
    button.lang = code;
    button.addEventListener('click', () => setLocale(code));
    languageButtons.set(code, button);
    languages.appendChild(button);
  }
  header.append(title, languages);
  const lead = bindUiText(el('p', 'first-run-wizard__lead'), { text: 'wizardLead' }, i18n);
  dialog.append(header, lead);

  // The choices: one radio card each.
  const choices = el('div', 'first-run-wizard__choices');
  choices.setAttribute('role', 'radiogroup');
  bindUiText(choices, { ariaLabel: 'wizardChoices' }, i18n);
  const radioName = uid('choice');
  const cards = new Map<string, HTMLElement>();
  for (const entry of presetChoices) {
    const card = el('label', 'first-run-wizard__choice');
    card.dataset['choice'] = entry.id;
    const radio = el('input', 'first-run-wizard__radio');
    radio.type = 'radio';
    radio.name = radioName;
    radio.value = entry.id;
    radio.addEventListener('change', () => { if (radio.checked) select(entry.id); });
    const body = el('span', 'first-run-wizard__choice-body');
    body.append(
      bindUiText(el('span', 'first-run-wizard__choice-title'), { text: entry.title }, i18n),
      bindUiText(el('span', 'first-run-wizard__choice-text'), { text: entry.text }, i18n),
    );
    card.append(radio, body);
    cards.set(entry.id, card);
    choices.appendChild(card);
  }
  dialog.appendChild(choices);

  // The own-server form, shown under the choices when it is picked.
  const form = el('div', 'first-run-wizard__form');
  form.hidden = true;
  const nameInput = el('input', 'first-run-wizard__input');
  nameInput.type = 'text';
  nameInput.maxLength = MAX_NAME_CHARS;
  nameInput.autocomplete = 'off';
  bindUiText(nameInput, { placeholder: 'wizardNamePlaceholder' }, i18n);
  const hostInput = el('input', 'first-run-wizard__input');
  hostInput.type = 'text';
  hostInput.autocomplete = 'off';
  hostInput.spellcheck = false;
  hostInput.setAttribute('autocapitalize', 'off');
  bindUiText(hostInput, { placeholder: 'wizardHostPlaceholder' }, i18n);
  const portInput = el('input', 'first-run-wizard__input first-run-wizard__input_port');
  portInput.type = 'text';
  portInput.inputMode = 'numeric';
  portInput.autocomplete = 'off';
  portInput.value = '4000';
  const commandsInput = el('textarea', 'first-run-wizard__input first-run-wizard__commands');
  commandsInput.rows = 2;
  commandsInput.spellcheck = false;
  const commandsNote = bindUiText(el('p', 'first-run-wizard__note'), { text: 'wizardCommandsNote' }, i18n);
  const mccpInput = el('input', 'first-run-wizard__checkbox');
  mccpInput.type = 'checkbox';
  mccpInput.checked = true;
  mccpInput.id = uid('mccp');
  const mccpLabel = el('label', 'first-run-wizard__check');
  mccpLabel.append(mccpInput, bindUiText(el('span', ''), { text: 'wizardMccp' }, i18n));
  // Filled by loadFormats; until then (or if it fails) the select is empty and
  // the server's default applies (which also follows the host table).
  const formatSelect = el('select', 'first-run-wizard__input');
  let formats: WizardFormat[] = [];
  // Once the player picks a format, the host no longer changes it.
  let formatPicked = false;
  formatSelect.addEventListener('change', () => { formatPicked = true; });
  // The host's own format when it has one, else the generic one.
  const followHost = () => {
    if (formatPicked || formats.length === 0) return;
    const ref = formatForHost(hostInput.value, formats) ?? GENERIC_FORMAT_REF;
    if (formats.some((format) => format.ref === ref)) formatSelect.value = ref;
    else if (formatSelect.options[0]) formatSelect.value = formatSelect.options[0].value;
  };
  hostInput.addEventListener('input', followHost);

  const serverRow = el('div', 'first-run-wizard__row');
  serverRow.append(labelled('wizardHost', hostInput, i18n), labelled('wizardPort', portInput, i18n));
  const optionsRow = el('div', 'first-run-wizard__row first-run-wizard__row_options');
  optionsRow.append(labelled('wizardFormat', formatSelect, i18n), mccpLabel);
  form.append(
    labelled('wizardName', nameInput, i18n),
    serverRow,
    labelled('wizardCommands', commandsInput, i18n, commandsNote),
    optionsRow,
  );
  dialog.appendChild(form);

  // Footer: the error line and the finish button.
  const footer = el('div', 'first-run-wizard__footer');
  const error = el('p', 'first-run-wizard__error');
  error.setAttribute('role', 'alert');
  error.hidden = true;
  const finish = bindUiText(el('button', 'first-run-wizard__finish'), { text: 'wizardFinish' }, i18n);
  finish.type = 'button';
  finish.disabled = true;
  finish.addEventListener('click', () => void submit());
  footer.append(error, finish);
  dialog.appendChild(footer);

  function renderError() {
    error.hidden = errorKey === null;
    error.textContent = errorKey ? i18n.t(errorKey, errorValues) : '';
  }

  function setError(key: UiMessageKey | null, values: Record<string, string | number> = {}, field?: string) {
    errorKey = key;
    errorValues = values;
    for (const input of [nameInput, hostInput, portInput, commandsInput, formatSelect]) input.removeAttribute('aria-invalid');
    const target = ({ name: nameInput, host: hostInput, port: portInput, initial_commands: commandsInput, mapper_format: formatSelect } as Record<string, HTMLElement | undefined>)[field ?? ''];
    if (target) {
      target.setAttribute('aria-invalid', 'true');
      target.focus();
    }
    renderError();
  }

  // A field marked invalid stops being so, with the message, once it changes.
  for (const control of [nameInput, hostInput, portInput, commandsInput, formatSelect]) {
    const clear = () => { if (control.getAttribute('aria-invalid') === 'true') setError(null); };
    control.addEventListener('input', clear);
    control.addEventListener('change', clear);
  }

  function setLocale(next: Locale) {
    locale = next;
    i18n = createUiI18n(next);
    root.lang = next;
    applyUiLocale(root, i18n);
    renderError();
    for (const [code, button] of languageButtons) button.setAttribute('aria-pressed', String(code === next));
    opts.onLocaleChange?.(next);
  }

  function select(id: string) {
    selected = id;
    for (const [choice, card] of cards) card.classList.toggle('first-run-wizard__choice_selected', choice === id);
    form.hidden = id !== CUSTOM_CHOICE;
    finish.disabled = busy;
    setError(null);
    if (id === CUSTOM_CHOICE && !nameInput.value) nameInput.focus();
  }

  function values(): CustomFormValues {
    return {
      name: nameInput.value, host: hostInput.value, port: portInput.value,
      commands: commandsInput.value, mccp: mccpInput.checked, format: formatSelect.value,
    };
  }

  async function submit() {
    if (busy || !selected) return;
    if (selected === CUSTOM_CHOICE) {
      const problem = checkCustomForm(values());
      if (problem) {
        setError(problem.key, { max: MAX_NAME_CHARS }, problem.field);
        return;
      }
    }
    busy = true;
    finish.disabled = true;
    bindUiText(finish, { text: 'wizardApplying' }, i18n);
    setError(null);
    try {
      const language = wizardLanguageSetting(locale, opts.systemLocale);
      const response = await opts.submit(buildChoice(selected, language, selected === CUSTOM_CHOICE ? values() : undefined));
      if (response.ok || response.status === 409) {
        // 409: set up already (another window finished first) — go on.
        opts.onDone();
        return;
      }
      let body: { error?: string; field?: string } = {};
      try { body = await response.json(); } catch { /* not JSON */ }
      const key = body.error ? errorKeys[body.error] : undefined;
      if (key) setError(key, { max: MAX_NAME_CHARS }, body.field);
      else setError('wizardErrorFailed', { error: body.error || response.statusText || String(response.status) });
    } catch (err) {
      setError('wizardErrorFailed', { error: err instanceof Error ? err.message : String(err) });
    }
    busy = false;
    finish.disabled = false;
    bindUiText(finish, { text: 'wizardFinish' }, i18n);
  }

  if (opts.loadFormats) {
    opts.loadFormats().then((loaded) => {
      // The generic format first; every format under its own name (data, not
      // translated). The selection follows the host typed so far.
      const ordered = [
        ...loaded.filter((format) => format.ref === GENERIC_FORMAT_REF),
        ...loaded.filter((format) => format.ref !== GENERIC_FORMAT_REF),
      ];
      for (const format of ordered) {
        const option = el('option', '');
        option.value = format.ref;
        option.textContent = format.title;
        formatSelect.appendChild(option);
      }
      formats = ordered;
      followHost();
    }).catch(() => { /* no list: the server's default format applies */ });
  }

  if (opts.app) opts.app.inert = true;
  opts.container.appendChild(root);
  setLocale(locale);
  root.querySelector<HTMLInputElement>('.first-run-wizard__radio')?.focus();

  return {
    root,
    locale: () => locale,
    destroy() {
      root.remove();
      if (opts.app) opts.app.inert = false;
    },
  };
}
