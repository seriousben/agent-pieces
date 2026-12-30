# memgit

Syncs a git repository through an encrypted object store, and serves it over git's remote helper and smart HTTP protocols.

## Push a clone to a bucket

```go
package main

import (
	"context"
	"log"

	"github.com/seriousben/agent-pieces/memgit"
	"github.com/seriousben/agent-pieces/memgit/memstore"
)

// backend is the bucket plus the sealer: only ciphertext leaves the host.
type backend struct {
	*memstore.GCSBucket
	*memstore.AgeSealer
}

func push(ctx context.Context, dir string, bucket *memstore.GCSBucket, sealer *memstore.AgeSealer) error {
	repo, err := memgit.Open(ctx, dir)
	if err != nil {
		return err
	}

	syncer := &memgit.Syncer{Repo: repo, Profile: "notes", Backend: backend{bucket, sealer}}

	// The push is a fast-forward check, a full-history bundle, and a
	// compare-and-swap on the pointer. A stale tip returns memgit.ErrFetchFirst.
	if err := syncer.Push(ctx, "refs/heads/main", memstore.MainRef); err != nil {
		log.Fatal(err)
	}
	return nil
}
```

## Fetch the published tip

```go
func fetch(ctx context.Context, syncer *memgit.Syncer) (string, error) {
	// Fetch adds the published objects to the local repository and moves no ref.
	return syncer.Fetch(ctx, "", memstore.MainRef)
}
```

## Serve a published memory over smart HTTP

```go
import "io"

func serve(ctx context.Context, dir string, b backend, body io.Reader, w io.Writer) error {
	// BuildBare makes a bare repository holding the published tip, and returns
	// the syncer that publishes from it.
	syncer, _, err := memgit.BuildBare(ctx, dir, "notes", b)
	if err != nil {
		return err
	}

	// One request: upload-pack for a clone, receive-pack for a push. advertise
	// answers an info/refs request instead of a request body.
	return syncer.Repo.ServeStateless(ctx, memgit.UploadPack, false, body, w)
}
```
