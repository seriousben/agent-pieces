package wif

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// DefaultSTSEndpoint is Google's Security Token Service token exchange.
const DefaultSTSEndpoint = "https://sts.googleapis.com/v1/token"

const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// Config is one workload identity provider and the signing key that proves the
// subject.
type Config struct {
	ProjectNumber string
	PoolID        string
	ProviderID    string
	Issuer        string
	Subject       string
	Key           *ecdsa.PrivateKey

	// Endpoint and HTTPClient are seams for tests; production keeps the
	// defaults.
	Endpoint   string
	HTTPClient *http.Client
	// Now is the clock seam; production keeps time.Now.
	Now func() time.Time
}

// Audience is the provider resource name the JWT audience and the STS request
// both carry.
func (c *Config) Audience() (string, error) {
	return Audience(c.ProjectNumber, c.PoolID, c.ProviderID)
}

func (c *Config) endpoint() string {
	if c.Endpoint != "" {
		return c.Endpoint
	}
	return DefaultSTSEndpoint
}

func (c *Config) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// ExchangeError is a token exchange STS answered with a status other than 200.
// It carries the status and the OAuth error STS named, so a caller can tell a
// refused identity from an outage or a rate limit. It never
// carries the subject token or the answer's body.
type ExchangeError struct {
	StatusCode  int
	Code        string // OAuth error code, empty when the answer had none
	Description string // error_description, empty when the answer had none
}

func (e *ExchangeError) Error() string {
	msg := fmt.Sprintf("token exchange answered %d", e.StatusCode)
	if e.Code != "" {
		msg += ": " + e.Code
	}
	if e.Description != "" {
		msg += ": " + e.Description
	}
	return msg
}

// Exchange mints the ES256 subject token and trades it at STS for a short-lived
// Google access token. An STS answer other than 200 is an *ExchangeError. The
// subject token never appears in an error.
func (c *Config) Exchange(ctx context.Context) (string, time.Time, error) {
	audience, err := c.Audience()
	if err != nil {
		return "", time.Time{}, err
	}
	if c.Issuer == "" || c.Subject == "" {
		return "", time.Time{}, errors.New("workload identity needs an issuer and a subject")
	}
	now := c.now()
	subjectToken, err := SignJWT(c.Key, c.Issuer, audience, c.Subject, now)
	if err != nil {
		return "", time.Time{}, err
	}
	//nolint:gosec // G101: these are OAuth token-exchange type strings, not credentials
	body, err := json.Marshal(struct {
		GrantType          string `json:"grantType"`
		Audience           string `json:"audience"`
		Scope              string `json:"scope"`
		RequestedTokenType string `json:"requestedTokenType"`
		SubjectTokenType   string `json:"subjectTokenType"`
		SubjectToken       string `json:"subjectToken"`
	}{
		GrantType:          "urn:ietf:params:oauth:grant-type:token-exchange",
		Audience:           audience,
		Scope:              cloudPlatformScope,
		RequestedTokenType: "urn:ietf:params:oauth:token-type:access_token",
		SubjectTokenType:   "urn:ietf:params:oauth:token-type:jwt",
		SubjectToken:       subjectToken,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("encoding the token exchange: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("building the token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("token exchange request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("reading the token exchange answer: %w", err)
	}
	var answer struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(payload, &answer); err != nil {
		if resp.StatusCode != http.StatusOK {
			return "", time.Time{}, &ExchangeError{StatusCode: resp.StatusCode}
		}
		return "", time.Time{}, fmt.Errorf("decoding the token exchange answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, &ExchangeError{
			StatusCode:  resp.StatusCode,
			Code:        answer.Error,
			Description: answer.ErrorDescription,
		}
	}
	if answer.AccessToken == "" {
		return "", time.Time{}, errors.New("the token exchange answer has no access token")
	}
	expiresIn := time.Duration(answer.ExpiresIn) * time.Second
	if expiresIn <= 0 {
		expiresIn = time.Hour
	}
	return answer.AccessToken, now.Add(expiresIn), nil
}

// TokenSource returns an oauth2.TokenSource that caches the access token and
// refreshes it two minutes before expiry.
func (c *Config) TokenSource() oauth2.TokenSource {
	return &tokenSource{cfg: c}
}

type tokenSource struct {
	cfg *Config
	mu  sync.Mutex
	tok *oauth2.Token
}

// Token implements oauth2.TokenSource.
func (t *tokenSource) Token() (*oauth2.Token, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.cfg.now()
	if t.tok != nil && now.Before(t.tok.Expiry.Add(-2*time.Minute)) {
		return t.tok, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	access, expiry, err := t.cfg.Exchange(ctx)
	if err != nil {
		return nil, err
	}
	t.tok = &oauth2.Token{
		AccessToken: access,
		TokenType:   "Bearer",
		Expiry:      expiry,
	}
	return t.tok, nil
}
