// Catalog for the main game window chrome: the input bar, bottom toolbar,
// status pills, pane headers/menus, scrollback search, the side panels, the
// first-run hint, the desktop first-run wizard and the new-version notice. The
// canvas mapper keeps its own catalog (map/i18n.ts).
//
// The game page switches language live (app_language_changed). Static nodes
// carry their catalog keys in data-i18n* attributes, so applyUiLocale() can
// re-label everything already in the DOM without rebuilding panes or touching
// focus, scroll positions or input values. Copy rendered per update (status,
// ticker, history hint) reads uiI18n() when it is drawn.
//
// Game output, buffer names, commands, hotkey shortcuts, variable names and
// other user data are never passed through this catalog.

import {
  extractPlaceholders,
  interpolate,
  normalizeLocale,
  readBootLocale,
  type Locale,
  type MessageValues,
} from './i18n';

const en = {
  inputPlaceholder: 'Type a command and press Enter',
  historyPrevious: 'Previous command',
  historyNext: 'Next command',
  panelGroups: 'Groups',
  panelGroupsTitle: 'Groups panel',
  panelKeyboard: 'Keyboard',
  panelKeyboardTitle: 'Keyboard panel',
  panelVariables: 'Variables',
  panelVariablesTitle: 'Variables panel',
  panelSettings: 'Settings',
  panelSettingsTitle: 'Open Settings',
  tickOff: 'tick off',
  tick: '{icon} tick {time}',
  statusConnected: 'connected',
  statusDisconnected: 'disconnected',
  statusConnecting: 'connecting',
  statusNoSession: 'no session',
  reconnect: 'Reconnect',
  fontSizeControls: 'Font size controls',
  fontSizeDecrease: 'Decrease font size',
  fontSizeIncrease: 'Increase font size',
  scrollbackSplit: 'Toggle scrollback split',
  searchBuffer: 'Search this buffer',
  searchPlaceholder: 'Search buffer',
  olderMatch: 'Older match',
  newerMatch: 'Newer match',
  closeSearch: 'Close search',
  paneMenu: 'Pane menu',
  splitDown: 'Split Down',
  splitRight: 'Split Right',
  closePane: 'Close',
  scrollToBottom: 'Scroll to bottom',
  noGroups: 'No groups defined in active profiles.',
  noVariables: 'No variables defined yet.',
  clearOverride: 'Clear override',
  echoNoSession: '[no session selected]',
  echoDisconnected: '[disconnected]',
  echoStatus: '[{status}]',
  echoConnectFailed: '[connect failed: {error}]',
  reverseSearchPrefix: 'reverse-i-search: ',
  noHistoryMatch: 'No history match',
  acceptHistoryMatch: 'Accept history match: {match}',
  firstRunKeyMap: 'key map',
  hideHint: 'Hide hint',
  firstRunChangeOrAdd: 'change or add:',
  firstRunHotkeySettings: 'Settings → Hotkeys',
  firstConnectAction: '▶ connect',
  firstConnectBubble: 'Click to connect to {name} ({host})',
  firstConnectBubbleAddress: 'Click to connect to {address}',
  wizardTitle: 'Welcome to RubyMUD',
  wizardLead: 'Choose how to start. Everything can be changed later in Settings.',
  wizardLanguage: 'Language',
  wizardLanguageRu: 'Русский',
  wizardLanguageEn: 'English',
  wizardChoices: 'How to start',
  wizardRmudTitle: 'RMUD (rmud.org)',
  wizardRmudText: 'A Russian-language MUD: the session, the room format for the map and walking hotkeys are ready to play.',
  wizardCustomTitle: 'Your own server',
  wizardCustomText: 'Any MUD by its address.',
  wizardEmptyTitle: 'Empty profile',
  wizardEmptyText: 'No game yet: add a server later in Settings.',
  wizardName: 'Name',
  wizardNamePlaceholder: 'My MUD',
  wizardHost: 'Host',
  wizardHostPlaceholder: 'mud.example.org',
  wizardPort: 'Port',
  wizardCommands: 'Send after connecting',
  wizardCommandsNote: 'One command per line. A password written here is stored in plain text on this computer.',
  wizardMccp: 'MCCP compression',
  wizardFormat: 'Room format',
  wizardFinish: 'Finish',
  wizardApplying: 'Setting up…',
  wizardErrorNameRequired: 'Enter a name.',
  wizardErrorNameTooLong: 'The name is too long: at most {max} characters.',
  wizardErrorNameInvalid: 'The name cannot contain tabs or other control characters.',
  wizardErrorHostRequired: 'Enter the server address.',
  wizardErrorHostInvalid: 'Enter a host name or IP address, without a port or protocol.',
  wizardErrorHostHasPort: 'Put the port in the Port field; enter only the host name here, such as mud.example.org.',
  wizardErrorPortRange: 'The port is a number from 1 to 65535.',
  wizardErrorCommandsTooLong: 'Too much text to send after connecting.',
  wizardErrorFormatUnknown: 'Unknown room format.',
  wizardErrorFailed: 'Setup failed: {error}',
  updateNotice: 'Version {version} is out — download',
  updateNoticeTitle: 'Open the release page',
  updateNoticeHide: 'Hide this version',
} as const;

