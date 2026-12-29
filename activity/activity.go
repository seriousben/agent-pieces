// Package activity holds one live-state value per session: what the agent is
// doing, since when, and whether a message sent now would steer the running
// turn. One store, one lock, one event; per-surface renderers.
package activity

import (
	"fmt"
	"sync"
)

// State is the resolved live state of a session. The string values are the
// vocabulary surfaces render; Label maps a Snapshot to the exact text.
type State string

const (
	StateIdle          State = "no turn"               // before the first turn, between turns
	StateStarting      State = "starting"              // the session or the run is starting, before its first model call
	StateLoadingMemory State = "loading memory"        // the session is starting and its memory is loading
	StateWaiting       State = "waiting for model"     // a model call is in flight, no delta yet
	StateThinking      State = "thinking"              // reasoning deltas are arriving
	StateTool          State = "waiting for tool call" // one or more tool calls are running
	StateWaitingUser   State = "waiting for you"       // the run is blocked on approval or login
	StateWaitingFile   State = "waiting for your file" // an upload link is out and nothing is running
	StateQueued        State = "queued"                // input waiting, nothing running
	StateFailed        State = "failed"                // the last turn ended in error
)

// TypeActivity is the event type a Store publishes when the resolved value
// changes.
const TypeActivity = "activity"

// Snapshot is the resolved value a surface renders. Read atomically: a reader
// can never see one producer's field from one instant and another's from
// another.
type Snapshot struct {
	State      State  `json:"state"`
	Since      int64  `json:"since"`      // Unix millis this state was entered
	BusySince  int64  `json:"busy_since"` // Unix millis this stretch of work began; 0 before the first turn
	Tool       string `json:"tool,omitempty"`
	OpenTools  int    `json:"open_tools,omitempty"`
	WaitReason string `json:"wait_reason,omitempty"` // "", "approval", "login"
	// PendingUpload is set while an upload link this session minted has not
	// produced a file. It is not a wait reason: the run is not blocked on it, so
	// it never pauses a tool call's budget and only becomes the state when
	// nothing else is happening.
	PendingUpload bool `json:"pending_upload,omitempty"`
	Queued        int  `json:"queued,omitempty"`    // input waiting for the next turn, 0 when none
	CanSteer      bool `json:"can_steer,omitempty"` // a run is in flight and its steering channel is live
}

// Wait reasons passed to SetWaiting.
const (
	WaitApproval = "approval"
	WaitLogin    = "login"
)

// PublishFunc is the store's publish seam. The caller adapts it to its event
// broker.
type PublishFunc func(sessionID, typ string, payload any) error

// toolOpen is one in-flight tool call. The store keeps a map keyed by CallID so
// parallel calls in one step each track their own start.
type toolOpen struct {
	tool    string
	startMs int64
}

// Store holds one session's live state. Each field has exactly one producer.
// Setters resolve under the lock, unlock, and only then publish, so a
// subscriber that calls Snapshot can never deadlock.
type Store struct {
	mu        sync.Mutex
	sessionID string
	publish   PublishFunc
	nowMs     func() int64 // injectable clock; default time.Now

	// Start fields, written before the first turn exists.
	launching     bool // the session is being started
	loadingMemory bool // its memory is loading, a step of the start

	// Run fields, written by the turn.
	run      bool // a turn is in flight
	starting bool // the run accepted but has not reached its first model call
	steer    bool // the in-flight turn has a live steering channel
	thinking bool // reasoning deltas are arriving this step
	open     map[string]toolOpen

	// Overlay fields, written by their setters.
	waitReason string
	queued     int
	// pendingUpload tracks an upload link with no file yet.
	pendingUpload bool

	// failed records that the last turn ended in error; cleared by RunStart.
	failed bool

	// state and since track the last resolved state so Since only moves when
	// the state changes. For StateTool, Since comes from the named call.
	state State
	since int64
	// busySince is when the current stretch of turns began. It survives a turn
	// that ends with input queued, so a burst reads as one stretch.
	busySince int64

	// lastPublished dedupes: an unchanged resolved value publishes nothing.
	lastPublished Snapshot
	published     bool
}

// NewStore returns a store for one session. publish may be nil (the value is
// still readable; nothing is announced).
func NewStore(sessionID string, publish PublishFunc) *Store {
	return &Store{
		sessionID: sessionID,
		publish:   publish,
		nowMs:     defaultNowMs,
		open:      map[string]toolOpen{},
		state:     StateIdle,
	}
}

