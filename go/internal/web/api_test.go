package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/vm"
)

func TestAppSettingsAPIIncludesAndPersistsLocalCommandToggles(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := ts.URL + "/api/app/settings"
	req, err := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET): %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET app settings: %v", err)
	}
	defer resp.Body.Close()
	var initial appSettingsJSON
	if err := json.NewDecoder(resp.Body).Decode(&initial); err != nil {
		t.Fatalf("decode initial app settings: %v", err)
	}
	if initial.AllowExecCommand || initial.AllowWebFetchCommand {
		t.Fatalf("app settings default toggles = exec:%v webfetch:%v, want false/false", initial.AllowExecCommand, initial.AllowWebFetchCommand)
	}
	// A new database follows the system (English until one is detected).
	if initial.Language != "auto" || initial.LanguageEffective != "en" || initial.LanguageSystem != "en" {
		t.Fatalf("app settings default language = %q (effective %q, system %q), want auto/en/en", initial.Language, initial.LanguageEffective, initial.LanguageSystem)
	}

	body := bytes.NewBufferString(`{"allow_exec_command":true,"allow_webfetch_command":true}`)
	req, err = newAuthenticatedRequest(http.MethodPut, url, body, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(PUT): %v", err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT app settings: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200", resp.StatusCode)
	}
	var updated appSettingsJSON
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated app settings: %v", err)
	}
	if !updated.AllowExecCommand || !updated.AllowWebFetchCommand {
		t.Fatalf("updated toggles = exec:%v webfetch:%v, want true/true", updated.AllowExecCommand, updated.AllowWebFetchCommand)
	}
	if updated.Language != "auto" {
		t.Fatalf("language after omitted update = %q, want preserved auto", updated.Language)
	}
}

