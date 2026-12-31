package credential

import (
	"errors"
	"fmt"
	"os"

	"filippo.io/age"
	"github.com/99designs/keyring"
)

// SecretSource abstracts where bootstrap secrets come from.
// Implementations: keyring, environment variable.
type SecretSource interface {
	// Get retrieves a secret by key. Returns empty string if not found.
	Get(key string) (string, error)
	// Set stores a secret. A read-only source (the environment) refuses it.
	Set(key, value string) error
}

// KeyringSource uses the OS keychain (macOS Keychain, Linux secret service).
type KeyringSource struct {
	serviceName string
}

// NewKeyringSource creates a KeyringSource for the given service name.
func NewKeyringSource(serviceName string) *KeyringSource {
	return &KeyringSource{serviceName: serviceName}
}

// Get retrieves a secret from the OS keychain.
func (k *KeyringSource) Get(key string) (string, error) {
	ring, err := keyring.Open(keyring.Config{
		ServiceName: k.serviceName,
	})
	if err != nil {
		// No usable keyring backend on this platform (e.g. headless Linux).
		// Treat as not found so callers fall through to the next source.
		if errors.Is(err, keyring.ErrNoAvailImpl) {
			return "", nil
		}
		return "", fmt.Errorf("opening keyring: %w", err)
	}
	item, err := ring.Get(key)
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return "", nil
		}
		// Any other error (e.g. file keyring with no directory configured)
		// means we can't use this backend — treat as not found.
		return "", nil
	}
	return string(item.Data), nil
}

// Set stores a secret in the OS keychain.
func (k *KeyringSource) Set(key, value string) error {
	ring, err := keyring.Open(keyring.Config{
		ServiceName: k.serviceName,
	})
	if err != nil {
		return fmt.Errorf("opening keyring: %w", err)
	}
	return ring.Set(keyring.Item{
		Key:  key,
		Data: []byte(value),
	})
}

// EnvSource reads secrets from environment variables.
type EnvSource struct{}

// NewEnvSource creates an EnvSource.
func NewEnvSource() *EnvSource { return &EnvSource{} }

// Get retrieves a secret from an environment variable.
func (e *EnvSource) Get(key string) (string, error) {
	return os.Getenv(key), nil
}

// Set is not supported for environment variables.
func (e *EnvSource) Set(_, _ string) error {
	return errors.New("EnvSource does not support Set")
}

// ResolveIdentity tries multiple sources in order to find the age identity key.
// Returns the parsed identity or an error if not found anywhere.
func ResolveIdentity(sources ...SecretSource) (*age.HybridIdentity, error) {
	for _, src := range sources {
		val, err := src.Get("age_identity")
		if err != nil {
			return nil, fmt.Errorf("checking secret source: %w", err)
		}
		if val != "" {
			return ParseIdentity(val)
		}
	}
	return nil, errors.New("age identity not found in any secret source")
}
