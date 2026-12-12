package web

import (
	"strings"

	"rubymud/go/internal/storage"
)

// exportIncompleteNote is the closing line of an export that is not whole:
// an archived period could not be read, or the stream failed midway. Empty
// for a complete export. Exports stream with the status sent already, so
// this line is how a reader learns of a gap.
func exportIncompleteNote(report storage.ArchiveReadReport, streamErr error) string {
	switch {
	case streamErr != nil:
		return "Export incomplete: reading the log failed midway (" + streamErr.Error() + ")"
	case report.Incomplete:
		return "Export incomplete: some archived periods could not be read (" + strings.Join(report.Unreadable, ", ") + ")"
	}
	return ""
}

// mcpArchiveNote is appended to an MCP log result that lacks an unreadable
// archived period.
func mcpArchiveNote(incomplete bool) string {
	if !incomplete {
		return ""
	}
	return "\n\nNote: some archived log periods could not be read, so older lines may be missing from this result."
}
