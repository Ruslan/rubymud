#!/bin/sh
# Install RubyMUD for the current user (no sudo): the program as
# ~/.local/bin/rubymud, plus the menu entry and icon under ~/.local/share.
# Run it again after unpacking a newer version to update. To uninstall, delete
# the three files it prints.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
bin_dir="$HOME/.local/bin"
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
apps="$data_home/applications"
icons="$data_home/icons/hicolor/256x256/apps"

mkdir -p "$bin_dir" "$apps" "$icons"
# Through a temporary name: replacing the file of a running RubyMUD in place
# fails ("Text file busy").
cp "$here/rubymud" "$bin_dir/.rubymud.new"
chmod 755 "$bin_dir/.rubymud.new"
mv -f "$bin_dir/.rubymud.new" "$bin_dir/rubymud"
cp "$here/rubymud.png" "$icons/rubymud.png"
# The menu entry needs the full path: ~/.local/bin is not always on the
# desktop session's PATH. Quoted as the desktop entry spec asks: inside the
# double quotes \ " ` $ get a backslash and % is doubled, then every \ is
# doubled again (the string value escape). awk takes the line from the
# environment, so no character of the path means anything to it.
case "$bin_dir" in
*'
'*)
	echo "install.sh: cannot install under a path with a line break: $bin_dir" >&2
	exit 1
	;;
esac
quoted=$(printf '%s\n' "$bin_dir/rubymud" | sed -e 's/[\\"`$]/\\&/g' -e 's/%/%%/g' -e 's/\\/\\\\/g')
RUBYMUD_EXEC="Exec=\"$quoted\"" awk '/^Exec=/ { print ENVIRON["RUBYMUD_EXEC"]; next } { print }' \
	"$here/rubymud.desktop" > "$apps/rubymud.desktop"

echo "Installed:"
echo "  $bin_dir/rubymud"
echo "  $apps/rubymud.desktop"
echo "  $icons/rubymud.png"
echo "RubyMUD is now in the applications menu (Games)."
