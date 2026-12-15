# Lua в RubyMUD: совместимость с плагинами Tortilla

Статус на **2026-12-13**. План, ничего не реализовано. Дополняет раздел
«Гипотеза: встроенный Lua» в [`scripting.md`](scripting.md). Цель — чтобы
плагин Tortilla переносился в RubyMUD с минимальной правкой: где это разумно,
берём имена и формы функций и обратных вызовов Tortilla. Полной обратной
совместимости не обещаем.

Готовый промпт для переноса скриптов чат-моделью:
[`lua-porting-prompt.md`](lua-porting-prompt.md). Он повторяет раздел «API v1»
отсюда и должен меняться вместе с ним.

Состояние скрипта, хранимые таблицы и панели в стиле Svelte —
[`lua-reactive.md`](lua-reactive.md).

**Источники.** Пути вида `mudclient/src/...`, `plugins/...`, `sdk/...` — от
корня исходников Tortilla (вне репозитория; git `tmud/tortilla`, коммит
`cdea0f3`, 2022-04-16). Короткие имена `plugin*.cpp`, `plugins*.cpp/.h` —
в `mudclient/src/plugins/`; `mudGameView.h`, `logicProcessor*.cpp`,
`compareObject.cpp`, `common/…`, `msdp/…` — в `mudclient/src/`. Пути `go/...`
и `docs/...` — от корня RubyMUD.
Пометка **(вывод)** — заключение, а не прямое утверждение кода или документации.

## 1. Лицензия

| Что проверено | Результат |
|---|---|
| Файл лицензии в дереве (`LICENSE`, `COPYING` и т.п.) | **нет** |
| Такие файлы в истории git (`git log --all`, все пути) | **нет ни в одном коммите** (1451 коммит с 2014-08-31) |
| `README.md` | о лицензии ничего |
| Ресурсы exe, `mudclient/res/mudclient.rc:598` | `LegalCopyright` = `"http://tmud.github.io"`, название лицензии не указано |
| GitHub API `repos/tmud/tortilla` (проверено 2026-12-13) | `"license": null` |
| Чужие файлы внутри дерева | свои уведомления: `plugins/mapper/src/md5.h:7`, `plugins/clickpad/ToolTipDialog.h:9`, `plugins/mapper/src/editListBox.h:6`, `mudclient/src/modules/rnd/tinymt32.*` |

**Итог: у Tortilla нет лицензии; точного названия нет, потому что её нет.**
Обычно это означает, что все права остаются у автора и разрешения копировать
код нет **(вывод; это не юридическое заключение)**. RubyMUD распространяется
под Apache-2.0 (`LICENSE`), поэтому код Tortilla в него попасть не может.

Что мы делаем и чего не делаем:

| Действие | Решение |
|---|---|
| Копировать код Tortilla (C++, Lua из `plugins/`, `modules/`), даже переведённый на Go | **нет** |
| Копировать тексты справки (`sdk/help.html`, `help/tortilla.htm`) в наши документы, UI, промпт | **нет**, описания пишем своими словами |
| Брать имена функций и обратных вызовов, порядок аргументов, соглашения о возвращаемых значениях (`createTrigger(pattern, f)`, `syscmd(t)` → `table\|nil\|false`) | **да** — это интерфейс, а не реализация; всё пишем заново на Go |
| Реальный текст игр из плагинов Tortilla в наших тестах и примерах | **нет**, только выдуманный текст (как в остальных фикстурах) |

Почему имена и сигнатуры, скорее всего, допустимы: функциональность, язык
программирования и форматы, как правило, не охраняются авторским правом
(в ЕС — дело SAS Institute v World Programming, 2012); в США
Верховный суд признал перенос объявлений Java API добросовестным
использованием (Google v. Oracle, 2021). Это ориентиры, а не гарантия для
нашего случая; уверенности юриста у нас нет.

Рекомендуется (не обязательно):

1. В пользовательской документации по Lua — строка вроде «Имена части функций
   совпадают с API плагинов Tortilla, чтобы облегчить перенос скриптов.
   RubyMUD не связан с проектом Tortilla и не содержит его кода».
2. Не использовать название и логотип Tortilla как бренд — только как ссылку
   («совместимо по именам с Tortilla»).
3. По желанию — вежливо сообщить автору Tortilla (GitHub `gmax79`), что имена
   API заимствованы.
4. NOTICE-файл ради имён не нужен **(вывод)**: мы не распространяем чужой код.

## 2. Как устроен плагин Tortilla

| Свойство | Где | Как |
|---|---|---|
| Версия Lua | `sdk/help.html:48` | Lua 5.2 |
| Одно состояние Lua на всё приложение | `mudclient/src/plugins/pluginsApi.cpp:1651-1726` | все плагины и модули в одном `lua_State` |
| Плагин | `mudclient/src/plugins/plugin.cpp:219-270` | файл `plugins/<имя>.lua` возвращает таблицу; она кладётся в глобальную `_G[<имя файла>]` |
| Обязательные функции | `plugin.cpp:259-263`, `sdk/help.html:233` | `name()` и `version()` (без них плагин не грузится); `description()` читается, но не проверяется |
| Модули | `mudclient/src/plugins/pluginsModules.cpp:24-79` | все `modules/*.lua` выполняются при старте, общие глобальные (`gentr` из `modules/generic.lua`) |
| Встроенные модули | `mudclient/src/modules/embedded.cpp:8-13` | `system`, `rnd`, `extra` |
| Открытые библиотеки | `pluginsApi.cpp:1658-1668` | base, `math`, `table`, своя `string`; `debug` только в отладочной сборке; **нет `io`, `os`** |
| `require` | `pluginsModules.cpp:24-45` | заглушка, если нет папки `modules`; иначе `package.cpath` = `modules\?.dll`, `package.path` пуст |
| Ошибка в обратном вызове | `pluginsManager.cpp:588-602`, `729-743` | плагин выключается с сообщением |
| Порядок вызова | `sdk/help.html:227`; циклы в `pluginsManager.cpp` | «приоритетные» вызовы идут по плагинам в порядке из настроек, по цепочке |
| Уборка при выгрузке | `pluginsApi.cpp:1728-1762` | меню, кнопки, панели, команды `addCommand` и Lua-триггеры удаляются автоматически |

