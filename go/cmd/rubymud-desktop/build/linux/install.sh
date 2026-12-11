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
# desktop session's PATH.
sed "s|^Exec=.*|Exec=\"$bin_dir/rubymud\"|" "$here/rubymud.desktop" > "$apps/rubymud.desktop"

echo "Installed:"
echo "  $bin_dir/rubymud"
echo "  $apps/rubymud.desktop"
echo "  $icons/rubymud.png"
echo "RubyMUD is now in the applications menu (Games)."
