package token

import (
	"errors"
)

// Sentinel errors for token mint and verify. Distinct values so the
// HTTP layer maps each to the right status without string matching:
// ErrWrongBinding and ErrExpired are client-visible 401/403 material,
// ErrMalformed likewise; a rand failure from Mint is infrastructure and
// surfaces as the raw error, not a sentinel.
var (
	// ErrEmptyToken: the request carried no token at all.
	ErrEmptyToken = errors.New("widget token: empty")

	// ErrMalformed: the token is not decodable base64url or not a valid
	// encoded token structure.
	ErrMalformed = errors.New("widget token: malformed")

	// ErrWrongBinding: the token decodes but was minted for a different
	// (widgetID, sessionID) pair. This is the IDOR/anti-replay outcome.
	ErrWrongBinding = errors.New("widget token: wrong binding")

	// ErrExpired: the token's binding matched but its TTL has passed.
	ErrExpired = errors.New("widget token: expired")

	// ErrEmptyClaims: a mint or verify call omitted widgetID or sessionID.
	// A programming error rather than a client condition.
	ErrEmptyClaims = errors.New("widget token: empty widget or session id")
)
