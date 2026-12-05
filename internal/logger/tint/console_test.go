package tint

import (
	"bytes"
	"log/slog"
	"testing"
)

func TestConsoleHandlerMarksWarnings(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewConsoleHandler(&buf, &Options{Level: slog.LevelDebug}))
	log.Debug("a debug line")
	log.Info("an info line")
	log.Warn("a warning line")
	log.Error("an error line")
	want := "a debug line\nan info line\nwarning: a warning line\nan error line\n"
	if got := buf.String(); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
