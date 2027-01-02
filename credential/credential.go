package credential

import (
	"bytes"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"filippo.io/age"
	"gopkg.in/yaml.v3"
)

// Policy defines when human approval is required.
type Policy string

const (
	PolicyAllow           Policy = "allow"
	PolicyRequireApproval Policy = "require_approval"
	PolicyDeny            Policy = "deny"
)

// Strategy defines one injection strategy for a credential.
// Each credential can have multiple strategies: bearer for one host, basic for
// another, env for a sandbox.
type Strategy struct {
	Kind string `yaml:"kind"` // bearer, basic, header, env, host_rewrite, json_patch, form_fields, oauth2, ssh

	// HTTP strategies (bearer, basic, header)
	Host        string `yaml:"host,omitempty"`
	HeaderName  string `yaml:"header_name,omitempty"`  // header only
	BasicUser   string `yaml:"basic_user,omitempty"`   // basic only
	PathPattern string `yaml:"path_pattern,omitempty"` // glob filter for request path (* matches any chars)

	// Env strategy
	EnvName     string `yaml:"name,omitempty"`        // env var name
	Placeholder string `yaml:"placeholder,omitempty"` // env var placeholder value

	// Host rewrite strategy
	Match  string `yaml:"match,omitempty"`  // hostname to match
	Target string `yaml:"target,omitempty"` // hostname to rewrite to

	// JSON patch strategy
	Path    string            `yaml:"path,omitempty"`    // URL path to match
	Patch   []JSONPatchOp     `yaml:"patch,omitempty"`   // RFC 6902 operations
	Headers map[string]string `yaml:"headers,omitempty"` // extra headers to inject

	// Form fields strategy
	LoginPath string            `yaml:"login_path,omitempty"` // URL path to match
	Fields    map[string]string `yaml:"fields,omitempty"`     // form field name → value

	// OAuth2 strategy
	Provider         string            `yaml:"provider,omitempty"`
	GrantType        string            `yaml:"grant_type,omitempty"` // authorization_code or device_code; inferred from provider when empty
	ClientID         string            `yaml:"client_id,omitempty"`
	AuthorizationURL string            `yaml:"authorization_url,omitempty"`
	TokenURL         string            `yaml:"token_url,omitempty"`
	AvailableScopes  []string          `yaml:"available_scopes,omitempty"`
	ExtraAuthParams  map[string]string `yaml:"extra_auth_params,omitempty"`
	// Resource is the RFC 8707 audience, sent on the authorize, exchange,
	// refresh, and device requests. For an MCP server it is the server's
	// canonical URI.
	Resource string `yaml:"resource,omitempty"`
	// Registration is how the client identity reaches the sign-in: pi presents its
	// own document or registers at sign-in, and supplied names a client a person
	// registered at the provider. recorded, cimd, and dcr are what an older
	// version wrote.
	Registration string `yaml:"registration,omitempty"`
	// ClientMetadataDocument records that the authorization server takes a client
	// id metadata document, so a host that serves one presents it instead of
	// leaving the identity to pi.
	ClientMetadataDocument bool `yaml:"client_metadata_document,omitempty"`
	// RedirectURI is the callback the server has on file. A fixed port, so the
	// login binds the port the client registered rather than a new one.
	RedirectURI string `yaml:"redirect_uri,omitempty"`
	// LoopbackRedirect makes the sign-in present RedirectURI, a loopback address
	// this host cannot receive: the person pastes the address their browser ended
	// on instead, and the caller exchanges the code.
	LoopbackRedirect bool `yaml:"loopback_redirect,omitempty"`
}

// JSONPatchOp is a single RFC 6902 JSON Patch operation.
type JSONPatchOp struct {
	Op    string `yaml:"op"    json:"op"`
	Path  string `yaml:"path"  json:"path"`
	Value any    `yaml:"value" json:"value"`
}

// CredentialFile is the YAML schema for credentials/<name>.yaml (plaintext).
type CredentialFile struct {
	Description      string     `yaml:"description,omitempty"`
	Strategies       []Strategy `yaml:"strategies,omitempty"`
	ReadPolicy       Policy     `yaml:"read_policy,omitempty"`
	WritePolicy      Policy     `yaml:"write_policy,omitempty"`
	GraphqlEndpoints []string   `yaml:"graphql_endpoints,omitempty"`
	GitEndpoints     []string   `yaml:"git_endpoints,omitempty"`
	MCPEndpoints     []string   `yaml:"mcp_endpoints,omitempty"`
	Rules            []RawRule  `yaml:"rules,omitempty"`

	// Secret names another credential whose decrypted Value this credential
	// inherits instead of reading its own <name>.age. Empty (default) means the
	// credential uses its own .age file, or has no secret (yaml-only policy
	// credential). Used to share a client secret (e.g. one OAuth app) across
	// multiple independent token grants — same secret, different tokens —
	// without copying the encrypted blob. Resolution happens in LoadFromDir
	// after the .age files are decrypted; a missing or empty referenced
	// credential fails closed.
	Secret string `yaml:"secret,omitempty"`
}

// Credential is a loaded credential with its strategies and decrypted value.
// Value exists only in memory, never serialized.
type Credential struct {
	Name             string
	Description      string
	Strategies       []Strategy
	ReadPolicy       Policy
	WritePolicy      Policy
	GraphqlEndpoints []string
	GitEndpoints     []string
	MCPEndpoints     []string
	Rules            []RawRule
	Value            string // decrypted secret, in-memory only

	// SecretName is the credential whose Value this one inherits ("" = own
	// .age file or no secret). Diagnostic; populated by LoadFromDir.
	SecretName string
}

// RawRule is a protocol-specific policy rule stored as a map.
// Validation and type-safe access happen in the caller.
type RawRule map[string]any

// Store holds decrypted credentials in memory.
// Thread-safe for concurrent reads after initialization.
type Store struct {
	byName map[string]*Credential
}

// NewStore creates an empty store.
func NewStore() *Store {
	return &Store{
		byName: make(map[string]*Credential),
	}
}

// Add adds a credential to the store.
func (s *Store) Add(c *Credential) {
	s.byName[c.Name] = c
}

// ByName returns the credential with the given name, or nil.
func (s *Store) ByName(name string) *Credential {
	return s.byName[name]
}

// Names returns all credential names in sorted order.
func (s *Store) Names() []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.byName))
}

// credentialFiles lists the credential names in dir by the files that carry them.
//
// Files written by an OAuth2 token store (<name>.oauth2.{age,yaml}) have a
// different schema and are not credentials. They are skipped, so a persisted
// OAuth token metadata file does not break credential loading.
func credentialFiles(dir string) (ageNames, yamlNames map[string]bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("reading credential directory: %w", err)
	}
	ageNames = make(map[string]bool)
	yamlNames = make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".oauth2.age"):
			continue
		case strings.HasSuffix(name, ".oauth2.yaml"):
			continue
		case strings.HasSuffix(name, ".age"):
			ageNames[strings.TrimSuffix(name, ".age")] = true
		case strings.HasSuffix(name, ".yaml"):
			yamlNames[strings.TrimSuffix(name, ".yaml")] = true
		}
	}
	return ageNames, yamlNames, nil
}

// loadCredential reads one credential's two files: the value decrypted from
// <name>.age when hasAge, and the plaintext policy from <name>.yaml when it exists.
// A credential with an .age file and no .yaml is valid: it carries a value and no
// policy of its own.
func loadCredential(dir, name string, identity age.Identity, hasAge bool) (*Credential, error) {
	cred := &Credential{Name: name}
	yamlPath := filepath.Join(dir, name+".yaml")
	if hasAge {
		agePath := filepath.Join(dir, name+".age")
		ciphertext, err := os.ReadFile(agePath) //nolint:gosec // G304: reads credential files from the configured credential dir
		if err != nil {
			return nil, fmt.Errorf("reading age file %s: %w", agePath, err)
		}
		plaintext, err := Decrypt(ciphertext, identity)
		if err != nil {
			return nil, fmt.Errorf("decrypting credential %s: %w", name, err)
		}
		cred.Value = strings.TrimSpace(string(plaintext))
	}
	yamlData, err := os.ReadFile(yamlPath) //nolint:gosec // G304: reads credential files from the configured credential dir
	switch {
	case err == nil:
		if err := applyYAML(cred, yamlData, yamlPath); err != nil {
			return nil, err
		}
	case hasAge:
		// A value-only credential is valid.
	default:
		return nil, fmt.Errorf("reading credential file %s: %w", yamlPath, err)
	}
	return cred, nil
}

// LoadFromDir loads all credentials from a directory.
// Credentials with an <name>.age file are decrypted using the provided identity.
// A <name>.yaml without a matching .age file creates a policy-only credential
// (no secret value). This is useful for credentials whose strategies reference
// other credentials via ${{cred:<name>}} placeholders.
//
// After loading, ${{cred:<name>}} placeholders in strategy fields are expanded
// by looking up the referenced credential's Value in the store.
func LoadFromDir(dir string, identity age.Identity) (*Store, error) {
	ageNames, yamlNames, err := credentialFiles(dir)
	if err != nil {
		return nil, err
	}

	store := NewStore()

	// Pass 1: load credentials that have .age files.
	for _, name := range slices.Sorted(maps.Keys(ageNames)) {
		cred, err := loadCredential(dir, name, identity, true)
		if err != nil {
			return nil, err
		}
		store.Add(cred)
	}

	// Pass 2: load yaml-only credentials (no .age file).
	for _, name := range slices.Sorted(maps.Keys(yamlNames)) {
		if ageNames[name] {
			continue // already loaded
		}
		cred, err := loadCredential(dir, name, identity, false)
		if err != nil {
			return nil, err
		}
		store.Add(cred)
	}

	// Pass 3: expand ${{cred:name}} references in all strategies.
	if err := store.expandCredRefs(); err != nil {
		return nil, err
	}

	// Pass 4: resolve `secret:` inheritance. A credential that declares
	// `secret: <other>` takes the referenced credential's decrypted Value as
	// its own, instead of reading (or needing) its own <name>.age file. This
	// lets one OAuth app's client secret back several independent token grants
	// — same secret, different tokens — with a single encrypted blob. A missing
	// referenced credential fails closed; self-reference is a no-op (own Value).
	if err := store.resolveSecrets(); err != nil {
		return nil, err
	}

	return store, nil
}

// AddTo loads the named credentials from dir into a copy of store and returns the
// merged store. Every credential store already holds keeps the value this process
// decrypted; only the named ones are read and decrypted.
//
// It is how a running process takes a credential it did not load at startup.
// The caller names an add, so a name that is not in dir, or one store already
// holds, is an error rather than a guess. Expansion and `secret:` inheritance run
// for the added names only: an existing credential's fields are already expanded,
// and expanding them again would read a value that happens to contain the
// placeholder syntax as a reference.
func AddTo(store *Store, dir string, identity age.Identity, names []string) (*Store, error) {
	if len(names) == 0 {
		return store, nil
	}
	ageNames, yamlNames, err := credentialFiles(dir)
	if err != nil {
		return nil, err
	}
	merged := NewStore()
	if store != nil {
		for _, name := range store.Names() {
			merged.Add(store.ByName(name))
		}
	}
	added := make([]string, 0, len(names))
	for _, name := range names {
		if merged.ByName(name) != nil {
			return nil, fmt.Errorf("credential %q is already loaded", name)
		}
		hasAge := ageNames[name]
		if !hasAge && !yamlNames[name] {
			return nil, fmt.Errorf("credential %q is not in %s", name, dir)
		}
		if hasAge && identity == nil {
			return nil, fmt.Errorf("credential %q needs an age identity to decrypt", name)
		}
		cred, err := loadCredential(dir, name, identity, hasAge)
		if err != nil {
			return nil, err
		}
		merged.Add(cred)
		added = append(added, name)
	}
	slices.Sort(added)
	for _, name := range added {
		cred := merged.ByName(name)
		for i := range cred.Strategies {
			if err := expandStrategyRefs(&cred.Strategies[i], merged); err != nil {
				return nil, fmt.Errorf("credential %s strategy %d: %w", name, i, err)
			}
		}
	}
	if err := merged.resolveSecretsFor(added); err != nil {
		return nil, err
	}
	return merged, nil
}

// ReadFile decodes one credential file with the loader's strict decoder.
func ReadFile(path string) (*CredentialFile, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the caller names a file in the configured credential directory
	if err != nil {
		return nil, err
	}
	cf, err := DecodeFile(data, path)
	if err != nil {
		return nil, err
	}
	return cf, nil
}

// DecodeFile decodes and validates credential YAML, naming path in errors.
func DecodeFile(data []byte, path string) (*CredentialFile, error) {
	var cf CredentialFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cf); err != nil {
		return nil, fmt.Errorf("parsing credential file %s: %w", path, err)
	}
	if err := cf.validate(path); err != nil {
		return nil, err
	}
	return &cf, nil
}

func applyYAML(cred *Credential, data []byte, path string) error {
	cf, err := DecodeFile(data, path)
	if err != nil {
		return err
	}
	cred.Description = cf.Description
	cred.ReadPolicy = cf.ReadPolicy
	cred.WritePolicy = cf.WritePolicy
	cred.Strategies = cf.Strategies
	cred.GraphqlEndpoints = cf.GraphqlEndpoints
	cred.GitEndpoints = cf.GitEndpoints
	cred.MCPEndpoints = cf.MCPEndpoints
	cred.Rules = cf.Rules
	cred.SecretName = cf.Secret
	return nil
}

// validStrategyKinds is the set of recognized strategy kinds.
var validStrategyKinds = map[string]bool{
	"ssh":          true,
	"bearer":       true,
	"basic":        true,
	"header":       true,
	"env":          true,
	"host_rewrite": true,
	"json_patch":   true,
	"form_fields":  true,
	"oauth2":       true,
	// rules_only binds a host to classification and rules and injects
	// nothing, so an unauthenticated MCP server still gets policed and
	// audited.
	"rules_only": true,
}

// validPolicies is the set of recognized policy values.
var validPolicies = map[Policy]bool{
	"":                    true, // omitted is valid
	PolicyAllow:           true,
	PolicyRequireApproval: true,
	PolicyDeny:            true,
}

// validPatchOps is the set of supported RFC 6902 operations.
var validPatchOps = map[string]bool{
	"add":     true,
	"replace": true,
	"remove":  true,
}

func (cf *CredentialFile) validate(path string) error {
	if !validPolicies[cf.ReadPolicy] {
		return fmt.Errorf("%s: invalid read_policy %q", path, cf.ReadPolicy)
	}
	if !validPolicies[cf.WritePolicy] {
		return fmt.Errorf("%s: invalid write_policy %q", path, cf.WritePolicy)
	}
	for i, s := range cf.Strategies {
		if err := s.validate(); err != nil {
			return fmt.Errorf("%s: strategies[%d]: %w", path, i, err)
		}
	}

	// A rules_only credential is a policy statement about a host, not a
	// secret: it stands alone and inherits nothing.
	if hasRulesOnly(cf.Strategies) {
		if len(cf.Strategies) != 1 {
			return fmt.Errorf("%s: a rules_only credential cannot carry another strategy", path)
		}
		if cf.Secret != "" {
			return fmt.Errorf("%s: a rules_only credential cannot inherit a secret", path)
		}
	}
	return nil
}

// hasRulesOnly reports whether any strategy is rules_only.
func hasRulesOnly(strategies []Strategy) bool {
	return slices.ContainsFunc(strategies, func(s Strategy) bool { return s.Kind == "rules_only" })
}