## 3. Инвентарь API плагинов Tortilla

Колонка «UI» — **да**, если функция имеет смысл только в оконном интерфейсе
Windows и в RubyMUD не переносится.

### 3.1. Обратные вызовы (функции таблицы плагина)

| Вызов | Аргументы → результат | Когда | Где | UI |
|---|---|---|---|---|
| `name()`, `version()`, `description()` | → строка | загрузка | `plugin.cpp:259-261` | |
| `init()` | — | включение плагина | `plugin.cpp:109-120` | |
| `release()` | — | выключение; ресурсы удаляет клиент | `plugin.cpp:121-126` | |
| `connect()` / `disconnect()` | — | соединение с мадом / потеря | `pluginsManager.cpp:457-466`; `mudGameView.h:704-736` | |
| `tick()` | — | раз в секунду (40 × 25 мс), **только при соединении** | `pluginsManager.cpp:478-481`; `mudGameView.h:490`, `774-778`; `sdk/help.html:474` | |
| `debugtick()` | — | только в отладочной сборке | `pluginsManager.cpp:483-488` | |
| `streamdata(s)` | сырой поток после MCCP/telnet/перекодировки → строка; `nil` очищает поток и обрывает цепочку | до разбиения на строки | `pluginsManager.cpp:313-322`, `604-644` | |
| `barcmd(t)` | список введённых команд → новый список | ввод игрока, до любой обработки | `pluginsManager.cpp:403-409`; `mudGameView.h:827-833` | |
| `historycmd(cmd)` | → `false` = не писать в историю (цепочка обрывается) | ввод игрока | `pluginsManager.cpp:411-455` | |
| `gamecmd(t)` | `{команда, параметры...}` (пробелы остаются в параметрах) → `table` (изменить), `nil`/`true` (обработано, не отправлять), `false` (отбросить с пометкой), строка (отбросить с ошибкой) | каждая команда в мад после всей обработки | `pluginsManager.cpp:324-349`, `646-727`, `745-798`; `sdk/help.html:325-364` | |
| `syscmd(t)` | то же для `#`-команд (без `#`) | каждая системная команда | те же; `sdk/help.html:365-376` | |
| `before(view, vd)` | номер окна (0 — главное, 1..N — output) и `viewdata` | до триггеров, замен, подсветок | `pluginsManager.cpp:351-368`; `mudGameView.h:1179-1182` | |
| `after(view, vd)` | то же | после них, до вывода | `mudGameView.h:1184-1187` | |
| `msdp(t)` | таблица MSDP | данные MSDP | `mudclient/src/msdp/msdpNetwork.cpp:122-138` | |
| `msdpon()` / `msdpoff()` | — | MSDP включён / выключен | `msdpNetwork.cpp:67`, `73`, `315-369` | |
| `menucmd(id)` | id пункта меню или кнопки | клик | `plugin.cpp:129-133` | **да** |
| `closewindow(hwnd)` | HWND окна | закрытие окна плагина | `plugin.cpp:135-140` | **да** |
| `activated()` / `deactivated()` | — | фокус окна клиента | `mudGameView.h:637` | **да** |
| `propsblocked()` / `propsupdated()` / `fontupdated()` | — | окно настроек открыто / закрыто / сменился шрифт | `mudGameView.h:886`, `911`, `913` | **да** |
| `compsupdated()` | — | сменилось состояние компонентов клиента | `mudGameView.h:878`; `logicProcessor2.cpp:256` | **да** |

### 3.2. Глобальные функции

Регистрация: `mudclient/src/plugins/pluginsApi.cpp:1669-1712` и файлы в колонке «Где».