export type UiMessageKey = keyof typeof en;
type Catalog = Readonly<Record<UiMessageKey, string>>;

const ru = {
  inputPlaceholder: 'Введите команду и нажмите Enter',
  historyPrevious: 'Предыдущая команда',
  historyNext: 'Следующая команда',
  panelGroups: 'Группы',
  panelGroupsTitle: 'Панель групп',
  panelKeyboard: 'Клавиатура',
  panelKeyboardTitle: 'Панель горячих клавиш',
  panelVariables: 'Переменные',
  panelVariablesTitle: 'Панель переменных',
  panelSettings: 'Настройки',
  panelSettingsTitle: 'Открыть настройки',
  tickOff: 'тик выкл',
  tick: '{icon} тик {time}',
  statusConnected: 'подключено',
  statusDisconnected: 'отключено',
  statusConnecting: 'подключение',
  statusNoSession: 'нет сессии',
  reconnect: 'Переподключиться',
  fontSizeControls: 'Размер шрифта',
  fontSizeDecrease: 'Уменьшить шрифт',
  fontSizeIncrease: 'Увеличить шрифт',
  scrollbackSplit: 'Разделить прокрутку',
  searchBuffer: 'Поиск в этом буфере',
  searchPlaceholder: 'Поиск в буфере',
  olderMatch: 'Предыдущее совпадение',
  newerMatch: 'Следующее совпадение',
  closeSearch: 'Закрыть поиск',
  paneMenu: 'Меню панели',
  splitDown: 'Разделить вниз',
  splitRight: 'Разделить вправо',
  closePane: 'Закрыть',
  scrollToBottom: 'Прокрутить вниз',
  noGroups: 'В активных профилях нет групп.',
  noVariables: 'Переменных пока нет.',
  clearOverride: 'Сбросить значение',
  echoNoSession: '[сессия не выбрана]',
  echoDisconnected: '[отключено]',
  echoStatus: '[{status}]',
  echoConnectFailed: '[не удалось подключиться: {error}]',
  reverseSearchPrefix: 'поиск в истории: ',
  noHistoryMatch: 'В истории не найдено',
  acceptHistoryMatch: 'Взять из истории: {match}',
  firstRunKeyMap: 'схема клавиш',
  hideHint: 'Скрыть подсказку',
  firstRunChangeOrAdd: 'изменить или добавить:',
  firstRunHotkeySettings: 'Настройки → Горячие клавиши',
  firstConnectAction: '▶ подключиться',
  firstConnectBubble: 'Нажмите, чтобы подключиться к {name} ({host})',
  firstConnectBubbleAddress: 'Нажмите, чтобы подключиться к {address}',
  wizardTitle: 'Добро пожаловать в RubyMUD',
  wizardLead: 'Выберите, с чего начать. Всё можно поменять позже в настройках.',
  wizardLanguage: 'Язык',
  wizardLanguageRu: 'Русский',
  wizardLanguageEn: 'English',
  wizardChoices: 'С чего начать',
  wizardRmudTitle: 'RMUD (rmud.org)',
  wizardRmudText: 'Русскоязычный MUD: сессия, формат комнат для карты и горячие клавиши ходьбы уже настроены.',
  wizardCustomTitle: 'Свой сервер',
  wizardCustomText: 'Любой MUD по адресу.',
  wizardEmptyTitle: 'Пустой профиль',
  wizardEmptyText: 'Пока без игры: сервер можно добавить позже в настройках.',
  wizardName: 'Название',
  wizardNamePlaceholder: 'Мой MUD',
  wizardHost: 'Адрес',
  wizardHostPlaceholder: 'mud.example.org',
  wizardPort: 'Порт',
  wizardCommands: 'Отправить после подключения',
  wizardCommandsNote: 'По одной команде в строке. Пароль, записанный здесь, хранится на этом компьютере открытым текстом.',
  wizardMccp: 'Сжатие MCCP',
  wizardFormat: 'Формат комнат',
  wizardFinish: 'Готово',
  wizardApplying: 'Настраиваю…',
  wizardErrorNameRequired: 'Введите название.',
  wizardErrorNameTooLong: 'Слишком длинное название: не больше {max} символов.',
  wizardErrorNameInvalid: 'В названии не может быть табуляций и других управляющих символов.',
  wizardErrorHostRequired: 'Введите адрес сервера.',
  wizardErrorHostInvalid: 'Введите имя хоста или IP-адрес, без порта и протокола.',
  wizardErrorHostHasPort: 'Порт укажите в поле «Порт», а здесь — только имя хоста, например mud.example.org.',
  wizardErrorPortRange: 'Порт — число от 1 до 65535.',
  wizardErrorCommandsTooLong: 'Слишком много текста для отправки после подключения.',
  wizardErrorFormatUnknown: 'Неизвестный формат комнат.',
  wizardErrorFailed: 'Не удалось настроить: {error}',
  updateNotice: 'Вышла версия {version} — скачать',
  updateNoticeTitle: 'Открыть страницу выпуска',
  updateNoticeHide: 'Скрыть эту версию',
} as const satisfies Catalog;

