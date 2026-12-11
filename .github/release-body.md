## Что скачать / Which file

| Файл / File | Что это / What it is |
| --- | --- |
| `RubyMUD-mac.zip` | **Приложение для macOS** (Apple Silicon и Intel): распакуйте и запустите `RubyMUD.app`, игра откроется в окне. Работает только на этом компьютере. <br> **Desktop app for macOS** (Apple Silicon and Intel): unzip and run `RubyMUD.app`; the game opens in its own window. Local to this computer only. |
| `mudhost.exe`, `mudhost-mac-arm`, `mudhost-mac-intel`, `mudhost-linux-amd64` | **Сервер** для своего компьютера или сервера (Windows, macOS, Linux): запустите и откройте его в браузере, в том числе с телефона или другого компьютера. <br> **Server** for your own machine or server (Windows, macOS, Linux): run it and open it in a browser, including from a phone or another computer. |

**macOS:** приложение не подписано Apple, поэтому первый запуск macOS заблокирует. Щёлкните `RubyMUD.app` правой кнопкой мыши → «Открыть» → «Открыть» (на macOS 15 и новее: «Системные настройки» → «Конфиденциальность и безопасность» → «Всё равно открыть») или выполните в Терминале в папке с `RubyMUD.app`:

**macOS:** the app is not signed by Apple, so macOS blocks the first launch. Right-click `RubyMUD.app` → Open → Open (macOS 15 and later: System Settings → Privacy & Security → Open Anyway), or run in Terminal, in the folder that contains `RubyMUD.app`:

```sh
xattr -dr com.apple.quarantine RubyMUD.app
```

Если macOS пишет, что `RubyMUD.app` «повреждено и не может быть открыто», файл в порядке: так macOS показывает карантин неподписанного приложения, и та же команда `xattr` это исправляет.

If macOS says that `RubyMUD.app` "is damaged and can't be opened", the download is fine: that is the quarantine flag on an unsigned app, and the same `xattr` command fixes it.

**Новые версии:** раз в день RubyMUD спрашивает у GitHub (`api.github.com`), какой выпуск последний, и сообщает о новом в окне игры. В запросе только версия приложения: без cookies и идентификаторов. Выключается в «Настройки → Приложение → Проверять обновления»; в приложении для macOS проверка включена по умолчанию, в `mudhost` выключена.

**New versions:** once a day RubyMUD asks GitHub (`api.github.com`) for the latest release and shows a notice in the game window when a newer one is out. The request carries only the app version: no cookies, no identifiers. Turn it off in Settings → App → Check for updates; it is on by default in the macOS app and off in `mudhost`.

Данные приложения / App data: `~/Library/Application Support/RubyMUD` (`mudhost.db`, `config/`, `rubymud.log`). Настройки окна (шрифт, раскладка, история команд) / Window settings (font, layout, command history): `~/Library/WebKit/com.rubymud.desktop`.