| Группа | Функция | Что делает | Где | UI |
|---|---|---|---|---|
| Команды | `runCommand(cmd)` | как ввод игрока: разделитель, алиасы, `#`-команды | `pluginsApi.cpp:178-188` → `logicProcessor.cpp:84-93` | |
| | `sendCommand(window, cmd, ...)` | шлёт команду **в другие экземпляры Tortilla** (WM_COPYDATA); `window` = имя профиля, `nil` = всем, включая себя | `pluginsApi.cpp:215-245`; `common/common.cpp:423-451`; `mudGameView.h:846-856` | |
| | `addCommand(name)` | регистрирует `#name`, обрабатывается в `syscmd` | `pluginsApi.cpp:160-176` | |
| | `setCommand(s)` / `getCommand()` | пишет / читает строку ввода | `pluginsApi.cpp:190-213` | **да** |
| Вывод | `print(...)` | в главное окно; **триггеры срабатывают**; в `before`/`after` отключена | `pluginsApi.cpp:1486-1501`; `sdk/help.html:1122-1129` | |
| | `vprint(view, ...)` | в окно по номеру; триггеры не срабатывают | `pluginsApi.cpp:1503-1527`; `sdk/help.html:1132-1138` | |
| | `log(...)` | лог плагинов (окно из настроек) | `pluginsApi.cpp:1292-1308` | |
| | `terminate(...)` | сообщение и выключение плагина | `pluginsApi.cpp:1310-1332` | |
| | `clearView(view)` | очистить окно | `pluginsApi.cpp:1470-1484` | |
| Триггеры | `createTrigger(key\|{keys}, f)` → `trigger` | Lua-триггер; таблица = многострочный; `f(vd)` | `mudclient/src/plugins/pluginsTriggers.cpp:230-251`, `194-228` | |
| | `trigger:enable()`, `:disable()`, `:isEnabled()` | | `pluginsTriggers.cpp:258-289`, `314-325` | |
| Регулярки | `createPcre(re)` → `pcre` | PCRE | `mudclient/src/plugins/pluginsPcre.cpp:4-19` | |
| | `pcre:find(s)`, `:findall(s)`, `:size()`, `:first(i)`, `:last(i)`, `:get(i)`, `:regexp()` | индексы символов с 1 | `pluginsPcre.cpp:21-115`, `152-167` | |
| Данные | `loadTable(file)` / `saveTable(t, file)` | таблица в файл `gamedata/<мир>/<плагин>/<file>`; `.xml` или Lua по расширению; `false` = файла нет, `nil` = ошибка | `pluginsApi.cpp:673-...`, `924-...`; `sdk/help.html:1001-1027` | |
| | `getPath(f)`, `getProfilePath()`, `getResource(f)` | пути к файлам плагина | `pluginsApi.cpp:443-520` | |
| | `getProfile()` | имя профиля (персонажа) | `pluginsApi.cpp:522-531` | |
| Группы | `isGroupActive(name)` | | `pluginsApi.cpp:1598-1618` | |
| Версия | `getVersion()` → major, minor; `checkVersion(major, minor)` | версия клиента Tortilla | `pluginsApi.cpp:1564-1596` | |
| Компоненты | `setComponent(name, on)` | вкл./выкл. компонент клиента | `pluginsApi.cpp:1620-1634` | |
| Цвета | `translateColors(s, text, bg)`, `createColor(s)` | строка цвета → COLORREF / сериализованный цвет | `pluginsApi.cpp:1529-1562` | частично |
| Окна вывода | `updateView(view, f)`, `getViewSize`, `isViewVisible`, `showView`, `hideView` | | `pluginsApi.cpp:1334-1430` | **да** |
| Окно клиента | `flashWindow()`, `focusWindow()`, `getParent()`, `getDpi()` | | `pluginsApi.cpp:1432-1466`, `533`, `1280-1290` | **да** |
| Меню, тулбары | `addMenu`, `addButton`, `addToolbar`, `hideToolbar`, `showToolbar`, `checkMenu`, `uncheckMenu`, `enableMenu`, `disableMenu` | | `pluginsApi.cpp:247-441` | **да** |
| Окна, панели, рисование | `createWindow[Dpi]` → `window`; `createPanel[Dpi]` → `panel`; `render` (`textColor`, `print`, `rect`, ...); `image` | | `pluginsApi.cpp:1214-1278`; `mudclient/src/plugins/pluginsApi2.cpp:236-253`; `pluginsPanels.cpp:97-108`; `pluginsViewRender.cpp:755-777`; `pluginsImage.cpp:64-71` | **да** |
| Служебное | `pluginName(name)`, `regUnloadFunction(f)` | контекст плагина; выгрузка модулей | `pluginsApi.cpp:150-158`; `pluginsModules.cpp:94-107` | |
| Строки вида | `createViewString()` → `viewstring` | копия строки с блоками | `pluginsApi2.cpp:1790-1823` | |

### 3.3. Объект `viewdata` (`vd`)

Приходит в `before`, `after`, `updateView` и в функцию Lua-триггера.
Регистрация методов: `pluginsApi2.cpp:1338-1387`. Строка выбирается
`vd:select(i)`; **по умолчанию не выбрана ни одна** (`pluginsParseData.h:36`,
`40-44`), поэтому плагины сначала вызывают `vd:select(1)`.

| Группа | Методы | Где |
|---|---|---|
| Навигация | `size`, `select(i)`, `getIndex`, `find(pcre[, from])` | `pluginsApi2.cpp:258-292`, `967-993` |
| Признаки строки | `isGameCmd`, `isSystem`, `isPrompt`, `isDropped` (→ два bool), `getPrompt` | `pluginsApi2.cpp:294-367` |
| Текст | `getText`, `getTextLen` | `pluginsApi2.cpp:391-422` |
| Параметры триггера | `parameters`, `getParameter(i)` (0 = вся строка), `getKey`, `translate(s)`, `isChanged` | `pluginsApi2.cpp:1159-1227`; `sdk/help.html:1566-1568` |
| Замена и подсветка | `replace(color[, text])` — по совпавшему участку | `pluginsApi2.cpp:1229-1249`; `pluginsParseData.h:245-...` |
| Цветные блоки | `blocks`, `get/set(i, attr)`, `getBlockText/setBlockText`, `getBlockColor/setBlockColor`, `setBlocksCount`, `insertBlock`, `deleteBlock`, `deleteAllBlocks`, `copyBlock`, `getBlockPos` | `pluginsApi2.cpp:424-845`, `995-1068` |
| Строки | `createString`, `insertString`, `deleteString`, `deleteStrings`, `deleteAllStrings`, `dropString([show])` | `pluginsApi2.cpp:847-965` |
| Перенос строк | `isFirst`, `isLast`, `setNext`, `setPrev`, `isNext`, `isPrev` | `pluginsApi2.cpp:369-389`, `1089-1157` |
| Вывод | `print(view)`, `createViewString` | `pluginsApi2.cpp:1251-1285` |

### 3.4. Глобальные таблицы

