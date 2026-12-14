// Package hotkeyname turns a hotkey shortcut into the one spelling the
// browser matches key presses against (ui/src/hotkeys.ts normalizeShortcut is
// its mirror): lower case, modifiers in the order ctrl, alt, command, shift,
// the key last, and JMC/Tortilla key names (NUM8, ADD, PGUP, ...) replaced by
// the browser's names (num_8, num_+, pageup, ...).
package hotkeyname

import (
	"sort"
	"strings"
)

// LegacyKeys maps a JMC/Tortilla key name, lower case, to its canonical name.
// Keep it identical to LEGACY_KEY_NAMES in ui/src/hotkeys.ts; both are checked
// against testdata/shortcuts.json.
var LegacyKeys = map[string]string{
	"num0": "num_0", "num1": "num_1", "num2": "num_2", "num3": "num_3", "num4": "num_4",
	"num5": "num_5", "num6": "num_6", "num7": "num_7", "num8": "num_8", "num9": "num_9",
	"add": "num_+", "min": "num_-", "mul": "num_*", "div": "num_/",
	"pgup": "pageup", "pgdn": "pagedown",
	"ins": "insert", "del": "delete",
	"esc": "escape", "back": "backspace", "return": "enter",
}

// ModifierOrder is the order the browser writes modifiers in (eventToShortcut).
var ModifierOrder = []string{"ctrl", "alt", "command", "shift"}

// ModifierAliases maps other spellings of a modifier to the canonical one.
// Keep it identical to MODIFIER_ALIASES in ui/src/hotkeys.ts.
var ModifierAliases = map[string]string{
	"cmd": "command", "meta": "command", "control": "ctrl", "option": "alt",
}

// Canonical returns the canonical spelling of a shortcut. A canonical
// shortcut comes back unchanged.
func Canonical(shortcut string) string {
	raw := strings.Split(shortcut, "+")
	parts := make([]string, len(raw))
	for i, p := range raw {
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	n := len(parts)
	var key string
	var mods []string
	switch {
	case n >= 2 && parts[n-1] == "" && parts[n-2] == "":
		// "+" or "ctrl++": the key is the plus sign itself.
		key, mods = "+", parts[:n-2]
	case n >= 2 && parts[n-1] == "" && parts[n-2] == "num_":
		key, mods = "num_+", parts[:n-2]
	case raw[n-1] != "" && strings.TrimSpace(raw[n-1]) == "":
		// "ctrl+ ": the space bar as older captures wrote it.
		key, mods = "space", parts[:n-1]
	default:
		parts = nonEmpty(parts)
		if len(parts) == 0 {
			return ""
		}
		key, mods = parts[len(parts)-1], parts[:len(parts)-1]
	}
	if canonical, ok := LegacyKeys[key]; ok {
		key = canonical
	}
	mods = canonicalModifiers(mods)
	sort.SliceStable(mods, func(i, j int) bool { return modifierRank(mods[i]) < modifierRank(mods[j]) })
	return strings.Join(append(mods, key), "+")
}

// canonicalModifiers spells each modifier canonically and drops repeats.
func canonicalModifiers(mods []string) []string {
	out := make([]string, 0, len(mods))
	seen := make(map[string]bool, len(mods))
	for _, m := range nonEmpty(mods) {
		if canonical, ok := ModifierAliases[m]; ok {
			m = canonical
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

func nonEmpty(parts []string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func modifierRank(mod string) int {
	for i, m := range ModifierOrder {
		if m == mod {
			return i
		}
	}
	return len(ModifierOrder)
}
