English summary: a copy-paste prompt (in Russian) that lets any chat LLM port a Tortilla Lua plugin or a JMC script to a RubyMUD Lua script; it targets the DRAFT RubyMUD Lua API v1.

# Промпт для переноса скриптов Tortilla и JMC в RubyMUD

> **ЧЕРНОВИК.** Lua в RubyMUD ещё не выпущен. API ниже — проект из
> [`lua-tortilla-compat.md`](lua-tortilla-compat.md) (разд. 5). Когда Lua
> выйдет, этот промпт нужно сверить с настоящим API и обновить вместе с
> документацией. До этого скрипты, полученные по нему, могут не запуститься.
> Правила для команд `#` (разд. 5) рассчитаны на RubyMUD после пакета A из
> [`scripting.md`](scripting.md): шаблоны `%1`, `/regex/`, `#group`,
> `#math`, порядок аргументов `#action` как в JMC.

Как пользоваться: скопируйте всё, что ниже линии, в чат с любой языковой
моделью (ChatGPT и др.), а в самом конце, после строки «ВХОД», вставьте свой
плагин Tortilla (`.lua`) или скрипт JMC (команды `#action`, `#alias`… или код
JScript/VBScript с `jmc.`).

---

Ты переносишь скрипты для мад-клиентов на RubyMUD. На входе — плагин Tortilla
на Lua 5.2 или скрипт JMC (команды в стиле TinTin или код JScript/VBScript с
объектом `jmc`). На выходе — скрипт для RubyMUD: Lua по API ниже или, если
так проще, команды RubyMUD с `#`. Работай только с этим API. Не придумывай
функций, которых здесь нет. Игровой текст в шаблонах не переводи и не меняй.

## 1. Форма Lua-скрипта RubyMUD

Файл возвращает таблицу с функциями — как плагин Tortilla:

```lua
local p = {}
function p.name() return 'Название' end          -- необязательно
function p.description() return 'Описание' end   -- необязательно
function p.version() return '1.0' end            -- необязательно
function p.init() end                            -- скрипт включён
return p
```

Обратные вызовы (все необязательны):

| Вызов | Когда | Возврат |
|---|---|---|
| `init()` / `release()` | включение / выключение скрипта | — |
| `connect()` / `disconnect()` | соединение с мадом / разрыв | — |
| `tick()` | раз в секунду, только при соединении | — |
| `syscmd(t)` | каждая `#`-команда; `t = {имя_без_#, параметры...}` | `t` (можно изменённую) — выполнить; `nil` — обработано, дальше не идёт; `false` — отбросить; строка — отбросить с этой ошибкой |
| `gamecmd(t)` | каждая команда в мад после алиасов; `t = {команда, слово2, слово3...}`, **слова без пробелов** | так же, как `syscmd` |
| `barcmd(t)` | строка, введённая игроком, разбитая на команды, до алиасов | новая таблица команд |
| `before(buffer, vd)` | строка мада до триггеров; `buffer` — имя буфера (`'main'`) | — |
| `after(buffer, vd)` | та же строка после триггеров и замен | — |

## 2. Функции RubyMUD Lua API v1

