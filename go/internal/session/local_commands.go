package session

import (
	"errors"
	"net/url"
	"strconv"

	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/vm"
)

func (s *Session) runLocalResult(res vm.Result) []string {
	switch res.Kind {
	case vm.ResultExec:
		if !s.allowExecCommand() {
			return []string{appi18n.Message(s.appLocale(), appi18n.LocalExecDisabled, nil)}
		}
		return s.runLocalExec(res.Text, res.Args)
	case vm.ResultWebFetch:
		if !s.allowWebFetchCommand() {
			return []string{appi18n.Message(s.appLocale(), appi18n.LocalWebFetchDisabled, nil)}
		}
		queryKey, queryValue := webFetchArgs(res.Args)
		return s.runLocalWebFetch(res.Text, queryKey, queryValue)
	case vm.ResultLua:
		return s.runLuaClientCommand(res.Text)
	case vm.ResultMapGoto:
		return s.runGoto(res.Text)
	default:
		return nil
	}
}

func isLocalResultKind(kind vm.ResultKind) bool {
	return kind == vm.ResultExec || kind == vm.ResultWebFetch || kind == vm.ResultLua || kind == vm.ResultMapGoto
}

// localError is a #exec/#webfetch refusal authored by RubyMUD. It is built
// deep in validation and redirect/dial callbacks that know no locale, so it
// carries its catalog key and renders when the notice is written.
type localError struct {
	key    appi18n.Key
	values map[string]string
}

func newLocalError(key appi18n.Key, values map[string]string) error {
	return &localError{key: key, values: values}
}

func (e *localError) Error() string { return appi18n.Message(appi18n.English, e.key, e.values) }

// localErrorText renders err in the interface language. Our own refusals are
// translated, also inside an HTTP client error, whose method and URL stay;
// system errors (exec, DNS, TLS) are shown as Go reports them.
func localErrorText(locale appi18n.Locale, err error) string {
	var local *localError
	if !errors.As(err, &local) {
		return err.Error()
	}
	text := appi18n.Message(locale, local.key, local.values)
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Op + " " + strconv.Quote(urlErr.URL) + ": " + text
	}
	return text
}
