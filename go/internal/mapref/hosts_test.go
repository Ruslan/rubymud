package mapref

import (
	"reflect"
	"testing"
)

func TestDefaultFormatForHost(t *testing.T) {
	for _, tc := range []struct {
		host, want string
	}{
		{"alteraeon.com", "builtin:alter-aeon"},
		{"AlterAeon.COM", "builtin:alter-aeon"},
		{"  www.alteraeon.com ", "builtin:alter-aeon"},
		{"WWW.AlterAeon.com.", "builtin:alter-aeon"},
		// RMUD keeps today's default: no entry, so the session stays NULL.
		{"rmud.org", ""},
		{"www.rmud.org", ""},
		// Unknown hosts and look-alikes get nothing.
		{"example.invalid", ""},
		{"notalteraeon.com", ""},
		{"alteraeon.com.example.invalid", ""},
		{"mud.alteraeon.com", ""},
		{"", ""},
	} {
		if got := DefaultFormatForHost(tc.host); got != tc.want {
			t.Errorf("DefaultFormatForHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestHostsForFormat(t *testing.T) {
	if got := HostsForFormat("builtin:alter-aeon"); !reflect.DeepEqual(got, []string{"alteraeon.com"}) {
		t.Fatalf("alter-aeon hosts = %v", got)
	}
	if got := HostsForFormat("builtin:rmud"); got != nil {
		t.Fatalf("rmud hosts = %v, want none", got)
	}
}