| Таблица | Содержимое | Где | UI |
|---|---|---|---|
| `string` | своя, UTF-8: `len`, `substr`, `strstr`, `strall`, `lower`, `upper`, `lfup`, `tokenize`, `trim`, `only`, `contain`, `clone`, `find`, `gsub`, `sub`, `rep`, `reverse`, `format`; ставится и метатаблицей строк | `pluginsApi.cpp:2083-2114`; `format` — `pluginsApi3.cpp:63-134` | |
| `props` | `cmdPrefix`, `cmdSeparator`, `serverHost`, `serverPort`, `connected` | `pluginsApi.cpp:2173-2237`, `2313-2333` | |
| | `paletteColor`, `backgroundColor`, `currentFont*`, `activated`, `isPropertiesOpen`, `pluginsLogWindow`, `component`, `isClearCommandLine`, `isShowSystemCommand` | `pluginsApi.cpp:2116-2171`, `2239-2310` | **да** |
| `aliases`, `actions`, `subs`, `antisubs`, `highlights`, `hotkeys`, `gags`, `groups`, `tabs`, `timers`, `vars` | объекты-курсоры: `size`, `select(i\|key)`, `selectNext`, `get/set('key'\|'value'\|'group')`, `add`, `replace`, `delete`, `getIndex`, `setIndex`, `isGroupActive`, `update` (применить) | `pluginsApi2.cpp:1849-2188`; `sdk/help.html:1456-1504` | |
| `msdp` | `list`, `send`, `reset`, `report`, `unreport` | `msdpNetwork.cpp:406-480` | |
| `system` (модуль) | `getTime` (сек, мин, час), `getDate` (день, мес, год), `getTicks` (мс), `beep`, `sleep`, `loadTextFile`, `saveTextFile`, `appendStringToFile`, `deleteFile`, `convertFromWin/ToWin`, `msgbox`, `alert`, `dbg*` | `mudclient/src/modules/system/system.cpp:167-470` | частично |
| `rnd` (модуль) | `seed`, `rand`, `uint`, `float`, `string` | `mudclient/src/modules/rnd/rnd.cpp:105-119` | |
| `extra` (модуль) | `declension()` (склонения имён), `dictonary()` | `mudclient/src/modules/extra/extra.cpp:8-16` | |

### 3.5. Строки в Tortilla — важное уточнение к `scripting.md`

Справка прямо говорит, что стандартная `string` не используется
(`sdk/help.html:1661`). В своей `string`:

| Функция | Поведение в Tortilla | Где |
|---|---|---|
| `find(what[, from])`, `strstr` | **простой поиск подстроки**, не шаблон Lua; возвращает **одно** число — позицию в символах | `pluginsApi.cpp:1799-1844` |
| `gsub(what, with)` | **простая замена** всех вхождений, ровно 3 аргумента, одно значение | `pluginsApi.cpp:2032-2044` |
| `sub(from[, n])` | второй аргумент — **длина**, а не конец; `from < 0` — от конца | `pluginsApi.cpp:2046-2078` |
| `substr([from,] n)` | `n` первых символов или `n` символов с `from` | `pluginsApi.cpp:1776-1797` |
| `match`, `gmatch`, `byte`, `char` | **нет вообще** | `pluginsApi.cpp:2083-2104` |
| `#s` | байты, не символы | `sdk/help.html:1664-1665` |

Значит, плагины Tortilla шаблонами Lua не пользуются — для разбора строк там
`createPcre` (12 плагинов) и триггеры.

### 3.6. Шаблоны Lua-триггеров Tortilla

| Запись | Значение | Где |
|---|---|---|
| `%0`..`%9` | захват `(.*?)`, последний в шаблоне — `(.*)` | `mudclient/src/compareObject.cpp:333-364` |
| `%%` | **любой текст без захвата** (`.*?`) | `mudclient/src/common/paramsHelper.cpp:39-40`; `compareObject.cpp:357-362` |
| `$` в начале и нет `%N` | остальное — регулярка PCRE | `compareObject.cpp:46-55` |
| `$var` внутри | значение переменной | `compareObject.cpp:79-...` |
| `{"a", "b"}` | многострочный: подряд идущие строки; `""` = любая строка | `pluginsTriggers.cpp:17-64`; `sdk/help.html:1804` |

## 4. Что реально используют плагины

Подсчёт по `plugins/*.lua`, `plugins/ext/*.lua`, `modules/*.lua`: **38 файлов**
(без `test*.lua` и `modules/tests.lua` — ещё 12 файлов). Комментарии вырезаны.
«Файлов» — сколько файлов используют хотя бы раз. Методы `vd` считались по
получателям `v`/`vd`/`data`; методы строк — по вызовам `s:имя(...)`. Подсчёт
регулярками, погрешность в единицы **(вывод)**.

### 4.1. Первые 15 по числу файлов

| # | Элемент | Вид | Файлов | Вызовов | В RubyMUD v1 |
|---|---|---|---|---|---|
| 1 | `name()` | обратный вызов | 33 | 33 | то же имя и смысл |
| 2 | `description()` | обратный вызов | 33 | 33 | то же имя и смысл |
| 3 | `version()` | обратный вызов | 33 | 33 | то же имя и смысл |
| 4 | `init()` | обратный вызов | 29 | 29 | то же имя и смысл |
| 5 | `terminate(...)` | функция | 19 | 36 | то же имя и смысл |
| 6 | `print(...)` | функция | 16 | 138 | имя то же, смысл другой |
| 7 | `syscmd(t)` | обратный вызов | 15 | 15 | то же имя и смысл |
| 8 | `loadTable(f)` | функция | 14 | 17 | имя то же, смысл другой |
| 9 | `createPcre(re)` | функция | 12 | 28 | имя то же, смысл другой |
| 10 | `runCommand(cmd)` | функция | 12 | 22 | то же имя и смысл |
| 11 | `vd:select(i)` | метод | 11 | 29 | то же имя и смысл |
| 12 | `props.backgroundColor()` | функция | 11 | 18 | не поддерживается (UI) |
| 13 | `props.cmdPrefix()` | функция | 11 | 17 | то же имя и смысл |
| 14 | `log(...)` | функция | 10 | 99 | то же имя и смысл |
| 15 | `disconnect()` | обратный вызов | 10 | 10 | то же имя и смысл |
| = | `s:len()` | строка | 10 | 33 | то же имя и смысл |
| = | `vd:size()` | метод | 10 | 20 | то же имя и смысл |