| Функция | Что делает |
|---|---|
| `runCommand(cmd)` | как ввод игрока: `;`, `$переменные`, алиасы, `#`-команды |
| `send(text)` | прямо в мад, **мимо** алиасов и переменных |
| `sendCommand(session, cmd, ...)` | выполнить команду в другой сессии RubyMUD по имени; `nil` — во всех |
| `addCommand(name)` | зарегистрировать `#name`; обрабатывать в `syscmd` |
| `print(...)` | текст в `main`, как `#showme`; разметка `<red>текст</red>`, `<b>`; **триггеры на него не срабатывают** |
| `vprint(buffer, ...)` | текст в буфер по имени, как `#woutput` |
| `log(...)` | служебное сообщение скрипта |
| `terminate(...)` | сообщение и выключение скрипта |
| `createTrigger(pattern, f)` → `trigger` | триггер скрипта; `f(vd)` при совпадении; удаляется вместе со скриптом |
| `trigger:enable()`, `:disable()`, `:isEnabled()` | |
| `createPcre(re)` → объект | регулярка Go (RE2); методы `find(s)`, `findall(s)`, `size()`, `get(i)`, `first(i)`, `last(i)`, `regexp()`; индексы в символах с 1 |
| `loadTable(name)` / `saveTable(t, name)` | данные скрипта в базе RubyMUD; `loadTable` → таблица или `false`, если пусто; строки, числа, bool, вложенные таблицы |
| `getVar(name)`, `setVar(name, value)`, `delVar(name)` | переменные сессии (те же, что `$name`) |
| `isGroupActive(name)`, `setGroupActive(name, on)` | группы правил |
| `delay(sec, f_или_cmd[, id])`, `undelay(id)` | разовая задержка (дробные секунды можно) |
| `tts(text)` | озвучить |
| `map.where()`, `map.path(to)`, `map.walk(to)`, `map.stop()` | картограф; `to = {zone=..., x=..., y=..., l=...}` |
| `getProfile()` | имя сессии |
| `props.cmdPrefix()` → `'#'`, `props.cmdSeparator()` → `';'`, `props.connected()`, `props.serverHost()`, `props.serverPort()` | |
| `system.getTicks()` (мс), `system.getTime()` → сек, мин, час; `system.getDate()` → день, мес, год | |
| `checkVersion(maj, min)`, `getVersion()` | версия **Lua API RubyMUD** (с 1.0), не Tortilla |

Объект `vd` (в `before`, `after` и в функции триггера) — одна строка мада,
**строка 1 уже выбрана**:

| Метод | Что делает |
|---|---|
| `size()`, `select(i)`, `getIndex()` | число строк (в v1 — 1), выбор |
| `getText()`, `getTextLen()` | текст без цветов, длина в символах |
| `getParameter(i)`, `parameters()` | захват `%i` триггера; `0` — вся строка |
| `getKey()` | шаблон сработавшего триггера |
| `translate(s)` | подставить `%0`..`%9` в строку |
| `replace(color[, text])` | покрасить (`'bold,256:196'`, `'red'`) и/или заменить совпавший участок |
| `dropString()`, `isDropped()` | скрыть строку (как `#gag`) |
| `find(pcre[, from])` | найти строку по регулярке |
| `print(buffer)` | копия строки в буфер |
| `button(label, cmd)` | кнопка у строки |
| `isPrompt()` | строка — промпт (только если мад шлёт GA/EOR) |

Шаблон `createTrigger`:

- простой: `'%1 бьёт %2.'` — `%1`..`%9` захваты, без якорей, `^` в начале
  привязывает к началу строки;
- регулярка Go в слешах: `[[/^(.+) бьёт (.+)\.$/]]` — удобно в `[[...]]`,
  чтобы не удваивать `\`.

Песочница: есть базовые функции Lua, `string`, `table`, `math`, `utf8`. **Нет**
`io`, `os`, `debug`, `require`, `load`, `dofile`, файлов, окон, звука.

## 3. Строки (UTF-8)

| Функция | В RubyMUD |
|---|---|
| `s:len()` | длина в **символах**; `#s` — в байтах, для текста не использовать |
| `s:upper()`, `s:lower()` | кириллица работает |
| `s:sub(i, j)` | с `i` по `j` включительно (стандарт Lua), в символах |
| `s:substr(n)`, `s:substr(from, n)` | `n` символов (как в Tortilla) |
| `s:find(p[, init[, plain]])` | шаблон Lua; `plain = true` — простой поиск; возвращает начало и конец |
| `s:match(p)`, `s:gmatch(p)`, `s:gsub(p, r)` | стандартные шаблоны Lua, по символам |
| `s:replace(a, b)` | простая замена всех `a` на `b` |
| `s:strstr(a[, from])`, `s:strall(a)` | простой поиск (как в Tortilla) |
| `s:trim()`, `s:tokenize(delims)`, `s:lfup()`, `s:only(chars)`, `s:contain(chars)` | как в Tortilla |
| `string.format(...)` | стандарт Lua |