const catalogs: Readonly<Record<Locale, Catalog>> = { en, ru };

export interface UiI18n {
  readonly locale: Locale;
  t(key: UiMessageKey, values?: MessageValues): string;
}

export function createUiI18n(value: unknown): UiI18n {
  const locale = normalizeLocale(value);
  return { locale, t: (key, values = {}) => interpolate(catalogs[locale][key], values) };
}

export function uiCatalogKeys(locale: Locale): UiMessageKey[] { return (Object.keys(catalogs[locale]) as UiMessageKey[]).sort(); }
export function uiPlaceholders(locale: Locale, key: UiMessageKey): string[] { return extractPlaceholders(catalogs[locale][key]); }

let current: UiI18n = createUiI18n(readBootLocale());

/** The catalog for the page's current language. */
export function uiI18n(): UiI18n { return current; }

/** Switch the page's chrome language; call applyUiLocale() to relabel the DOM. */
export function setUiLocale(locale: Locale): UiI18n {
  current = createUiI18n(locale);
  if (typeof document !== 'undefined') document.documentElement.lang = locale;
  return current;
}

// Status values are protocol strings from the server; only the known ones
// have a label, anything else is shown as sent.
const statusKeys: Readonly<Record<string, UiMessageKey>> = {
  connected: 'statusConnected',
  disconnected: 'statusDisconnected',
  connecting: 'statusConnecting',
  'no session': 'statusNoSession',
};

export function connectionStatusLabel(status: string, i18n: UiI18n = current): string {
  const key = statusKeys[status];
  return key ? i18n.t(key) : status;
}

export interface UiBinding {
  text?: UiMessageKey;
  title?: UiMessageKey;
  ariaLabel?: UiMessageKey;
  placeholder?: UiMessageKey;
  alt?: UiMessageKey;
}

// dataset property → the DOM attribute it labels (null = textContent).
const bindingSlots = [
  ['i18n', null],
  ['i18nTitle', 'title'],
  ['i18nAriaLabel', 'aria-label'],
  ['i18nPlaceholder', 'placeholder'],
  ['i18nAlt', 'alt'],
] as const;

const bindingSelector = '[data-i18n],[data-i18n-title],[data-i18n-aria-label],[data-i18n-placeholder],[data-i18n-alt]';

function isKey(value: string | undefined): value is UiMessageKey {
  return value !== undefined && Object.prototype.hasOwnProperty.call(en, value);
}

function applyBinding(el: HTMLElement, i18n: UiI18n): void {
  for (const [prop, attr] of bindingSlots) {
    const key = el.dataset[prop];
    if (!isKey(key)) continue;
    const value = i18n.t(key);
    if (attr === null) el.textContent = value;
    else el.setAttribute(attr, value);
  }
}

/** Label an element from the catalog and remember its keys for live switches. */
export function bindUiText<T extends HTMLElement>(el: T, binding: UiBinding, i18n: UiI18n = current): T {
  if (binding.text) el.dataset['i18n'] = binding.text;
  if (binding.title) el.dataset['i18nTitle'] = binding.title;
  if (binding.ariaLabel) el.dataset['i18nAriaLabel'] = binding.ariaLabel;
  if (binding.placeholder) el.dataset['i18nPlaceholder'] = binding.placeholder;
  if (binding.alt) el.dataset['i18nAlt'] = binding.alt;
  applyBinding(el, i18n);
  return el;
}

/** Relabel every bound element under root in the current language. */
export function applyUiLocale(root: ParentNode = document, i18n: UiI18n = current): void {
  if (root instanceof HTMLElement && root.matches(bindingSelector)) applyBinding(root, i18n);
  root.querySelectorAll<HTMLElement>(bindingSelector).forEach((el) => applyBinding(el, i18n));
}
