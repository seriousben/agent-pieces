package logging

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestRingKeepsTheNewestRecords(t *testing.T) {
	r := NewRing(2)
	at := time.Unix(0, 0)
	r.Append(LogRecord{Time: at, Level: slog.LevelInfo, Message: "first"})
	r.Append(LogRecord{Time: at, Level: slog.LevelInfo, Message: "second"})
	r.Append(LogRecord{Time: at, Level: slog.LevelWarn, Message: "third"})

	out := Render(r.Records(), 0)
	if !strings.Contains(out, "third") || strings.Contains(out, "first") {
		t.Fatalf("got %q", out)
	}
}

func TestRunLogReplaysACrashedRun(t *testing.T) {
	dir := t.TempDir()
	rl, _, err := OpenRunLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	rl.Append(LogRecord{Time: time.Unix(0, 0), Level: slog.LevelError, Message: "boom"})

	// No Stop, so the marker stays behind and the next start reads a crash.
	rl2, prior, err := OpenRunLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rl2.Stop() }()
	if !prior.Crashed || len(prior.Lines) != 1 || !strings.Contains(prior.Lines[0], "boom") {
		t.Fatalf("prior = %+v", prior)
	}
}