// SetClock replaces the store's clock, for tests. Nil restores the default.
func (s *Store) SetClock(now func() int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now == nil {
		now = defaultNowMs
	}
	s.nowMs = now
}

// Now reads the store's clock (injectable, default wall clock in Unix millis).
// A surface that renders the store's line uses it so the bracket and the
// store's own timestamps come from one clock, which also makes the rendered
// line deterministic under SetClock. Nil-safe.
func (s *Store) Now() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nowMs()
}

// SessionID returns the session this store belongs to.
func (s *Store) SessionID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// RunStart opens a turn: the run is in flight and starting, the steering
// channel is live when steerable, and any previous failure is cleared. It also
// clears a stale waiting reason, so a restarted or resumed turn cannot inherit
// one. The state resolves to StateStarting until RunModel reports the first
// model call, so a slow setup shows status rather than looking idle.
//
// Nil-safe: a nil *Store is a no-op.
func (s *Store) RunStart(steerable bool, nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		// A queued burst continues the same stretch; s.state is read before
		// settleLocked recomputes it.
		if s.state != StateQueued {
			s.busySince = nowMs
		}
		s.run = true
		s.starting = true
		s.steer = steerable
		s.thinking = false
		s.failed = false
		s.waitReason = ""
		s.open = map[string]toolOpen{}
	})
}

// SessionStarting records that the session itself is starting. memory selects
// StateLoadingMemory; other startup work resolves to StateStarting. It clears
// the run fields and any stale waiting reason. Nil-safe.
func (s *Store) SessionStarting(memory bool, nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		s.launching = true
		s.loadingMemory = memory
		s.run = false
		s.starting = false
		s.steer = false
		s.thinking = false
		s.open = map[string]toolOpen{}
		s.waitReason = ""
	})
}

// SessionStarted ends the session's start, whether it started or not: the
// surface that asked says which. Nil-safe.
func (s *Store) SessionStarted(nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		s.launching = false
		s.loadingMemory = false
	})
}

// RunModel reports that the run reached its first model call, ending the
// starting state. Thinking and ToolOpen also end it, so a path that skips this
// call still leaves Starting.
func (s *Store) RunModel(nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() { s.starting = false })
}

// Thinking records that reasoning deltas are arriving in the current step.
func (s *Store) Thinking(nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		s.thinking = true
		s.starting = false
	})
}

// ToolOpen records a tool call in flight. Several calls can be open at once;
// the earliest by start time is the one State names.
func (s *Store) ToolOpen(callID, tool string, nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		if s.open == nil {
			s.open = map[string]toolOpen{}
		}
		s.open[callID] = toolOpen{tool: tool, startMs: nowMs}
		s.thinking = false
		s.starting = false
	})
}

// ToolClose records a tool call finished. The last close returns the run to
// waiting-for-model; a close with calls still open hands the name and Since to
// the next earliest call.
func (s *Store) ToolClose(callID string, nowMs int64) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		delete(s.open, callID)
		s.thinking = false
	})
}

// RunEnd closes a turn. failed records that the turn ended in error, so the
// state resolves to Failed until the next RunStart; a clean end resolves to
// Idle (or Queued when input is waiting). CanSteer always drops. BusySince
// stays set: a queued burst continues the same stretch.
func (s *Store) RunEnd(nowMs int64, failed bool) {
	if s == nil {
		return
	}
	s.mutate(nowMs, func() {
		s.run = false
		s.starting = false
		s.steer = false
		s.thinking = false
		s.open = map[string]toolOpen{}
		s.failed = failed
		s.waitReason = ""
	})
}

// SetWaiting records why the run is blocked on a person ("approval" or
// "login"), or clears it with "". Callers should clear it on every exit path.
func (s *Store) SetWaiting(reason string) {
	if s == nil {
		return
	}
	s.mutateNow(func() { s.waitReason = reason })
}

// SetQueued records how much input is waiting for the next turn.
func (s *Store) SetQueued(n int) {
	if s == nil {
		return
	}
	s.mutateNow(func() { s.queued = n })
}

// SetPendingUpload records that an upload link this session minted has not
// produced a file yet (true), or that it has, or was abandoned (false).
func (s *Store) SetPendingUpload(pending bool) {
	if s == nil {
		return
	}
	s.mutateNow(func() { s.pendingUpload = pending })
}

