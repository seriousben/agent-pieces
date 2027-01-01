// Package logging keeps the most recent log lines in memory, so a surface can
// show them without a shell on the host.
//
// A process logs to stderr, which the host's journal holds, and the journal is
// not readable from inside the service. A ring handler copies each record as it
// is logged, so a log command answers from the surface a person is already on.
// The ring holds one process's lines: it starts
// empty at boot and never sees a child's stderr.
//
// A ring dies with its process, so the handler can also copy each record to a
// file: RunLog keeps the run's own lines on disk, and the next start puts a run
// that crashed back in the log.
package logging

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Ring holds the most recent records. It is safe for concurrent use. The zero
// value is not usable; build one with NewRing.
type Ring struct {
	mu   sync.Mutex
	recs []LogRecord
	// next is the index of the oldest record, once recs holds capacity records.
	next     int
	capacity int
}

// LogRecord is the part of a slog.Record a surface draws. It is a copy, so it
// outlives the call that logged it.
type LogRecord struct {
	Time    time.Time
	Level   slog.Level
	Message string
	// Attrs are in the order they were logged.
	Attrs []slog.Attr
}

// defaultCapacity is what a caller that names no size gets: enough to diagnose a
// failure without holding the process's history.
const defaultCapacity = 1000

// NewRing returns a ring that keeps the last capacity records. A capacity of
// zero or less is the default.
func NewRing(capacity int) *Ring {
	if capacity <= 0 {
		capacity = defaultCapacity
	}
	return &Ring{capacity: capacity}
}

// Append adds a record, dropping the oldest once the ring is full.
func (r *Ring) Append(rec LogRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.recs) < r.capacity {
		r.recs = append(r.recs, rec)
		return
	}
	r.recs[r.next] = rec
	r.next = (r.next + 1) % r.capacity
}

// Records returns the stored records, oldest first.
func (r *Ring) Records() []LogRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]LogRecord, 0, len(r.recs))
	if len(r.recs) < r.capacity {
		return append(out, r.recs...)
	}
	out = append(out, r.recs[r.next:]...)
	return append(out, r.recs[:r.next]...)
}

// Render draws records as the monospace block a surface shows: one line per
// record, oldest first, with the time, the level, the message, then each
// attribute as key=value.
//
// A block longer than maxChars keeps its tail, because the newest lines are what
// a person reads for, and says it cut. A maxChars of zero or less draws it all.
// The marker adds a line of its own beyond maxChars. A backtick run in a value is
// rewritten, so a log line cannot close the block it is drawn in.
func Render(recs []LogRecord, maxChars int) string {
	var b strings.Builder
	for _, rec := range recs {
		b.WriteString(drawRecord(rec))
		b.WriteByte('\n')
	}
	body := strings.ReplaceAll(b.String(), "```", "'''")
	if maxChars > 0 && len(body) > maxChars {
		body = body[len(body)-maxChars:]
		// The cut lands mid-line. Drop it: half a line reads as a fact.
		if idx := strings.IndexByte(body, '\n'); idx >= 0 {
			body = body[idx+1:]
		}
		body = "...truncated...\n" + body
	}
	// The cut is a byte count, so keep the result valid UTF-8 for the surface.
	body = strings.ToValidUTF8(body, "")
	return "```\n" + body + "```"
}

// drawRecord is one record on one line: the time, the level, the message, then
// each attribute as key=value. Render draws a block of these, and RunLog writes
// the same text to disk, so a person comparing the two reads one format.
func drawRecord(rec LogRecord) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %-5s %s", rec.Time.Format("01-02 15:04:05"), levelLabel(rec.Level), oneLine(rec.Message))
	for _, attr := range rec.Attrs {
		fmt.Fprintf(&b, "  %s=%s", attr.Key, oneLine(attr.Value.String()))
	}
	return b.String()
}

// oneLine draws a value on the record's own line: a newline in an error message
// would add lines the block does not count.
func oneLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\r", " ")
}

// levelLabel is the level in five columns, so messages line up.
func levelLabel(level slog.Level) string {
	label := strings.ToUpper(level.String())
	if len(label) > 5 {
		return label[:5]
	}
	return label
}

// RecordSink takes a copy of every record the handler stores, so a second place
// can keep the same lines. Ring and RunLog are the two.
type RecordSink interface {
	Append(LogRecord)
}

// Handler copies every record into each sink, then passes it to the handler it
// wraps, so the process still logs to stderr and the journal keeps the record
// from before this process started.
type Handler struct {
	next   slog.Handler
	sinks  []RecordSink
	attrs  []slog.Attr
	groups []string
}

// NewHandler wraps next and copies each record into every sink.
func NewHandler(next slog.Handler, sinks ...RecordSink) *Handler {
	return &Handler{next: next, sinks: sinks}
}

// Enabled reports what the wrapped handler reports: the ring holds exactly what
// the process logs.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle copies the record, then hands it on.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	rec := LogRecord{
		Time:    r.Time,
		Level:   r.Level,
		Message: r.Message,
	}
	// An inherited attribute comes first, as context for the line.
	rec.Attrs = append(rec.Attrs, h.attrs...)
	prefix := groupPrefix(h.groups)
	r.Attrs(func(attr slog.Attr) bool {
		rec.Attrs = append(rec.Attrs, scopedAttr(prefix, attr))
		return true
	})
	for _, sink := range h.sinks {
		sink.Append(rec)
	}
	return h.next.Handle(ctx, r)
}

// WithAttrs carries attributes onto the record, under the groups entered so far.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := *h
	prefix := groupPrefix(h.groups)
	next.attrs = make([]slog.Attr, 0, len(h.attrs)+len(attrs))
	next.attrs = append(next.attrs, h.attrs...)
	for _, attr := range attrs {
		next.attrs = append(next.attrs, scopedAttr(prefix, attr))
	}
	next.next = h.next.WithAttrs(attrs)
	return &next
}

// WithGroup nests later attributes under name, which the ring draws as a key
// prefix: a record is one line, not a tree.
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.groups = append(append([]string{}, h.groups...), name)
	next.next = h.next.WithGroup(name)
	return &next
}

// groupPrefix is the dotted prefix a record's own attributes carry, so a drawn
// key matches the name the wrapped handler gives it.
func groupPrefix(groups []string) string {
	if len(groups) == 0 {
		return ""
	}
	return strings.Join(groups, ".") + "."
}

// scopedAttr is attr with prefix ahead of its key.
func scopedAttr(prefix string, attr slog.Attr) slog.Attr {
	if prefix == "" {
		return attr
	}
	return slog.Attr{Key: prefix + attr.Key, Value: attr.Value}
}
