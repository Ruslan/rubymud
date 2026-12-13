package vm

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"rubymud/go/internal/storage"
)

// unknownCommandResults answers a #word the VM does not know. It is never sent
// to the MUD: a typo or another client's command must not reach the game.
func unknownCommandResults(input string, depth int) []Result {
	keyword := strings.TrimPrefix(input, "#")
	if idx := strings.IndexAny(keyword, " \t{"); idx != -1 {
		keyword = keyword[:idx]
	}
	return errorResults([]string{fmt.Sprintf("#%s: unknown command, not sent to the MUD (to send a line starting with #, use #send {%s})", keyword, input)}, depth)
}

// cmdSend sends its argument to the MUD as it is: no alias, no speedwalk and
// no # command, so it can send a line that starts with #.
func (v *VM) cmdSend(rest string, depth int) []Result {
	text := strings.TrimSpace(rest)
	if strings.HasPrefix(text, "{") {
		text, _ = splitBraceArg(text)
	}
	if text == "" {
		return errorResults([]string{"#send: usage: #send {text}"}, depth)
	}
	return []Result{{Text: text, Kind: ResultCommand, TargetBuffer: "main", Depth: depth}}
}

// storeVariable sets a session variable the way #variable does: persisted in
// SQLite, and the matchers that use $vars rebuilt.
func (v *VM) storeVariable(name, value string) error {
	if v.store != nil {
		if err := v.store.SetVariable(v.sessionID, name, value); err != nil {
			return err
		}
		v.setVariableLocked(name, value)
		v.rulesVersion++
		v.ensureFresh()
		return nil
	}
	v.variables[name] = value
	v.publishVariablesLocked()
	v.rulesVersion++
	return nil
}

// cmdGroup switches rule groups on and off from a script:
//
//	#group                  list the groups of the session's profiles
//	#group {list}           the same
//	#group {on} {name}      enable every alias, trigger, highlight and sub of the group
//	#group {off} {name}     disable them
//
// enable/disable are accepted for on/off. The change is stored in the rules
// (the same flag Settings shows and toggles) in every profile of the session,
// and the running VM picks it up at once.
func (v *VM) cmdGroup(rest string, depth int) []Result {
	action, afterAction := splitBraceArg(rest)
	name, _ := splitBraceArg(afterAction)
	name = strings.TrimSpace(name)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", "list":
		return v.listGroups(depth)
	case "on", "enable":
		return v.setGroup(name, true, depth)
	case "off", "disable":
		return v.setGroup(name, false, depth)
	}
	return errorResults([]string{"#group: usage: #group {on|off} {name}, or #group {list}"}, depth)
}

func (v *VM) listGroups(depth int) []Result {
	var groups []storage.UnifiedGroupSummary
	if v.store != nil {
		profileIDs, err := v.store.GetOrderedProfileIDs(v.sessionID)
		if err != nil {
			return errorResults([]string{fmt.Sprintf("#group: error: %v", err)}, depth)
		}
		groups, err = v.store.ListGroupsForProfiles(profileIDs)
		if err != nil {
			return errorResults([]string{fmt.Sprintf("#group: error: %v", err)}, depth)
		}
	} else {
		groups = v.memoryGroups()
	}
	var lines []string
	for _, g := range groups {
		state := "on"
		switch {
		case g.EnabledCount == 0:
			state = "off"
		case g.DisabledCount > 0:
			state = fmt.Sprintf("mixed (%d on, %d off)", g.EnabledCount, g.DisabledCount)
		}
		lines = append(lines, fmt.Sprintf("#group {%s}: %s, %d rules", g.GroupName, state, g.TotalCount))
	}
	if len(lines) == 0 {
		lines = append(lines, "#group: no groups defined")
	}
	return inputEchoResults(lines, depth)
}

