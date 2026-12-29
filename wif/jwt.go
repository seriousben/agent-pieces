package wif

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// Audience formats the workload identity provider resource name the STS token
// exchange expects: //iam.googleapis.com/projects/<number>/locations/global/
// workloadIdentityPools/<pool>/providers/<provider>.
func Audience(projectNumber, poolID, providerID string) (string, error) {
	if projectNumber == "" || poolID == "" || providerID == "" {
		return "", errors.New("workload identity audience needs a project number, pool id, and provider id")
	}
	return fmt.Sprintf("//iam.googleapis.com/projects/%s/locations/global/workloadIdentityPools/%s/providers/%s",
		projectNumber, poolID, providerID), nil
}

// ParseKeyPEM reads an ES256 (ECDSA P-256) private key from PKCS#8 or SEC 1
// PEM.
func ParseKeyPEM(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("signing key: no PEM block found")
	}
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return p256Key(parsed)
	}
	if parsed, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return p256Key(parsed)
	}
	return nil, errors.New("signing key: not an EC private key")
}

func p256Key(parsed any) (*ecdsa.PrivateKey, error) {
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("signing key: not an EC private key")
	}
	if key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("signing key: curve %s is not P-256 (ES256)", key.Curve.Params().Name)
	}
	return key, nil
}

func MarshalKeyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encoding the signing key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// GenerateKey makes a new P-256 key.
func GenerateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// KeyID is the JWK thumbprint (RFC 7638) of the public key, so the JWT header
// and the JWKS entry agree without a stored kid.
func KeyID(pub *ecdsa.PublicKey) (string, error) {
	x, y, err := keyCoords(pub)
	if err != nil {
		return "", err
	}
	thumbprint := fmt.Sprintf(`{"crv":"P-256","kty":"EC","x":%q,"y":%q}`, x, y)
	sum := sha256.Sum256([]byte(thumbprint))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// keyCoords returns the base64url coordinates of a P-256 public key from its
// uncompressed SEC 1 encoding (0x04 || X || Y).
func keyCoords(pub *ecdsa.PublicKey) (string, string, error) {
	if pub == nil {
		return "", "", errors.New("nil public key")
	}
	raw, err := pub.Bytes()
	if err != nil {
		return "", "", fmt.Errorf("encoding the public key: %w", err)
	}
	if len(raw) != 65 || raw[0] != 4 {
		return "", "", errors.New("public key is not an uncompressed P-256 point")
	}
	return base64.RawURLEncoding.EncodeToString(raw[1:33]),
		base64.RawURLEncoding.EncodeToString(raw[33:65]), nil
}

// JWK is one public key in the JWKS document.
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
}

// PublicJWK returns the key's JWKS entry.
func PublicJWK(pub *ecdsa.PublicKey) (JWK, error) {
	x, y, err := keyCoords(pub)
	if err != nil {
		return JWK{}, err
	}
	kid, err := KeyID(pub)
	if err != nil {
		return JWK{}, err
	}
	return JWK{
		Kty: "EC",
		Crv: "P-256",
		X:   x,
		Y:   y,
		Kid: kid,
		Use: "sig",
		Alg: "ES256",
	}, nil
}

// JWKS renders the public JWKS document.
func JWKS(pub *ecdsa.PublicKey) ([]byte, error) {
	jwk, err := PublicJWK(pub)
	if err != nil {
		return nil, err
	}
	doc := struct {
		Keys []JWK `json:"keys"`
	}{Keys: []JWK{jwk}}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("rendering jwks: %w", err)
	}
	return append(out, '\n'), nil
}

// Discovery renders the OIDC discovery document for the issuer. The JWT ES256
// this package mints is the only subject, so the document advertises only that.
func Discovery(issuer string) ([]byte, error) {
	if issuer == "" {
		return nil, errors.New("an issuer URL is required")
	}
	doc := map[string]any{
		"issuer":                                issuer,
		"jwks_uri":                              jwksURI(issuer),
		"response_types_supported":              []string{"id_token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"ES256"},
		"claims_supported":                      []string{"iss", "sub", "aud", "exp", "iat"},
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("rendering the discovery document: %w", err)
	}
	return append(out, '\n'), nil
}

// SignJWT mints the subject token: iss is the issuer URL, aud is the workload
// identity provider resource name, sub is the subject the provider condition
// pins, and exp is five minutes out.
func SignJWT(key *ecdsa.PrivateKey, issuer, audience, subject string, now time.Time) (string, error) {
	if key == nil {
		return "", errors.New("a signing key is required")
	}
	if issuer == "" || audience == "" || subject == "" {
		return "", errors.New("issuer, audience, and subject are required")
	}
	kid, err := KeyID(&key.PublicKey)
	if err != nil {
		return "", err
	}
	header := struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}{Alg: "ES256", Kid: kid, Typ: "JWT"}
	claims := struct {
		Iss string `json:"iss"`
		Aud string `json:"aud"`
		Sub string `json:"sub"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}{
		Iss: issuer,
		Aud: audience,
		Sub: subject,
		Iat: now.Unix(),
		Exp: now.Add(5 * time.Minute).Unix(),
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("encoding the JWT header: %w", err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encoding the JWT claims: %w", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." +
		base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", fmt.Errorf("signing the JWT: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
