RubyMUD @VERSION@ для Linux / for Linux (x86_64)

--- Русский ---

Нужна библиотека WebKitGTK 4.1 (её окно показывает игру). Установите её
одной командой:

  Ubuntu 22.04+, Debian 12+, Mint:  sudo apt install libwebkit2gtk-4.1-0
  Fedora:                           sudo dnf install webkit2gtk4.1
  Arch:                             sudo pacman -S webkit2gtk-4.1

Запуск без установки: ./rubymud в этой папке.

Установка в меню приложений (только для вас, без sudo): ./install.sh
Он копирует программу в ~/.local/bin/rubymud, а значок и пункт меню в
~/.local/share. Удаление: удалите три файла, которые он перечислит.

Данные приложения: ~/.config/RubyMUD (база mudhost.db, папка config/ для
файлов профилей .tt, журнал rubymud.log). Настройки окна (шрифт, раскладка,
история команд) хранятся в ~/.local/share/rubymud.

Настройки открываются во втором окне, ссылки — в браузере. Закрытие главного
окна останавливает приложение и отключает игровые сессии. Приложение
работает только на этом компьютере; чтобы играть с телефона или другого
компьютера, скачайте сервер mudhost-linux-amd64.

--- English ---

RubyMUD needs the WebKitGTK 4.1 library (its window shows the game).
Install it with one command:

  Ubuntu 22.04+, Debian 12+, Mint:  sudo apt install libwebkit2gtk-4.1-0
  Fedora:                           sudo dnf install webkit2gtk4.1
  Arch:                             sudo pacman -S webkit2gtk-4.1

Run without installing: ./rubymud in this folder.

Add it to the applications menu (just for you, no sudo): ./install.sh
It copies the program to ~/.local/bin/rubymud and the icon and menu entry
to ~/.local/share. To uninstall, delete the three files it lists.

App data: ~/.config/RubyMUD (the database mudhost.db, the config/ folder for
.tt profile files, the log rubymud.log). The window's own settings (font
size, layout, command history) are kept in ~/.local/share/rubymud.

Settings open in a second window, links in your browser. Closing the main
window stops the app and disconnects its game sessions. The app only runs on
this computer; to play from a phone or another computer, download the
mudhost-linux-amd64 server instead.
