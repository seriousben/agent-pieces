package wif

import (
	"crypto/ecdsa"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// jwksURI is where the public key set lives under the issuer.
func jwksURI(issuer string) string {
	return strings.TrimRight(issuer, "/") + "/jwks.json"
}

// WriteStaticFiles writes the two public files the issuer serves: the OIDC
// discovery document at .well-known/openid-configuration and the JWKS at
// jwks.json. Both are public: only the private key is a secret.
func WriteStaticFiles(pub *ecdsa.PublicKey, issuer, outDir string) error {
	if pub == nil {
		return fmt.Errorf("a public key is required")
	}
	discovery, err := Discovery(issuer)
	if err != nil {
		return err
	}
	jwks, err := JWKS(pub)
	if err != nil {
		return err
	}
	wellKnown := filepath.Join(outDir, ".well-known")
	//nolint:gosec // G301: the public OIDC files must be readable by the web server
	if err := os.MkdirAll(wellKnown, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", wellKnown, err)
	}
	//nolint:gosec // G306: the discovery document is public
	if err := os.WriteFile(filepath.Join(wellKnown, "openid-configuration"), discovery, 0o644); err != nil {
		return fmt.Errorf("writing the discovery document: %w", err)
	}
	//nolint:gosec // G306: the JWKS is public
	if err := os.WriteFile(filepath.Join(outDir, "jwks.json"), jwks, 0o644); err != nil {
		return fmt.Errorf("writing the JWKS: %w", err)
	}
	return nil
}
