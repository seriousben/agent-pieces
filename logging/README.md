# logging

Keeps recent log lines in memory, renders them into a fenced block a chat surface cannot break, and leaves a crashed run's last lines on disk for the next start.

## Keep the log in memory and show it

```go
package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/seriousben/agent-pieces/logging"
)

func main() {
	ring := logging.NewRing(500)
	// The handler copies each record into the ring and still logs to stderr.
	base := slog.NewTextHandler(os.Stderr, nil)
	log := slog.New(logging.NewHandler(base, ring))

	log.Warn("the turn failed", "session", "s1")

	// The tail is kept when the block is too long, and backtick runs inside a
	// record cannot close the fences.
	fmt.Println(logging.Render(ring.Records(), 4000))
}
```

## Recover the lines of a run that crashed

```go
package main

import (
	"fmt"
	"log/slog"

	"github.com/seriousben/agent-pieces/logging"
)

func main() {
	// A clean stop removes the marker and the run's file. A marker found here
	// means the process before this one died, so its lines come back and the
	// file is kept as crash.log.
	runLog, prior, err := logging.OpenRunLog("state")
	if err != nil {
		slog.Error("opening the run log", "error", err)
		return
	}
	for _, line := range prior.Lines {
		fmt.Println(line)
	}

	// Each record written here lands on disk as it is logged, so a panic or a
	// kill still leaves every line the run logged.
	runLog.Append(logging.LogRecord{
		Level:   slog.LevelError,
		Message: "shutting down",
	})
	defer func() { _ = runLog.Stop() }()
}
```
