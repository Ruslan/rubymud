package vm

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

func (v *VM) substituteVars(s string) string {
	return v.varPattern.ReplaceAllStringFunc(s, func(match string) string {
		key := match[1:]
		if val, ok := v.variables[key]; ok {
			return val
		}
		if val, ok := builtinVarIn(key, v.location()); ok {
			return val
		}
		return match
	})
}

// builtinVar expands time-based builtins in the host's local zone. It is used by
// contexts without a VM/session (e.g. #if expression evaluation).
func builtinVar(key string) (string, bool) {
	return builtinVarIn(key, time.Local)
}

func builtinVarIn(key string, loc *time.Location) (string, bool) {
	if loc == nil {
		loc = time.UTC
	}
	return builtinVarAt(time.Now().In(loc), key)
}

// builtinVarAt expands a time-based builtin for a specific instant. Kept
// separate from the wall clock so it can be tested deterministically.
func builtinVarAt(now time.Time, key string) (string, bool) {
	switch key {
	case "DATE":
		return now.Format("02-01-2006"), true
	case "TIME":
		return now.Format("15:04:05"), true
	case "HOUR":
		return fmt.Sprintf("%02d", now.Hour()), true
	case "MINUTE":
		return fmt.Sprintf("%02d", now.Minute()), true
	case "SECOND":
		return fmt.Sprintf("%02d", now.Second()), true
	case "TIMESTAMP":
		return fmt.Sprintf("%d", now.Unix()), true
	default:
		return "", false
	}
}

func ExpandCaptures(template string, captures []string) string {
	if len(captures) == 0 {
		return template
	}
	r := regexp.MustCompile(`%(\d+)`)
	return r.ReplaceAllStringFunc(template, func(match string) string {
		idx := 0
		for _, c := range match[1:] {
			idx = idx*10 + int(c-'0')
		}
		if idx >= 0 && idx < len(captures) {
			return captures[idx]
		}
		return match
	})
}

// speedwalkLetters are the step letters expandSpeedwalk splits a word into.
const speedwalkLetters = "nsewud"

// SetLiteralCommands names the session's movement words that must reach the
// MUD as typed: the words of its room format's movement vocabulary that the
// speedwalk would otherwise split ("ne" is a northeast step on a mud with
// diagonals, not "n" then "e"). Only such words are kept, so a vocabulary
// without them (RMUD's) leaves the speedwalk exactly as it was. Lock-free: the
// session calls it while holding its own mapper lock.
func (v *VM) SetLiteralCommands(words []string) {
	set := map[string]bool{}
	for _, word := range words {
		word = strings.ToLower(strings.TrimSpace(word))
		if len(word) > 1 && strings.Trim(word, speedwalkLetters) == "" {
			set[word] = true
		}
	}
	if len(set) == 0 {
		v.literalCommands.Store(nil)
		return
	}
	v.literalCommands.Store(&set)
}

// isLiteralCommand reports a SetLiteralCommands word.
func (v *VM) isLiteralCommand(stmt string) bool {
	set := v.literalCommands.Load()
	return set != nil && (*set)[stmt]
}

func expandSpeedwalk(input string) ([]string, bool) {
	dirSet := map[rune]bool{'n': true, 's': true, 'e': true, 'w': true, 'u': true, 'd': true}

	allDirs := true
	for _, c := range input {
		if !dirSet[c] && (c < '0' || c > '9') {
			allDirs = false
			break
		}
	}
	if !allDirs || len(input) == 0 {
		return nil, false
	}

	var commands []string
	count := 0
	for _, c := range input {
		if c >= '0' && c <= '9' {
			count = count*10 + int(c-'0')
			continue
		}
		n := count
		if n == 0 {
			n = 1
		}
		if n > 100 {
			n = 100
		}
		for i := 0; i < n; i++ {
			commands = append(commands, string(c))
		}
		count = 0
	}

	if len(commands) == 0 {
		return nil, false
	}
	return commands, true
}
