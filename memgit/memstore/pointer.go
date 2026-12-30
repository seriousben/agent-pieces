package memstore

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// MainRef is the only branch a memory repo has. The helper refuses any
// other ref, so branch cleanup never becomes a job.
const MainRef = "refs/heads/main"

// PointerVersion is the shape of the pointer document this package writes.
const PointerVersion = 1

// ErrUnsupportedRef reports a ref other than refs/heads/main.
var ErrUnsupportedRef = errors.New("only refs/heads/main is supported")

// profileNamePattern is the shape a profile name must have: lowercase
// letters, digits, and inner hyphens. It also keeps a profile name from
// escaping the memory/ prefix as a path segment.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Pointer is the small mutable object per ref that is the CAS target. Tip is
// authoritative and is also inside the bundle; the object names the stored
// encrypted bundle relative to the ref directory.
type Pointer struct {
	Version int    `json:"version"`
	Ref     string `json:"ref"`
	Tip     string `json:"tip"`
	Object  string `json:"object"`
}

// Validate checks the parts a reader relies on, so a corrupt pointer fails
// before a fetch or a push trusts it.
func (p *Pointer) Validate() error {
	if p == nil {
		return errors.New("pointer is nil")
	}
	if p.Version != PointerVersion {
		return fmt.Errorf("unsupported pointer version %d", p.Version)
	}
	if p.Ref != MainRef {
		return fmt.Errorf("%w, got %q", ErrUnsupportedRef, p.Ref)
	}
	if err := validateTip(p.Tip); err != nil {
		return err
	}
	if err := validateObjectName(p.Object); err != nil {
		return err
	}
	return nil
}

// Marshal encodes a pointer as the JSON body stored in the bucket.
func (p *Pointer) Marshal() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

// ParsePointer decodes and validates a stored pointer.
func ParsePointer(body []byte) (*Pointer, error) {
	var p Pointer
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("decoding pointer: %w", err)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// validateTip accepts a SHA-1 (40 hex) or SHA-256 (64 hex) object id. The
// length also tells a reader which hash algorithm the bundle uses.
func validateTip(tip string) error {
	if len(tip) != 40 && len(tip) != 64 {
		return fmt.Errorf("tip %q is not a 40- or 64-hex object id", tip)
	}
	if _, err := hex.DecodeString(tip); err != nil {
		return fmt.Errorf("tip %q is not hex: %w", tip, err)
	}
	return nil
}

// validateObjectName checks the pointer's relative object name:
// obj/<uuid>.bundle.age, with no path that can leave the ref directory.
func validateObjectName(name string) error {
	if !strings.HasPrefix(name, "obj/") {
		return fmt.Errorf("object name %q must start with obj/", name)
	}
	if !strings.HasSuffix(name, ".bundle.age") {
		return fmt.Errorf("object name %q must end with .bundle.age", name)
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `\`) {
		return fmt.Errorf("object name %q is not a plain relative path", name)
	}
	if strings.Count(name, "/") != 1 {
		return fmt.Errorf("object name %q must name one file under obj/", name)
	}
	return nil
}

// RefDir returns the bucket prefix for one profile's one ref:
// memory/<profile>/refs/heads/main.
func RefDir(profile, ref string) (string, error) {
	if err := validateProfile(profile); err != nil {
		return "", err
	}
	if ref != MainRef {
		return "", fmt.Errorf("%w, got %q", ErrUnsupportedRef, ref)
	}
	return "memory/" + profile + "/" + ref, nil
}

// PointerKey returns memory/<profile>/refs/heads/main/current.
func PointerKey(profile, ref string) (string, error) {
	dir, err := RefDir(profile, ref)
	if err != nil {
		return "", err
	}
	return dir + "/current", nil
}

// ObjectKey returns memory/<profile>/refs/heads/main/<object>, where object is
// the pointer's relative obj/<uuid>.bundle.age name.
func ObjectKey(profile, ref, object string) (string, error) {
	dir, err := RefDir(profile, ref)
	if err != nil {
		return "", err
	}
	if err := validateObjectName(object); err != nil {
		return "", err
	}
	return dir + "/" + object, nil
}

// ValidateKey checks a bucket key before a backend uses it, so a request
// cannot name an object outside the memory/ prefix even if its credential were
// broader.
func ValidateKey(key string) error {
	if !strings.HasPrefix(key, "memory/") {
		return fmt.Errorf("key %q is outside the memory/ prefix", key)
	}
	if strings.Contains(key, "..") || strings.HasPrefix(key, "/") || strings.ContainsAny(key, "\\\x00") {
		return fmt.Errorf("key %q is not a clean bucket key", key)
	}
	return nil
}

func validateProfile(profile string) error {
	if !profileNamePattern.MatchString(profile) {
		return fmt.Errorf("invalid profile name %q", profile)
	}
	return nil
}