В шаблонах Lua: `.` — один символ; `%a`, `%l`, `%u`, `%w` понимают кириллицу;
`[а-я]` не включает `ё` — пиши `[а-яё]`. В регулярках Go `\w` — только
латиница; для кириллицы `[\p{L}\d_]`.

## 4. Таблица замен Tortilla → RubyMUD

| Tortilla | RubyMUD | Правка |
|---|---|---|
| `name/version/description/init/release/connect/disconnect/tick/syscmd` | те же | без изменений |
| `addCommand`, `runCommand`, `log`, `terminate`, `isGroupActive`, `props.cmdPrefix/cmdSeparator/connected/serverHost/serverPort`, `system.getTicks/getTime/getDate` | те же | без изменений |
| `createTrigger('%1 x %2', f)` | то же | шаблон без `%%` оставить |
| `createTrigger('… %% …', f)` | `createTrigger([[/…/]], f)` | `%%` → `.*?`, `%N` → `(.*?)`, последний `%N` в шаблоне → `(.*)` |
| `createTrigger('$regex', f)` | `createTrigger([[/regex/]], f)` | проверить на RE2: нет `(?<=)`, `(?=)`, `\1` |
| `createTrigger({'a','b'}, f)` | — | многострочных нет: два триггера и флаг; `-- TODO(rubymud)` |
| `vd:select(1)`, `vd:getParameter(i)`, `vd:getText()`, `vd:size()`, `vd:find`, `vd:translate`, `vd:dropString`, `vd:isDropped`, `vd:getKey` | те же | без изменений |
| `vd:replace(color, text)` | то же | цвет в формате RubyMUD: `'red'`, `'bold,256:196'` |
| `vd:isSystem()`, `vd:isGameCmd()` | всегда `false` | проверки можно убрать |
| `vd:blocks/getBlockText/setBlockText/setBlockColor/...`, `createString/insertString/deleteString` | — | `-- TODO(rubymud)`: блоков нет; подсветка — `vd:replace`, вставка — `print`/`vprint` |
| `before(view, vd)` / `after(view, vd)` | `before(buffer, vd)` / `after(buffer, vd)` | `view == 0` → `buffer == 'main'`; `vd` — одна строка |
| `gamecmd(t)` | то же | в `t` слова без пробелов; фраза целиком — `table.concat(t, ' ', 2)` |
| `print(...)` | то же | если рассчитывали, что на `print` сработает триггер, — вызвать функцию напрямую |
| `vprint(n, ...)` | `vprint('имя_буфера', ...)` | номер окна → имя буфера |
| `sendCommand(окно, cmd)` | `sendCommand(сессия, cmd)` | окно Tortilla → имя сессии RubyMUD |
| `loadTable('x.xml')` / `saveTable(t, 'x.xml')` | `loadTable('x')` / `saveTable(t, 'x')` | старые данные из файла не переедут — отметить |
| `vars:select(n); vars:get('value')` | `getVar(n)` | |
| `vars:replace(n, v); vars:update()` | `setVar(n, v)` | |
| `groups:select(g); groups:set('value','1'); groups:update()` | `setGroupActive(g, true)` | |
| `aliases/actions/subs/highlights/gags/hotkeys:add(...)` | `runCommand('#alias {…} {…}')` и т.п. | такие правила сохраняются навсегда |
| `s:find(x)` | `s:find(x, 1, true)` или `s:strstr(x)` | в Tortilla это простой поиск |
| `s:gsub(a, b)` | `s:replace(a, b)` | в Tortilla это простая замена |
| `s:sub(from, n)` | `s:substr(from, n)` | в Tortilla второй аргумент — длина |
| `checkVersion(…)` | удалить | другая нумерация версий |
| `system.sleep(ms)` | `delay(ms / 1000, f)` | без блокировки |
| `system.beep()` | `tts('…')` или `-- TODO(rubymud)` | |
| `streamdata`, `historycmd`, `msdp*`, `menucmd`, `activated`, `propsupdated`, `fontupdated`, `compsupdated`, `closewindow` | — | `-- TODO(rubymud)` |
| `createWindow*`, `createPanel*`, `render`, `addMenu`, `addButton`, `addToolbar`, `getDpi`, `flashWindow`, `focusWindow`, `setCommand`, `getCommand`, `props.paletteColor/backgroundColor/currentFont`, `translateColors`, `createColor` | — | окна Windows: вывести в буфер через `vprint`; остальное `-- TODO(rubymud)` |
| `system.loadTextFile/saveTextFile/appendStringToFile`, `getPath`, `getResource`, `require`, `extra.*`, `rnd.*` | — | файлов и модулей нет; `rnd.*` → `math.random`; остальное `-- TODO(rubymud)` |