func TestAppSettingsLanguagePersistsAndRejectsInvalidValues(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := ts.URL + "/api/app/settings"
	put := func(body string) *http.Response {
		t.Helper()
		req, err := newAuthenticatedRequest(http.MethodPut, url, strings.NewReader(body), s.apiToken)
		if err != nil {
			t.Fatalf("newAuthenticatedRequest(PUT): %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT app settings: %v", err)
		}
		return resp
	}

	resp := put(`{"language":"ru","allow_exec_command":true}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT ru status = %d, want 200", resp.StatusCode)
	}
	var updated appSettingsJSON
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatalf("decode PUT ru: %v", err)
	}
	if updated.Language != "ru" || !updated.AllowExecCommand {
		t.Fatalf("PUT ru response = %+v", updated)
	}

	resp = put(`{"allow_webfetch_command":true}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT omitted language status = %d, want 200", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatalf("decode PUT omitted language: %v", err)
	}
	if updated.Language != "ru" {
		t.Fatalf("language after omitted PUT = %q, want preserved ru", updated.Language)
	}

	resp = put(`{"language":"de","allow_exec_command":false}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT invalid language status = %d, want 400", resp.StatusCode)
	}
	stored, err := s.store.GetSetting("language")
	if err != nil {
		t.Fatalf("GetSetting(language): %v", err)
	}
	if stored != "ru" {
		t.Fatalf("stored language after rejected update = %q, want ru", stored)
	}
	allowExec, err := s.store.GetSetting("allow_exec_command")
	if err != nil {
		t.Fatalf("GetSetting(allow_exec_command): %v", err)
	}
	if allowExec != "true" {
		t.Fatalf("allow_exec_command changed by rejected update = %q, want true", allowExec)
	}
}

func TestAppSettingsUpdateRollsBackAllFieldsWhenOneWriteFails(t *testing.T) {
	s, _ := setupTestServer(t)
	if err := s.store.SetSetting("allow_exec_command", "false"); err != nil {
		t.Fatalf("seed allow_exec_command: %v", err)
	}
	if err := s.store.SetSetting("allow_webfetch_command", "false"); err != nil {
		t.Fatalf("seed allow_webfetch_command: %v", err)
	}
	if err := s.store.DB().Exec(`
		CREATE TRIGGER reject_webfetch_app_setting
		BEFORE UPDATE ON app_settings
		WHEN NEW.key = 'allow_webfetch_command' AND NEW.value = 'true'
		BEGIN
			SELECT RAISE(ABORT, 'webfetch rejected');
		END;
	`).Error; err != nil {
		t.Fatalf("create rejecting trigger: %v", err)
	}
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	req, err := newAuthenticatedRequest(
		http.MethodPut,
		ts.URL+"/api/app/settings",
		strings.NewReader(`{"allow_exec_command":true,"allow_webfetch_command":true}`),
		s.apiToken,
	)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(PUT): %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT app settings: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("PUT status = %d, want 500", resp.StatusCode)
	}

	for _, key := range []string{"allow_exec_command", "allow_webfetch_command"} {
		got, getErr := s.store.GetSetting(key)
		if getErr != nil {
			t.Fatalf("GetSetting(%s): %v", key, getErr)
		}
		if got != "false" {
			t.Fatalf("%s after failed request = %q, want false", key, got)
		}
	}
}

func TestHTMLBootInjectsNormalizedAppLanguage(t *testing.T) {
	s, _ := setupTestServer(t)
	if err := s.store.SetSetting("language", "ru"); err != nil {
		t.Fatalf("SetSetting(language): %v", err)
	}
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	for _, path := range []string{"/", "/settings"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		html := string(body)
		if !strings.Contains(html, `<html lang="ru">`) {
			t.Errorf("GET %s missing ru html lang", path)
		}
		if !strings.Contains(html, `window.APP_LANGUAGE="ru"`) {
			t.Errorf("GET %s missing safe ru boot locale", path)
		}
	}

	if err := s.store.SetSetting("language", `</script><script>alert(1)</script>`); err != nil {
		t.Fatalf("SetSetting(invalid language): %v", err)
	}
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET / with invalid stored language: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read invalid-language response: %v", err)
	}
	html := string(body)
	if !strings.Contains(html, `<html lang="en">`) || !strings.Contains(html, `window.APP_LANGUAGE="en"`) {
		t.Fatalf("invalid stored language did not fall back to en")
	}
	if strings.Contains(html, `alert(1)`) {
		t.Fatalf("invalid stored language was interpolated into HTML")
	}
}

func TestVariablesAPI(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	sessionID := sess.SessionID()

	// 1. Create variable
	payload, _ := json.Marshal(map[string]string{
		"key":   "test_var",
		"value": "test_val",
	})
	url := fmt.Sprintf("%s/api/sessions/%d/variables", ts.URL, sessionID)
	req, err := newAuthenticatedRequest(http.MethodPost, url, bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(POST %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST %s status = %d, want 204", url, resp.StatusCode)
	}

	// 2. List variables
	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	var vars []session.VariableJSON
	json.NewDecoder(resp.Body).Decode(&vars)

	found := false
	for _, v := range vars {
		if v.Key == "test_var" && v.Value == "test_val" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("variable not found in list: %v", vars)
	}

	// 3. Verify VM reloaded
	if v := sess.Variables()["test_var"]; v != "test_val" {
		t.Fatalf("VM variable = %q, want %q", v, "test_val")
	}
}

func TestVariablesAPIRejectsDollarPrefixedName(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	sessionID := sess.SessionID()
	payload, _ := json.Marshal(map[string]string{
		"key":   "$bad",
		"value": "test_val",
	})
	url := fmt.Sprintf("%s/api/sessions/%d/variables", ts.URL, sessionID)
	req, err := newAuthenticatedRequest(http.MethodPost, url, bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(POST %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST %s status = %d, want 400", url, resp.StatusCode)
	}
}

func TestVariablesAPIDeleteNotFound(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	sessionID := sess.SessionID()
	url := fmt.Sprintf("%s/api/sessions/%d/variables/%s", ts.URL, sessionID, "missing_var")
	req, err := newAuthenticatedRequest(http.MethodDelete, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(DELETE %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE %s status = %d, want 404", url, resp.StatusCode)
	}
}

func TestVariablesAPIDeletesExistingDollarPrefixedName(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	sessionID := sess.SessionID()
	if err := s.store.DB().Create(&storage.Variable{
		SessionID: sessionID,
		Scope:     "session",
		Key:       "$kast2",
		Value:     "Брумлис",
		UpdatedAt: storage.SQLiteTime{Time: time.Now().UTC()},
	}).Error; err != nil {
		t.Fatalf("insert legacy dollar-prefixed variable: %v", err)
	}

	url := fmt.Sprintf("%s/api/sessions/%d/variables/%%24kast2", ts.URL, sessionID)
	req, err := newAuthenticatedRequest(http.MethodDelete, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(DELETE %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("DELETE %s status = %d, want 204: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var count int64
	if err := s.store.DB().Model(&storage.Variable{}).
		Where("session_id = ? AND scope = 'session' AND key = ?", sessionID, "$kast2").
		Count(&count).Error; err != nil {
		t.Fatalf("count legacy dollar-prefixed variable: %v", err)
	}
	if count != 0 {
		t.Fatalf("legacy dollar-prefixed variable still exists after DELETE")
	}
}

func TestHistoryAPISearchesPagedFilteredEntries(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	for _, entry := range []struct {
		kind string
		line string
	}{
		{kind: "input", line: "raw look"},
		{kind: "expanded", line: "LOOK"},
		{kind: "input", line: "raw kill"},
		{kind: "input", line: "look north"},
	} {
		if err := s.store.AppendHistoryEntry(sess.SessionID(), entry.kind, entry.line); err != nil {
			t.Fatalf("AppendHistoryEntry(%s): %v", entry.line, err)
		}
	}

	url := fmt.Sprintf("%s/api/sessions/%d/history?limit=2&q=look", ts.URL, sess.SessionID())
	req, err := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET history search status = %d, want 200: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var firstPage struct {
		Entries      []historyEntryAPI `json:"entries"`
		HasMore      bool              `json:"has_more"`
		NextBeforeID *int64            `json:"next_before_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&firstPage); err != nil {
		t.Fatalf("decode history search first page: %v", err)
	}
	if !firstPage.HasMore || firstPage.NextBeforeID == nil {
		t.Fatalf("history search first page cursor = hasMore:%v next:%v, want hasMore true with cursor", firstPage.HasMore, firstPage.NextBeforeID)
	}
	if got := historyAPILines(firstPage.Entries); fmt.Sprint(got) != "[look north LOOK]" {
		t.Fatalf("history search first page lines = %v, want [look north LOOK]", got)
	}
	if len(firstPage.Entries) == 0 || firstPage.Entries[0].ID == 0 {
		t.Fatalf("history search first page entry id = %d, want non-zero lowercase JSON id", firstPage.Entries[0].ID)
	}
	if firstPage.Entries[0].LegacyID != nil {
		t.Fatalf("history search first page entry included legacy JSON ID field: %+v", firstPage.Entries[0])
	}

	url = fmt.Sprintf("%s/api/sessions/%d/history?limit=2&q=look&before_id=%d&kind=input", ts.URL, sess.SessionID(), *firstPage.NextBeforeID)
	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET history search second page status = %d, want 200: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var secondPage struct {
		Entries      []historyEntryAPI `json:"entries"`
		HasMore      bool              `json:"has_more"`
		NextBeforeID *int64            `json:"next_before_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&secondPage); err != nil {
		t.Fatalf("decode history search second page: %v", err)
	}
	if secondPage.HasMore {
		t.Fatalf("history search second page hasMore = true, want false")
	}
	if secondPage.NextBeforeID != nil {
		t.Fatalf("history search second page next_before_id = %v, want nil", secondPage.NextBeforeID)
	}
	if got := historyAPILines(secondPage.Entries); fmt.Sprint(got) != "[raw look]" {
		t.Fatalf("history search second page lines = %v, want [raw look]", got)
	}
}

func TestHistoryAPIListsPagedFilteredEntries(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	for _, entry := range []struct {
		kind string
		line string
	}{
		{kind: "input", line: "raw look"},
		{kind: "expanded", line: "look"},
		{kind: "input", line: "raw kill"},
	} {
		if err := s.store.AppendHistoryEntry(sess.SessionID(), entry.kind, entry.line); err != nil {
			t.Fatalf("AppendHistoryEntry(%s): %v", entry.line, err)
		}
	}

	url := fmt.Sprintf("%s/api/sessions/%d/history?limit=2", ts.URL, sess.SessionID())
	req, err := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET history status = %d, want 200: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var firstPage struct {
		Entries      []historyEntryAPI `json:"entries"`
		HasMore      bool              `json:"has_more"`
		NextBeforeID *int64            `json:"next_before_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&firstPage); err != nil {
		t.Fatalf("decode history first page: %v", err)
	}
	if !firstPage.HasMore || firstPage.NextBeforeID == nil {
		t.Fatalf("first page cursor = hasMore:%v next:%v, want hasMore true with cursor", firstPage.HasMore, firstPage.NextBeforeID)
	}
	if got := historyAPILines(firstPage.Entries); fmt.Sprint(got) != "[raw kill look]" {
		t.Fatalf("first page lines = %v, want [raw kill look]", got)
	}
	if len(firstPage.Entries) == 0 || firstPage.Entries[0].ID == 0 {
		t.Fatalf("first page entry id = %d, want non-zero lowercase JSON id", firstPage.Entries[0].ID)
	}
	if firstPage.Entries[0].LegacyID != nil {
		t.Fatalf("first page entry included legacy JSON ID field: %+v", firstPage.Entries[0])
	}

	url = fmt.Sprintf("%s/api/sessions/%d/history?limit=2&before_id=%d", ts.URL, sess.SessionID(), *firstPage.NextBeforeID)
	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var secondPage struct {
		Entries []historyEntryAPI `json:"entries"`
		HasMore bool              `json:"has_more"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&secondPage); err != nil {
		t.Fatalf("decode history second page: %v", err)
	}
	if secondPage.HasMore {
		t.Fatal("second page has_more = true, want false")
	}
	if got := historyAPILines(secondPage.Entries); fmt.Sprint(got) != "[raw look]" {
		t.Fatalf("second page lines = %v, want [raw look]", got)
	}

	url = fmt.Sprintf("%s/api/sessions/%d/history?kind=input&limit=10", ts.URL, sess.SessionID())
	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var filteredPage struct {
		Entries []historyEntryAPI `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&filteredPage); err != nil {
		t.Fatalf("decode history filtered page: %v", err)
	}
	if got := historyAPILines(filteredPage.Entries); fmt.Sprint(got) != "[raw kill raw look]" {
		t.Fatalf("filtered page lines = %v, want [raw kill raw look]", got)
	}
}

