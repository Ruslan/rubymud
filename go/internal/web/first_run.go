package web

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"

	"rubymud/go/internal/firstrun"
)

// EnableFirstRunWizard turns on the first-run wizard: while the database is
// fresh and has no first-run marker, the main page gets
// window.APP_FIRST_RUN_WIZARD and POST /api/first-run applies the player's
// choice (see internal/firstrun). The desktop app enables it
// (hostapp.Options.FirstRunWizard); mudhost does not, so there the endpoint
// is a 404. It must be called before the server starts serving.
func (s *Server) EnableFirstRunWizard() {
	s.firstRunWizard = true
}

// firstRunWizardPending reports whether the page should show the wizard. A
// marker never goes away, so once it is seen the database is not asked again.
func (s *Server) firstRunWizardPending() bool {
	if !s.firstRunWizard || s.firstRunDone.Load() {
		return false
	}
	pending, err := firstrun.Pending(s.store)
	if err != nil {
		log.Printf("first-run state: %v", err)
		return false
	}
	if !pending {
		s.firstRunDone.Store(true)
	}
	return pending
}

const firstRunBodyLimit = 16 << 10

type firstRunErrorJSON struct {
	Error string `json:"error"`
	Field string `json:"field,omitempty"`
}

func writeFirstRunError(w http.ResponseWriter, status int, body firstRunErrorJSON) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// handleFirstRun applies the wizard's choice in one transaction:
// 204 when applied, 400 {error, field} for a refused choice, 409 once
// first-run setup is done, 404 when the wizard is not enabled.
func (s *Server) handleFirstRun(w http.ResponseWriter, r *http.Request) {
	if !s.firstRunWizard {
		http.NotFound(w, r)
		return
	}
	if !validateMCPAdminOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, firstRunBodyLimit))
	decoder.DisallowUnknownFields()
	var choice firstrun.Choice
	if err := decoder.Decode(&choice); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeFirstRunError(w, http.StatusBadRequest, firstRunErrorJSON{Error: "invalid_request"})
		return
	}

	// The language changes like a Settings save: same lock, same cached
	// mapper locale and live event.
	s.appSettingsMu.Lock()
	defer s.appSettingsMu.Unlock()
	previousLanguage := s.mapperLanguage()
	err := firstrun.Apply(s.store, choice)
	var input *firstrun.InputError
	switch {
	case errors.Is(err, firstrun.ErrDone):
		s.firstRunDone.Store(true)
		writeFirstRunError(w, http.StatusConflict, firstRunErrorJSON{Error: "first_run_done"})
		return
	case errors.As(err, &input):
		writeFirstRunError(w, http.StatusBadRequest, firstRunErrorJSON{Error: input.Code, Field: input.Field})
		return
	case err != nil:
		log.Printf("first-run setup: %v", err)
		http.Error(w, "first-run setup failed", http.StatusInternalServerError)
		return
	}
	s.firstRunDone.Store(true)
	log.Printf("first-run setup: applied %q", choice.Preset)
	// The stored choice may be auto: what open pages see is what it
	// resolves to.
	language := s.appLanguage()
	s.setMapperLanguage(language)
	if language != previousLanguage {
		s.manager.BroadcastAppLanguageChanged(string(language))
	}
	w.WriteHeader(http.StatusNoContent)
}
