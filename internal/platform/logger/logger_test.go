package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNewRespectsLevelAndWritesStructuredJSON(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("warn", &buf)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	log.Info().Str("ignored", "yes").Msg("not emitted")
	log.Warn().Str("component", "test").Msg("emitted")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 log line, got %d: %q", len(lines), buf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("log is not JSON: %v", err)
	}
	if entry["level"] != "warn" || entry["message"] != "emitted" || entry["component"] != "test" {
		t.Fatalf("unexpected log entry: %#v", entry)
	}
	if _, ok := entry["time"]; !ok {
		t.Fatalf("log entry has no time: %#v", entry)
	}
	if _, ok := entry["ignored"]; ok {
		t.Fatalf("filtered log was emitted")
	}
}

func TestNewRejectsInvalidLevel(t *testing.T) {
	for _, level := range []string{"", "verbose", "fatal"} {
		if _, err := New(level, &bytes.Buffer{}); err == nil {
			t.Fatalf("level %q should be rejected", level)
		}
	}
}