func (s *Strategy) validate() error {
	if s.Kind == "" {
		return fmt.Errorf("kind is required")
	}
	if !validStrategyKinds[s.Kind] {
		return fmt.Errorf("unknown kind %q", s.Kind)
	}

	switch s.Kind {
	case "bearer", "basic":
		if s.Host == "" {
			return fmt.Errorf("%s: host is required", s.Kind)
		}
	case "rules_only":
		if s.Host == "" {
			return fmt.Errorf("rules_only: host is required")
		}
	case "header":
		if s.Host == "" {
			return fmt.Errorf("header: host is required")
		}
		if s.HeaderName == "" {
			return fmt.Errorf("header: header_name is required")
		}
	case "env":
		if s.EnvName == "" {
			return fmt.Errorf("env: name is required")
		}
	case "host_rewrite":
		if s.Match == "" {
			return fmt.Errorf("host_rewrite: match is required")
		}
		if s.Target == "" {
			return fmt.Errorf("host_rewrite: target is required")
		}
	case "json_patch":
		if s.Host == "" {
			return fmt.Errorf("json_patch: host is required")
		}
		if s.Path == "" {
			return fmt.Errorf("json_patch: path is required")
		}
		if len(s.Patch) == 0 {
			return fmt.Errorf("json_patch: patch is required")
		}
		for j, op := range s.Patch {
			if !validPatchOps[op.Op] {
				return fmt.Errorf("json_patch: patch[%d]: unknown op %q", j, op.Op)
			}
			if op.Path == "" {
				return fmt.Errorf("json_patch: patch[%d]: path is required", j)
			}
		}
	case "form_fields":
		if s.Host == "" {
			return fmt.Errorf("form_fields: host is required")
		}
		if s.LoginPath == "" {
			return fmt.Errorf("form_fields: login_path is required")
		}
		if len(s.Fields) == 0 {
			return fmt.Errorf("form_fields: fields is required")
		}
	case "ssh":
		if s.Host == "" {
			return fmt.Errorf("ssh: host is required")
		}
	case "oauth2":
		if s.Host == "" {
			return fmt.Errorf("oauth2: host is required")
		}
		if s.Provider == "" {
			return fmt.Errorf("oauth2: provider is required")
		}
		switch s.GrantType {
		case "", "authorization_code", "device_code":
		default:
			return fmt.Errorf("oauth2: grant_type %q must be authorization_code or device_code", s.GrantType)
		}
		if err := validateResourceURI(s.Resource); err != nil {
			return fmt.Errorf("oauth2: %w", err)
		}
		// `pi` means the sign-in supplies its own client identity (its client
		// metadata document or a registration made at sign-in), so the file records
		// no client id. The other kinds name a client this file holds.
		switch s.Registration {
		case "", "recorded", "cimd", "dcr", "supplied", "pi":
		default:
			return fmt.Errorf("oauth2: registration %q must be pi, recorded, cimd, dcr, or supplied", s.Registration)
		}
		if s.RedirectURI != "" {
			u, err := url.Parse(s.RedirectURI)
			if err != nil || u.Host == "" {
				return fmt.Errorf("oauth2: redirect_uri %q is not an absolute URL", s.RedirectURI)
			}
			if u.Fragment != "" {
				// RFC 6749 §3.1.2: the redirection endpoint URI must not include a
				// fragment component.
				return fmt.Errorf("oauth2: redirect_uri %q must carry no fragment", s.RedirectURI)
			}
		}
		if s.LoopbackRedirect {
			if !isLoopbackRedirect(s.RedirectURI) {
				return fmt.Errorf("oauth2: loopback_redirect needs a loopback redirect_uri, got %q", s.RedirectURI)
			}
		}
	}

	return nil
}

// isLoopbackRedirect reports whether raw is a loopback callback the sign-in can
// present without listening: http on a loopback host, 127.0.0.1, ::1, or
// localhost (RFC 8252 §7.3).
func isLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Path == "" || u.Fragment != "" {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}