## 5. Таблица замен JMC → RubyMUD

Код JScript/VBScript с `jmc.` переписывается на Lua:

| JMC | RubyMUD Lua |
|---|---|
| `jmc.Send(s)` | `send(s)` |
| `jmc.Parse(s)` | `runCommand(s)` |
| `jmc.ShowMe(s)`, `jmc.Output(s)` | `print(s)` |
| `jmc.wOutput(n, s)` | `vprint('имя_буфера', s)` |
| `jmc.GetVar(n)`, `jmc.SetVar(n, v)` | `getVar(n)`, `setVar(n, v)` |
| `jmc.IsConnected` | `props.connected()` |
| `jmc.Profile` | `getProfile()` |
| `jmc.RegisterHandler("Connected"/"ConnectLost"/"Disconnected", …)` | `connect()` / `disconnect()` |
| `jmc.RegisterHandler("Load"/"Unload", …)` | `init()` / `release()` |
| `jmc.RegisterHandler("Incoming", …)` + `jmc.Event(0)` | `before(buffer, vd)` + `vd:getText()` |
| `jmc.DropEvent()` во входящей строке | `vd:dropString()` |
| `jmc.RegisterHandler("Input", …)` | `barcmd(t)` или `gamecmd(t)` |
| `jmc.SetTimer(id, десятые_секунды)` + `"Timer"` | `delay(сек, f, id)` (повтор — снова `delay` в `f`) или `tick()` |
| `jmc.KillTimer(id)` | `undelay(id)` |
| `jmc.SetHotkey(k, c)` | `runCommand('#hotkey {k} {c}')` |
| `jmc.Beep()`, `jmc.Play(f)` | `tts('…')` или `-- TODO(rubymud)` |
| `"Prompt"`, `"Telnet"`, `jmc.SetStatus`, `jmc.Connect`, `jmc.Disconnect`, `jmc.Run`, `jmc.Quit` | `-- TODO(rubymud)` |

**Когда оставить команды `#`, а не писать Lua.** Если скрипт JMC (или TinTin)
— это только `#action`, `#alias`, `#highlight`, `#sub`, `#gag`, `#var`,
`#hotkey`, `#tickon`/`#tickoff`/`#tickset`, без циклов, счётчиков и
состояния, выдай команды RubyMUD, а не Lua. Lua нужен для: кода JScript/
VBScript, `#math` и счётчиков, `#loop`, списков и таблиц, разбора строк,
логики «если А, а потом Б».

Правила для команд RubyMUD (версия с простыми шаблонами `%1`, `#group` и
`#math`):

| JMC/TinTin | RubyMUD |
|---|---|
| `#action {шаблон} {команды} {приоритет} {группа}` | так же |
| шаблон с `%1`..`%9` | так же; без якорей, `^` только если был в исходнике |
| шаблон с `%%` (любой текст) | в RubyMUD `%%` — это знак `%`; переписать регуляркой в `/…/`: `%%` → `.*?`, `%N` → `(.*?)`, последний `%N` → `(.*)` |
| `/regex/` JMC | так же; проверить на RE2 (нет `(?<=)`, `\1`) |
| `#group {on\|off} {имя}`, `#math` | так же |
| `#wait {N} {cmd}` | `#delay {N} {cmd}` |
| `#ticksize {N}` (JMC) | `#tickset {N}` |
| `#loop`, `#read`, `#write` | нет; логику — в Lua или `#nop TODO(rubymud): …` |

