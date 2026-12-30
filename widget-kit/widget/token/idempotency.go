package token

import (
	"errors"
	"time"
)

// ErrZeroWindow: Decide was called with a non-positive dedupe window. A
// programming error rather than a client condition; see Decide.
var ErrZeroWindow = errors.New("idempotency: dedupe window must be positive")

// Idempotency semantics as pure types and functions. The HTTP layer lands
// later and owns the in-flight and completed registries plus
// the 409/429 plumbing; everything it needs to make decisions is here,
// testable without a server.
//
// Dedupe window (documented contract for the server):
//
//   - The window is the TTL of the idempotency record, not the token TTL.
//     The server keeps each record from firstSeenAt until
//     firstSeenAt + IdempotencyWindow (this package pins the default at
//     24 hours, matching the binding-token default so a retried submit
//     never outlives the token that authorizes it).
//   - Within the window, a submit with the same (widgetID, submitID) is a
//     replay of the first accepted one: return the stored resultStatus,
//     do not re-enter the session. This is what makes the kit's
//     retry-with-same-key safe (the session re-entry race).
//   - After the window expires, the server forgets the record. A submit with
//     the same key then re-enters the session as a new submit. The server
//     garbage-collects expired records opportunistically; there is no global
//     state in this package to expire.
//
// The decision input is the prior record plus the new request; the
// decision itself is a pure function of those values and the clock.
type IdempotencyRecord struct {
	// SubmitID is the dedupe key, in its canonical (trimmed) form.
	SubmitID string

	// WidgetID scopes the dedupe: the same submitID on two different
	// widgets is two submits, not a replay.
	WidgetID string

	// FirstSeenAt is when the server first accepted a submit with this key.
	// The dedupe window runs from here.
	FirstSeenAt time.Time

	// ResultStatus is the status the first accepted submit produced (e.g.
	// 200). On replay this is what the server returns to the client.
	ResultStatus int
}

// IdempotencyWindow is the default dedupe window: 24 hours, matching
// DefaultTTL so a retried submit never outlives the token authorizing
// it. A server may configure a shorter window; this value is the documented
// default.
const IdempotencyWindow = 24 * time.Hour

// Decision is what the server does with an incoming submit given a prior
// record.
type Decision int

const (
	// Replay: a record exists with the same (widgetID, submitID) inside
	// the dedupe window. Return the stored result; do not re-enter.
	Replay Decision = iota

	// DuplicateInFlight: a record exists with the same key but no result
	// yet (the first submit is still being processed). The server maps this to
	// 409 with the stored record's status as the conflict body.
	DuplicateInFlight

	// Accept: no prior record (or the prior record is outside the dedupe
	// window, which the server must have garbage-collected before consulting
	// this function). Stamp firstSeenAt at now and process the submit.
	Accept
)

// Decide returns the decision for a submit given the prior record for
// the same (widgetID, submitID) pair, the window in force, and now.
//
// The rules, in order:
//
//  1. prior == nil → Accept.
//  2. prior.FirstSeenAt + window <= now → the prior record is outside
//     the dedupe window. This function cannot garbage-collect, so it
//     returns Accept and the server must treat the prior record as expired
//     (delete it, stamp a new record at now). This keeps the window a
//     single-argument knob.
//  3. prior.ResultStatus != 0 → a completed prior submit → Replay.
//  4. otherwise the prior submit never produced a result → the same
//     submit is in flight → DuplicateInFlight.
//
// zeroWindow (window <= 0) is rejected as an error rather than guessed:
// a zero window would make every retry a re-entry and every same-key
// submit a replay, both silently wrong.
func Decide(prior *IdempotencyRecord, window time.Duration, now time.Time) (Decision, error) {
	if window <= 0 {
		return 0, ErrZeroWindow
	}
	if prior == nil {
		return Accept, nil
	}
	if !prior.FirstSeenAt.Add(window).After(now) {
		// The prior record has left the dedupe window. The server must expire it
		// and stamp a fresh record; from this function's point of view the
		// submit is new.
		return Accept, nil
	}
	if prior.ResultStatus != 0 {
		return Replay, nil
	}
	return DuplicateInFlight, nil
}
