// Catalog for the Settings page outside the mapper tabs (those use
// mapperI18n.ts). Saving the interface language reloads Settings, so each
// component builds its catalog once from the boot locale (or a `locale` prop).
//
// Profile, session, rule and variable names, patterns, commands, buffer
// names, hotkey shortcuts, server error bodies and protocol values are user or
// server data: they are passed as interpolation values, never translated.

import {
  extractPlaceholders,
  interpolate,
  normalizeLocale,
  readBootLocale,
  selectPluralForm,
  type Locale,
  type MessageValues,
} from '../i18n';

const en = {
  // Shared words
  add: 'Add', edit: 'Edit', delete: 'Delete', save: 'Save', cancel: 'Cancel', close: 'Close', copy: 'Copy',
  remove: 'Remove', editing: 'Editing…', enabled: 'Enabled', disabled: 'Disabled', enable: 'Enable', disable: 'Disable',
  order: 'Order', status: 'Status', name: 'Name', group: 'Group', groupName: 'Group Name', actions: 'Actions',
  position: 'Position', pattern: 'Pattern', patternPlaceholder: 'Pattern ($vars literal)', command: 'Command',
  syntaxPattern: 'Pattern', syntaxRegex: 'Regex', patternSyntaxAria: 'Pattern syntax',
  patternSyntaxHelp: 'Pattern: %1..%9 wildcards, %d digits, %w a word; no anchors unless ^ or $ is written. Regex: a Go regular expression.',
  patternPreviewRegex: 'Regex:', patternPreviewError: 'Invalid: {error}', patternPreviewUnavailable: 'Preview unavailable',
  priority: 'Priority', priorityTitle: 'Priority {priority}: lower numbers are checked first', triggerPriorityAria: 'Trigger priority',
  triggerPriorityInvalid: 'Priority must be a whole number from 0.', moveAcrossPriority: 'Change the priority to move past rules of another priority',
  description: 'Description', preview: 'Preview', previewValue: 'Preview: {preview}', key: 'Key', value: 'Value',
  saving: 'Saving...', loading: 'Loading...', searching: 'Searching...', search: 'Search', clear: 'Clear',
  refresh: 'Refresh', refreshing: 'Refreshing...', active: 'Active', inactive: 'Inactive',
  selectedSession: 'selected session', time: 'Time', moveUp: 'Move up', moveDown: 'Move down',

  // Sidebar and selectors
  settingsTitle: 'Settings', pageTitle: 'RubyMUD Settings',
  tabSessions: 'Sessions', tabProfiles: 'Profiles', tabVariables: 'Variables', tabDeclaredVariables: 'Declared Vars',
  tabAliases: 'Aliases', tabTriggers: 'Triggers', tabSubstitutions: 'Substitutions', tabHighlights: 'Highlights',
  tabHotkeys: 'Hotkeys', tabTickers: 'Tickers', tabGroups: 'Groups', tabHistory: 'History', tabLogs: 'Logs', tabApp: 'App',
  configuringSession: 'Configuring Session:', noSessionsAvailable: 'No sessions available',
  configuringProfile: 'Configuring Profile:', noProfilesAvailable: 'No profiles available',

  // Validation
  aliasPositionInvalid: 'Alias position must be a positive whole number.',
  triggerPositionInvalid: 'Trigger position must be a positive whole number.',
  substitutionPositionInvalid: 'Substitution position must be a positive whole number.',
  highlightPositionInvalid: 'Highlight position must be a positive whole number.',
  declaredVariablePositionInvalid: 'Declared variable position must be a positive whole number.',
  variableKeyRequired: 'Variable key is required.', variableKeyDollar: "Variable key cannot start with '$'.",
  aliasNameRequired: 'Alias name is required.', aliasTemplateRequired: 'Alias template is required.',
  triggerPatternRequired: 'Trigger pattern is required.', triggerCommandRequired: 'Trigger command is required.',
  substitutionPatternRequired: 'Substitution pattern is required.', highlightPatternRequired: 'Highlight pattern is required.',
  shortcutRequired: 'Shortcut is required.', commandRequired: 'Command is required.',
  shortcutDuplicate: 'Shortcut is already bound in this profile.',
  variableNameRequired: 'Variable name is required.', variableNameDollar: "Variable name cannot start with '$'.",
  sessionNameRequired: 'Session name is required.', mudHostRequired: 'MUD host is required.', mudPortRequired: 'MUD port is required.',
  profileNameRequired: 'Profile name is required.', tickerNameRequired: 'Ticker name is required',

  // Unsaved inline edits
  discardVariable: 'Discard unsaved variable changes?', discardDeclaredVariable: 'Discard unsaved declared variable changes?',
  discardAlias: 'Discard unsaved alias changes?', discardTrigger: 'Discard unsaved trigger changes?',
  discardSubstitution: 'Discard unsaved substitution changes?', discardHighlight: 'Discard unsaved highlight changes?',
  discardHotkey: 'Discard unsaved hotkey changes?', discardProfile: 'Discard unsaved profile changes?',
  discardSession: 'Discard unsaved session changes?',

  // Save / delete per rule kind
  saveVariableFailed: 'Failed to save variable.', saveDeclaredVariableFailed: 'Failed to save declared variable.',
  saveAliasFailed: 'Failed to save alias.', saveTriggerFailed: 'Failed to save trigger.',
  saveSubstitutionFailed: 'Failed to save substitution.', saveHighlightFailed: 'Failed to save highlight.',
  saveHotkeyFailed: 'Failed to save hotkey.', saveProfileFailed: 'Failed to save profile.', saveSessionFailed: 'Failed to save session.',
  deleteVariableConfirm: 'Delete this variable?', deleteDeclaredVariableConfirm: 'Delete this declared variable?',
  deleteAliasConfirm: 'Delete this alias?', deleteTriggerConfirm: 'Delete this trigger?',
  deleteSubstitutionConfirm: 'Delete this substitution?', deleteHighlightConfirm: 'Delete this highlight?',
  deleteHotkeyConfirm: 'Delete this hotkey?', deleteProfileConfirm: 'Delete this profile?',
  deleteSessionConfirm: 'Delete this session?', deleteHistoryConfirm: 'Delete this history entry?',
  deleteVariableFailed: 'Failed to delete variable.', deleteDeclaredVariableFailed: 'Failed to delete declared variable.',
  deleteAliasFailed: 'Failed to delete alias.', deleteTriggerFailed: 'Failed to delete trigger.',
  deleteSubstitutionFailed: 'Failed to delete substitution.', deleteHighlightFailed: 'Failed to delete highlight.',
  deleteHotkeyFailed: 'Failed to delete hotkey.', deleteProfileFailed: 'Failed to delete profile.',
  deleteSessionFailed: 'Failed to delete session.', deleteHistoryFailed: 'Failed to delete history entry.',

  // Tickers (script messages)
  saveTickerFailed: 'Failed to save ticker: {error}', deleteTickerFailed: 'Failed to delete ticker: {error}',
  deleteTickerConfirm: 'Delete ticker "{name}"? This will also delete all its subscriptions.',
  saveSubscriptionFailed: 'Failed to save subscription: {error}', deleteSubscriptionFailed: 'Failed to delete subscription: {error}',
  deleteSubscriptionConfirm: 'Delete subscription for second {second}?',

  // Profiles (script messages)
  exportFailed: 'Export failed: {error}', exportedTo: 'Exported to config/{filename}', importFailed: 'Import failed: {error}',
  importAllConfirm: 'Import all .tt files from config/? This will create new profiles for each file.',
  importFileConfirm: 'Import profile from {filename}?',

  // Variables tab
  variablesDescription: 'State variables for {session}.', variableKeyAria: 'Variable key', variableValueAria: 'Variable value',

  // Declared variables tab
  declaredTitle: 'Declared Variables', declaredDescription: 'Variables declared by profile {profile}.', defaultValue: 'Default Value',
  declaredPositionAria: 'Declared variable position', declaredNameAria: 'Declared variable name',
  declaredDefaultAria: 'Declared variable default value', declaredDescriptionAria: 'Declared variable description',

  // Aliases tab
  aliasesDescription: 'Command shortcuts for profile {profile}.', aliasNamePlaceholder: 'Alias Name', template: 'Template',
  aliasPositionAria: 'Alias position', aliasNameAria: 'Alias name', aliasTemplateAria: 'Alias template', aliasGroupAria: 'Alias group',

  // Triggers tab
  triggersDescription: 'Automatic reactions for profile {profile}.', triggerNamePlaceholder: 'Trigger Name',
  noRouting: 'No Routing', routeMove: 'Move', routeCopy: 'Copy', routeEcho: 'Echo',
  targetBufferExample: 'Target Buffer (e.g. chat)', targetBuffer: 'Target Buffer', isButton: 'Is Button', button: 'Button',
  stopAfterMatchTitle: 'Stop After Match', stopAfterMatch: 'Stop after match', flags: 'Flags', noName: '(no name)', routing: 'Routing',
  routedMove: '↳ move to [{buffer}]', routedCopy: '↳ copy to [{buffer}]', routedEcho: '↳ echo to [{buffer}]',
  routedOther: '↳ {action} to [{buffer}]',
  triggerPositionAria: 'Trigger position', triggerNameAria: 'Trigger name', triggerPatternAria: 'Trigger pattern',
  triggerCommandAria: 'Trigger command', triggerGroupAria: 'Trigger group', triggerBufferActionAria: 'Trigger buffer action',
  triggerTargetBufferAria: 'Trigger target buffer',

  // Substitutions tab
  substitutionsDescription: 'Display substitutions and gags for profile {profile}.',
  replacementPlaceholder: 'Replacement (%0, %1, $vars)',
  previewSample: 'Preview sample', gag: 'Gag', gagBadge: 'GAG', hidden: '(hidden)', replacement: 'Replacement',
  gagged: '(gagged)', invalidPattern: '(invalid pattern)',
  substitutionPositionAria: 'Substitution position', substitutionPatternAria: 'Substitution pattern',
  substitutionReplacementAria: 'Substitution replacement', substitutionGroupAria: 'Substitution group',

  // Highlights tab
  highlightsDescription: 'Visual formatting for profile {profile}.', fgShort: 'FG', bgShort: 'BG',
  colorDefault: 'default', colorCustom: 'custom', colorDefaultShort: 'def',
  resetForeground: 'Reset foreground color', resetBackground: 'Reset background color',
  bold: 'Bold', faint: 'Faint', italic: 'Italic', underline: 'Underline', strikethrough: 'Strikethrough', strike: 'Strike',
  blink: 'Blink', reverse: 'Reverse', colors: 'Colors', sampleText: 'Sample Text', foreground: 'Foreground', background: 'Background',
  highlightPositionAria: 'Highlight position', highlightPatternAria: 'Highlight pattern', highlightForegroundAria: 'Highlight foreground',
  highlightBackgroundAria: 'Highlight background', highlightGroupAria: 'Highlight group',

  // Hotkeys tab
  hotkeysDescription: 'Keyboard shortcuts for profile {profile}. Saved changes sync to the game client automatically.',
  shortcutPlaceholder: 'Press a key (e.g. F1, num_8) or type it', capturing: 'Capturing…', captureShortcut: 'Capture Shortcut',
  captureHint: 'Press a shortcut now. Modifier-only keys are ignored.', cancelCapture: 'Cancel capture',
  mobRowLabel: 'Mob Row:', orderLabel: 'Order:', shortcut: 'Shortcut', mobRow: 'Mob Row', mobOrder: 'Mob Ord',
  hotkeyShortcutAria: 'Hotkey shortcut', hotkeyCommandAria: 'Hotkey command', hotkeyMobileRowAria: 'Hotkey mobile row',
  hotkeyMobileOrderAria: 'Hotkey mobile order',

  // Tickers tab
  tickersDescription: 'Manage timer declarations and tick subscriptions (#tickat) across all your profiles.',
  profileID: 'ID: {id}', tickerName: 'Ticker Name', cycleMs: 'Cycle (ms)', icon: 'Icon', repeatMode: 'Repeat Mode',
  repeating: 'Repeating', once: 'Once', hideSubscriptions: '▲ Hide Subs', showSubscriptions: '▼ Show Subs',
  subscriptionsFor: 'Subscriptions for Ticker:', second: 'Second', removal: 'Removal', bulk: 'Bulk',
  tickCommandPlaceholder: '#echo Tick command', addSubscription: '+ Add Sub', addTicker: '+ Add Ticker',
  noTickers: 'No tickers declared in this profile.', tickerNameExample: 'Name (e.g. herb)', iconOptional: 'Icon (optional)',

  // Groups tab
  groupsDescription: 'Bulk enable/disable rule groups for profile {profile}.', rules: 'Rules', defaultGroup: 'default',
  groupTotal: '{count} total', groupOn: '{count} on', groupOff: '{count} off',

  // Profiles tab
  profilesDescription: 'Manage settings profiles.', exportAll: 'Export All to config/', importAll: 'Import All from config/',
  profileNamePlaceholder: 'Profile Name', export: 'Export', import: 'Import', filesInConfig: 'Files in config/',
  filename: 'Filename', noTtFiles: 'No .tt files found in config/ directory.',
  profileNameAria: 'Profile name', profileDescriptionAria: 'Profile description',

  // Sessions tab
  sessionsDescription: 'Manage your MUD connections and active profiles.', sessionNamePlaceholder: 'Session Name',
  mudHost: 'MUD Host', port: 'Port', network: 'Network', connection: 'Connection',
  sessionConnected: 'connected', sessionDisconnected: 'disconnected',
  mccpActive: 'MCCP Active', mccpBytesTitle: 'Compressed / Decompressed', mccpSaved: '{ratio} saved',
  disconnect: 'Disconnect', connect: 'Connect', view: 'View',
  sessionNameAria: 'Session name', mudHostAria: 'MUD host', mudPortAria: 'MUD port',
  initialCommands: 'Initial Commands', initialCommandsAria: 'Initial commands', enableMccp: 'Enable MCCP2 compression', showKxwt: 'Show kxwt protocol lines in the game output (Alter Aeon; they are logged either way)',
  ansiTheme: 'ANSI color theme', themeClassic: 'Classic (default)', themeHighContrast: 'High Contrast',
  followBrowserTimezone: 'Follow browser timezone', timezone: 'Timezone', sessionTimezoneAria: 'Session timezone',
  activeProfilesFor: 'Active Profiles for {session}',
  activeProfilesNote: 'Profiles at the bottom of the list have higher priority and will override rules from profiles above them.',
  profileName: 'Profile Name', noActiveProfiles: 'No active profiles for this session.', selectProfileToAdd: 'Select a profile to add',

  // History tab
  historyDescription: 'Stored command history rows for {session}, newest first. Use Logs for canonical output/search/export.',
  historyKindAll: 'All kinds', historyKindInput: 'Raw input', historyKindExpanded: 'Sent from input',
  historyKindTrigger: 'Trigger sends', historyKindKey: 'Hotkey sends', historyKindButton: 'Button sends',
  historyKindScheduler: 'Scheduled sends', historyKindConnect: 'Connect sends',
  kind: 'Kind', commandSearch: 'Command search', historySearchPlaceholder: 'Search command history...',
  historyNote: 'Search filters stored command history rows by command text only. Use Logs for canonical output/search/export.',
  noHistory: 'No history entries found for this session.', loadOlderHistory: 'Load older history',
  historyFetchFailed: 'Failed to fetch history.',

  // Logs tab
  logsDescription: 'Browse and download historical logs for {session}.', from: 'From', to: 'To',
  downloadTxt: 'Download .txt', downloadHtml: 'Download .html', includeSentCommands: 'Include sent commands',
  exportNoteRange: 'Exports the selected date/time range.',
  exportNoteHtml: "is a self-contained colored file of the raw server output (no highlights or substitutions, nothing gagged) in this session's theme palette;",
  exportNoteTxt: 'is plain text.',
  searchLogsPlaceholder: 'Search logs...', backToBrowsing: 'Back to Browsing', searchingLogsFor: 'Searching logs for "{query}"...',
  logSearchNote: 'Search scans the whole session history and ignores the date range above — it does not affect what gets exported.',
  loadMoreAbove: 'Load more above...', loadMoreBelow: 'Load more below...', matchContext: '(Match +-5 lines)',
  viewContext: '[View Context]', noMatches: 'No matches found for "{query}".', searchIncomplete: 'Some archived periods could not be read, so older matches may be missing.', logsIncomplete: 'Some archived periods in this range could not be read, so their lines are missing.', loadMoreResults: 'Load more search results...',
  noLogs: 'No logs found for this period.', previous: 'Previous', next: 'Next', pageOf: 'Page {page} of {pages} ({total} total)',

  // App tab
  appTitle: 'App Settings', appDescription: 'Global application configuration.',
  languageTitle: 'Interface Language',
  languageDescription: 'Applies to RubyMUD interface text. MUD output, map names and commands are never translated. System follows the language of the computer RubyMUD runs on. The game window switches at once; other open Settings tabs update when reloaded.',
  language: 'Language', saveLanguageFailed: 'Failed to save interface language. Reload the page to verify the current language.',
  languageSystem: 'System ({language})',
  wakeLockTitle: 'Wake Lock',
  wakeLockDescription: 'Keep the screen awake while the main client tab or installed app is visible. Local to this browser/PWA.',
  keepScreenAwake: 'Keep screen awake while active',
  hooksTitle: 'Local Command Hooks',
  hooksDescription: 'Power-user local commands are disabled by default. Enable only if you trust your profiles and triggers.',
  allowExec: 'Allow #exec', allowWebfetch: 'Allow #webfetch', saveAppSettingsFailed: 'Failed to save app settings.',
  updatesTitle: 'Updates',
  updatesDescription: 'Once a day RubyMUD asks GitHub (api.github.com) for its latest release and, when a newer one is out, shows a notice in the game window. The request carries only the app version; nothing else is sent. Turned off, no requests are made at all.',
  checkForUpdates: 'Check for updates',
  updateCurrentVersion: 'This version: {version}',
  updateDevelopmentBuild: 'Development build: there is no release to compare it with.',
  updateUpToDate: 'Up to date (latest: {version})',
  updateAvailable: 'Version {version} is out',
  updateDownload: 'Download',
  updateNotChecked: 'Not checked yet',
  updateLastChecked: 'Last checked: {time}',
  updateCheckFailed: 'Could not reach GitHub; RubyMUD will try again later.',
  updateCheckNow: 'Check now',
  updateChecking: 'Checking…',
  apiTokenTitle: 'API Token', apiTokenDescription: 'Use this token for external REST or WebSocket access. Header:',
  rotateToken: 'Rotate Token',
  rotateTokenConfirm: 'Are you sure you want to rotate the API token? This will invalidate all external clients.',
  webAccessTitle: 'Web Access', protected: 'Protected', credentialsConfigured: 'Credentials configured', noCredentials: 'No credentials',
  username: 'Username', newPassword: 'New password', confirmPassword: 'Confirm password',
  changeCredentials: 'Change credentials', saveAndEnable: 'Save and enable',
  listenerNextStart: 'Listener for next start', restartRequired: 'Restart required', listenerModeAria: 'Web listener mode',
  localOnly: 'Local only', networkAccess: 'Network access', listenAddress: 'Listen address',
  listenerCurrent: 'Current: {listener} ({exposure})', listenerNext: 'Next: {listener} ({exposure})', saveListener: 'Save listener',
  listenerFlagBefore: 'The current listener is set by', listenerFlagAfter: 'The saved listener applies after starting without that flag.',
  networkWarning: 'Network access sends a reusable Basic Auth password. Use a TLS reverse proxy outside a trusted local network.',
  disableWebAuthConfirm: 'Disable web access protection?', webAuthUpdateFailed: 'Failed to update web access protection.',
  webAuthMaybeChanged: 'Web access protection may have changed. Reload the page to verify the current credentials.',
  passwordsMismatch: 'Passwords do not match.', webAuthSaveFailed: 'Failed to save web access credentials.',
  webAuthCredentialsMaybeChanged: 'Web access credentials may have changed. Reload the page and sign in with the new credentials.',
  listenerSaveFailed: 'Failed to save web listener.',
  listenerMaybeChanged: 'Web listener settings may have changed. Reload the page to verify them.',
  mcpTitle: 'Integration: MCP', credentialConfigured: 'Credential configured', noCredential: 'No credential',
  rotateCredential: 'Rotate credential', generateCredential: 'Generate credential', mcpCredential: 'MCP credential',
  mcpCredentialNote: 'This credential cannot be retrieved again. Closing this dialog removes it from the page.',
  mcpUpdateFailed: 'Failed to update MCP settings.',
  mcpUpdateLost: 'The update response was lost. Check the current status; rotate the credential if no token was received.',
  mcpRotateFailed: 'Failed to rotate MCP credential.',
  mcpRotateLost: 'The rotation response was lost. The credential may have changed; rotate it again to receive a usable token.',
  copied: 'Copied.', copyFailed: 'Copy failed. Select the credential and copy it manually.',
} as const;