func (v *VM) setGroup(name string, enabled bool, depth int) []Result {
	if name == "" {
		return errorResults([]string{"#group: usage: #group {on|off} {name}"}, depth)
	}
	state := "off"
	if enabled {
		state = "on"
	}
	var count int64
	if v.store != nil {
		profileIDs, err := v.store.GetOrderedProfileIDs(v.sessionID)
		if err != nil {
			return errorResults([]string{fmt.Sprintf("#group: error: %v", err)}, depth)
		}
		count, err = v.store.SetGroupEnabledForProfiles(profileIDs, name, enabled)
		if err != nil {
			return errorResults([]string{fmt.Sprintf("#group: error: %v", err)}, depth)
		}
		v.rulesVersion++
		v.ensureFresh()
	} else {
		count = v.setMemoryGroup(name, enabled)
		v.rulesVersion++
	}
	if count == 0 {
		return errorResults([]string{fmt.Sprintf("#group: no rules in group {%s}", name)}, depth)
	}
	return echoResults([]string{fmt.Sprintf("#group {%s} %s: %d rules", name, state, count)}, depth)
}

// memoryGroups and setMemoryGroup serve a VM without a store (tests).
func (v *VM) memoryGroups() []storage.UnifiedGroupSummary {
	var out []storage.UnifiedGroupSummary
	index := map[string]int{}
	add := func(group string, enabled bool) {
		if group == "" {
			group = "default"
		}
		i, ok := index[group]
		if !ok {
			i = len(out)
			index[group] = i
			out = append(out, storage.UnifiedGroupSummary{GroupName: group})
		}
		out[i].TotalCount++
		if enabled {
			out[i].EnabledCount++
		} else {
			out[i].DisabledCount++
		}
	}
	for _, a := range v.aliases {
		add(a.GroupName, a.Enabled)
	}
	for _, t := range v.triggers {
		add(t.GroupName, t.Enabled)
	}
	for _, h := range v.highlights {
		add(h.GroupName, h.Enabled)
	}
	for _, s := range v.substitutes {
		add(s.GroupName, s.Enabled)
	}
	return out
}

func (v *VM) setMemoryGroup(name string, enabled bool) int64 {
	var count int64
	in := func(group string) bool { return group == name || (group == "" && name == "default") }
	for i := range v.aliases {
		if in(v.aliases[i].GroupName) {
			v.aliases[i].Enabled = enabled
			count++
		}
	}
	for i := range v.triggers {
		if in(v.triggers[i].GroupName) {
			v.triggers[i].Enabled = enabled
			count++
		}
	}
	for i := range v.highlights {
		if in(v.highlights[i].GroupName) {
			v.highlights[i].Enabled = enabled
			count++
		}
	}
	for i := range v.substitutes {
		if in(v.substitutes[i].GroupName) {
			v.substitutes[i].Enabled = enabled
			count++
		}
	}
	return count
}

// maxMathExpressionLength bounds the work one #math or #if can ask for.
const maxMathExpressionLength = 2000

// dispatchMath runs #math {variable} {expression}. The expression is the one
// #if evaluates: $variables and %N captures are values, not pasted text. The
// result is stored like #variable stores a value.
func (v *VM) dispatchMath(input string, depth int, captures []string) []Result {
	rest := strings.TrimSpace(strings.TrimPrefix(input, "#math"))
	nameArg, afterName := splitBraceArg(rest)
	afterName = strings.TrimSpace(afterName)
	exprStr := afterName
	if strings.HasPrefix(afterName, "{") {
		var tail string
		exprStr, tail = splitBraceArg(afterName)
		if strings.TrimSpace(tail) != "" {
			return errorResults([]string{"#math: too many arguments; usage: #math {variable} {expression}"}, depth)
		}
	}
	name := strings.TrimSpace(v.substituteVars(ExpandCaptures(nameArg, captures)))
	if name == "" || strings.TrimSpace(exprStr) == "" {
		return errorResults([]string{"#math: usage: #math {variable} {expression}"}, depth)
	}
	if err := storage.ValidateVariableName(name); err != nil {
		return errorResults([]string{"#math: invalid variable name; use {hp} and read it as $hp"}, depth)
	}
	value, err := EvalMath(exprStr, v.variables, captures)
	if err != nil {
		return errorResults([]string{fmt.Sprintf("#math {%s}: %v", name, err)}, depth)
	}
	if refused, ok := v.refuseProtectedVar("math", name, depth); ok {
		return refused
	}
	if err := v.storeVariable(name, value); err != nil {
		return errorResults([]string{fmt.Sprintf("#math: save error: %v", err)}, depth)
	}
	return variableChangedResults([]string{fmt.Sprintf("#math {%s} = {%s}", name, value)}, depth)
}

