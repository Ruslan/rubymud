package web

import (
	"encoding/json"
	"net/http"
	"regexp"

	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/storage"
)

// validateRulePattern rejects a rule whose syntax is unknown or whose simple
// pattern does not translate. Regexps are left to the VM, as before.
func validateRulePattern(pattern, syntax string) error {
	if syntax == "" {
		return nil // an update that keeps the stored syntax
	}
	normalized, err := rulepattern.Normalize(syntax)
	if err != nil {
		return err
	}
	if normalized == rulepattern.Pattern {
		return storage.ValidateRulePattern(pattern, normalized)
	}
	return nil
}

// patternVarToken matches the $name tokens the VM expands in a pattern
// template (vm.New's varPattern).
var patternVarToken = regexp.MustCompile(`\$([\p{L}\p{N}_]+)`)

type patternPreviewRequest struct {
	Syntax  string `json:"syntax"`
	Pattern string `json:"pattern"`
}

type patternPreviewResponse struct {
	Syntax string `json:"syntax"`
	// Regex is the regexp template the rule matches with, $vars kept.
	Regex string `json:"regex"`
	Valid bool   `json:"valid"`
	Error string `json:"error,omitempty"`
}

// previewPattern shows Settings what a pattern means in the chosen syntax,
// through the same translation the VM uses. Nothing is stored.
func (s *Server) previewPattern(w http.ResponseWriter, r *http.Request) {
	var req patternPreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := patternPreviewResponse{}
	syntax, err := rulepattern.Normalize(req.Syntax)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp.Syntax = syntax
	if req.Pattern == "" {
		resp.Error = "pattern is required"
	} else if compiled, err := rulepattern.Template(req.Pattern, syntax); err != nil {
		resp.Error = err.Error()
	} else {
		resp.Regex = compiled.Regex
		// Undefined $vars expand to nothing at run time; a regexp that does
		// not compile even so never matches.
		if _, err := regexp.Compile(patternVarToken.ReplaceAllString(compiled.Regex, "")); err != nil {
			resp.Error = err.Error()
		} else {
			resp.Valid = true
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