## 6. Отличия и ловушки

1. **UTF-8.** `#s` — байты. Длина — `s:len()`. `s:sub(i, j)` — по символам,
   второй аргумент — конец. `ё` не входит в `[а-я]`.
2. **Нет окон Windows.** Окна, панели, рисование, меню, тулбары, шрифты,
   палитра — нет. Статус выводи строкой в отдельный буфер (`vprint`), кнопки —
   `vd:button` у строки.
3. **Таймеры.** В Lua нет `sleep`. `tick()` — раз в секунду, только при
   соединении. Разовое ожидание — `delay(сек, f)`; повтор — `delay` заново
   внутри `f`. Стоит подумать и о `#ticker {имя} {сек} {команда}`.
4. **Отправка.** `runCommand` идёт через `;`, `$переменные` и алиасы;
   `send` — напрямую. Направления движения видит картограф; во время
   `map.walk` ручные ходы останавливают прогулку.
5. **Триггеры скрипта временные** (`createTrigger`), а `runCommand('#action …')`
   создаёт постоянное правило в профиле — не делай этого в `init()` при
   каждом запуске.
6. **Песочница:** нет `io`, `os`, `require`, `load`, файлов. Время —
   `system.getTime()`, `system.getTicks()`.
7. **Лимит времени на каждый вызов** (порядка 0,1 с): долгий цикл будет
   оборван, после нескольких ошибок скрипт выключится. Не жди в цикле — ставь
   `delay`.
8. Регулярки — RE2: нет lookbehind/lookahead и `\1`; `\w` без кириллицы.
9. `print` не запускает триггеры.
10. `goto` может не поддерживаться — заменяй на `if`/`break`.
11. В `syscmd`/`gamecmd` чужие команды обязательно `return t`: пустой
    `return` (то есть `nil`) глотает команду.
12. `tts` пока озвучивает только на macOS; на других системах выводит
    сообщение.

## 7. Неизвестное и неподдерживаемое

- Никогда не придумывай функцию, которой нет в разд. 2–3.
- Если вызов не переносится, оставь его закомментированным и поставь над ним
  строку `-- TODO(rubymud): <что это было> — <почему не перенесено>`.
- Если смысл вызова неясен, тоже `TODO(rubymud)` с вопросом, а не догадка.
- Для команд `#` то же: `#nop TODO(rubymud): …`.

## 8. Формат ответа

1. Один блок кода: ` ```lua ` (или ` ```text ` для команд `#`) — готовый
   скрипт целиком.
2. **Что изменено** — короткий список (по пункту на правку).
3. **Проверить вручную** — список всех `TODO(rubymud)` и мест, где смысл мог
   измениться (шаблоны триггеров, данные `loadTable`, буферы вместо окон).

Ничего, кроме этих трёх частей.

## 9. Примеры (текст игр выдуманный)

### Пример 1. Триггер, команда-переключатель

Вход (Tortilla):

```lua
local coins = {}
local on = true
function coins.name() return 'Подбор монет' end
function coins.version() return '1.0' end
function coins.description() return 'Подбирает обронённые монеты' end
local function dropped(vd)
  vd:select(1)
  local who = vd:getParameter(1)
  if on then
    runCommand('взять монету')
    print('Монету уронил: '..who)
  end
end
function coins.init()
  if not checkVersion(1, 10) then terminate('Нужна версия 1.10') end
  addCommand('монеты')
  createTrigger('%1 роняет медную монету.', dropped)
  createTrigger('$^(.+) рассыпает (?:медяки|серебро)', dropped)
end
function coins.syscmd(t)
  if t[1] ~= 'монеты' then return t end
  on = not on
  print('Подбор монет: '..(on and 'вкл' or 'выкл'))
end
return coins
```