export type SettingsMessageKey = keyof typeof en;
type Catalog = Readonly<Record<SettingsMessageKey, string>>;

const ru = {
  add: 'Добавить', edit: 'Изменить', delete: 'Удалить', save: 'Сохранить', cancel: 'Отмена', close: 'Закрыть', copy: 'Копировать',
  remove: 'Убрать', editing: 'Редактируется…', enabled: 'Включено', disabled: 'Выключено', enable: 'Включить', disable: 'Выключить',
  order: 'Порядок', status: 'Статус', name: 'Имя', group: 'Группа', groupName: 'Группа', actions: 'Действия',
  position: 'Позиция', pattern: 'Шаблон', patternPlaceholder: 'Шаблон ($переменные буквально)', command: 'Команда',
  syntaxPattern: 'Шаблон', syntaxRegex: 'Регулярка', patternSyntaxAria: 'Синтаксис шаблона',
  patternSyntaxHelp: 'Шаблон: %1..%9 — любой текст, %d — цифры, %w — слово; без якорей, пока не написаны ^ или $. Регулярка: регулярное выражение Go.',
  patternPreviewRegex: 'Регулярка:', patternPreviewError: 'Ошибка: {error}', patternPreviewUnavailable: 'Предпросмотр недоступен',
  priority: 'Приоритет', priorityTitle: 'Приоритет {priority}: меньшие числа проверяются раньше', triggerPriorityAria: 'Приоритет триггера',
  triggerPriorityInvalid: 'Приоритет — целое число от 0.', moveAcrossPriority: 'Чтобы переставить мимо правил с другим приоритетом, измените приоритет',
  description: 'Описание', preview: 'Предпросмотр', previewValue: 'Предпросмотр: {preview}', key: 'Ключ', value: 'Значение',
  saving: 'Сохранение...', loading: 'Загрузка...', searching: 'Поиск...', search: 'Найти', clear: 'Очистить',
  refresh: 'Обновить', refreshing: 'Обновление...', active: 'Активно', inactive: 'Неактивно',
  selectedSession: 'выбранной сессии', time: 'Время', moveUp: 'Выше', moveDown: 'Ниже',

  settingsTitle: 'Настройки', pageTitle: 'Настройки RubyMUD',
  tabSessions: 'Сессии', tabProfiles: 'Профили', tabVariables: 'Переменные', tabDeclaredVariables: 'Объявленные переменные',
  tabAliases: 'Алиасы', tabTriggers: 'Триггеры', tabSubstitutions: 'Замены', tabHighlights: 'Подсветка',
  tabHotkeys: 'Горячие клавиши', tabTickers: 'Тикеры', tabGroups: 'Группы', tabHistory: 'История', tabLogs: 'Логи', tabApp: 'Приложение',
  configuringSession: 'Сессия:', noSessionsAvailable: 'Нет сессий',
  configuringProfile: 'Профиль:', noProfilesAvailable: 'Нет профилей',

  aliasPositionInvalid: 'Позиция алиаса должна быть целым положительным числом.',
  triggerPositionInvalid: 'Позиция триггера должна быть целым положительным числом.',
  substitutionPositionInvalid: 'Позиция замены должна быть целым положительным числом.',
  highlightPositionInvalid: 'Позиция подсветки должна быть целым положительным числом.',
  declaredVariablePositionInvalid: 'Позиция объявленной переменной должна быть целым положительным числом.',
  variableKeyRequired: 'Укажите ключ переменной.', variableKeyDollar: "Ключ переменной не может начинаться с '$'.",
  aliasNameRequired: 'Укажите имя алиаса.', aliasTemplateRequired: 'Укажите подстановку алиаса.',
  triggerPatternRequired: 'Укажите шаблон триггера.', triggerCommandRequired: 'Укажите команду триггера.',
  substitutionPatternRequired: 'Укажите шаблон замены.', highlightPatternRequired: 'Укажите шаблон подсветки.',
  shortcutRequired: 'Укажите сочетание клавиш.', commandRequired: 'Укажите команду.',
  shortcutDuplicate: 'Это сочетание уже назначено в этом профиле.',
  variableNameRequired: 'Укажите имя переменной.', variableNameDollar: "Имя переменной не может начинаться с '$'.",
  sessionNameRequired: 'Укажите имя сессии.', mudHostRequired: 'Укажите хост MUD.', mudPortRequired: 'Укажите порт MUD.',
  profileNameRequired: 'Укажите имя профиля.', tickerNameRequired: 'Укажите имя тикера',

  discardVariable: 'Отменить несохранённые изменения переменной?', discardDeclaredVariable: 'Отменить несохранённые изменения объявленной переменной?',
  discardAlias: 'Отменить несохранённые изменения алиаса?', discardTrigger: 'Отменить несохранённые изменения триггера?',
  discardSubstitution: 'Отменить несохранённые изменения замены?', discardHighlight: 'Отменить несохранённые изменения подсветки?',
  discardHotkey: 'Отменить несохранённые изменения горячей клавиши?', discardProfile: 'Отменить несохранённые изменения профиля?',
  discardSession: 'Отменить несохранённые изменения сессии?',

  saveVariableFailed: 'Не удалось сохранить переменную.', saveDeclaredVariableFailed: 'Не удалось сохранить объявленную переменную.',
  saveAliasFailed: 'Не удалось сохранить алиас.', saveTriggerFailed: 'Не удалось сохранить триггер.',
  saveSubstitutionFailed: 'Не удалось сохранить замену.', saveHighlightFailed: 'Не удалось сохранить подсветку.',
  saveHotkeyFailed: 'Не удалось сохранить горячую клавишу.', saveProfileFailed: 'Не удалось сохранить профиль.', saveSessionFailed: 'Не удалось сохранить сессию.',
  deleteVariableConfirm: 'Удалить эту переменную?', deleteDeclaredVariableConfirm: 'Удалить эту объявленную переменную?',
  deleteAliasConfirm: 'Удалить этот алиас?', deleteTriggerConfirm: 'Удалить этот триггер?',
  deleteSubstitutionConfirm: 'Удалить эту замену?', deleteHighlightConfirm: 'Удалить эту подсветку?',
  deleteHotkeyConfirm: 'Удалить эту горячую клавишу?', deleteProfileConfirm: 'Удалить этот профиль?',
  deleteSessionConfirm: 'Удалить эту сессию?', deleteHistoryConfirm: 'Удалить эту запись истории?',
  deleteVariableFailed: 'Не удалось удалить переменную.', deleteDeclaredVariableFailed: 'Не удалось удалить объявленную переменную.',
  deleteAliasFailed: 'Не удалось удалить алиас.', deleteTriggerFailed: 'Не удалось удалить триггер.',
  deleteSubstitutionFailed: 'Не удалось удалить замену.', deleteHighlightFailed: 'Не удалось удалить подсветку.',
  deleteHotkeyFailed: 'Не удалось удалить горячую клавишу.', deleteProfileFailed: 'Не удалось удалить профиль.',
  deleteSessionFailed: 'Не удалось удалить сессию.', deleteHistoryFailed: 'Не удалось удалить запись истории.',

  saveTickerFailed: 'Не удалось сохранить тикер: {error}', deleteTickerFailed: 'Не удалось удалить тикер: {error}',
  deleteTickerConfirm: 'Удалить тикер «{name}»? Все его подписки тоже будут удалены.',
  saveSubscriptionFailed: 'Не удалось сохранить подписку: {error}', deleteSubscriptionFailed: 'Не удалось удалить подписку: {error}',
  deleteSubscriptionConfirm: 'Удалить подписку на секунде {second}?',

  exportFailed: 'Ошибка экспорта: {error}', exportedTo: 'Экспортировано в config/{filename}', importFailed: 'Ошибка импорта: {error}',
  importAllConfirm: 'Импортировать все файлы .tt из config/? Для каждого файла будет создан новый профиль.',
  importFileConfirm: 'Импортировать профиль из {filename}?',

  variablesDescription: 'Переменные состояния для {session}.', variableKeyAria: 'Ключ переменной', variableValueAria: 'Значение переменной',

  declaredTitle: 'Объявленные переменные', declaredDescription: 'Переменные, объявленные профилем {profile}.', defaultValue: 'Значение по умолчанию',
  declaredPositionAria: 'Позиция объявленной переменной', declaredNameAria: 'Имя объявленной переменной',
  declaredDefaultAria: 'Значение объявленной переменной по умолчанию', declaredDescriptionAria: 'Описание объявленной переменной',

  aliasesDescription: 'Сокращения команд для профиля {profile}.', aliasNamePlaceholder: 'Имя алиаса', template: 'Подстановка',
  aliasPositionAria: 'Позиция алиаса', aliasNameAria: 'Имя алиаса', aliasTemplateAria: 'Подстановка алиаса', aliasGroupAria: 'Группа алиаса',

  triggersDescription: 'Автоматические реакции для профиля {profile}.', triggerNamePlaceholder: 'Имя триггера',
  noRouting: 'Без перенаправления', routeMove: 'Переместить', routeCopy: 'Копировать', routeEcho: 'Эхо',
  targetBufferExample: 'Целевой буфер (напр. chat)', targetBuffer: 'Целевой буфер', isButton: 'Кнопка', button: 'Кнопка',
  stopAfterMatchTitle: 'Остановиться после совпадения', stopAfterMatch: 'Остановиться после совпадения', flags: 'Флаги', noName: '(без имени)', routing: 'Перенаправление',
  routedMove: '↳ перемещение в [{buffer}]', routedCopy: '↳ копия в [{buffer}]', routedEcho: '↳ эхо в [{buffer}]',
  routedOther: '↳ {action} в [{buffer}]',
  triggerPositionAria: 'Позиция триггера', triggerNameAria: 'Имя триггера', triggerPatternAria: 'Шаблон триггера',
  triggerCommandAria: 'Команда триггера', triggerGroupAria: 'Группа триггера', triggerBufferActionAria: 'Перенаправление триггера',
  triggerTargetBufferAria: 'Целевой буфер триггера',

  substitutionsDescription: 'Замены и скрытие строк для профиля {profile}.',
  replacementPlaceholder: 'Замена (%0, %1, $переменные)',
  previewSample: 'Пример для предпросмотра', gag: 'Скрыть строку', gagBadge: 'СКР', hidden: '(скрыто)', replacement: 'Замена',
  gagged: '(скрыто)', invalidPattern: '(неверный шаблон)',
  substitutionPositionAria: 'Позиция замены', substitutionPatternAria: 'Шаблон замены',
  substitutionReplacementAria: 'Текст замены', substitutionGroupAria: 'Группа замены',

  highlightsDescription: 'Оформление текста для профиля {profile}.', fgShort: 'Текст', bgShort: 'Фон',
  colorDefault: 'по умолчанию', colorCustom: 'свой', colorDefaultShort: 'умолч.',
  resetForeground: 'Сбросить цвет текста', resetBackground: 'Сбросить цвет фона',
  bold: 'Жирный', faint: 'Тусклый', italic: 'Курсив', underline: 'Подчёркнутый', strikethrough: 'Зачёркнутый', strike: 'Зачёркнутый',
  blink: 'Мигание', reverse: 'Инверсия', colors: 'Цвета', sampleText: 'Пример текста', foreground: 'Цвет текста', background: 'Цвет фона',
  highlightPositionAria: 'Позиция подсветки', highlightPatternAria: 'Шаблон подсветки', highlightForegroundAria: 'Цвет текста подсветки',
  highlightBackgroundAria: 'Цвет фона подсветки', highlightGroupAria: 'Группа подсветки',

  hotkeysDescription: 'Горячие клавиши профиля {profile}. Сохранённые изменения сразу попадают в окно игры.',
  shortcutPlaceholder: 'Нажмите клавишу (напр. F1, num_8) или впишите', capturing: 'Нажмите клавиши…', captureShortcut: 'Записать сочетание',
  captureHint: 'Нажмите сочетание клавиш. Одиночные модификаторы не учитываются.', cancelCapture: 'Отменить запись',
  mobRowLabel: 'Моб. ряд:', orderLabel: 'Порядок:', shortcut: 'Сочетание', mobRow: 'Моб. ряд', mobOrder: 'Моб. поз.',
  hotkeyShortcutAria: 'Сочетание клавиш', hotkeyCommandAria: 'Команда горячей клавиши', hotkeyMobileRowAria: 'Ряд на мобильном',
  hotkeyMobileOrderAria: 'Позиция на мобильном',

  tickersDescription: 'Тикеры и подписки на тики (#tickat) во всех ваших профилях.',
  profileID: 'ID: {id}', tickerName: 'Имя тикера', cycleMs: 'Цикл (мс)', icon: 'Значок', repeatMode: 'Повтор',
  repeating: 'Повторяющийся', once: 'Однократный', hideSubscriptions: '▲ Скрыть подписки', showSubscriptions: '▼ Подписки',
  subscriptionsFor: 'Подписки тикера:', second: 'Секунда', removal: 'Снятие', bulk: 'Пакетно',
  tickCommandPlaceholder: '#echo Команда на тик', addSubscription: '+ Подписка', addTicker: '+ Тикер',
  noTickers: 'В этом профиле нет тикеров.', tickerNameExample: 'Имя (напр. herb)', iconOptional: 'Значок (необязательно)',

  groupsDescription: 'Включение и выключение групп правил профиля {profile} целиком.', rules: 'Правила', defaultGroup: 'по умолчанию',
  groupTotal: 'всего {count}', groupOn: 'вкл.: {count}', groupOff: 'выкл.: {count}',

  profilesDescription: 'Управление профилями настроек.', exportAll: 'Экспортировать все в config/', importAll: 'Импортировать все из config/',
  profileNamePlaceholder: 'Имя профиля', export: 'Экспорт', import: 'Импорт', filesInConfig: 'Файлы в config/',
  filename: 'Имя файла', noTtFiles: 'В каталоге config/ нет файлов .tt.',
  profileNameAria: 'Имя профиля', profileDescriptionAria: 'Описание профиля',

  sessionsDescription: 'Подключения к MUD и их активные профили.', sessionNamePlaceholder: 'Имя сессии',
  mudHost: 'Хост MUD', port: 'Порт', network: 'Сеть', connection: 'Адрес',
  sessionConnected: 'подключена', sessionDisconnected: 'отключена',
  mccpActive: 'MCCP вкл.', mccpBytesTitle: 'Сжато / распаковано', mccpSaved: 'экономия {ratio}',
  disconnect: 'Отключить', connect: 'Подключить', view: 'Открыть',
  sessionNameAria: 'Имя сессии', mudHostAria: 'Хост MUD', mudPortAria: 'Порт MUD',
  initialCommands: 'Команды при подключении', initialCommandsAria: 'Команды при подключении', enableMccp: 'Включить сжатие MCCP2', showKxwt: 'Показывать строки протокола kxwt в окне игры (Alter Aeon; в журнал они пишутся всегда)',
  ansiTheme: 'Цветовая тема ANSI', themeClassic: 'Классическая (по умолчанию)', themeHighContrast: 'Высокий контраст',
  followBrowserTimezone: 'Часовой пояс браузера', timezone: 'Часовой пояс', sessionTimezoneAria: 'Часовой пояс сессии',
  activeProfilesFor: 'Активные профили сессии {session}',
  activeProfilesNote: 'Профили ниже по списку важнее: их правила переопределяют правила профилей выше.',
  profileName: 'Профиль', noActiveProfiles: 'У этой сессии нет активных профилей.', selectProfileToAdd: 'Выберите профиль',

  historyDescription: 'Сохранённая история команд для {session}, сначала новые. Вывод, поиск и экспорт — во вкладке «Логи».',
  historyKindAll: 'Все типы', historyKindInput: 'Ввод как есть', historyKindExpanded: 'Отправлено из ввода',
  historyKindTrigger: 'Отправлено триггером', historyKindKey: 'Отправлено горячей клавишей', historyKindButton: 'Отправлено кнопкой',
  historyKindScheduler: 'Отправлено по расписанию', historyKindConnect: 'Отправлено при подключении',
  kind: 'Тип', commandSearch: 'Поиск по командам', historySearchPlaceholder: 'Поиск в истории команд...',
  historyNote: 'Поиск фильтрует сохранённую историю только по тексту команды. Вывод, поиск и экспорт — во вкладке «Логи».',
  noHistory: 'Для этой сессии нет записей истории.', loadOlderHistory: 'Загрузить более старые записи',
  historyFetchFailed: 'Не удалось загрузить историю.',

  logsDescription: 'Просмотр и загрузка логов для {session}.', from: 'С', to: 'По',
  downloadTxt: 'Скачать .txt', downloadHtml: 'Скачать .html', includeSentCommands: 'Включить отправленные команды',
  exportNoteRange: 'Экспортируется выбранный диапазон дат и времени.',
  exportNoteHtml: '— самодостаточный цветной файл с исходным выводом сервера (без подсветки и замен, ничего не скрыто) в палитре темы этой сессии;',
  exportNoteTxt: '— простой текст.',
  searchLogsPlaceholder: 'Поиск по логам...', backToBrowsing: 'Назад к просмотру', searchingLogsFor: 'Поиск «{query}» в логах...',
  logSearchNote: 'Поиск идёт по всей истории сессии и не учитывает диапазон дат выше — на экспорт он не влияет.',
  loadMoreAbove: 'Загрузить выше...', loadMoreBelow: 'Загрузить ниже...', matchContext: '(совпадение ±5 строк)',
  viewContext: '[Контекст]', noMatches: 'По запросу «{query}» ничего не найдено.', searchIncomplete: 'Часть архивных периодов не удалось прочитать, поэтому старые совпадения могут отсутствовать.', logsIncomplete: 'Часть архивных периодов в этом диапазоне не удалось прочитать, их строк здесь нет.', loadMoreResults: 'Загрузить ещё результаты...',
  noLogs: 'За этот период логов нет.', previous: 'Назад', next: 'Вперёд', pageOf: 'Стр. {page} из {pages} (всего {total})',

  appTitle: 'Настройки приложения', appDescription: 'Общие настройки приложения.',
  languageTitle: 'Язык интерфейса',
  languageDescription: 'Применяется к текстам интерфейса RubyMUD. Вывод MUD, названия на карте и команды не переводятся. «Как в системе» — язык компьютера, на котором запущен RubyMUD. Окно игры переключается сразу, другие открытые вкладки настроек — после перезагрузки.',
  language: 'Язык', saveLanguageFailed: 'Не удалось сохранить язык интерфейса. Перезагрузите страницу, чтобы проверить текущий язык.',
  languageSystem: 'Как в системе ({language})',
  wakeLockTitle: 'Не гасить экран',
  wakeLockDescription: 'Экран не гаснет, пока видна вкладка клиента или установленное приложение. Действует только в этом браузере/PWA.',
  keepScreenAwake: 'Не гасить экран во время игры',
  hooksTitle: 'Локальные команды',
  hooksDescription: 'Локальные команды для опытных пользователей по умолчанию выключены. Включайте их, только если доверяете своим профилям и триггерам.',
  allowExec: 'Разрешить #exec', allowWebfetch: 'Разрешить #webfetch', saveAppSettingsFailed: 'Не удалось сохранить настройки приложения.',
  updatesTitle: 'Обновления',
  updatesDescription: 'Раз в день RubyMUD спрашивает у GitHub (api.github.com), какой выпуск последний, и, если вышел более новый, показывает уведомление в окне игры. В запросе есть только версия приложения, больше ничего не отправляется. Если выключить, запросов не будет совсем.',
  checkForUpdates: 'Проверять обновления',
  updateCurrentVersion: 'Эта версия: {version}',
  updateDevelopmentBuild: 'Сборка для разработки: сравнивать её не с чем.',
  updateUpToDate: 'Установлена последняя версия ({version})',
  updateAvailable: 'Вышла версия {version}',
  updateDownload: 'Скачать',
  updateNotChecked: 'Ещё не проверялось',
  updateLastChecked: 'Последняя проверка: {time}',
  updateCheckFailed: 'Не удалось связаться с GitHub; RubyMUD попробует позже.',
  updateCheckNow: 'Проверить сейчас',
  updateChecking: 'Проверка…',
  apiTokenTitle: 'API-токен', apiTokenDescription: 'Токен для внешнего доступа по REST или WebSocket. Заголовок:',
  rotateToken: 'Сменить токен',
  rotateTokenConfirm: 'Сменить API-токен? Все внешние клиенты со старым токеном перестанут работать.',
  webAccessTitle: 'Веб-доступ', protected: 'Защита паролем', credentialsConfigured: 'Учётные данные заданы', noCredentials: 'Нет учётных данных',
  username: 'Имя пользователя', newPassword: 'Новый пароль', confirmPassword: 'Повторите пароль',
  changeCredentials: 'Изменить учётные данные', saveAndEnable: 'Сохранить и включить',
  listenerNextStart: 'Адрес при следующем запуске', restartRequired: 'Нужен перезапуск', listenerModeAria: 'Режим веб-доступа',
  localOnly: 'Только локально', networkAccess: 'Доступ по сети', listenAddress: 'Адрес',
  listenerCurrent: 'Сейчас: {listener} ({exposure})', listenerNext: 'Далее: {listener} ({exposure})', saveListener: 'Сохранить адрес',
  listenerFlagBefore: 'Текущий адрес задан флагом', listenerFlagAfter: 'Сохранённый адрес применится после запуска без этого флага.',
  networkWarning: 'При доступе по сети многоразовый пароль передаётся через Basic Auth. Вне доверенной локальной сети используйте обратный прокси с TLS.',
  disableWebAuthConfirm: 'Отключить защиту веб-доступа?', webAuthUpdateFailed: 'Не удалось изменить защиту веб-доступа.',
  webAuthMaybeChanged: 'Защита веб-доступа могла измениться. Перезагрузите страницу, чтобы проверить текущие учётные данные.',
  passwordsMismatch: 'Пароли не совпадают.', webAuthSaveFailed: 'Не удалось сохранить учётные данные веб-доступа.',
  webAuthCredentialsMaybeChanged: 'Учётные данные веб-доступа могли измениться. Перезагрузите страницу и войдите с новыми данными.',
  listenerSaveFailed: 'Не удалось сохранить адрес веб-доступа.',
  listenerMaybeChanged: 'Настройки адреса веб-доступа могли измениться. Перезагрузите страницу, чтобы проверить их.',
  mcpTitle: 'Интеграция: MCP', credentialConfigured: 'Ключ доступа задан', noCredential: 'Нет ключа доступа',
  rotateCredential: 'Сменить ключ доступа', generateCredential: 'Создать ключ доступа', mcpCredential: 'Ключ доступа MCP',
  mcpCredentialNote: 'Этот ключ больше нельзя будет получить. При закрытии окна он исчезнет со страницы.',
  mcpUpdateFailed: 'Не удалось изменить настройки MCP.',
  mcpUpdateLost: 'Ответ на изменение потерян. Проверьте текущее состояние; если ключ не получен, смените его.',
  mcpRotateFailed: 'Не удалось сменить ключ доступа MCP.',
  mcpRotateLost: 'Ответ на смену ключа потерян. Ключ мог измениться; смените его ещё раз, чтобы получить рабочий.',
  copied: 'Скопировано.', copyFailed: 'Не удалось скопировать. Выделите ключ и скопируйте его вручную.',
} as const satisfies Catalog;

