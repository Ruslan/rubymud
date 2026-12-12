package hostapp

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"rubymud/go/internal/storage"
)

// Test-only overrides of the log rotation clock and size threshold, for the
// e2e spec. They are honoured only on a loopback listener, so they cannot
// change a reachable installation, and they make the archiver check at once
// and every second.
const (
	LogArchiveTestNowEnv      = "MUDHOST_TEST_LOG_ARCHIVE_NOW"
	LogArchiveTestMinBytesEnv = "MUDHOST_TEST_LOG_ARCHIVE_MIN_BYTES"

	logArchiveStartDelay    = 2 * time.Minute
	logArchiveCheckInterval = time.Hour
)

func logArchiveSettings(lookup func(string) (string, bool), listenAddr string) (storage.LogArchiveConfig, time.Duration, time.Duration, error) {
	cfg := storage.DefaultLogArchiveConfig()
	rawNow, hasNow := lookup(LogArchiveTestNowEnv)
	rawMin, hasMin := lookup(LogArchiveTestMinBytesEnv)
	rawNow, rawMin = strings.TrimSpace(rawNow), strings.TrimSpace(rawMin)
	if (!hasNow || rawNow == "") && (!hasMin || rawMin == "") {
		return cfg, logArchiveStartDelay, logArchiveCheckInterval, nil
	}
	if !loopbackAddr(listenAddr) {
		return cfg, 0, 0, fmt.Errorf("%s/%s need a loopback listener, not %q", LogArchiveTestNowEnv, LogArchiveTestMinBytesEnv, listenAddr)
	}
	if rawNow != "" {
		at, err := time.Parse(time.RFC3339, rawNow)
		if err != nil {
			return cfg, 0, 0, fmt.Errorf("%s: %w", LogArchiveTestNowEnv, err)
		}
		offset := time.Until(at)
		cfg.Now = func() time.Time { return time.Now().Add(offset) }
	}
	if rawMin != "" {
		n, err := strconv.ParseInt(rawMin, 10, 64)
		if err != nil || n < 0 {
			return cfg, 0, 0, fmt.Errorf("%s: want a byte count, got %q", LogArchiveTestMinBytesEnv, rawMin)
		}
		cfg.MinBytes = n
	}
	return cfg, 0, time.Second, nil
}

func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