type historyEntryAPI struct {
	ID        int64  `json:"id"`
	LegacyID  *int64 `json:"ID"`
	SessionID int64  `json:"session_id"`
	Kind      string `json:"kind"`
	Line      string `json:"line"`
	CreatedAt string `json:"created_at"`
}

func historyAPILines(entries []historyEntryAPI) []string {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, entry.Line)
	}
	return lines
}

func TestAliasesAPI(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := fmt.Sprintf("%s/api/profiles/1/aliases", ts.URL)

	// 1. Create alias
	payload, _ := json.Marshal(map[string]any{
		"name":     "gre",
		"template": "get all from corpse",
		"enabled":  true,
	})
	req, err := newAuthenticatedRequest(http.MethodPost, url, bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(POST %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s status = %d, want 201", url, resp.StatusCode)
	}

	// 2. List aliases to get ID
	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	var aliases []storage.AliasRule
	json.NewDecoder(resp.Body).Decode(&aliases)
	if len(aliases) == 0 {
		t.Fatal("no aliases returned")
	}
	aliasID := aliases[0].ID

	// 3. Update alias
	payload, _ = json.Marshal(map[string]any{
		"name":     "gre",
		"template": "get all",
		"enabled":  false,
	})
	req, err = newAuthenticatedRequest(http.MethodPut, fmt.Sprintf("%s/%d", url, aliasID), bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(PUT %s/%d): %v", url, aliasID, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s/%d: %v", url, aliasID, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", resp.StatusCode)
	}

	// 4. Delete alias
	req, err = newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("%s/%d", url, aliasID), nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(DELETE %s/%d): %v", url, aliasID, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s/%d: %v", url, aliasID, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
}

func TestProfileVariablesAPIUpdateNotFound(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := fmt.Sprintf("%s/api/profiles/1/variables/999999", ts.URL)
	payload, _ := json.Marshal(map[string]any{
		"name":          "ok_name",
		"default_value": "value",
		"description":   "desc",
		"position":      1,
	})
	req, err := newAuthenticatedRequest(http.MethodPut, url, bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(PUT %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("PUT %s status = %d, want 404", url, resp.StatusCode)
	}
}

func TestProfileVariablesAPIDeleteNotFound(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := fmt.Sprintf("%s/api/profiles/1/variables/999999", ts.URL)
	req, err := newAuthenticatedRequest(http.MethodDelete, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(DELETE %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("DELETE %s status = %d, want 404", url, resp.StatusCode)
	}
}

func TestSubstitutesAPI(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := fmt.Sprintf("%s/api/profiles/1/subs", ts.URL)
	payload, _ := json.Marshal(map[string]any{
		"pattern":     "foo (.*)",
		"replacement": "bar %1",
		"enabled":     true,
		"group_name":  "test",
	})
	req, err := newAuthenticatedRequest(http.MethodPost, url, bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(POST %s): %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s status = %d, want 201", url, resp.StatusCode)
	}

	req, err = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	var subs []storage.SubstituteRule
	json.NewDecoder(resp.Body).Decode(&subs)
	if len(subs) != 1 || subs[0].Pattern != "foo (.*)" || subs[0].Replacement != "bar %1" {
		t.Fatalf("subs = %+v, want created rule", subs)
	}

	subID := subs[0].ID
	subs[0].IsGag = true
	subs[0].Replacement = ""
	payload, _ = json.Marshal(subs[0])
	req, err = newAuthenticatedRequest(http.MethodPut, fmt.Sprintf("%s/%d", url, subID), bytes.NewBuffer(payload), s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(PUT %s/%d): %v", url, subID, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s/%d: %v", url, subID, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", resp.StatusCode)
	}

	req, err = newAuthenticatedRequest(http.MethodDelete, fmt.Sprintf("%s/%d", url, subID), nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(DELETE %s/%d): %v", url, subID, err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s/%d: %v", url, subID, err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
}

func TestRestoreStateIncludesBellPositions(t *testing.T) {
	s, sess := setupTestServer(t)
	start, end := 1, 6
	if _, err := s.store.AppendLogEntryWithOverlays(sess.SessionID(), "main", "x[BEL]y", "x[BEL]y", []storage.LogOverlay{{
		OverlayType: "bell",
		StartOffset: &start,
		EndOffset:   &end,
		PayloadJSON: "{}",
	}}); err != nil {
		t.Fatalf("AppendLogEntryWithOverlays: %v", err)
	}

	var msg session.ServerMsg
	if err := s.sendRestoreState(sess, func(next session.ServerMsg) error {
		if next.Type == "restore_begin" {
			msg = next
		}
		return nil
	}); err != nil {
		t.Fatalf("sendRestoreState: %v", err)
	}

	entries := msg.Buffers["main"]
	if len(entries) != 1 {
		t.Fatalf("restore main entries = %d, want 1", len(entries))
	}
	if got, want := entries[0].BellPositions, []int{1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("restore bell positions = %v, want %v", got, want)
	}
}

func TestRestoreStateIncludesKnownZeroCursorWhenNoVisibleLogs(t *testing.T) {
	s, sess := setupTestServer(t)

	var msg session.ServerMsg
	if err := s.sendRestoreState(sess, func(next session.ServerMsg) error {
		if next.Type == "restore_begin" {
			msg = next
		}
		return nil
	}); err != nil {
		t.Fatalf("sendRestoreState: %v", err)
	}
	if msg.RestoreCursor == nil || *msg.RestoreCursor != 0 {
		t.Fatalf("restore cursor = %v, want known zero cursor", msg.RestoreCursor)
	}
}

func TestRestoreStateCapturesCursorBeforeReadingPayload(t *testing.T) {
	s, sess := setupTestServer(t)
	initialID, err := s.store.AppendLogEntry(sess.SessionID(), "main", "before", "before")
	if err != nil {
		t.Fatalf("AppendLogEntry before: %v", err)
	}
	var insertedID int64
	s.restoreAfterCursorHook = func(*session.Session) error {
		id, err := s.store.AppendLogEntry(sess.SessionID(), "main", "during restore", "during restore")
		insertedID = id
		return err
	}

	var msg session.ServerMsg
	if err := s.sendRestoreState(sess, func(next session.ServerMsg) error {
		if next.Type == "restore_begin" {
			msg = next
		}
		return nil
	}); err != nil {
		t.Fatalf("sendRestoreState: %v", err)
	}

	if insertedID <= initialID {
		t.Fatalf("inserted id = %d, want after initial id %d", insertedID, initialID)
	}
	if msg.RestoreCursor == nil || *msg.RestoreCursor != initialID {
		t.Fatalf("restore cursor = %v, want pre-payload high-water mark %d", msg.RestoreCursor, initialID)
	}
}

func TestRestoreStateIncludesLatestVisibleCursorWhenPayloadIsLimited(t *testing.T) {
	s, sess := setupTestServer(t)
	var latestID int64
	for i := 0; i < 505; i++ {
		id, err := s.store.AppendLogEntry(sess.SessionID(), "main", fmt.Sprintf("line-%03d", i), fmt.Sprintf("line-%03d", i))
		if err != nil {
			t.Fatalf("AppendLogEntry(%d): %v", i, err)
		}
		latestID = id
	}

	var msg session.ServerMsg
	if err := s.sendRestoreState(sess, func(next session.ServerMsg) error {
		if next.Type == "restore_begin" {
			msg = next
		}
		return nil
	}); err != nil {
		t.Fatalf("sendRestoreState: %v", err)
	}

	if got := len(msg.Buffers["main"]); got != 500 {
		t.Fatalf("restore main entries = %d, want limited 500", got)
	}
	if msg.RestoreCursor == nil || *msg.RestoreCursor != latestID {
		t.Fatalf("restore cursor = %v, want latest visible id %d", msg.RestoreCursor, latestID)
	}
}

func TestRestoreStateCursorUsesLatestVisibleLog(t *testing.T) {
	s, sess := setupTestServer(t)
	visibleID, err := s.store.AppendLogEntry(sess.SessionID(), "main", "visible", "visible")
	if err != nil {
		t.Fatalf("AppendLogEntry visible: %v", err)
	}
	if _, err := s.store.AppendLogEntryWithOverlays(sess.SessionID(), "main", "hidden", "hidden", []storage.LogOverlay{{
		OverlayType: "gag",
		PayloadJSON: "{}",
	}}); err != nil {
		t.Fatalf("AppendLogEntryWithOverlays gag: %v", err)
	}

	var msg session.ServerMsg
	if err := s.sendRestoreState(sess, func(next session.ServerMsg) error {
		if next.Type == "restore_begin" {
			msg = next
		}
		return nil
	}); err != nil {
		t.Fatalf("sendRestoreState: %v", err)
	}
	if msg.RestoreCursor == nil || *msg.RestoreCursor != visibleID {
		t.Fatalf("restore cursor = %v, want latest visible id %d", msg.RestoreCursor, visibleID)
	}
}

func TestLiveLogsSinceIDReturnsClientEntries(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	firstID, err := s.store.AppendLogEntry(sess.SessionID(), "main", "old", "old")
	if err != nil {
		t.Fatalf("AppendLogEntry(old): %v", err)
	}
	secondID, err := s.store.AppendLogEntry(sess.SessionID(), "main", "new", "new")
	if err != nil {
		t.Fatalf("AppendLogEntry(new): %v", err)
	}
	if err := s.store.AppendCommandHintToLatestLogEntry(sess.SessionID(), "look"); err != nil {
		t.Fatalf("AppendCommandHintToLatestLogEntry: %v", err)
	}

	url := fmt.Sprintf("%s/api/sessions/%d/logs/live?after_id=%d", ts.URL, sess.SessionID(), firstID)
	req, err := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET live logs status = %d, want 200: %s", resp.StatusCode, string(body))
	}

	var data struct {
		Entries []session.ClientLogEntry `json:"entries"`
		HasMore bool                     `json:"has_more"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		t.Fatalf("decode live logs: %v", err)
	}
	if data.HasMore {
		t.Fatalf("has_more = true, want false")
	}
	if len(data.Entries) != 1 {
		t.Fatalf("live entries = %d, want 1: %+v", len(data.Entries), data.Entries)
	}
	entry := data.Entries[0]
	if entry.ID != secondID || entry.Text != "new" || entry.Buffer != "main" {
		t.Fatalf("live entry = %+v, want id=%d text=new buffer=main", entry, secondID)
	}
	if !reflect.DeepEqual(entry.Commands, []string{"look"}) {
		t.Fatalf("live entry commands = %v, want [look]", entry.Commands)
	}
}

func setupTestServer(t *testing.T) (*Server, *session.Session) {
	dbName := uuid.New().String()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", dbName)

	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	// Build the schema from the real embedded migrations so the web tests run the
	// same DDL as production — unique indexes, FK cascades, and the ALTERed
	// sessions.active_map_set_id column — rather than a GORM AutoMigrate
	// approximation.
	if err := storage.MigrateForTest(db); err != nil {
		t.Fatalf("MigrateForTest: %v", err)
	}

	store := storage.NewTestStore(db)
	store.CreateProfile("Default", "")

	// Ensure a session exists
	record, err := store.EnsureDefaultSession("localhost", 1234)
	if err != nil {
		t.Fatalf("EnsureDefaultSession: %v", err)
	}

	manager := session.NewManager(store)
	v := vm.New(store, record.ID)

	// Mock session (without real TCP connection)
	sess := &session.Session{}
	setUnexportedField(t, sess, "sessionID", record.ID)
	setUnexportedField(t, sess, "store", store)
	setUnexportedField(t, sess, "vm", v)

	clientsField := reflect.ValueOf(sess).Elem().FieldByName("clients")
	clientsMap := reflect.MakeMap(clientsField.Type())
	setUnexportedField(t, sess, "clients", clientsMap.Interface())

	// Manually inject into manager's private map
	managerMapField := reflect.ValueOf(manager).Elem().FieldByName("sessions")
	reflect.NewAt(managerMapField.Type(), unsafe.Pointer(managerMapField.UnsafeAddr())).Elem().Set(reflect.ValueOf(map[int64]*session.Session{
		record.ID: sess,
	}))

	// Tests exercise the handler directly through httptest, so use a concrete
	// loopback address rather than the wildcard shorthand a real listener would
	// reject without Web Access protection.
	s, err := New("127.0.0.1:8080", manager, store, t.TempDir(), BasicAuth{}, MCPConfig{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, sess
}

func setUnexportedField(t *testing.T, target any, fieldName string, value any) {
	t.Helper()
	v := reflect.ValueOf(target).Elem().FieldByName(fieldName)
	if !v.IsValid() {
		t.Fatalf("field %s not found in %T", fieldName, target)
	}
	reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

func newAuthenticatedRequest(method, url string, body io.Reader, token string) (*http.Request, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Session-Token", token)
	return req, nil
}

func TestSessionHotkeysAPI(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	profileIDs, err := s.store.GetOrderedProfileIDs(sess.SessionID())
	if err != nil {
		t.Fatalf("GetOrderedProfileIDs: %v", err)
	}
	if len(profileIDs) == 0 {
		t.Fatal("expected setup session to have at least one profile")
	}
	if _, err := s.store.CreateHotkey(profileIDs[0], "ctrl+k", "look", 2, 3); err != nil {
		t.Fatalf("CreateHotkey: %v", err)
	}

	url := fmt.Sprintf("%s/api/sessions/%d/hotkeys", ts.URL, sess.SessionID())
	req, err := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	if err != nil {
		t.Fatalf("newAuthenticatedRequest(GET %s): %v", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", url, resp.StatusCode)
	}
	var hotkeys []session.HotkeyJSON
	if err := json.NewDecoder(resp.Body).Decode(&hotkeys); err != nil {
		t.Fatalf("decode hotkeys: %v", err)
	}
	if len(hotkeys) != 1 || hotkeys[0].Shortcut != "ctrl+k" || hotkeys[0].Command != "look" || hotkeys[0].MobileRow != 2 || hotkeys[0].MobileOrder != 3 {
		t.Fatalf("hotkeys = %+v, want ctrl+k/look row 2 order 3", hotkeys)
	}
}

func TestProfileFileEndpoints(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	profileID := int64(1) // "Default" profile created in setupTestServer
	tok := s.apiToken

	// 1. Add an alias so the export file has content to round-trip
	payload, _ := json.Marshal(map[string]any{"name": "n", "template": "north", "enabled": true})
	req, _ := newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/profiles/%d/aliases", ts.URL, profileID), bytes.NewBuffer(payload), tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create alias: status=%d err=%v", resp.StatusCode, err)
	}

	// 2. Export single profile → file written to configDir
	req, _ = newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/profiles/%d/export", ts.URL, profileID), nil, tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST export: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST export status = %d, want 200", resp.StatusCode)
	}
	var exportResult map[string]string
	json.NewDecoder(resp.Body).Decode(&exportResult)
	filename := exportResult["filename"]
	if filename == "" {
		t.Fatal("export response missing filename")
	}

	// Verify file exists on disk
	if _, err := os.Stat(s.configDir + "/" + filename); err != nil {
		t.Fatalf("exported file not on disk: %v", err)
	}

	// 3. List files → should include the exported file
	req, _ = newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("%s/api/profiles/files", ts.URL), nil, tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET files: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET files status = %d, want 200", resp.StatusCode)
	}
	var files []map[string]string
	json.NewDecoder(resp.Body).Decode(&files)
	found := false
	for _, f := range files {
		if f["filename"] == filename {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("exported file %q not in /api/profiles/files listing: %v", filename, files)
	}

	// 4. Import from file → creates a new profile with the same rules
	payload, _ = json.Marshal(map[string]string{"filename": filename})
	req, _ = newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/profiles/import", ts.URL), bytes.NewBuffer(payload), tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST import: %v", err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST import status = %d, want 204", resp.StatusCode)
	}

	// Verify a new profile exists
	req, _ = newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("%s/api/profiles", ts.URL), nil, tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET profiles: %v", err)
	}
	var profiles []storage.Profile
	json.NewDecoder(resp.Body).Decode(&profiles)
	if len(profiles) < 2 {
		t.Fatalf("expected at least 2 profiles after import, got %d", len(profiles))
	}

	// 5. Export all profiles → one file per profile
	req, _ = newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/profiles/export/all", ts.URL), nil, tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST export/all: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST export/all status = %d, want 200", resp.StatusCode)
	}
	var allFiles []string
	json.NewDecoder(resp.Body).Decode(&allFiles)
	if len(allFiles) < 2 {
		t.Fatalf("expected at least 2 filenames from export/all, got %d: %v", len(allFiles), allFiles)
	}

	// 6. Import all → idempotent (profiles with same name get recreated)
	req, _ = newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("%s/api/profiles/import/all", ts.URL), nil, tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST import/all: %v", err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST import/all status = %d, want 204", resp.StatusCode)
	}
}

func TestGroupsAPI(t *testing.T) {
	t.Run("fresh session fallback", func(t *testing.T) {
		s, sess := setupTestServer(t)
		ts := httptest.NewServer(s.httpServer.Handler)
		defer ts.Close()

		sessionID := sess.SessionID()
		tok := s.apiToken

		// Remove all auto-attached profiles to simulate a fresh session
		// where the user hasn't selected any profiles yet.
		_ = s.store.DB().Where("session_id = ?", sessionID).Delete(&storage.SessionProfile{}).Error

		// A profile with rules exists in the system but is NOT attached to the session.
		p, _ := s.store.CreateProfile("Fallback Profile", "")
		_ = s.store.DB().Create(&storage.TriggerRule{ProfileID: p.ID, Pattern: "test", GroupName: "fallback_group", Enabled: true}).Error

		// GET groups: should see fallback_group via ListProfiles fallback.
		url := fmt.Sprintf("%s/api/sessions/%d/groups", ts.URL, sessionID)
		req, _ := newAuthenticatedRequest(http.MethodGet, url, nil, tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET groups: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET groups status = %d, want 200", resp.StatusCode)
		}
		var groups []storage.UnifiedGroupSummary
		json.NewDecoder(resp.Body).Decode(&groups)
		found := false
		for _, g := range groups {
			if g.GroupName == "fallback_group" {
				found = true
			}
		}
		if !found {
			t.Errorf("fallback_group not visible for fresh session: %+v", groups)
		}

		// POST toggle: should work even with no attached profiles.
		toggleURL := fmt.Sprintf("%s/api/sessions/%d/groups/fallback_group/toggle", ts.URL, sessionID)
		payload, _ := json.Marshal(map[string]bool{"enabled": false})
		req, _ = newAuthenticatedRequest(http.MethodPost, toggleURL, bytes.NewBuffer(payload), tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST toggle: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST toggle status = %d, want 200", resp.StatusCode)
		}

		// Verify the rule was actually disabled.
		req, _ = newAuthenticatedRequest(http.MethodGet, url, nil, tok)
		resp, _ = http.DefaultClient.Do(req)
		var groups2 []storage.UnifiedGroupSummary
		json.NewDecoder(resp.Body).Decode(&groups2)
		for _, g := range groups2 {
			if g.GroupName == "fallback_group" && g.EnabledCount != 0 {
				t.Errorf("expected 0 enabled after toggle, got %d", g.EnabledCount)
			}
		}
	})

	t.Run("session with attached profile", func(t *testing.T) {
		s, sess := setupTestServer(t)
		ts := httptest.NewServer(s.httpServer.Handler)
		defer ts.Close()

		sessionID := sess.SessionID()
		tok := s.apiToken

		p, _ := s.store.CreateProfile("API Groups", "")
		_ = s.store.AddProfileToSession(sessionID, p.ID, 0)
		_ = s.store.DB().Create(&storage.TriggerRule{ProfileID: p.ID, Pattern: "a", GroupName: "api_test", Enabled: true}).Error

		url := fmt.Sprintf("%s/api/sessions/%d/groups", ts.URL, sessionID)
		req, _ := newAuthenticatedRequest(http.MethodGet, url, nil, tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET groups: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET groups status = %d, want 200", resp.StatusCode)
		}
		var groups []storage.UnifiedGroupSummary
		json.NewDecoder(resp.Body).Decode(&groups)
		found := false
		for _, g := range groups {
			if g.GroupName == "api_test" {
				found = true
				if g.EnabledCount != 1 {
					t.Errorf("expected 1 enabled rule, got %d", g.EnabledCount)
				}
			}
		}
		if !found {
			t.Errorf("api_test group not found: %+v", groups)
		}

		toggleURL := fmt.Sprintf("%s/api/sessions/%d/groups/api_test/toggle", ts.URL, sessionID)
		payload, _ := json.Marshal(map[string]bool{"enabled": false})
		req, _ = newAuthenticatedRequest(http.MethodPost, toggleURL, bytes.NewBuffer(payload), tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST toggle: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST toggle status = %d, want 200", resp.StatusCode)
		}

		req, _ = newAuthenticatedRequest(http.MethodGet, url, nil, tok)
		resp, _ = http.DefaultClient.Do(req)
		var groups2 []storage.UnifiedGroupSummary
		json.NewDecoder(resp.Body).Decode(&groups2)
		for _, g := range groups2 {
			if g.GroupName == "api_test" && g.EnabledCount != 0 {
				t.Errorf("expected 0 enabled after toggle, got %d", g.EnabledCount)
			}
		}
	})
}

func TestColorsAPI(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	url := fmt.Sprintf("%s/api/colors", ts.URL)

	// 1. Unauthorized request
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized GET status = %d, want 401", resp.StatusCode)
	}

	// 2. Authorized request
	req, _ = newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated GET %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET status = %d, want 200", resp.StatusCode)
	}

	var colors []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&colors); err != nil {
		t.Fatalf("decode colors: %v", err)
	}

	if len(colors) == 0 {
		t.Fatal("no colors returned")
	}

	// Check for a known color
	found := false
	for _, c := range colors {
		if c["name"] == "red" {
			found = true
			if c["hex"] != "#aa0000" {
				t.Errorf("red hex = %v, want #aa0000", c["hex"])
			}
			if fmt.Sprintf("%v", c["ansi_fg"]) != "31" {
				t.Errorf("red ansi_fg = %v, want 31", c["ansi_fg"])
			}
			break
		}
	}
	if !found {
		t.Error("color 'red' not found in response")
	}
}

func TestLogsAPI(t *testing.T) {
	s, sess := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	sessionID := sess.SessionID()

	// 1. Seed some logs
	for i := 1; i <= 5; i++ {
		text := fmt.Sprintf("Log entry %d", i)
		s.store.AppendLogEntry(sessionID, "main", text, text)
	}

	// 2. Test List Logs (JSON)
	url := fmt.Sprintf("%s/api/sessions/%d/logs?limit=2", ts.URL, sessionID)
	req, _ := newAuthenticatedRequest(http.MethodGet, url, nil, s.apiToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", url, resp.StatusCode)
	}

	var data struct {
		Entries []storage.LogEntry `json:"entries"`
		Total   int64              `json:"total"`
		Page    int                `json:"page"`
		Limit   int                `json:"limit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		t.Fatalf("decode logs: %v", err)
	}

	if data.Total != 5 {
		t.Errorf("expected 5 total logs, got %d", data.Total)
	}
	if len(data.Entries) != 2 {
		t.Errorf("expected 2 logs in response (limit=2), got %d", len(data.Entries))
	}

	// 3. Test Download Logs (Stream)
	dlUrl := fmt.Sprintf("%s/api/sessions/%d/logs/download", ts.URL, sessionID)
	req, _ = newAuthenticatedRequest(http.MethodGet, dlUrl, nil, s.apiToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", dlUrl, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", dlUrl, resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", ct)
	}

	body, _ := io.ReadAll(resp.Body)
	content := string(body)
	for i := 1; i <= 5; i++ {
		expected := fmt.Sprintf("Log entry %d", i)
		if !strings.Contains(content, expected) {
			t.Errorf("download content missing %q", expected)
		}
	}
}

func TestAPIInvalidIDHandling(t *testing.T) {
	s, _ := setupTestServer(t)
	ts := httptest.NewServer(s.httpServer.Handler)
	defer ts.Close()

	// Test with a string that is not a number
	url := fmt.Sprintf("%s/api/profiles/1/subs/notanumber", ts.URL)
	req, _ := newAuthenticatedRequest(http.MethodPut, url, bytes.NewBufferString("{}"), s.apiToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT status = %d, want 400", resp.StatusCode)
	}

	// Test DELETE
	req, _ = newAuthenticatedRequest(http.MethodDelete, url, nil, s.apiToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("DELETE status = %d, want 400", resp.StatusCode)
	}
}
