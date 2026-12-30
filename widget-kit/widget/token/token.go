// Package token implements the widget binding token and widget ID
// primitives, the action envelope rules, and the pure idempotency
// semantics for a widget.
//
// Why this package (and not the action package): the binding token is
// the security primitive that every other rule here depends on. Envelope
// validation ends with "token must verify against (widgetID, sessionID)",
// so the envelope belongs beside the token, in the package that owns
// token mint and verify. Widget IDs are minted by the same 128-bit
// random + base64url discipline and are the other half of the token
// binding, so they live here too.
//
// Contracts the HTTP layer must preserve: the token travels in the
// X-Widget-Token header, never a form field; it reaches the page only
// in the URL fragment, never the query string. No token value is ever
// logged; this package emits no log calls at all.
package token

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"time"
)

// TokenHeader is the request header that carries the binding token on a
// submit. Constant so the server and the kit pin the same name.
//
//nolint:gosec // HTTP header name, not a credential
const TokenHeader = "X-Widget-Token"

// WidgetIDLen is the raw byte width of a widget ID: 128 bits, the
// unguessability bound.
const WidgetIDLen = 16

// TokenLen is the raw byte width of a binding token: 128 bits.
const TokenLen = 16

// DefaultTTL is the default binding-token lifetime: 24 hours. A token
// outlives its widget only up to this bound; the store's session-scoped wipe
// on session close ends it earlier in practice.
const DefaultTTL = 24 * time.Hour

// EncodedLen is the base64url (unpadded) length of a 128-bit value. It
// is the ceil(128/6) = 22-char unguessable ID shape the format pins:
// URL-safe.
const EncodedLen = 22

// b64url is unpadded base64url: URL-safe for path segments and headers,
// and no padding so IDs are exactly 22 characters.
var b64url = base64.RawURLEncoding

// WidgetID returns a fresh 128-bit widget ID: base64url, exactly 22
// characters (EncodedLen), suitable for /w/<id> paths.
// 128 bits of crypto/rand is the IDOR bound: enumeration
// finds nothing.
func WidgetID() (string, error) {
	return randomEncoded(WidgetIDLen)
}

// randomEncoded fills a raw buffer from crypto/rand and base64url-encodes
// it unpadded. Any rand failure surfaces as an error; a mint never
// silently returns a weak or empty value.
func randomEncoded(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return b64url.EncodeToString(raw), nil
}

// Issuer mints and verifies binding tokens. Explicit deps, no globals:
// the caller constructs one per widget service and injects the TTL and
// the clock.
type Issuer struct {
	// TTL bounds a token's validity from its mint time. Zero or negative
	// falls back to DefaultTTL so a misconfigured service fails safe
	// (short default) rather than minting immortal tokens.
	TTL time.Duration

	// Now returns the current time. Injected so tests pin exact instants;
	// nil falls back to time.Now, keeping prod wiring one line.
	Now func() time.Time
}

// NewIssuer returns an Issuer with the given TTL and wall clock. It is
// the construction path for callers that have not built a custom clock;
// tests construct Issuer literals directly to inject fixed times.
func NewIssuer(ttl time.Duration) *Issuer {
	return &Issuer{TTL: ttl, Now: time.Now}
}

// now resolves the injected clock, defaulting to time.Now.
func (iss *Issuer) now() time.Time {
	if iss.Now == nil {
		return time.Now()
	}
	return iss.Now()
}

// ttl resolves the configured TTL, defaulting to DefaultTTL.
func (iss *Issuer) ttl() time.Duration {
	if iss.TTL <= 0 {
		return DefaultTTL
	}
	return iss.TTL
}

// Mint creates a fresh binding token bound to (widgetID, sessionID) and
// TTL-bounded from the issuer's clock at mint time.
//
// The token carries its binding and TTL internally, so verification
// needs no server-side token state: mint and verify are pure functions
// of the token value plus the claim (widgetID, sessionID, now). The
// returned token is opaque to every caller; nothing may parse it,
// truncate it, or log it.
func (iss *Issuer) Mint(widgetID, sessionID string) (string, error) {
	return iss.MintAt(widgetID, sessionID, iss.now())
}

// MintAt is Mint with an explicit mint time so tests pin exact TTL
// boundaries without a real clock.
func (iss *Issuer) MintAt(widgetID, sessionID string, at time.Time) (string, error) {
	if widgetID == "" || sessionID == "" {
		return "", ErrEmptyClaims
	}
	raw, err := randomEncoded(TokenLen)
	if err != nil {
		return "", err
	}
	tok := token{
		Nonce:     raw,
		WidgetID:  widgetID,
		SessionID: sessionID,
		ExpiresAt: at.Add(iss.ttl()).Unix(),
	}
	return b64url.EncodeToString(tok.marshal()), nil
}

// Verify checks a token against the expected (widgetID, sessionID)
// binding at the given time. It returns nil only when the token parses,
// both claims match exactly, and the token has not expired. Every other
// outcome returns a distinct error so callers (and the HTTP layer above)
// can map failures to the right status without guessing.
func (iss *Issuer) Verify(tok, widgetID, sessionID string, at time.Time) error {
	if tok == "" {
		return ErrEmptyToken
	}
	if widgetID == "" || sessionID == "" {
		return ErrEmptyClaims
	}
	decoded, err := b64url.DecodeString(tok)
	if err != nil {
		return ErrMalformed
	}
	t, err := unmarshal(decoded)
	if err != nil {
		return ErrMalformed
	}
	// Constant-time claim comparison. The claims are identifiers rather
	// than secrets, so a timing leak would be harmless, but the compare
	// is cheap and keeps the verify path uniform.
	if subtle.ConstantTimeCompare([]byte(t.WidgetID), []byte(widgetID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(t.SessionID), []byte(sessionID)) != 1 {
		return ErrWrongBinding
	}
	if at.After(time.Unix(t.ExpiresAt, 0)) {
		return ErrExpired
	}
	return nil
}
