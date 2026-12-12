package hostapp

import (
	"testing"
	"time"

	"rubymud/go/internal/storage"
)

func TestLogArchiveSettings(t *testing.T) {
	env := func(values map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := values[k]; return v, ok }
	}
	cfg, delay, every, err := logArchiveSettings(env(nil), "0.0.0.0:8080")
	if err != nil || cfg.MinBytes != storage.LogArchiveMinBytes || delay != logArchiveStartDelay || every != logArchiveCheckInterval {
		t.Fatalf("defaults: %+v %v %v %v", cfg, delay, every, err)
	}
	hook := map[string]string{LogArchiveTestNowEnv: "2026-03-20T05:00:00Z", LogArchiveTestMinBytesEnv: "1"}
	if _, _, _, err := logArchiveSettings(env(hook), "0.0.0.0:8080"); err == nil {
		t.Fatal("test hook accepted on a non-loopback listener")
	}
	if _, _, _, err := logArchiveSettings(env(hook), "192.168.1.5:8080"); err == nil {
		t.Fatal("test hook accepted on a LAN listener")
	}
	cfg, delay, every, err = logArchiveSettings(env(hook), "127.0.0.1:43123")
	if err != nil || cfg.MinBytes != 1 || delay != 0 || every != time.Second {
		t.Fatalf("hook: %+v %v %v %v", cfg, delay, every, err)
	}
	if got := cfg.Now(); got.Sub(time.Date(2026, 3, 20, 5, 0, 0, 0, time.UTC)).Abs() > time.Minute {
		t.Fatalf("clock = %v", got)
	}
	if _, _, _, err := logArchiveSettings(env(map[string]string{LogArchiveTestMinBytesEnv: "lots"}), "[::1]:9000"); err == nil {
		t.Fatal("bad byte count accepted")
	}
}
