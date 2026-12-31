// Package fileshare serves a file over a tailnet link instead of the chat
// surface.
//
// The capability is a self-contained ticket, v1.<payload>.<HMAC-SHA256>, naming
// the direction, session, path and expiry. The key is random bytes minted at
// process start, so a ticket cannot outlive the process: no table, no
// migration, no sweep. It still needs a login allowlist in front of the
// listener, so a forwarded link is readable only by whoever that allowlist
// admits.
//
// The package is pure. Reading a session's file and storing an upload go
// through the HandlerDeps seams, so nothing here knows about containers, the
// sandbox, or the tool layer.
package fileshare

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TicketPrefix versions the ticket format, so a format change invalidates every
// outstanding link.
const TicketPrefix = "v1"

// Direction says which way a ticket moves bytes.
type Direction string

const (
	// DirGet authorizes a download: GET /f/<ticket>.
	DirGet Direction = "get"
	// DirPut authorizes an upload: GET/POST /u/<ticket>.
	DirPut Direction = "put"
)

var (
	// ErrMalformed: the ticket is not v1.<payload>.<sig> with a decodable payload.
	ErrMalformed = errors.New("fileshare: malformed ticket")
	// ErrBadSignature: the ticket was not minted by this process.
	ErrBadSignature = errors.New("fileshare: bad ticket signature")
	// ErrExpired: the ticket's expiry has passed.
	ErrExpired = errors.New("fileshare: ticket expired")
	// ErrWrongDirection: the ticket is valid but for the other route.
	ErrWrongDirection = errors.New("fileshare: ticket is for the other direction")
)

// Claims is a ticket's payload. Single-letter JSON names keep the link short.
type Claims struct {
	Dir       Direction `json:"d"`
	SessionID string    `json:"s"`
	// Path is the absolute path: the file to serve, or the directory an upload
	// lands in. Already resolved when the ticket is minted.
	Path string `json:"p"`
	// Name is the file's base name. Authoritative: the URL segment is
	// decorative, so an edited link still downloads the right name.
	Name string `json:"n"`
	// Expiry is the Unix second the ticket stops working.
	Expiry int64 `json:"e"`
}

// Issuer mints and verifies tickets with one process-scoped key.
type Issuer struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

// DefaultTTL is how long a link works. Short by design: a link posted in a
// channel is a capability anyone in that channel can forward.
const DefaultTTL = time.Hour

// NewIssuer builds an issuer over key. A short key returns nil, so the caller
// disables the feature. ttl <= 0 means DefaultTTL.
func NewIssuer(key []byte, ttl time.Duration) *Issuer {
	if len(key) < 16 {
		return nil
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	k := make([]byte, len(key))
	copy(k, key)
	return &Issuer{key: k, ttl: ttl, now: time.Now}
}

// NewRandomIssuer builds an issuer with a fresh random key. The key lives only
// in memory, so a ticket dies with the process.
func NewRandomIssuer(ttl time.Duration) (*Issuer, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("fileshare: generating ticket key: %w", err)
	}
	iss := NewIssuer(key, ttl)
	if iss == nil {
		return nil, errors.New("fileshare: ticket key too short")
	}
	return iss, nil
}

// TTL is the ticket lifetime this issuer mints.
func (i *Issuer) TTL() time.Duration {
	if i == nil {
		return 0
	}
	return i.ttl
}

// Mint returns a ticket for c, expiring one TTL from now. SessionID, Path and
// Name are required.
func (i *Issuer) Mint(c Claims) (string, error) {
	if i == nil {
		return "", errors.New("fileshare: no ticket issuer")
	}
	return i.MintExpiring(c, i.now().Add(i.ttl))
}

// MintExpiring returns a ticket expiring at exp. Used to mint an expired link in
// tests.
func (i *Issuer) MintExpiring(c Claims, exp time.Time) (string, error) {
	if i == nil {
		return "", errors.New("fileshare: no ticket issuer")
	}
	if c.Dir != DirGet && c.Dir != DirPut {
		return "", fmt.Errorf("fileshare: invalid direction %q", c.Dir)
	}
	if c.SessionID == "" || c.Path == "" || c.Name == "" {
		return "", errors.New("fileshare: session, path and name are required")
	}
	c.Expiry = exp.Unix()
	payload, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("fileshare: encoding ticket: %w", err)
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	return TicketPrefix + "." + enc + "." + i.sign(enc), nil
}

// Verify checks the signature and expiry and returns the claims. Session and
// direction are the caller's job: it knows which route it serves.
func (i *Issuer) Verify(tok string) (Claims, error) {
	if i == nil {
		return Claims{}, errors.New("fileshare: no ticket issuer")
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != TicketPrefix {
		return Claims{}, ErrMalformed
	}
	enc, sig := parts[1], parts[2]
	if enc == "" || sig == "" {
		return Claims{}, ErrMalformed
	}
	if !hmac.Equal([]byte(sig), []byte(i.sign(enc))) {
		return Claims{}, ErrBadSignature
	}
	payload, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return Claims{}, ErrMalformed
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return Claims{}, ErrMalformed
	}
	if c.Dir != DirGet && c.Dir != DirPut {
		return Claims{}, ErrMalformed
	}
	if c.SessionID == "" || c.Path == "" || c.Name == "" || c.Expiry == 0 {
		return Claims{}, ErrMalformed
	}
	if i.now().Unix() >= c.Expiry {
		return Claims{}, ErrExpired
	}
	return c, nil
}

// sign returns the base64url HMAC of an encoded payload.
func (i *Issuer) sign(encodedPayload string) string {
	mac := hmac.New(sha256.New, i.key)
	mac.Write([]byte(encodedPayload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