// Snapshot returns the resolved value as a value copy under the lock.
func (s *Store) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{State: StateIdle}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recomputeLocked()
}

// WaitingOnPerson reports whether the run is blocked on a person (an approval
// or an interactive login). A tool call's budget pauses while this is true, so
// a wait on a person has no timeout of its own. Nil-safe.
func (s *Store) WaitingOnPerson() bool {
	return s.Snapshot().State == StateWaitingUser
}

// mutateNow applies fn and stamps with the store's own clock, read under the
// lock so a concurrent SetClock cannot race it. Used by the overlay setters
// (SetWaiting, SetQueued, SetPendingUpload), which have no timestamp of their
// own to stamp.
func (s *Store) mutateNow(fn func()) {
	s.mu.Lock()
	nowMs := s.nowMs()
	s.mu.Unlock()
	s.mutate(nowMs, fn)
}

// mutate applies fn under the lock, resolves, unlocks, and publishes only when
// the resolved value differs from the last one published. nowMs stamps Since
// when the state changed; the turn setters pass their own timestamp (a tool's
// start, say), so Since reflects when the work began, not when it was recorded.
func (s *Store) mutate(nowMs int64, fn func()) {
	s.mu.Lock()
	fn()
	snap := s.settleLocked(nowMs)
	changed := !s.published || snap != s.lastPublished
	if changed {
		s.lastPublished = snap
		s.published = true
	}
	sid, pub := s.sessionID, s.publish
	s.mu.Unlock()
	if changed && pub != nil {
		_ = pub(sid, TypeActivity, snap)
	}
}

// settleLocked resolves and stamps Since when the state changed. Caller holds
// the lock.
func (s *Store) settleLocked(nowMs int64) Snapshot {
	snap := s.recomputeLocked()
	if snap.State != s.state {
		s.state = snap.State
		s.since = nowMs
		snap = s.recomputeLocked()
	}
	return snap
}

// recomputeLocked resolves the fields, highest precedence first, without
// mutating anything. Queued and a pending upload are orthogonal: they ride every
// state and become the state itself only when nothing else is happening, with a
// failed turn outranking an owed file. Caller holds the lock.
func (s *Store) recomputeLocked() Snapshot {
	snap := Snapshot{
		Queued:        s.queued,
		CanSteer:      s.run && s.steer,
		PendingUpload: s.pendingUpload,
	}
	// Only a turn in flight carries the work clock, including its wait on a
	// person, so a later total spans that wait.
	if s.run {
		snap.BusySince = s.busySince
	}
	switch {
	case s.waitReason != "":
		// The run is blocked on a person. CanSteer stays honest: the run is
		// still in flight and a message would still steer it.
		snap.State = StateWaitingUser
		snap.WaitReason = s.waitReason
		snap.Since = s.since
	case s.run:
		if len(s.open) > 0 {
			tool, start := s.earliestOpenLocked()
			snap.State = StateTool
			snap.Tool = tool
			snap.OpenTools = len(s.open)
			snap.Since = start
			return snap
		}
		switch {
		case s.thinking:
			snap.State = StateThinking
		case s.starting:
			snap.State = StateStarting
		default:
			snap.State = StateWaiting
		}
		snap.Since = s.since
	case s.launching:
		snap.State = StateStarting
		if s.loadingMemory {
			snap.State = StateLoadingMemory
		}
		snap.Since = s.since
	case s.queued > 0:
		snap.State = StateQueued
		snap.Since = s.since
	case s.failed:
		// A turn that failed is the more urgent truth, even while a file is
		// still owed: the person needs to know the work stopped.
		snap.State = StateFailed
		snap.Since = s.since
	case s.pendingUpload:
		snap.State = StateWaitingFile
		snap.Since = s.since
	default:
		snap.State = StateIdle
		snap.Since = s.since
	}
	return snap
}

// earliestOpenLocked names the earliest still-open call: smallest start time,
// ties broken by tool name then call ID so the choice is deterministic rather
// than arrival-order dependent. Caller holds the lock.
func (s *Store) earliestOpenLocked() (string, int64) {
	bestID := ""
	best := toolOpen{}
	for id, o := range s.open {
		if bestID == "" || less(o, best) || (equal(o, best) && id < bestID) {
			bestID, best = id, o
		}
	}
	return best.tool, best.startMs
}

// less orders two open calls by start time, then tool name.
func less(a, b toolOpen) bool {
	if a.startMs != b.startMs {
		return a.startMs < b.startMs
	}
	return a.tool < b.tool
}

