// Package sharelog is the append-only record of what happened to a shared file
// and to an exposed port: a file shared out of a session, a file that arrived
// through an upload link, a port opened or released.
//
// It answers the operator's questions that neither a log line nor a session
// transcript answers: did the person open the link, did the upload land, and
// what else was refused.
//
// It holds no bytes, no ticket and no ticket key: a name, a port, an outcome,
// and the class of a refusal. Rows age out on the instance's retention window,
// pruned as rows are written, so the table cannot grow without bound.
package sharelog

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"time"
)

// Kind says which lane an event belongs to.
type Kind string

const (
	// KindDownload is a file shared out of a session.
	KindDownload Kind = "file_download"
	// KindUpload is a file arriving through an upload link.
	KindUpload Kind = "file_upload"
	// KindPort is a port exposed for a session.
	KindPort Kind = "port"
)

// Outcome is what happened. A refusal keeps its own word and puts the class in
// Reason, so "how many links expired" is a count and "what else was refused" is
// not lost.
type Outcome string

const (
	// OutcomeMinted is a link created. Nothing has reached the person yet.
	OutcomeMinted Outcome = "minted"
	// OutcomeServed is a download that started.
	OutcomeServed Outcome = "served"
	// OutcomeStored is an upload that landed in the session.
	OutcomeStored Outcome = "stored"
	// OutcomeOpened is a port a person approved and the ingress now serves.
	OutcomeOpened Outcome = "opened"
	// OutcomeClosed is an exposure that ended, because it was revoked, its
	// session closed, or the process stopped.
	OutcomeClosed Outcome = "closed"
	// OutcomeDenied is a person refusing an exposure.
	OutcomeDenied Outcome = "denied"
	// OutcomeRefused is anything the lane would not do.
	OutcomeRefused Outcome = "refused"
)

// Refusal reasons. The set is closed so a count is meaningful; the words are
// the lane's own, not the model's.
const (
	ReasonExpired        = "expired"
	ReasonInvalid        = "invalid"
	ReasonWrongDirection = "wrong_direction"
	ReasonSpent          = "spent"
	ReasonSessionClosed  = "session_closed"
	ReasonSessionUnknown = "session_unknown"
	ReasonPolicy         = "policy"
	ReasonOutside        = "outside_workspace"
	ReasonNotFound       = "not_found"
	ReasonDirectory      = "directory"
	ReasonTooLarge       = "too_large"
	ReasonUnavailable    = "unavailable"
	ReasonLaneOff        = "lane_off"
	ReasonCrossSite      = "cross_site"
	ReasonInvalidUpload  = "invalid_upload"
	ReasonDispatch       = "dispatch_failed"
	ReasonCapacity       = "capacity"
	ReasonNoSlot         = "no_slot"
	ReasonApproval       = "approval"

	// The four ways an exposure ends without a person revoking it. An exposure
	// never outlives the container that serves it, so the record says which took
	// it away rather than leaving the URL to be guessed at.
	ReasonContainerReplaced  = "container_replaced"
	ReasonContainerDestroyed = "container_destroyed"
	ReasonContainerStopped   = "container_stopped"
	ReasonShutdown           = "shutdown"
)

// Event is one thing that happened.
type Event struct {
	Kind    Kind
	Session string
	Profile string
	// Detail names what the event is about in one short string: a file's path as
	// the session sees it, or "port 3000".
	Detail  string
	Outcome Outcome
	// Reason is the class of a refusal, empty when the event succeeded.
	Reason string
	// Bytes is how much was served or stored; zero for a mint or a refusal.
	Bytes int64
}

// Row is one stored event.
type Row struct {
	At time.Time
	Event
}

// Filter narrows a read. Every zero field matches everything.
type Filter struct {
	Kind    Kind
	Session string
	// Limit caps the rows returned, newest first. Zero takes DefaultLimit.
	Limit int
}

const (
	// DefaultLimit is the row count a read returns when the caller names none.
	DefaultLimit = 50
	// MaxLimit bounds one read, so a caller cannot ask for the whole table.
	MaxLimit = 500
)

// Log writes events to SQLite. A nil *Log discards, so a caller that wired no
// lane needs no branch.
type Log struct {
	db *sql.DB
	// window is how long a row lives. Zero or negative keeps rows forever.
	window time.Duration
}

// New returns a log over db. window is the retention window for the rows.
func New(db *sql.DB, window time.Duration) *Log {
	return &Log{db: db, window: window}
}

// PortDetail renders a port event's detail, so a file and a port read the same
// way in one listing.
func PortDetail(port int) string {
	return "port " + strconv.Itoa(port)
}

// Record writes one event and prunes what has aged out. It never returns an
// error: a lane must not fail because its record did, and a lost row is logged
// where it stops propagating.
func (l *Log) Record(ctx context.Context, e Event) {
	if l == nil || l.db == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	now := time.Now()
	if _, err := l.db.ExecContext(ctx,
		`INSERT INTO share_events (created_at, kind, session_id, profile, detail, outcome, reason, bytes)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		now.Unix(), string(e.Kind), nilIfEmpty(e.Session), nilIfEmpty(e.Profile),
		nilIfEmpty(e.Detail), string(e.Outcome), nilIfEmpty(e.Reason), e.Bytes,
	); err != nil {
		slog.Error("sharelog: recording a share event", "kind", e.Kind, "session", e.Session, "error", err)
		return
	}
	if l.window <= 0 {
		return
	}
	cutoff := now.Add(-l.window).Unix()
	if _, err := l.db.ExecContext(ctx, `DELETE FROM share_events WHERE created_at < ?`, cutoff); err != nil {
		slog.Warn("sharelog: pruning old share events", "error", err)
	}
}

// Recent returns the newest events matching f.
func (l *Log) Recent(ctx context.Context, f Filter) ([]Row, error) {
	if l == nil || l.db == nil {
		return nil, nil
	}
	limit := f.Limit
	switch {
	case limit <= 0:
		limit = DefaultLimit
	case limit > MaxLimit:
		limit = MaxLimit
	}
	where := " WHERE 1=1"
	args := make([]any, 0, 2)
	if f.Kind != "" {
		where += " AND kind = ?"
		args = append(args, string(f.Kind))
	}
	if f.Session != "" {
		where += " AND session_id = ?"
		args = append(args, f.Session)
	}
	args = append(args, limit)
	query := `SELECT created_at, kind, session_id, profile, detail, outcome, reason, bytes
		 FROM share_events` + where + ` ORDER BY id DESC LIMIT ?`
	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("reading share events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Row, 0, limit)
	for rows.Next() {
		var (
			at      int64
			kind    string
			session sql.NullString
			profile sql.NullString
			detail  sql.NullString
			outcome string
			reason  sql.NullString
			bytes   int64
		)
		if err := rows.Scan(&at, &kind, &session, &profile, &detail, &outcome, &reason, &bytes); err != nil {
			return nil, fmt.Errorf("reading a share event: %w", err)
		}
		out = append(out, Row{
			At: time.Unix(at, 0),
			Event: Event{
				Kind:    Kind(kind),
				Session: session.String,
				Profile: profile.String,
				Detail:  detail.String,
				Outcome: Outcome(outcome),
				Reason:  reason.String,
				Bytes:   bytes,
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading share events: %w", err)
	}
	return out, nil
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