**1:1 из первых 15 — 11** (вместе с делящими 15-е место `s:len` и
`vd:size` — 13 из 17). С другим смыслом — 3, не поддерживается — 1.

### 4.2. Остальное (от 3 файлов)

| Элемент | Файлов / вызовов | Элемент | Файлов / вызовов |
|---|---|---|---|
| `addCommand` | 9 / 11 | `render:textColor`, `setRender`, `fontHeight`, ... (UI) | 9 / 10–27 |
| `props.paletteColor`, `props.currentFont` (UI) | 9 / 19, 9 / 11 | `s:substr` | 8 / 35 |
| `release` | 8 / 8 | `createTrigger` | 7 / 15 |
| `vd:isPrompt` | 7 / 10 | `saveTable` | 7 / 8 |
| `before` | 7 / 7 | `vd:getText`, `vd:getBlockText`, `vd:setBlockText`, `vd:blocks` | 6 / 9–15 |
| `gamecmd`, `tick` | 6 / 6 | `vd:find`, `vd:getIndex`, `vd:isSystem`, `vd:isGameCmd` | 5 / 8–9 |
| `s:tokenize`, `s:trim` | 5 / 10, 5 / 7 | `after`, `checkVersion`, `createWindow` (UI) | 5 / 5 |
| `connect`, `propsupdated` (UI), `createPanel` (UI) | 4 / 4 | `s:only` | 4 / 7 |
| `vd:setBlocksCount`, `vd:getParameter`, `translateColors` | 3 / 3–5 | `extra.declension`, `props.cmdSeparator`, `addButton`+`menucmd` (UI) | 3 / 3 |

Редкие (1–2 файла): `vars:*`, `groups:*`, `aliases:*` (gr, spit, autoalias,
helpers), `system.getTicks/getTime/beep/loadTextFile`, `getProfile`,
`getPath`, `streamdata` (bell, reconnect), `msdp*` (только msdpmapper),
`sendCommand` (send), `barcmd`, `historycmd`, `updateView`, `vd:replace`,
`vd:translate`, `vd:dropString`. `string.match`/`gmatch` не встречаются ни
разу (их нет в Tortilla). `goto` есть в 8 файлах (`autowrap`, `cmdfilter`,
`ext/pallad`, `speedwalk`, `timeline`, `autosbor`, `lor`, `modules/trprompt`).

**Вывод для приоритетов:** структура плагина, `init`, `print`/`log`/
`terminate`, `runCommand`, `syscmd`+`addCommand`, `createTrigger`+`vd`
(select/getParameter/getText), `createPcre`, `loadTable`/`saveTable`, строки
`len`/`substr`/`trim`/`tokenize`. Окна и рисование (9–11 из 38 файлов) не
переносятся вовсе.

## 5. Предлагаемое Lua API RubyMUD v1

Метки: **=** — то же имя и смысл; **≈** — то же имя, другой смысл (пояснение
рядом); **new** — новое имя; **—** — не поддерживается (почему).

Опора на возможности RubyMUD: конвейер ввода «переменные → `#`-команда →
алиас → speedwalk → мад» (`go/internal/vm/commands.go:44-98`); `#`-команды
(`commands.go:132-195`); конвейер строки мада «gag → триггеры → замены →
запись в лог → эффекты» (`go/internal/session/io.go:116-204`); триггеры с
кнопками и маршрутизацией по буферам (`go/internal/vm/triggers.go:10-60`);
таймеры и задержки (`go/internal/session/session.go:348`, `549`, `616`,
`756`, `783`); переменные (`session.go:1027-1070`); прогулка по карте
(`go/internal/session/map_walk.go:133`, `324`); MCP (`docs/mcp.md:216-254`).

### 5.1. Форма скрипта

Как в Tortilla: файл возвращает таблицу с функциями.

```lua
local p = {}
function p.name() return 'Автоответчик' end   -- необязательно
function p.init() createTrigger('...', on_line) end
return p
```

| Свойство | Tortilla | RubyMUD v1 | Метка |
|---|---|---|---|
| `name`, `version`, `description` | обязательны `name` и `version` | необязательны, показываются в настройках | ≈ |
| Где лежит | файл в `plugins/` | скрипт в профиле (слои профилей как у правил), включается для сессии | ≈ (открытый вопрос `scripting.md`, п. 5) |
| Состояние Lua | одно на приложение | **одно на сессию**; глобальные общие между скриптами сессии (как модули Tortilla) | ≈ |
| Ресурсы при выгрузке | удаляет клиент | то же: триггеры, команды, задержки скрипта | = |
| Ошибка в вызове | плагин выключается | ошибка в лог; после N ошибок подряд скрипт выключается | ≈ |

### 5.2. Обратные вызовы

