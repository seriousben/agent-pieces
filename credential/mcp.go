package credential

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"filippo.io/age"
	"gopkg.in/yaml.v3"
)

// MCPAuth is how a new MCP credential authenticates to its server.
type MCPAuth string

const (
	// MCPAuthBearer sends a bearer token. The token is the .age file's content.
	MCPAuthBearer MCPAuth = "bearer"
	// MCPAuthRulesOnly sends nothing. It exists so an unauthenticated server
	// still gets classification, rules, approval, and audit.
	MCPAuthRulesOnly MCPAuth = "rules_only"
	// MCPAuthOAuth2 gets its token from the server's authorization server. The
	// .age file holds the client secret; no file means a public client.
	MCPAuthOAuth2 MCPAuth = "oauth2"
)

// MCPCredentialSpec is one credential to write for an MCP server.
type MCPCredentialSpec struct {
	// Name is the credential name, also the base name of its files.
	Name string
	// Endpoint is the server URL. Its host scopes the strategy.
	Endpoint string
	// Description is one line, for a listing of credentials.
	Description string
	// Auth selects bearer, rules_only, or oauth2.
	Auth MCPAuth
	// Token is the bearer token. It is encrypted into <name>.age and never
	// written in plaintext.
	Token string
	// OAuth2 is the discovered strategy. Read only when Auth is MCPAuthOAuth2.
	OAuth2 *MCPOAuth2Spec
}

// MCPOAuth2Spec is one OAuth2 discovery and registration.
type MCPOAuth2Spec struct {
	// Provider is the label a person reads. `mcp` names whatever authorization
	// server the MCP server chose.
	Provider string
	ClientID string
	// ClientSecret is encrypted into <name>.age. Empty means a public client.
	ClientSecret     string
	AuthorizationURL string
	TokenURL         string
	Scopes           []string
	// Resource is the RFC 8707 audience.
	Resource string
	// Registration is how the client identity reaches the sign-in: pi presents
	// its own document or registers at sign-in, and supplied names a client a
	// person registered at the provider. recorded, cimd, and dcr are what an
	// older version wrote.
	Registration string
	// ClientMetadataDocument records that the authorization server takes a client
	// id metadata document, so a host that serves one can present its own identity
	// without probing again.
	ClientMetadataDocument bool
	// RedirectURI is the callback this client registered.
	RedirectURI string
	// LoopbackRedirect makes the sign-in present RedirectURI, a loopback address
	// this host cannot receive.
	LoopbackRedirect bool
}

// secret is the value the .age file holds: a bearer token, or an OAuth2 client
// secret. A public client and rules_only hold none.
func (s MCPCredentialSpec) secret() string {
	if s.Auth == MCPAuthOAuth2 {
		if s.OAuth2 == nil {
			return ""
		}
		return s.OAuth2.ClientSecret
	}
	return s.Token
}