const catalogs: Readonly<Record<Locale, Catalog>> = { en, ru };

const pluralEn = {
  exportedProfiles: { one: 'Exported {count} profile to config/', few: 'Exported {count} profiles to config/', many: 'Exported {count} profiles to config/' },
} as const;
export type SettingsPluralKey = keyof typeof pluralEn;
type Forms = Readonly<{ one: string; few: string; many: string }>;
type PluralCatalog = Readonly<Record<SettingsPluralKey, Forms>>;
const pluralRu = {
  exportedProfiles: { one: 'Экспортирован {count} профиль в config/', few: 'Экспортировано {count} профиля в config/', many: 'Экспортировано {count} профилей в config/' },
} as const satisfies PluralCatalog;
const plurals: Readonly<Record<Locale, PluralCatalog>> = { en: pluralEn, ru: pluralRu };

export interface SettingsI18n {
  readonly locale: Locale;
  t(key: SettingsMessageKey, values?: MessageValues): string;
  plural(key: SettingsPluralKey, count: number, values?: MessageValues): string;
}

export function createSettingsI18n(value: unknown): SettingsI18n {
  const locale = normalizeLocale(value);
  return {
    locale,
    t: (key, values = {}) => interpolate(catalogs[locale][key], values),
    plural: (key, count, values = {}) => interpolate(plurals[locale][key][selectPluralForm(locale, count)], { count, ...values }),
  };
}

export function settingsCatalogKeys(locale: Locale): SettingsMessageKey[] { return (Object.keys(catalogs[locale]) as SettingsMessageKey[]).sort(); }
export function settingsPluralKeys(locale: Locale): SettingsPluralKey[] { return (Object.keys(plurals[locale]) as SettingsPluralKey[]).sort(); }
export function settingsPlaceholders(locale: Locale, key: SettingsMessageKey): string[] { return extractPlaceholders(catalogs[locale][key]); }
export function settingsPluralPlaceholders(locale: Locale, key: SettingsPluralKey): Record<'one' | 'few' | 'many', string[]> {
  const forms = plurals[locale][key];
  return { one: extractPlaceholders(forms.one), few: extractPlaceholders(forms.few), many: extractPlaceholders(forms.many) };
}

export const settingsI18n = createSettingsI18n(readBootLocale());
