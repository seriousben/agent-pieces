package credential

import (
	"bytes"
	"io"

	"filippo.io/age"
)

// GenerateIdentity creates a new age hybrid (ML-KEM-768 + X25519) keypair.
func GenerateIdentity() (*age.HybridIdentity, error) {
	return age.GenerateHybridIdentity()
}

// Encrypt encrypts plaintext bytes for the given recipient (public key).
func Encrypt(plaintext []byte, recipient age.Recipient) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, recipient)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Decrypt decrypts ciphertext using the given identity (private key).
func Decrypt(ciphertext []byte, identity age.Identity) ([]byte, error) {
	r, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// ParseIdentity parses an AGE-SECRET-KEY-PQ-1... hybrid identity. An X25519
// identity is rejected: only post-quantum ciphertext is accepted.
func ParseIdentity(s string) (*age.HybridIdentity, error) {
	return age.ParseHybridIdentity(s)
}

// ParseRecipient parses an age1pq1... hybrid recipient. An X25519 recipient is
// rejected, so a caller cannot encrypt new data to a pre-quantum key.
func ParseRecipient(s string) (*age.HybridRecipient, error) {
	return age.ParseHybridRecipient(s)
}
