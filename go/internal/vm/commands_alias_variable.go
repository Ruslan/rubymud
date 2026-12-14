package vm

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"rubymud/go/internal/hotkeyname"
	"rubymud/go/internal/storage"
)

func (v *VM) cmdAlias(rest string, depth int) []Result {
	if rest == "" {
		var lines []string
		for _, a := range v.aliases {
			lines = append(lines, fmt.Sprintf("#alias {%s} {%s}", a.Name, a.Template))
		}
		if len(lines) == 0 {
			lines = append(lines, "#alias: no aliases defined")
		}
		return echoResults(lines, depth)
	}

	name, afterName := splitBraceArg(rest)
	name = v.substituteVars(name)
	template, _ := splitBraceArg(strings.TrimSpace(afterName))
	if name == "" {
		return echoResults([]string{"#alias: usage: #alias {name} {template}"}, depth)
	}

	if template == "" {
		for _, a := range v.aliases {
			if a.Name == name {
				return echoResults([]string{fmt.Sprintf("#alias {%s} = {%s}", name, a.Template)}, depth)
			}
		}
		return echoResults([]string{fmt.Sprintf("#alias: %s not found", name)}, depth)
	}

	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#alias: save error: no primary profile found"}, depth)
		}
		if err := v.store.SaveAlias(pid, name, template, true, "default"); err != nil {
			return echoResults([]string{fmt.Sprintf("#alias: save error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
	} else {
		v.aliases = append(v.aliases, storage.AliasRule{Name: name, Template: template, Enabled: true, GroupName: "default"})
		v.rulesVersion++
	}

	return echoResults([]string{fmt.Sprintf("#alias {%s} = {%s}", name, template)}, depth)
}

func (v *VM) cmdUnalias(rest string, depth int) []Result {
	name := strings.TrimSpace(unArgument(rest))
	if name == "" {
		return echoResults([]string{"#unalias: usage: #unalias {name}"}, depth)
	}
	var removed int64
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid != 0 {
			n, err := v.store.DeleteAlias(pid, name)
			if err != nil {
				return errorResults([]string{fmt.Sprintf("#unalias: error: %v", err)}, depth)
			}
			removed = n
			v.rulesVersion++
			v.ensureFresh()
		}
	} else {
		kept := v.aliases[:0]
		for _, a := range v.aliases {
			if a.Name == name {
				removed++
				continue
			}
			kept = append(kept, a)
		}
		v.aliases = kept
		v.rulesVersion++
	}
	return unResults("unalias", name, removed, depth)
}

func (v *VM) cmdVariable(rest string, depth int) []Result {
	if rest == "" {
		var names []string
		for k := range v.variables {
			names = append(names, k)
		}
		sort.Strings(names)

		var lines []string
		for _, name := range names {
			lines = append(lines, fmt.Sprintf("#variable {%s} = {%s}", name, v.variables[name]))
		}
		if len(lines) == 0 {
			lines = append(lines, "#variable: no variables defined")
		}
		return echoResults(lines, depth)
	}

	name, afterName := splitBraceArg(rest)
	value, _ := splitBraceArg(strings.TrimSpace(afterName))
	if name == "" {
		return echoResults([]string{"#variable: usage: #variable {name} [value]"}, depth)
	}

	if value == "" {
		if val, ok := v.variables[name]; ok {
			return inputEchoResults([]string{fmt.Sprintf("#variable {%s} = {%s}", name, val)}, depth)
		}
		return inputEchoResults([]string{fmt.Sprintf("#variable: %s not found", name)}, depth)
	}

	normalizedName := strings.TrimSpace(name)
	if err := storage.ValidateVariableName(normalizedName); err != nil {
		return echoResults([]string{"#variable: invalid name; use {kast2} and reference it as $kast2"}, depth)
	}
	if refused, ok := v.refuseProtectedVar("variable", normalizedName, depth); ok {
		return refused
	}

	if v.store != nil {
		if err := v.store.SetVariable(v.sessionID, normalizedName, value); err != nil {
			return echoResults([]string{fmt.Sprintf("#variable: save error: %v", err)}, depth)
		}
		v.setVariableLocked(normalizedName, value)
		v.rulesVersion++
		v.ensureFresh()
	} else {
		v.variables[normalizedName] = value
		v.publishVariablesLocked()
		v.rulesVersion++
	}

	return variableChangedResults([]string{fmt.Sprintf("#variable {%s} = {%s}", normalizedName, value)}, depth)
}

func (v *VM) cmdUnvariable(rest string, depth int) []Result {
	name := strings.TrimSpace(unArgument(rest))
	if name == "" {
		return echoResults([]string{"#unvariable: usage: #unvariable {name}"}, depth)
	}
	if refused, ok := v.refuseProtectedVar("unvariable", name, depth); ok {
		return refused
	}
	if v.store != nil {
		if err := v.store.DeleteVariable(v.sessionID, name); err != nil {
			if errors.Is(err, storage.ErrVariableNotFound) {
				return unResults("unvariable", name, 0, depth)
			}
			return errorResults([]string{fmt.Sprintf("#unvariable: error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
		delete(v.variables, name)
		v.publishVariablesLocked()
	} else {
		if _, ok := v.variables[name]; !ok {
			return unResults("unvariable", name, 0, depth)
		}
		delete(v.variables, name)
		v.publishVariablesLocked()
		v.rulesVersion++
	}
	return variableChangedResults([]string{fmt.Sprintf("#unvariable: %s removed", name)}, depth)
}

func (v *VM) cmdHotkey(rest string, depth int) []Result {
	shortcut, afterShortcut := splitBraceArg(strings.TrimSpace(rest))
	shortcut = hotkeyname.Canonical(v.substituteVars(shortcut))
	command, _ := splitBraceArg(strings.TrimSpace(afterShortcut))
	if shortcut == "" || command == "" {
		return echoResults([]string{"#hotkey: usage: #hotkey {shortcut} {command}"}, depth)
	}
	if v.store != nil {
		pid := v.primaryProfileID()
		if pid == 0 {
			return echoResults([]string{"#hotkey: error: no primary profile"}, depth)
		}
		if _, err := v.store.CreateHotkey(pid, shortcut, command, 0, 0); err != nil {
			return echoResults([]string{fmt.Sprintf("#hotkey: error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
	}
	return echoResults([]string{fmt.Sprintf("#hotkey {%s} {%s}", shortcut, command)}, depth)
}
