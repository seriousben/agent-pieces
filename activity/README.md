# activity

Tracks an agent's live state and renders status lines for different user interfaces.

## Track a turn

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/activity"
)

func main() {
	store := activity.NewStore("session-1", nil)
	store.RunStart(true, 1000)
	store.RunModel(1100)
	store.ToolOpen("call-1", "read", 1200)

	// Prints "waiting for tool call [45s]".
	fmt.Println(activity.Line(store.Snapshot(), 47000))

	store.ToolClose("call-1", 47500)
	store.RunEnd(48000, false)
}
```