// EvalMath evaluates an expression for #math and formats the value to store:
// integers as integers, whole floats without a fraction, true/false as 1/0.
func EvalMath(expression string, variables map[string]string, captures []string) (string, error) {
	if len(expression) > maxMathExpressionLength {
		return "", fmt.Errorf("expression is longer than %d characters", maxMathExpressionLength)
	}
	result, err := evalExpression(expression, variables, captures, evalOptions{emptyVarsAreZero: true})
	if err != nil {
		return "", err
	}
	switch r := result.(type) {
	case int:
		if err := checkIntOverflow(expression, variables, captures, float64(r)); err != nil {
			return "", err
		}
		return strconv.Itoa(r), nil
	case int64:
		if err := checkIntOverflow(expression, variables, captures, float64(r)); err != nil {
			return "", err
		}
		return strconv.FormatInt(r, 10), nil
	case float64:
		return formatMathFloat(r)
	case bool:
		if r {
			return "1", nil
		}
		return "0", nil
	case string:
		return r, nil
	}
	return "", fmt.Errorf("expression gave %T, not a number or text", result)
}

// checkIntOverflow catches integer arithmetic that wrapped around: Go integers
// overflow silently, so the expression is evaluated again with every number a
// float. An integer result grossly off the float one has wrapped (directly or
// through min, max or abs); small differences are only float rounding of huge
// numbers. An expression the float pass cannot evaluate (% on fractions) is
// not checked.
func checkIntOverflow(expression string, variables map[string]string, captures []string, got float64) error {
	res, err := evalExpression(expression, variables, captures, evalOptions{emptyVarsAreZero: true, floats: true})
	if err != nil {
		return nil
	}
	var f float64
	switch r := res.(type) {
	case float64:
		f = r
	case int:
		f = float64(r)
	case int64:
		f = float64(r)
	default:
		return nil
	}
	// + - * wrap modulo 2^64, so a wrapped result is about 2^64 away from
	// the true one; float rounding of in-range values is tiny next to 2^62.
	const tolerance = 1 << 62
	if math.IsInf(f, 0) || math.Abs(f-got) > tolerance {
		return fmt.Errorf("integer overflow: the result does not fit in a 64-bit integer")
	}
	return nil
}

// formatMathFloat writes a float result readably: 12 significant digits, so
// 0.1 + 0.2 stores 0.3, and a whole number without a fraction.
func formatMathFloat(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", fmt.Errorf("result is not a finite number (division by zero?)")
	}
	rounded, err := strconv.ParseFloat(strconv.FormatFloat(f, 'g', 12, 64), 64)
	if err != nil {
		return "", err
	}
	if rounded == math.Trunc(rounded) && math.Abs(rounded) < 1e15 {
		return strconv.FormatInt(int64(rounded), 10), nil
	}
	if a := math.Abs(rounded); a >= 1e-4 && a < 1e15 {
		return strconv.FormatFloat(rounded, 'f', -1, 64), nil
	}
	return strconv.FormatFloat(rounded, 'g', -1, 64), nil
}

