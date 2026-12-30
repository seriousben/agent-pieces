package token

import (
	"encoding/json"
	"errors"
)

// token is the internal token structure. It is encoded to the caller as
// opaque base64url of its compact JSON form. JSON (not a hand-packed
// binary layout) keeps the format stable across Go versions; the token
// is only 16 bytes of entropy plus claims, so the size cost is nil.
type token struct {
	Nonce     string `json:"n"` // 128-bit random, base64url of TokenLen raw bytes
	WidgetID  string `json:"w"` // binding claim
	SessionID string `json:"s"` // binding claim
	ExpiresAt int64  `json:"e"` // Unix seconds, mint + TTL
}

// marshal encodes the token to its compact JSON byte form.
func (t token) marshal() []byte {
	// json.Marshal of a fixed struct of strings and an int64 cannot fail;
	// if it somehow did we would rather panic here than mint a token with
	// silently dropped claims. Guarded by the exhaustive struct above.
	b, err := json.Marshal(t)
	if err != nil {
		panic("widget token: encode: " + err.Error())
	}
	return b
}

// unmarshal decodes a token from its compact JSON byte form and requires
// every claim to be present.
func unmarshal(b []byte) (token, error) {
	var t token
	if err := json.Unmarshal(b, &t); err != nil {
		return token{}, err
	}
	if t.Nonce == "" || t.WidgetID == "" || t.SessionID == "" || t.ExpiresAt == 0 {
		return token{}, errIncompleteToken
	}
	return t, nil
}

var errIncompleteToken = errors.New("widget token: encoded form missing claims")