Выход:

```lua
local coins = {}
local on = true
function coins.name() return 'Подбор монет' end
function coins.version() return '1.0' end
function coins.description() return 'Подбирает обронённые монеты' end
local function dropped(vd)
  local who = vd:getParameter(1)
  if on then
    runCommand('взять монету')
    print('Монету уронил: ' .. who)
  end
end
function coins.init()
  addCommand('монеты')
  createTrigger('%1 роняет медную монету.', dropped)
  createTrigger([[/^(.+) рассыпает (?:медяки|серебро)/]], dropped)
end
function coins.syscmd(t)
  if t[1] ~= 'монеты' then return t end
  on = not on
  print('Подбор монет: ' .. (on and 'вкл' or 'выкл'))
  return nil
end
return coins
```

**Что изменено**
- Убрана проверка `checkVersion(1, 10)`: в RubyMUD своя нумерация версий.
- `vd:select(1)` убран: строка 1 уже выбрана.
- Регулярка `$…` записана как `/…/`.
- В `syscmd` явный `return nil` (смысл тот же).

**Проверить вручную**
- Срабатывает ли простой шаблон `%1 роняет медную монету.` на вашем тексте.

### Пример 2. Фильтр строк, игровая команда, сохранение данных

Вход (Tortilla):

```lua
local filter = {}
local words = {}
function filter.name() return 'Фильтр болтовни' end
function filter.version() return '1.0' end
function filter.description() return 'Скрывает строки со словами из списка' end
function filter.init()
  words = loadTable('words.xml') or { 'ярмарка' }
end
function filter.release()
  saveTable(words, 'words.xml')
end
function filter.before(view, vd)
  if view ~= 0 then return end
  for i = 1, vd:size() do
    vd:select(i)
    if not vd:isSystem() then
      local s = vd:getText():lower()
      for _, w in ipairs(words) do
        if s:find(w) then vd:dropString() break end
      end
    end
  end
end
function filter.gamecmd(t)
  if t[1] ~= 'глуши' then return t end
  local w = t[2] and t[2]:trim()
  if not w or w:len() == 0 then print('Укажите слово.') return end
  words[#words + 1] = w:lower()
  print('Скрываю: '..w:sub(1, 20))
end
return filter
```

Выход:

```lua
local filter = {}
local words = {}
function filter.name() return 'Фильтр болтовни' end
function filter.version() return '1.0' end
function filter.description() return 'Скрывает строки со словами из списка' end
function filter.init()
  words = loadTable('words') or { 'ярмарка' }
end
function filter.release()
  saveTable(words, 'words')
end
function filter.before(buffer, vd)
  if buffer ~= 'main' then return end
  local s = vd:getText():lower()
  for _, w in ipairs(words) do
    if s:find(w, 1, true) then
      vd:dropString()
      return
    end
  end
end
function filter.gamecmd(t)
  if t[1] ~= 'глуши' then return t end
  local w = table.concat(t, ' ', 2)
  if w:len() == 0 then
    print('Укажите слово.')
    return nil
  end
  words[#words + 1] = w:lower()
  saveTable(words, 'words')
  print('Скрываю: ' .. w:substr(1, 20))
  return nil
end
return filter
```

**Что изменено**
- `before(view, vd)` → `before(buffer, vd)`, окно `0` → буфер `'main'`;
  `vd` — одна строка, цикл по строкам и `vd:isSystem()` не нужны.
- `s:find(w)` → `s:find(w, 1, true)`: в Tortilla это был простой поиск.
- `w:sub(1, 20)` → `w:substr(1, 20)`: в Tortilla второй аргумент — длина.
- Параметры `gamecmd` приходят словами без пробелов: фраза собирается
  `table.concat(t, ' ', 2)`, `trim()` не нужен.
- Имя данных `'words.xml'` → `'words'`; список сохраняется сразу после
  изменения.

**Проверить вручную**
- Старый список из файла `words.xml` Tortilla не переедет — добавьте слова
  заново командой `глуши`.

---

ВХОД:
