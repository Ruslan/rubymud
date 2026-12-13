package vm

// errorResults are local error lines. Unlike command confirmations they are
// shown wherever the command ran: typed, in an alias, a trigger or a timer.
func errorResults(lines []string, depth int) []Result {
	results := make([]Result, 0, len(lines))
	for _, line := range lines {
		results = append(results, Result{Text: line, Kind: ResultEcho, TargetBuffer: "main", Depth: depth})
	}
	return results
}
