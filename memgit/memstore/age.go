package memstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
)

// ErrDecrypt reports a stored bundle this machine's identity cannot open: the
// bundle was sealed to another identity, or its ciphertext is damaged.
var ErrDecrypt = errors.New("cannot decrypt stored bundle")

// AgeSealer seals bundles to the machine's hybrid identity and opens them with
// the same identity.
type AgeSealer struct {
	identity *age.HybridIdentity
}

// NewAgeSealer builds a sealer. A nil identity is refused: sealing with no key
// would produce an object no one can read, and opening needs the identity.
func NewAgeSealer(identity *age.HybridIdentity) (*AgeSealer, error) {
	if identity == nil {
		return nil, fmt.Errorf("an age identity is required")
	}
	return &AgeSealer{identity: identity}, nil
}

// Seal encrypts plaintext to the identity's hybrid recipient.
func (s *AgeSealer) Seal(_ context.Context, plaintext []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, s.identity.Recipient())
	if err != nil {
		return nil, fmt.Errorf("starting age encryption: %w", err)
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, fmt.Errorf("encrypting bundle: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("finishing age encryption: %w", err)
	}
	return buf.Bytes(), nil
}

// Open decrypts ciphertext with the identity. A wrong identity or a tampered
// ciphertext fails loudly.
func (s *AgeSealer) Open(_ context.Context, ciphertext []byte) ([]byte, error) {
	r, err := age.Decrypt(bytes.NewReader(ciphertext), s.identity)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	plaintext, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	return plaintext, nil
}