// cmdStrop stores the result of a string operation in a variable, after
// Tortilla's #strop:
//
//	#strop {var} {text} {len}                   length in characters
//	#strop {var} {text} {upper|lower|trim}
//	#strop {var} {text} {substr} {start} [{n}]  n characters from start (1 = first)
//	#strop {var} {text} {index} {needle}        position of needle (1 = first), 0 if absent
//	#strop {var} {text} {contains} {needle}     1 or 0
//	#strop {var} {text} {concat} {more}
//	#strop {var} {text} {replace} {old} {new}   every occurrence
//
// Positions and lengths count characters, so Cyrillic text works; contains and
// index are case-sensitive (use lower on both sides first to ignore case).
func (v *VM) cmdStrop(rest string, depth int) []Result {
	const usage = "#strop: usage: #strop {variable} {text} {len|upper|lower|trim|substr|index|contains|concat|replace} [args]"
	var args []string
	remaining := strings.TrimSpace(rest)
	for remaining != "" && len(args) < 6 {
		var arg string
		arg, remaining = splitBraceArg(remaining)
		args = append(args, arg)
		remaining = strings.TrimSpace(remaining)
	}
	if remaining != "" || len(args) < 3 {
		return errorResults([]string{usage}, depth)
	}
	name, text, op, params := strings.TrimSpace(args[0]), args[1], strings.ToLower(strings.TrimSpace(args[2])), args[3:]
	if err := storage.ValidateVariableName(name); err != nil {
		return errorResults([]string{"#strop: invalid variable name; use {name} and read it as $name"}, depth)
	}
	want := func(n ...int) bool {
		for _, k := range n {
			if len(params) == k {
				return true
			}
		}
		return false
	}
	var value string
	switch op {
	case "len", "length":
		if !want(0) {
			return errorResults([]string{"#strop: len takes no arguments"}, depth)
		}
		value = strconv.Itoa(utf8.RuneCountInString(text))
	case "upper":
		value = strings.ToUpper(text)
	case "lower":
		value = strings.ToLower(text)
	case "trim":
		value = strings.TrimSpace(text)
	case "substr":
		if !want(1, 2) {
			return errorResults([]string{"#strop: usage: #strop {variable} {text} {substr} {start} [{length}]"}, depth)
		}
		runes := []rune(text)
		start, err := strconv.Atoi(strings.TrimSpace(params[0]))
		if err != nil || start < 1 {
			return errorResults([]string{"#strop: substr start must be a whole number from 1"}, depth)
		}
		length := len(runes)
		if len(params) == 2 {
			length, err = strconv.Atoi(strings.TrimSpace(params[1]))
			if err != nil || length < 0 {
				return errorResults([]string{"#strop: substr length must be a whole number from 0"}, depth)
			}
		}
		from := min(start-1, len(runes))
		to := min(from+length, len(runes))
		value = string(runes[from:to])
	case "index":
		if !want(1) {
			return errorResults([]string{"#strop: usage: #strop {variable} {text} {index} {needle}"}, depth)
		}
		value = "0"
		if i := strings.Index(text, params[0]); i >= 0 {
			value = strconv.Itoa(utf8.RuneCountInString(text[:i]) + 1)
		}
	case "contains":
		if !want(1) {
			return errorResults([]string{"#strop: usage: #strop {variable} {text} {contains} {needle}"}, depth)
		}
		value = "0"
		if strings.Contains(text, params[0]) {
			value = "1"
		}
	case "concat":
		if !want(1) {
			return errorResults([]string{"#strop: usage: #strop {variable} {text} {concat} {more}"}, depth)
		}
		value = text + params[0]
	case "replace":
		if !want(2) || params[0] == "" {
			return errorResults([]string{"#strop: usage: #strop {variable} {text} {replace} {old} {new}"}, depth)
		}
		value = strings.ReplaceAll(text, params[0], params[1])
	default:
		return errorResults([]string{usage}, depth)
	}
	if (op == "upper" || op == "lower" || op == "trim") && !want(0) {
		return errorResults([]string{fmt.Sprintf("#strop: %s takes no arguments", op)}, depth)
	}
	if refused, ok := v.refuseProtectedVar("strop", name, depth); ok {
		return refused
	}
	if err := v.storeVariable(name, value); err != nil {
		return errorResults([]string{fmt.Sprintf("#strop: save error: %v", err)}, depth)
	}
	return variableChangedResults([]string{fmt.Sprintf("#strop {%s} = {%s}", name, value)}, depth)
}
