package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The run's own files, in the directory its state lives in.
const (
	// RunLogName is the file a running process appends its lines to.
	RunLogName = "run.log"
	// RunMarkerName is the file a running process leaves behind and a clean stop
	// removes. One found at a start is a process that died instead of stopping.
	RunMarkerName = "run.running"
	// CrashLogName is where a start puts the file of a run that did not stop, for
	// a person on the host.
	CrashLogName = "crash.log"
)

const (
	// runLogMaxBytes is the fence on one run's file. A process logs warn and error
	// lines only, so a run that reaches it has logged far more than a diagnosis
	// needs; past it the journal holds the rest.
	runLogMaxBytes = 1 << 20
	// runLogReplayLines is how much of a crashed run's file goes back into the log
	// a person reads next. Its end is what a crash is read from, and the file keeps
	// the whole of it.
	runLogReplayLines = 40
)

// PreviousRun is what the run before this one left in its directory.
type PreviousRun struct {
	// Crashed reports that the last run's marker was still there: the process died
	// instead of stopping, so what it was doing is worth reading.
	Crashed bool
	// LogPath is where the whole of that run's file was kept, empty when it left
	// none.
	LogPath string
	// Lines is the tail of that file, oldest first.
	Lines []string
}

// RunLog is the copy of a run's records on disk, beside the in-memory ring.
//
// The ring dies with the process, so a crash otherwise leaves a person the host's
// journal and a shell. The file is written as the process logs, which survives a
// panic, an out-of-memory kill and a SIGKILL, and a clean stop removes it: a file
// found at a start is a run that did not stop.
type RunLog struct {
	path   string
	marker string
	file   *os.File

	mu      sync.Mutex
	written int
	// done is set once the file takes no more lines: the cap, a write error, or
	// the stop.
	done bool
}

// OpenRunLog reads what the run before this one left in dir, keeps a crashed run's
// file as dir/crash.log, and starts this run's own file and marker.
//
// The previous run's tail comes back whether or not its file could be kept: the
// rename failing costs the whole file, never the lines a diagnosis is read from.
func OpenRunLog(dir string) (*RunLog, PreviousRun, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, PreviousRun{}, fmt.Errorf("creating %s: %w", dir, err)
	}
	path := filepath.Join(dir, RunLogName)
	markerPath := filepath.Join(dir, RunMarkerName)

	prior := PreviousRun{}
	if _, err := os.Stat(markerPath); err == nil {
		prior.Crashed = true
		prior.Lines = tailLines(path, runLogReplayLines)
		crashPath := filepath.Join(dir, CrashLogName)
		switch err := os.Rename(path, crashPath); {
		case err == nil:
			prior.LogPath = crashPath
		case errors.Is(err, os.ErrNotExist):
			// The run died before it logged a line.
		default:
			// Kept where it is. The file this start opens truncates it, which is
			// why the tail above is read first.
			prior.LogPath = path
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, PreviousRun{}, fmt.Errorf("reading the run marker %s: %w", markerPath, err)
	}

	//nolint:gosec // G304: the path is this process's own, under the state dir.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return nil, prior, fmt.Errorf("opening the run log %s: %w", path, err)
	}
	// The marker says a run is in flight, written after the file exists so a start
	// that dies in between reads as a clean one that had nothing to show.
	stamp := fmt.Sprintf("%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
	if err := os.WriteFile(markerPath, []byte(stamp), 0o600); err != nil {
		_ = file.Close()
		return nil, prior, fmt.Errorf("writing the run marker %s: %w", markerPath, err)
	}
	return &RunLog{path: path, marker: markerPath, file: file}, prior, nil
}

// Append writes one record as the line Render draws it. The write is unbuffered
// and shared with no one, so an ordinary crash leaves every line the process
// logged.
func (l *RunLog) Append(rec LogRecord) {
	line := drawRecord(rec) + "\n"
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return
	}
	text := line
	if l.written+len(line) > runLogMaxBytes {
		l.done = true
		// The fence, said once in the file it stops.
		text = fmt.Sprintf("... the run log reached its %d-byte cap; the journal holds the rest ...\n", runLogMaxBytes)
	}
	// A write that fails here cannot be reported through slog: this is the log's
	// own path, and a second record would take the same one. The file stops, and
	// the journal keeps what it kept.
	if err := l.write(text); err != nil {
		l.done = true
	}
}

// write appends text and counts it against the cap. The caller holds l.mu.
func (l *RunLog) write(text string) error {
	n, err := l.file.WriteString(text)
	l.written += n
	return err
}

// Stop is the clean stop: it removes the marker and the run's file, so the next
// start reads no crash. A stop that never runs is a crash by definition, which is
// what makes the marker the whole record.
func (l *RunLog) Stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.done = true
	var errs []error
	if err := l.file.Close(); err != nil {
		errs = append(errs, err)
	}
	if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	// The marker goes last: a marker left behind reports the stop as a crash, but
	// a marker removed over a file still there reports nothing false.
	if err := os.Remove(l.marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// tailLines reads the last n lines of path, oldest first. A file that is not
// there is no lines: a run can die before it logs anything. One run's file is
// capped, so reading it whole at a start is bounded.
func tailLines(path string, n int) []string {
	//nolint:gosec // G304: the path is this process's own, under the state dir.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}
