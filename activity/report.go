package activity

import "fmt"

// Report is a surface-neutral rendering of a session's state in the
// program-status vocabulary (OSC 7501, "Program Status Protocol"): whether the
// program is working, cannot continue without a person, or has a result nobody
// has looked at yet, and one line saying why.
type Report struct {
	State   ReportState
	Kind    BlockedKind // set only with StateBlocked
	Message string      // one line; empty when there is nothing to say
}

// ReportState is one state of the program-status protocol. The values are the
// protocol's own strings so the terminal encoder is a copy, not a translation.
type ReportState string

const (
	ReportIdle    ReportState = "idle"    // at rest, waiting for the next instruction
	ReportWorking ReportState = "working" // running
	ReportBlocked ReportState = "blocked" // cannot continue until a person acts
	ReportDone    ReportState = "done"    // finished, result not yet read
	ReportError   ReportState = "error"   // failed and stopped
)

// BlockedKind says what a blocked program waits for (protocol `kind`).
type BlockedKind string

const (
	BlockedPermission BlockedKind = "permission" // approval to do something
	BlockedQuestion   BlockedKind = "question"   // a person must answer
	BlockedAuth       BlockedKind = "auth"       // a login or credential
)

// ReportOfSnapshot maps the live activity state to a report. A turn in flight
// is working; a wait on a person is blocked with the recorded reason; a failed
// turn is error; input waiting with nothing running is
// working with its count, because the work the person asked for has not
// started. Anything else is idle.
//
// The message stays generic on purpose: the state is what a surface needs to
// decorate a tab or a title, and prompts, tool arguments, and output stay off
// this path (they belong on the surface that already shows them).
func ReportOfSnapshot(snap Snapshot) Report {
	switch snap.State {
	case StateWaitingUser:
		kind := BlockedQuestion
		message := "needs your input"
		switch snap.WaitReason {
		case WaitApproval:
			kind = BlockedPermission
			message = "approval needed"
		case WaitLogin:
			kind = BlockedAuth
			message = "login needed"
		}
		return Report{State: ReportBlocked, Kind: kind, Message: message}
	case StateWaitingFile:
		// The session is not blocked: nothing is running, and a file the person
		// said they would send is still owed. A surface that decorates a tab
		// reads it as waiting on a person, without alerting a second time.
		return Report{State: ReportBlocked, Kind: BlockedQuestion, Message: "a file is expected"}
	case StateStarting, StateLoadingMemory, StateWaiting, StateThinking, StateTool:
		return Report{State: ReportWorking}
	case StateQueued:
		if snap.Queued > 0 {
			return Report{State: ReportWorking, Message: fmt.Sprintf("%d queued", snap.Queued)}
		}
		return Report{State: ReportWorking}
	case StateFailed:
		return Report{State: ReportError, Message: "last turn failed"}
	default:
		return Report{State: ReportIdle}
	}
}

// ReportForTurnEnd is the report a finished turn produces, which the live
// snapshot cannot say: a clean run leaves the state idle, but the person has
// not seen the answer yet, so the protocol asks for done. Input still waiting
// keeps the session working instead, since more will be produced.
func ReportForTurnEnd(failed bool, queued int) Report {
	if failed {
		return Report{State: ReportError}
	}
	if queued > 0 {
		return Report{State: ReportWorking, Message: fmt.Sprintf("%d queued", queued)}
	}
	return Report{State: ReportDone}
}

// TurnFailed is a turn's verdict for a surface: it stopped on an error it did not
// recover from. A cancelled turn ends with an error too, but the person stopped
// it, so it is not a failure.
func TurnFailed(err error, cancelled bool) bool {
	return err != nil && !cancelled
}

// ShouldNotify decides whether a surface may alert a person that a turn ended.
// One rule, every surface: a turn that ends with queued input left is the
// middle of a burst the person already started, so its completion stays quiet;
// only the turn that finishes the burst pings.
//
// It decides the burst half only. A turn that ran a prompt the person queued
// behind an earlier one is silent whatever the queue holds, because that person
// wrote it before reading the reply in between and may be away: each surface
// reads whether the turn was queued beside this call.
func ShouldNotify(pending int) bool {
	return pending <= 0
}