// equal reports two open calls equal on the same keys less compares.
func equal(a, b toolOpen) bool { return a.startMs == b.startMs && a.tool == b.tool }

// Label renders the state token for a surface. Use LabelWithQueue to append
// the queue suffix; the Queued state renders as its count.
//
// The tool state reads "waiting for tool call" whatever tool is running.
// Snapshot.Tool is still recorded for a surface that wants to name it.
func Label(snap Snapshot) string {
	switch snap.State {
	case StateTool:
		return "waiting for tool call"
	case StateStarting:
		return "starting"
	case StateLoadingMemory:
		return "loading memory"
	case StateWaitingUser:
		return "waiting for you"
	case StateWaitingFile:
		return "waiting for your file"
	case StateWaiting:
		return "waiting for model"
	case StateThinking:
		return "thinking"
	case StateQueued:
		if snap.Queued > 0 {
			return fmt.Sprintf("%d queued", snap.Queued)
		}
		return "queued"
	case StateFailed:
		return "failed"
	default:
		return "no turn"
	}
}

// LabelWithQueue renders Label plus the queue suffix for a state that is not
// StateQueued. Callers that render the count separately use this so the suffix
// is not added twice.
func LabelWithQueue(snap Snapshot) string {
	base := Label(snap)
	if snap.State == StateQueued || snap.Queued == 0 {
		return base
	}
	return fmt.Sprintf("%s · %d queued", base, snap.Queued)
}

// Line renders the live status line a surface shows while work is happening:
// the queued-aware label plus the time spent in the current state, in brackets
// ("waiting for tool call [35s]"). Surfaces that refresh on a cadence re-render
// it so the bracket ticks; the state machine does not push on a timer, so an
// idle store publishes nothing.
//
// States that time nothing (idle, waiting on a person, queued, failed) and a
// stamp in the future render the bare label.
func Line(snap Snapshot, nowMs int64) string {
	base := LabelWithQueue(snap)
	if elapsed := Elapsed(snap, nowMs); elapsed != "" {
		return fmt.Sprintf("%s [%s]", base, elapsed)
	}
	return base
}

// NeedsUser reports whether the snapshot is a state where a person is expected
// to act: the run is blocked on approval or login. This is one of the two
// moments a surface may alert (the other is the turn being done); every other
// status update is silent.
func NeedsUser(snap Snapshot) bool {
	return snap.State == StateWaitingUser
}

// Elapsed renders how long the current state has lasted, for the states that
// time work. Empty for Idle, Queued, WaitingUser, and Failed, and for a
// stamp in the future (clock skew degrades to empty rather than a wrong "in 3
// minutes").
func Elapsed(snap Snapshot, nowMs int64) string {
	return durSince(snap.State, snap.Since, nowMs)
}

// Worked renders how long the current stretch of work has lasted: since the
// turn that opened it, across state changes and a queued turn boundary.
func Worked(snap Snapshot, nowMs int64) string {
	return durSince(snap.State, snap.BusySince, nowMs)
}

// durSince renders a stamp to now, for the states that time work. Empty for
// the other states and for a stamp in the future.
func durSince(state State, startMs, nowMs int64) string {
	switch state {
	case StateStarting, StateLoadingMemory, StateWaiting, StateThinking, StateTool:
	default:
		return ""
	}
	if startMs <= 0 || startMs > nowMs {
		return ""
	}
	return FmtDur(nowMs - startMs)
}

// workTotalMinGapMs keeps the total from restating the bracket.
const workTotalMinGapMs = 10_000

// LineWithWork renders Line plus the time worked, when it differs from the
// bracket: "waiting for model [12s] of 3m04s". The bracket answers how long
// this state has lasted, the total how long the turn has run.
func LineWithWork(snap Snapshot, nowMs int64) string {
	line := Line(snap, nowMs)
	total := Worked(snap, nowMs)
	if total == "" || snap.Since-snap.BusySince < workTotalMinGapMs {
		return line
	}
	return line + " of " + total
}

// FmtDur renders a millisecond duration as "0s", "6s", or "1m04s".
func FmtDur(ms int64) string {
	if ms < 1000 {
		return "0s"
	}
	d := ms / 1000
	if d < 60 {
		return fmt.Sprintf("%ds", d)
	}
	return fmt.Sprintf("%dm%02ds", d/60, d%60)
}