| Tortilla | RubyMUD v1 | Метка | Пояснение |
|---|---|---|---|
| `name`/`version`/`description` | те же | = | |
| `init()` | `init()` | = | при включении скрипта и старте сессии |
| `release()` | `release()` | = | |
| `connect()` / `disconnect()` | те же | = | `Manager.Connect/Disconnect` (`session/manager.go:227`, `284`) |
| `tick()` | `tick()` | = | раз в секунду, только при соединении |
| `syscmd(t)` | `syscmd(t)` | = | все `#`-команды (без `#`) до VM; возврат как в Tortilla: `table` / `nil`,`true` / `false` / строка-ошибка |
| `gamecmd(t)` | `gamecmd(t)` | ≈ | каждая команда в мад после алиасов; параметры **без пробелов**, при сборке соединяются одним пробелом |
| `barcmd(t)` | `barcmd(t)` | = | только ручной ввод (`source == "input"`), до алиасов |
| `before(view, vd)` / `after(view, vd)` | те же | ≈ | первый аргумент — **имя буфера** (`"main"`); `vd` — одна строка; правки текста — наложения (как `#sub`), сырой текст в логе не меняется (`io.go:153-180`) |
| `streamdata(s)` | — | — | правка сырого потока до разбора строк: дорого и опасно для конвейера; BEL RubyMUD уже показывает (`session/bell.go:12-33`) |
| `historycmd(cmd)` | — | — | история хранится на сервере, общая для браузеров |
| `msdp`, `msdpon`, `msdpoff` | — | — | MSDP/GMCP в RubyMUD нет (`go/internal/mapper/detector.go:56`) |
| `menucmd`, `closewindow`, `activated`, `deactivated`, `propsblocked`, `propsupdated`, `fontupdated`, `compsupdated` | — | — | окна, меню и настройки Windows |
| — | `prompt(text)`, `room(r)`, `varchanged(name)` | new, **v2** | события из `scripting.md`; промпта как признака строки пока нет |

### 5.3. Глобальные функции

| Tortilla | RubyMUD v1 | Метка | Пояснение |
|---|---|---|---|
| `runCommand(cmd)` | `runCommand(cmd)` | = | как ручной ввод: `;`, `$var`, алиасы, `#`-команды (`session/commands.go:59-75`) |
| — | `send(text)` | new | **мимо** алиасов и переменных прямо в мад, как JMC `jmc.Send` (`jmc/sources/ttcoreex/JmcObj.cpp:50-57`); ходы видит картограф |
| `sendCommand(window, cmd, ...)` | `sendCommand(session, cmd, ...)` | ≈ | другая **сессия** RubyMUD по имени вместо другого окна Tortilla; `nil` — все сессии, включая текущую |
| `addCommand(name)` | `addCommand(name)` | = | `#name` становится известной командой; обрабатывается в `syscmd` |
| `print(...)` | `print(...)` | ≈ | как `#showme` в `main`: разметка `<red>…</red>`, подсветки применяются, **триггеры не срабатывают** (у Tortilla срабатывают) |
| `vprint(view, ...)` | `vprint(buffer, ...)` | ≈ | как `#woutput`: буфер по **имени**; число `n` → буфер `"n"`, `0` → `main` |
| `log(...)` | `log(...)` | = | служебная строка скрипта (буфер из настроек, по умолчанию `main`), мимо триггеров |
| `terminate(...)` | `terminate(...)` | = | сообщение и выключение скрипта |
| `createTrigger(p, f)` | `createTrigger(p, f)` | ≈ | шаблон — как у `#action` после пакета A: простой `%1`..`%9` (без якорей, середина ленивая, хвост жадный — как в Tortilla) или регулярка Go в `/…/`; `$re` Tortilla → `/re/`; `%%` Tortilla не переносится (см. разд. 6); таблица строк (многострочный) — **v2** |
| `trigger:enable/disable/isEnabled` | те же | = | |
| `createPcre(re)` и методы | те же | ≈ | регулярки Go (RE2) вместо PCRE: нет обратных ссылок и lookaround; `\w` только ASCII; индексы — в символах, с 1 |
| `loadTable(name)` / `saveTable(t, name)` | те же | ≈ | хранится в БД (на скрипт и профиль), не в файле; расширение игнорируется; `false` — данных нет; только строки, числа, bool, вложенные таблицы |
| `getProfile()` | `getProfile()` | ≈ | имя сессии RubyMUD |
| `isGroupActive(name)` | `isGroupActive(name)` | = | `nil`, если группы нет |
| `groups:select/set/update` | `setGroupActive(name, on)` | new | одна функция вместо курсора; зависит от `#group` из пакета A |
| `vars:select/get/replace` | `getVar(name)`, `setVar(name, value)`, `delVar(name)` | new | переменные сессии, как `$name`; сохраняются в БД (`session.go:1055`) |
| `aliases`, `actions`, `subs`, `antisubs`, `highlights`, `hotkeys`, `gags`, `timers`, `tabs` (курсоры) | — | — | v1: `runCommand('#alias {…} {…}')` и т.п.; такие правила **постоянные**, в отличие от `createTrigger` |
| `checkVersion(maj, min)`, `getVersion()` | те же | ≈ | версия **Lua API RubyMUD** (начинается с 1.0), а не клиента; проверки из Tortilla (`checkVersion(1,13)`) нужно убирать |
| `props.cmdPrefix()`, `props.cmdSeparator()` | те же | = | `"#"`, `";"` |
| `props.connected()`, `props.serverHost()`, `props.serverPort()` | те же | = | |
| прочие `props.*` | — | — | палитра, шрифт, окно настроек Windows |
| — | `delay(sec, f\|cmd[, id])`, `undelay(id)` | new | разовая задержка; функция или команда; поверх `ScheduleDelay` (`session.go:756`); у Tortilla в Lua таймеров нет |
| — | `tts(text)` | new | как `#tts` (`go/internal/vm/commands_tts.go:8`); сейчас озвучка работает только на macOS (`docs/engine-commands.md`, раздел `#tts`) |
| — | `map.where()`, `map.path(to)`, `map.walk(to)`, `map.stop()` | new | картограф: как MCP `mud_where`/`mud_path`/`mud_map_walk`/`mud_map_walk_stop`; `to` — `{zone,x,y,l}` |
| `system.getTicks()`, `getTime()`, `getDate()` | те же | = | мс от старта; (сек, мин, час); (день, мес, год) — в зоне сессии |
| `system.sleep(ms)` | — | — | блокирует; вместо неё `delay` |
| `system.loadTextFile`, `saveTextFile`, `appendStringToFile`, `deleteFile`, `getPath`, `getProfilePath`, `getResource` | — | — | нет файлов в песочнице; данные — через `loadTable`/`saveTable` |
| `system.beep`, `msgbox`, `alert`, `flashWindow`, `focusWindow` | — | — | звук и окна Windows; вместо сигнала — `tts` или подсветка |
| `rnd.*` | — | — | `math.random` |
| `extra.declension`, `extra.dictonary` | — | — | кандидат на v2 (склонения в русских мадах нужны) |
| `msdp.*` | — | — | нет MSDP |
| `setCommand`, `getCommand` | — | — | строка ввода в браузере, браузеров может быть несколько |
| `clearView`, `updateView`, `getViewSize`, `isViewVisible`, `showView`, `hideView` | — | — | раскладка панелей живёт в браузере |
| `addMenu`, `addButton`, `addToolbar`, ..., `createWindow*`, `createPanel*`, `render`, `image`, `getDpi`, `getParent`, `translateColors`, `createColor`, `setComponent`, `pluginName`, `regUnloadFunction`, `createViewString` | — | — | Windows GUI или внутренности Tortilla |
| `require`, модули DLL | — | — | песочница; общий код — отдельный скрипт с глобальной таблицей |