// Validate checks the parts that do not depend on the filesystem.
func (s MCPCredentialSpec) Validate() error {
	if s.Name == "" {
		return fmt.Errorf("a credential name is required")
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil {
		return fmt.Errorf("endpoint %q is not a URL: %w", s.Endpoint, err)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("endpoint %q has no host", s.Endpoint)
	}
	switch s.Auth {
	case MCPAuthBearer:
		if s.Token == "" {
			return fmt.Errorf("auth %q needs a token", s.Auth)
		}
	case MCPAuthRulesOnly:
		if s.Token != "" {
			return fmt.Errorf("auth %q sends nothing, so it takes no token", s.Auth)
		}
	case MCPAuthOAuth2:
		if s.Token != "" {
			return fmt.Errorf("auth %q takes its secret from the OAuth2 spec, not a bearer token", s.Auth)
		}
		if s.OAuth2 == nil {
			return fmt.Errorf("auth %q needs the discovered OAuth2 settings", s.Auth)
		}
		// A client id is recorded only when a person supplied one. Otherwise the
		// sign-in presents its own identity, pi's document or a registration made
		// at sign-in, so an empty id is the normal case.
		if s.OAuth2.AuthorizationURL == "" || s.OAuth2.TokenURL == "" {
			return fmt.Errorf("auth %q needs an authorization endpoint and a token endpoint", s.Auth)
		}
		if s.OAuth2.Resource == "" {
			return fmt.Errorf("auth %q needs a resource, the MCP server's canonical URI (RFC 8707)", s.Auth)
		}
	default:
		return fmt.Errorf("unknown auth %q: use bearer, rules_only, or oauth2", s.Auth)
	}
	return nil
}

// CredentialFile renders the plaintext side of the credential: the strategy and
// the policies a person can read in the repo without the age key.
//
// The defaults are: reads are allowed and writes need approval, so a new
// server is useful at once and cannot mutate anything unattended.
func (s MCPCredentialSpec) CredentialFile() (*CredentialFile, error) {
	host := ""
	path := ""
	if u, err := url.Parse(s.Endpoint); err == nil {
		host = u.Hostname()
		path = u.Path
	}

	strategy := Strategy{Kind: string(s.Auth), Host: host}
	if s.Auth == MCPAuthOAuth2 && s.OAuth2 != nil {
		o := s.OAuth2
		strategy.Provider = o.Provider
		if strategy.Provider == "" {
			strategy.Provider = "mcp"
		}
		strategy.ClientID = o.ClientID
		strategy.AuthorizationURL = o.AuthorizationURL
		strategy.TokenURL = o.TokenURL
		strategy.AvailableScopes = o.Scopes
		strategy.Resource = o.Resource
		strategy.Registration = o.Registration
		strategy.ClientMetadataDocument = o.ClientMetadataDocument
		strategy.RedirectURI = o.RedirectURI
		strategy.LoopbackRedirect = o.LoopbackRedirect
	}
	cf := &CredentialFile{
		Description: s.Description,
		Strategies:  []Strategy{strategy},
		ReadPolicy:  PolicyAllow,
		WritePolicy: PolicyRequireApproval,
	}
	// The endpoint path is what makes the credential's traffic an MCP request:
	// without it the traffic is classified as plain HTTP and the tool name,
	// approval fields, and operation never apply.
	if path != "" && path != "/" {
		cf.MCPEndpoints = []string{path}
	}
	return cf, nil
}

// WriteMCPCredential writes <dir>/<name>.yaml and, for a credential that holds
// a secret (a bearer token, or an OAuth2 client secret), <dir>/<name>.age. It
// returns the file names it wrote, relative to dir, so a caller can stage
// exactly those.
//
// A rules_only credential writes no .age file: it holds no secret, which is
// what makes "nothing was injected" auditable.
//
// The function refuses to overwrite an existing credential unless force is set,
// so a re-run cannot silently replace a token a person rotated by hand.
func WriteMCPCredential(dir string, spec MCPCredentialSpec, recipient age.Recipient, force bool) ([]string, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if recipient == nil {
		return nil, fmt.Errorf("an age recipient is required to write a credential")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("creating credentials directory: %w", err)
	}

	yamlPath := filepath.Join(dir, spec.Name+".yaml")
	agePath := filepath.Join(dir, spec.Name+".age")
	if !force {
		for _, p := range []string{yamlPath, agePath} {
			if _, err := os.Stat(p); err == nil {
				return nil, fmt.Errorf("%s already exists: use --force to replace it", p)
			}
		}
	}

	cf, err := spec.CredentialFile()
	if err != nil {
		return nil, err
	}
	//nolint:gosec // G117: the "secret" field names another credential to inherit from, not a secret value.
	data, err := yaml.Marshal(cf)
	if err != nil {
		return nil, fmt.Errorf("rendering credential file: %w", err)
	}

	var written []string
	if err := os.WriteFile(yamlPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("writing credential file: %w", err)
	}
	written = append(written, spec.Name+".yaml")

	if secret := spec.secret(); secret != "" {
		ciphertext, err := Encrypt([]byte(secret), recipient)
		if err != nil {
			return nil, fmt.Errorf("encrypting credential: %w", err)
		}
		if err := os.WriteFile(agePath, ciphertext, 0o600); err != nil {
			return nil, fmt.Errorf("writing age file: %w", err)
		}
		written = append(written, spec.Name+".age")
	} else if err := os.Remove(agePath); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("removing stale age file: %w", err)
	}

	return written, nil
}

// MCPCredentialHost returns the host a credential's MCP strategy applies to, so
// a caller can check the written credential covers the server it names.
func MCPCredentialHost(c *CredentialFile) (string, bool) {
	if c == nil {
		return "", false
	}
	for _, s := range c.Strategies {
		switch s.Kind {
		case string(MCPAuthBearer), string(MCPAuthRulesOnly), string(MCPAuthOAuth2):
			return s.Host, true
		}
	}
	return "", false
}

// Names returns the credential names present in dir, sorted, from .yaml and
// .age files. It reads names only, so it needs no age key.
func Names(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading credentials directory: %w", err)
	}
	seen := make(map[string]struct{})
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".oauth2.age"), strings.HasSuffix(name, ".oauth2.yaml"):
			continue
		case strings.HasSuffix(name, ".yaml"):
			seen[strings.TrimSuffix(name, ".yaml")] = struct{}{}
		case strings.HasSuffix(name, ".age"):
			seen[strings.TrimSuffix(name, ".age")] = struct{}{}
		}
	}
	return slices.Sorted(mapKeys(seen)), nil
}

func mapKeys(m map[string]struct{}) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
