package logschema

import "testing"

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{"WARN": LevelWarn, "warning": LevelWarn, "err": LevelError, "Info": LevelInfo,
		"crit": LevelCritical, "fatal": LevelCritical, "emerg": LevelEmergency, "notice": LevelNotice, "debug": LevelDebug, "alert": LevelAlert} {
		if got, ok := ParseLevel(in); !ok || got != want {
			t.Fatalf("ParseLevel(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := ParseLevel("loud"); ok {
		t.Fatal("unknown level accepted")
	}
}