### 5.4. Объект `vd`

| Tortilla | RubyMUD v1 | Метка | Пояснение |
|---|---|---|---|
| `size()`, `select(i)`, `getIndex()` | те же | = | **строка 1 уже выбрана** (в Tortilla — нет); `select(1)` безвреден |
| `getText()`, `getTextLen()` | те же | = | текст без цветов; длина в символах |
| `parameters()`, `getParameter(i)` | те же | = | `0` — **вся строка**, как в Tortilla (у `%0` в `#action` иначе — всё совпадение) |
| `getKey()` | тот же | = | шаблон триггера |
| `translate(s)` | тот же | = | подстановка `%0`..`%9` (`go/internal/vm/expand.go:56`) |
| `replace(color[, text])` | тот же | ≈ | цвет — в формате `#highlight` (`bold,256:196`), не Tortilla; делается наложением замены/подсветки на совпавший участок |
| `dropString([show])` | тот же | ≈ | строка скрывается как `#gag`, но остаётся в логе (`io.go:153-160`) |
| `isDropped()` | тот же | = | |
| `find(pcre[, from])` | тот же | = | |
| `print(view)` | `print(buffer)` | ≈ | копия строки в буфер по имени (как `buffer_action = copy`, `triggers.go:43-54`) |
| `isPrompt()`, `getPrompt()` | те же | ≈ | правда только для строки, закрытой GA/EOR (`session/telnet.go:90-92`); без GA/EOR — всегда `false` до планов по промпту |
| `isSystem()`, `isGameCmd()` | те же | ≈ | всегда `false`: эхо и команды RubyMUD через `before`/`after` не идут |
| `isChanged()` | тот же | = | |
| — | `button(label, cmd)` | new | кнопка у строки, как `#action … {button}` (`triggers.go:32-38`) |
| блоки: `blocks`, `get/set`, `getBlockText/setBlockText`, `getBlockColor/setBlockColor`, `setBlocksCount`, `insertBlock`, `deleteBlock`, `deleteAllBlocks`, `copyBlock`, `getBlockPos` | — | —, **v2** | цвет в RubyMUD — ANSI в сыром тексте плюс наложения; понадобится отдельная модель |
| `createString`, `insertString`, `deleteString`, `deleteStrings`, `deleteAllStrings` | — | — | лог канонический; добавить — `print`/`vprint`, убрать — `dropString` |
| `isFirst`, `isLast`, `setNext`, `setPrev`, `isNext`, `isPrev` | — | — | внутренняя склейка строк Tortilla |
| `createViewString`, объект `viewstring` | — | — | нет блоков в v1 |

### 5.5. Строки и UTF-8

Как в Tortilla, глобальная `string` и метатаблица строк заменяются Go-функциями,
считающими символы (руны). В отличие от Tortilla, оставляем **стандартный
смысл Lua** там, где Tortilla его менял, — его знают по Mudlet и учебникам.

| Функция | Tortilla | RubyMUD v1 | Метка |
|---|---|---|---|
| `len` | символы | символы | = |
| `upper`, `lower` | Unicode | Unicode (`strings.ToUpper/ToLower`) | = |
| `rep(n)` | без разделителя | `rep(n[, sep])` | = |
| `reverse` | по символам | по символам | = |
| `substr([from,] n)`, `strstr(what[, from])`, `strall`, `lfup`, `tokenize`, `trim`, `only`, `contain`, `clone` | свои | те же, по символам | = |
| `sub(i[, x])` | `x` — **длина** | `x` — **конец** (стандарт), позиции в символах | ≈ |
| `find(s, p[, init[, plain]])` | простая подстрока, 1 значение | шаблон Lua, возвращает начало, конец и захваты в символах; `plain = true` — простой поиск | ≈ |
| `gsub(s, p, r[, n])` | простая замена, 3 аргумента | шаблон Lua; `r` — строка, таблица или функция; возвращает строку и число замен | ≈ |
| — | — | `string.replace(s, what, with)` — простая замена всех вхождений | new |
| `match`, `gmatch` | нет | стандарт, по символам | new для Tortilla |
| `format` | подмножество (`pluginsApi3.cpp:63-134`) | стандарт; ширина `%5s` — в символах | ≈ |
| `byte`, `char` | нет | стандарт (байты); для символов — свой `utf8` (`char`, `codepoint`, `len`, `codes`), не зависящий от движка | new |
| `#s` | байты | байты (оператор не переопределить) | = |

Шаблоны Lua (`find`, `match`, `gmatch`, `gsub`) работают по рунам:

