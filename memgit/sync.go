package memgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"github.com/seriousben/agent-pieces/memgit/memstore"
)

// Backend is the object store plus the age crypto. The caller holds the
// identity and seals locally, so only ciphertext reaches the bucket.
type Backend interface {
	memstore.Bucket
	memstore.Sealer
}

// PushRejected is a push the remote refuses with a reason git maps to its own
// advice. The only common one is "fetch first".
type PushRejected struct {
	Reason string
}

func (e *PushRejected) Error() string { return e.Reason }

// ErrFetchFirst is the rejection for a stale or diverged tip. Git prints its
// own hint when the helper answers this reason.
var ErrFetchFirst = &PushRejected{Reason: "fetch first"}

// Syncer runs the memory sync loop against one local clone and one backend.
type Syncer struct {
	Repo    *Repo
	Profile string
	Backend Backend
}

func (s *Syncer) pointerKey() (string, error) {
	return memstore.PointerKey(s.Profile, memstore.MainRef)
}

func (s *Syncer) objectKey(object string) (string, error) {
	return memstore.ObjectKey(s.Profile, memstore.MainRef, object)
}

// CurrentPointer reads the profile's pointer. A nil pointer with a nil error
// means no memory has been published yet, which is the create-only case.
func (s *Syncer) CurrentPointer(ctx context.Context) (*memstore.Pointer, string, error) {
	key, err := s.pointerKey()
	if err != nil {
		return nil, "", err
	}
	body, token, err := s.Backend.GetPointer(ctx, key)
	if errors.Is(err, memstore.ErrObjectNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("reading the pointer: %w", err)
	}
	ptr, err := memstore.ParsePointer(body)
	if err != nil {
		return nil, "", err
	}
	return ptr, token, nil
}

// List returns the published pointer, or nil when nothing is published. The
// helper's `list` lines come from this.
func (s *Syncer) List(ctx context.Context) (*memstore.Pointer, error) {
	ptr, _, err := s.CurrentPointer(ctx)
	if err != nil {
		return nil, err
	}
	return ptr, nil
}

// Push publishes src as refs/heads/main. It returns a *PushRejected when the
// remote refuses with a git reason, and any other error when the backend or
// the local repo failed.
func (s *Syncer) Push(ctx context.Context, src, dst string) error {
	if dst != memstore.MainRef {
		return &PushRejected{Reason: fmt.Sprintf("only %s is supported", memstore.MainRef)}
	}
	if src == "" {
		return &PushRejected{Reason: "deleting a ref is not supported"}
	}
	tip, err := s.Repo.LocalTip(ctx, src)
	if err != nil {
		return &PushRejected{Reason: "no match"}
	}

	ptr, token, err := s.CurrentPointer(ctx)
	if err != nil {
		return err
	}

	// The published objects may not be here yet. Bring them in without moving
	// refs so the ancestry check can see them.
	if ptr != nil {
		have, err := s.Repo.HasCommit(ctx, ptr.Tip)
		if err != nil {
			return err
		}
		if !have {
			if err := s.fetchObjects(ctx, ptr); err != nil {
				return err
			}
		}
		ancestor, err := s.Repo.IsAncestor(ctx, ptr.Tip, tip)
		if err != nil {
			return err
		}
		if !ancestor {
			return ErrFetchFirst
		}
	}

	bundle, err := s.Repo.CreateBundle(ctx, src)
	if err != nil {
		return err
	}
	ciphertext, err := s.Backend.Seal(ctx, bundle)
	if err != nil {
		return fmt.Errorf("sealing the bundle: %w", err)
	}
	objectName := "obj/" + uuid.NewString() + ".bundle.age"
	objKey, err := s.objectKey(objectName)
	if err != nil {
		return err
	}
	if err := s.Backend.PutObject(ctx, objKey, bytes.NewReader(ciphertext), int64(len(ciphertext))); err != nil {
		return fmt.Errorf("uploading the bundle: %w", err)
	}

	key, err := s.pointerKey()
	if err != nil {
		return err
	}
	next := &memstore.Pointer{
		Version: memstore.PointerVersion,
		Ref:     memstore.MainRef,
		Tip:     tip,
		Object:  objectName,
	}
	body, err := next.Marshal()
	if err != nil {
		return err
	}
	if err := s.Backend.PutPointer(ctx, key, body, token); err != nil {
		// A swap can land while the call reports failure: a client retry of a
		// conditional write that already succeeded answers 412, and a dropped
		// connection hides the answer. Read the pointer back. The object is
		// deleted only when the pointer is known to name another one, so the
		// pointer never names a deleted object.
		current, _, readErr := s.CurrentPointer(ctx)
		switch {
		case readErr != nil:
			slog.Warn("memory push kept its object: the pointer could not be read back after a failed swap",
				"profile", s.Profile, "ref", memstore.MainRef, "object", objectName, "error", readErr)
		case current != nil && current.Object == objectName:
			// The swap landed, so the push is published.
			return nil
		default:
			if delErr := s.Backend.DeleteObject(ctx, objKey); delErr != nil && !errors.Is(delErr, memstore.ErrObjectNotExist) {
				slog.Warn("memory push failed to delete its unpublished object",
					"profile", s.Profile, "ref", memstore.MainRef, "object", objectName, "error", delErr)
			}
		}
		if errors.Is(err, memstore.ErrCASLost) {
			return ErrFetchFirst
		}
		return fmt.Errorf("swapping the pointer: %w", err)
	}
	return nil
}

