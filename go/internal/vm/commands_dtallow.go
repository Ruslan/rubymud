package vm

import "strings"

// cmdDTAllow is the console form of the map pane's «Разрешить шаг в ловушку»:
// #dtallow (or #dtallow on) arms the session's one-step permission to walk into
// a death trap, #dtallow off disarms it. The VM only reports the request; the
// session holds the flag, consumes it on the next movement command and tells
// every tab.
func cmdDTAllow(rest string, depth int) []Result {
	arg, _ := splitBraceArg(strings.TrimSpace(rest))
	if arg == "" {
		arg = rest
	}
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "on":
		return []Result{{Text: "on", Kind: ResultMapAllowDT, TargetBuffer: "main", Depth: depth}}
	case "off":
		return []Result{{Text: "off", Kind: ResultMapAllowDT, TargetBuffer: "main", Depth: depth}}
	default:
		return echoResults([]string{"#dtallow: usage: #dtallow [on|off]"}, depth)
	}
}
