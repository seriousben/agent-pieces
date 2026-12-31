# fileshare

Serves a file over a signed link that expires, instead of a chat upload, with a deny-list policy for what may leave the machine.

## Mint a link and verify it

```go
package main

import (
	"fmt"
	"log"

	"github.com/seriousben/agent-pieces/fileshare"
)

func main() {
	// The key lives in memory, so every link dies when the process does.
	iss, err := fileshare.NewRandomIssuer(fileshare.DefaultTTL)
	if err != nil {
		log.Fatal(err)
	}

	token, err := iss.Mint(fileshare.Claims{
		Dir:       fileshare.DirGet,
		SessionID: "s1",
		Path:      "/work/report.pdf",
		Name:      "report.pdf",
	})
	if err != nil {
		log.Fatal(err)
	}

	claims, err := iss.Verify(token)
	fmt.Println(claims.Name, err)
}
```

## Serve the routes

```go
package main

import (
	"context"
	"io"
	"net/http"

	"github.com/seriousben/agent-pieces/fileshare"
)

// openFile is yours: it reads a path out of the session.
func openFile(ctx context.Context, sessionID, path string) (io.ReadCloser, int64, error) {
	return nil, 0, nil
}

func mount(mux *http.ServeMux, iss *fileshare.Issuer, policy fileshare.Policy) {
	mux.Handle("/", fileshare.Routes(fileshare.HandlerDeps{
		Issuer: iss,
		// The policy is checked when a link is minted and again when it is used.
		PolicyAt: func(context.Context, string) fileshare.Policy { return policy },
		OpenFile: openFile,
	}))
}
```

## Deny a path before it leaves

```go
package main

import (
	"context"
	"log"

	"github.com/seriousben/agent-pieces/fileshare"
)

func main() {
	// The policy follows symlinks first, so a link cannot be retargeted
	// between the check and the serve.
	p := fileshare.Policy{
		Roots:     []string{"/etc/keys"},
		Workspace: "/work",
	}
	resolved, err := p.Check(context.Background(), "~/.ssh/id_ed25519")
	log.Println(resolved, err)
}
```

## Record what happened

```go
// The log writes to a share_events table you create:
//
//	CREATE TABLE share_events (
//	    id INTEGER PRIMARY KEY AUTOINCREMENT,
//	    created_at INTEGER NOT NULL,
//	    kind TEXT NOT NULL,
//	    session_id TEXT,
//	    profile TEXT,
//	    detail TEXT,
//	    outcome TEXT NOT NULL,
//	    reason TEXT,
//	    bytes INTEGER NOT NULL DEFAULT 0
//	);
log := sharelog.New(db, 60*24*time.Hour)
log.Record(ctx, sharelog.Event{
	Kind:    sharelog.KindDownload,
	Session: "s1",
	Detail:  "/work/report.pdf",
	Outcome: sharelog.OutcomeServed,
	Bytes:   1024,
})
```
