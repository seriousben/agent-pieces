package token

import (
	"errors"
	"strings"
	"time"
)

// Action is the submitted payload for POST /w/<id>/action:
// the envelope the widget kit hands back and the server validates
// before dispatching re-entry.
//
// field validation is deliberately out of scope here: the spec package owns
// the typed spec and its validator, so this package treats fields as an opaque
// map[string]any. The caller owns how the payload is summarized into the
// synthetic re-entry prompt.
type Action struct {
	// WidgetID names the widget. It must equal the <id> in the URL path;
	// a mismatch is a client error, not a silent redirect.
	WidgetID string `json:"widgetID"`

	// SubmitID is the client-minted idempotency key: an opaque string the
	// kit mints at load and reuses across retries of the same submit.
	// Required, <=128 characters, any non-empty content (the kit mints
	// base64url; the value is never interpreted here).
	SubmitID string `json:"submitID"`

	// Fields carries the submitted values. Opaque here; the spec validator
	// rejects unknown fields against the stored spec before dispatch.
	Fields map[string]any `json:"fields"`

	// SubmittedAt is when the client composed the submit. Advisory: the
	// server stamps its own receipt time for idempotency records, so a
	// skewed client clock cannot shift dedupe windows.
	SubmittedAt time.Time `json:"submittedAt"`
}

// MaxSubmitIDLen is the submitID length bound: 128 characters.
const MaxSubmitIDLen = 128

// Envelope errors. Distinct values so the server maps each to the right status:
// ErrWidgetIDMismatch → 400 (or 403), ErrSubmitIDRequired →
// 400, ErrTokenRequired/verify outcomes → 401/403.
var (
	// ErrWidgetIDMismatch: the payload widgetID does not equal the URL
	// path's <id>.
	ErrWidgetIDMismatch = errors.New("widget action: widgetID does not match URL path")

	// ErrSubmitIDRequired: submitID is empty or only whitespace.
	ErrSubmitIDRequired = errors.New("widget action: submitID required")

	// ErrSubmitIDTooLong: submitID exceeds MaxSubmitIDLen.
	ErrSubmitIDTooLong = errors.New("widget action: submitID exceeds 128 characters")

	// ErrTokenRequired: no X-Widget-Token header on the request.
	ErrTokenRequired = errors.New("widget action: missing token header")
)

// ValidateSubmitID enforces the submitID rules: required (non-empty
// after trimming surrounding whitespace), <=128 characters. It returns
// the trimmed value, which is the canonical form used for idempotency
// dedupe so "abc" and " abc " cannot bypass the dedupe window.
func ValidateSubmitID(submitID string) (string, error) {
	trimmed := strings.TrimSpace(submitID)
	if trimmed == "" {
		return "", ErrSubmitIDRequired
	}
	if len(trimmed) > MaxSubmitIDLen {
		return "", ErrSubmitIDTooLong
	}
	return trimmed, nil
}

// ValidateAction enforces the envelope rules that do not involve the
// token: the payload's widgetID must equal the URL path's <id> and the
// submitID must satisfy the idempotency-key rules. Token verification is
// a separate step (ValidateToken) because the token rides in a header,
// not in this payload.
func ValidateAction(a Action, urlWidgetID string) error {
	if a.WidgetID != urlWidgetID {
		return ErrWidgetIDMismatch
	}
	_, err := ValidateSubmitID(a.SubmitID)
	return err
}

// ValidateToken enforces the token rules for a submit: the header value
// must be present and must verify against (urlWidgetID, sessionID) at
// the issuer's clock.
func (iss *Issuer) ValidateToken(tok, urlWidgetID, sessionID string) error {
	if tok == "" {
		return ErrTokenRequired
	}
	return iss.Verify(tok, urlWidgetID, sessionID, iss.now())
}