// Fetch brings the published tip's objects into the local repo without moving
// a ref, and returns the tip. A missing, undecryptable, or corrupt bundle, or
// one without the tip, fails loudly. A bundle a newer push pruned is not
// missing: see fetchObjects.
func (s *Syncer) Fetch(ctx context.Context, wantSHA, wantRef string) (string, error) {
	if wantRef != "" && wantRef != memstore.MainRef {
		return "", fmt.Errorf("%w, got %q", memstore.ErrUnsupportedRef, wantRef)
	}
	ptr, _, err := s.CurrentPointer(ctx)
	if err != nil {
		return "", err
	}
	if ptr == nil {
		return "", fmt.Errorf("no memory is published for profile %q", s.Profile)
	}
	if wantSHA != "" && wantSHA != ptr.Tip {
		return "", fmt.Errorf("the published tip is %s, not %s", ptr.Tip, wantSHA)
	}
	have, err := s.Repo.HasCommit(ctx, ptr.Tip)
	if err != nil {
		return "", err
	}
	if !have {
		if err := s.fetchObjects(ctx, ptr); err != nil {
			return "", err
		}
	}
	return ptr.Tip, nil
}

// fetchObjects brings ptr's tip into the local repo without moving a ref. A
// bundle that unpacks cleanly but does not hold ptr's tip fails: the pointer
// and its object disagree, and a fetch that reports the tip must have it.
//
// A reader can lose a race with a writer: after it reads ptr, another push
// publishes a newer pointer and prunes the object ptr names. Pushes only fast
// forward and every bundle holds full history, so the newer bundle holds ptr's
// tip too. The reader reads the pointer again, once, fetches that object, and
// succeeds when ptr's tip is then present.
func (s *Syncer) fetchObjects(ctx context.Context, ptr *memstore.Pointer) error {
	err := s.unbundle(ctx, ptr)
	if err == nil {
		have, err := s.Repo.HasCommit(ctx, ptr.Tip)
		if err != nil {
			return err
		}
		if !have {
			return fmt.Errorf("the stored object %s does not hold the published tip %s", ptr.Object, ptr.Tip)
		}
		return nil
	}
	if !errors.Is(err, memstore.ErrObjectNotExist) {
		return err
	}
	next, _, err := s.CurrentPointer(ctx)
	if err != nil {
		return err
	}
	if next == nil || next.Object == ptr.Object {
		return fmt.Errorf("the stored object %s is missing", ptr.Object)
	}
	if err := s.unbundle(ctx, next); err != nil {
		if errors.Is(err, memstore.ErrObjectNotExist) {
			return fmt.Errorf("the stored object %s is missing", next.Object)
		}
		return err
	}
	have, err := s.Repo.HasCommit(ctx, ptr.Tip)
	if err != nil {
		return err
	}
	if !have {
		return fmt.Errorf("the published memory moved to %s while fetching, and its history does not hold %s", next.Tip, ptr.Tip)
	}
	return nil
}

// unbundle downloads the object ptr names, opens it with the backend's
// identity, and adds its objects to the local repo. A missing object is
// memstore.ErrObjectNotExist.
func (s *Syncer) unbundle(ctx context.Context, ptr *memstore.Pointer) error {
	objKey, err := s.objectKey(ptr.Object)
	if err != nil {
		return err
	}
	rc, err := s.Backend.GetObject(ctx, objKey)
	if errors.Is(err, memstore.ErrObjectNotExist) {
		return err
	}
	if err != nil {
		return fmt.Errorf("downloading the bundle: %w", err)
	}
	defer func() { _ = rc.Close() }()
	ciphertext, err := io.ReadAll(rc)
	if err != nil {
		return fmt.Errorf("downloading the bundle: %w", err)
	}
	plaintext, err := s.Backend.Open(ctx, ciphertext)
	if err != nil {
		return err
	}
	if err := s.Repo.Unbundle(ctx, plaintext); err != nil {
		return err
	}
	return nil
}
