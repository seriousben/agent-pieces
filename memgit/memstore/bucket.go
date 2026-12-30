// Package memstore is the object layer under per-profile memory repos.
//
// One bucket object per ref holds an age-encrypted git bundle of full history,
// and one small pointer object per ref is the compare-and-swap target. Nothing
// in this package knows about git: it moves opaque bytes under generation
// preconditions. The GCS implementation is the only bucket implementation.
package memstore

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
)

// ErrCASLost reports that the pointer moved between read and write, or that a
// create-only pointer write found an existing pointer.
var ErrCASLost = errors.New("pointer changed")

// ErrObjectNotExist reports that the named pointer or object is absent.
var ErrObjectNotExist = errors.New("object does not exist")

// Bucket is the small object interface. A pointer read returns the object's
// generation number as the token; "" means create-only.
//
// Object keys are UUIDs and are never reused, so DeleteObject is unconditional:
// the pointer CAS is the only guard.
type Bucket interface {
	GetPointer(ctx context.Context, key string) (body []byte, token string, err error)
	PutPointer(ctx context.Context, key string, body []byte, token string) error
	PutObject(ctx context.Context, key string, r io.Reader, size int64) error
	GetObject(ctx context.Context, key string) (io.ReadCloser, error)
	DeleteObject(ctx context.Context, key string) error
}

// Sealer encrypts and decrypts a bundle with the machine's hybrid age identity.
// One shared identity seals every profile, so sealing needs no recipient list.
type Sealer interface {
	Seal(ctx context.Context, plaintext []byte) ([]byte, error)
	Open(ctx context.Context, ciphertext []byte) ([]byte, error)
}

// Pruner wraps a Bucket and deletes the object the previous pointer named
// after a successful pointer CAS.
//
// The bucket credential grants only storage.objects.get, create, and delete,
// so this cannot list obj/ to sweep a crash orphan. A crash between upload and
// CAS leaves one object behind.
type Pruner struct {
	Bucket
}

// PutPointer swaps the pointer and, when the swap wins, deletes the object the
// previous pointer named if the new pointer does not name the same one. A
// failed delete is logged and not returned: the pointer already moved, so the
// publish succeeded. A previous pointer that cannot be read is logged and
// skips the prune, so its object stays behind like a crash orphan; the swap
// still runs under the caller's token.
func (p *Pruner) PutPointer(ctx context.Context, key string, body []byte, token string) error {
	prev, _, err := p.GetPointer(ctx, key)
	if err != nil {
		if !errors.Is(err, ErrObjectNotExist) {
			slog.Warn("memory pointer prune skipped: reading the previous pointer failed", "key", key, "error", err)
		}
		prev = nil
	}
	// Call the embedded bucket, not this method: Pruner.PutPointer wraps it.
	if err := p.Bucket.PutPointer(ctx, key, body, token); err != nil {
		return err
	}
	p.prunePrevious(ctx, key, prev, body)
	return nil
}

func (p *Pruner) prunePrevious(ctx context.Context, key string, prev, body []byte) {
	if len(prev) == 0 {
		return
	}
	oldPtr, oldErr := ParsePointer(prev)
	newPtr, newErr := ParsePointer(body)
	if oldErr != nil || newErr != nil {
		slog.Warn("memory pointer prune skipped: unreadable pointer", "key", key)
		return
	}
	if oldPtr.Object == newPtr.Object {
		return
	}
	base, ok := strings.CutSuffix(key, "/current")
	if !ok {
		slog.Warn("memory pointer prune skipped: key is not a pointer", "key", key)
		return
	}
	oldKey := base + "/" + oldPtr.Object
	if err := p.DeleteObject(ctx, oldKey); err != nil && !errors.Is(err, ErrObjectNotExist) {
		slog.Warn("memory pointer prune failed to delete the previous object", "key", oldKey, "error", err)
	}
}