// validateResourceURI checks the RFC 8707 indicator: absolute, http or https, no
// fragment, no trailing slash.
func validateResourceURI(resource string) error {
	if resource == "" {
		return nil
	}
	u, err := url.Parse(resource)
	if err != nil {
		return fmt.Errorf("resource %q is not a URI: %w", resource, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("resource %q must be an absolute URI", resource)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("resource %q must be http or https", resource)
	}
	if u.Fragment != "" {
		return fmt.Errorf("resource %q must not carry a fragment", resource)
	}
	if strings.HasSuffix(u.Path, "/") {
		return fmt.Errorf("resource %q must not end with a slash", resource)
	}
	return nil
}

// credRefPattern matches ${{cred:<name>}} placeholders.
var credRefPattern = regexp.MustCompile(`\$\{\{cred:([^}]+)\}\}`)

// expandCredRefs replaces ${{cred:name}} in all strategy string fields
// with the referenced credential's Value.
func (s *Store) expandCredRefs() error {
	for _, name := range s.Names() {
		cred := s.byName[name]
		for i := range cred.Strategies {
			if err := expandStrategyRefs(&cred.Strategies[i], s); err != nil {
				return fmt.Errorf("credential %s strategy %d: %w", name, i, err)
			}
		}
	}
	return nil
}

// resolveSecrets applies `secret:` inheritance: a credential whose SecretName
// names another credential takes that credential's decrypted Value as its own.
// This runs after the .age files are decrypted and after cred-ref expansion, so
// a chain (A inherits B's secret) resolves against B's final Value. A missing
// referenced credential, or one with no secret value of its own, is a hard
// error (fail closed) — a misnamed or value-less `secret:` would otherwise
// silently produce a credential with an empty secret and mysterious OAuth
// failures at runtime. A self-reference is allowed and a no-op (the credential
// already carries its own Value).
func (s *Store) resolveSecrets() error {
	return s.resolveSecretsFor(s.Names())
}

// resolveSecretsFor resolves `secret:` inheritance for the named credentials, in
// sorted order, against the values the store already holds.
func (s *Store) resolveSecretsFor(names []string) error {
	for _, name := range names {
		cred := s.byName[name]
		if cred.SecretName == "" || cred.SecretName == name {
			continue
		}
		src := s.byName[cred.SecretName]
		if src == nil {
			return fmt.Errorf("credential %q references unknown secret credential %q", name, cred.SecretName)
		}
		if src.Value == "" {
			return fmt.Errorf("credential %q inherits secret from %q, which has no decrypted value", name, cred.SecretName)
		}
		cred.Value = src.Value
	}
	return nil
}

func expandStrategyRefs(st *Strategy, store *Store) error {
	var err error
	expand := func(val string) string {
		if err != nil || !strings.Contains(val, "${{cred:") {
			return val
		}
		return credRefPattern.ReplaceAllStringFunc(val, func(match string) string {
			parts := credRefPattern.FindStringSubmatch(match)
			refName := parts[1]
			ref := store.ByName(refName)
			if ref == nil {
				err = fmt.Errorf("referenced credential %q not found", refName)
				return match
			}
			return ref.Value
		})
	}

	st.Host = expand(st.Host)
	st.HeaderName = expand(st.HeaderName)
	st.BasicUser = expand(st.BasicUser)
	st.EnvName = expand(st.EnvName)
	st.Placeholder = expand(st.Placeholder)
	st.Match = expand(st.Match)
	st.Target = expand(st.Target)
	st.Path = expand(st.Path)
	st.LoginPath = expand(st.LoginPath)

	for j := range st.Patch {
		if sv, ok := st.Patch[j].Value.(string); ok {
			st.Patch[j].Value = expand(sv)
		}
	}

	for k, v := range st.Headers {
		st.Headers[k] = expand(v)
	}

	for k, v := range st.Fields {
		st.Fields[k] = expand(v)
	}

	return err
}
