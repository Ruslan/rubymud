package vm

import "strings"

// ResultMapGoto is a #goto request: walk to the bookmark whose name matches
// Text. A local control, never sent to the MUD; the session searches the
// bookmarks of its active map set and starts the map walk.
const ResultMapGoto ResultKind = "map_goto"

// cmdGoto is the console form of the bookmark list's «Идти»: #goto {name}.
// The VM only reports the request (an empty name too, for the usage line in
// the interface language); the session does the rest.
func cmdGoto(rest string, depth int) []Result {
	rest = strings.TrimSpace(rest)
	name := rest
	if rest != "" && strings.ContainsRune("{'\"", rune(rest[0])) {
		// {Северная башня} or a quoted name; an unbraced name is the whole rest.
		name, _ = splitBraceArg(rest)
	}
	return []Result{{Text: strings.TrimSpace(name), Kind: ResultMapGoto, TargetBuffer: "main", Depth: depth}}
}