| Элемент | Смысл в RubyMUD |
|---|---|
| `.` | один символ (руна), а не байт |
| `%a`, `%l`, `%u` | буква / строчная / заглавная по Unicode — кириллица входит |
| `%w` | буква или цифра; `%s` — пробел по Unicode; `%p` — знак препинания |
| `%d`, `%x` | только `0-9` / `0-9a-fA-F` |
| `[а-я]` | диапазон кодов; `ё`/`Ё` в `а-я`/`А-Я` **не входят** — писать `[а-яё]` |
| `%b()`, `%f[%a]`, `-`, `*`, `+`, `?`, захваты | стандартно, позиции в символах |
| Регистр | без флага; приводить `lower()` |
| `<`, `>` для строк | побайтно = по кодам: `ё` идёт после `я` |

Реализация — по `scripting.md`: перевести шаблоны Lua на Go (например, пакет
`pm` из gopher-lua) с байтов на руны или написать свои; проверить стоимость на
строку прототипом.

### 5.6. Песочница и лимиты (черновик)

| Пункт | Tortilla | RubyMUD v1 |
|---|---|---|
| Библиотеки | base, `math`, `table`, своя `string` (`pluginsApi.cpp:1658-1668`), плюс `system` с файлами и `require` DLL | base без `load`/`loadstring`/`dofile`/`loadfile`/`require`; `math`, `table` (`unpack` и `table.unpack`), своя `string` и `utf8`; **нет `io`, `os`, `debug`, `package`** |
| Время | `system.getTime/getDate/getTicks` | те же имена |
| Время на вызов | без ограничения | лимит на каждый вызов (начать с 100 мс, уточнить); бесконечный цикл обрывается, не останавливая чтение мада |
| Память | без ограничения | лимит на вызов (есть у glua); между вызовами следит хозяин |
| Блокирующие вызовы | `system.sleep` | нет; ожидание — `delay` (сопрограммы — v2) |
| Версия языка | 5.2, `goto` в 8 плагинах | glua (5.4) или gopher-lua (5.1); `goto` в запасном движке проверить прототипом |
| MCP | — | v1: агент видит вывод скриптов и переменные; своих MCP-инструментов для Lua нет (открытый вопрос `scripting.md`, п. 6) |

## 6. Что нельзя перенести автоматически

| Что в плагине | Почему | Что делать автору |
|---|---|---|
| Окна, панели, рисование (`createWindow`, `createPanel`, `render`, `image`), меню и тулбары | GUI Windows | статус — в отдельный буфер через `vprint` и панель-буфер в раскладке; таймер — `#ticker` с иконкой; кнопки — `vd:button` или `#action … {button}`; горячие клавиши — `#hotkey` |
| `props.paletteColor`, `backgroundColor`, шрифты | нет окна Windows | убрать; цвет задавать разметкой `<red>` или форматом `#highlight` |
| Многострочные триггеры `createTrigger({...}, f)` | в v1 нет | два триггера и флаг-переменная: первый ставит флаг, второй проверяет; или ждать v2 |
| `%%` в шаблоне | в RubyMUD `%%` — буквальный `%` (`pattern-editor.md`) | переписать шаблон регуляркой `/…/`: `%%` → `.*?`, `%N` → `(.*?)`, последний — `(.*)` |
| PCRE: `(?<=…)`, `\1`, `\w` для кириллицы | RE2 | `\w` → `[\p{L}\d_]`, обратные ссылки — проверкой в Lua |
| `s:find(x)`, `s:gsub(a, b)` | в Tortilla простой текст, у нас шаблон | `s:strstr(x)` или `s:find(x, 1, true)`; `s:replace(a, b)` |
| `s:sub(from, n)` | второй аргумент — длина | `s:substr(from, n)` |
| `checkVersion(…)` | другая нумерация | убрать проверку |
| Блоки и цвета строки в `before`/`after` | в v1 нет блоков | подсветку — `vd:replace(color)` или `#highlight`; перекраску частей — ждать v2 |
| Удаление и вставка строк в `vd` | лог канонический | скрыть — `vd:dropString()`; добавить — `print`/`vprint` |
| `print` для запуска триггеров на своём тексте | у нас триггеры на `print` не срабатывают | вызвать нужную функцию напрямую |
| Файлы: `system.*File`, `getPath`, конфиги `config.lua` | нет файлов | настройки — в начало скрипта или `loadTable`/`saveTable`; старые данные перенести руками |
| `loadTable(...)` со старыми данными | хранилище другое | один раз вставить данные в скрипт и сохранить `saveTable` |
| `streamdata` | нет в v1 | обычно хватает `before` или триггера; BEL RubyMUD показывает сам |
| `msdp`, `msdpmapper` | нет MSDP | картограф RubyMUD (`map.*`) |
| `system.beep`, звук, модули DLL (`lbass`, `voice`) | нет звука и DLL | `tts(text)` |
| `system.sleep` | блокирует | `delay(sec, f)` |
| `extra.declension` | нет в v1 | таблица форм имени в скрипте |
| Курсоры `aliases`, `actions`, `vars`, `groups`, … | нет в v1 | `runCommand('#alias {…} {…}')`, `getVar`/`setVar`, `setGroupActive` |
| `sendCommand` в другие окна Tortilla | у нас сессии | `sendCommand(имя_сессии, cmd)` |
| Порядок плагинов-«приоритетов» | у нас порядок скриптов в профиле | проверить, если два скрипта правят одни и те же команды |

## 7. Открытые вопросы

1. Где хранить скрипты и как они наслаиваются по профилям (`scripting.md`, п. 5).
2. Одно состояние Lua на сессию с общими глобальными или окружение на скрипт.
3. Синтаксис шаблона `createTrigger` до и после пакета A; нужен ли в Lua
   режим «шаблон Tortilla» (`%%` как подстановка).
4. Точное значение лимита времени на вызов и число ошибок до выключения.
5. Признак промпта без GA/EOR и событие `prompt`.
6. Делать ли `extra.declension` и блоки `vd` в v2.
