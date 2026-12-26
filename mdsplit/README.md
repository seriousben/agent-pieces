# mdsplit

Splits long markdown into chunks that fit a byte limit without breaking code fences, tables, or headings, taken from a coding harness built for long sessions.

## Split markdown to a byte limit

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/mdsplit"
)

func main() {
	text := "# Title\n\nSome prose.\n\n| a | b |\n| - | - |\n| 1 | 2 |\n"
	// SplitAll keeps each chunk at or under 40 bytes and ends chunks at
	// a newline, before a code fence or table, or at a heading.
	for i, chunk := range mdsplit.SplitAll(text, 40) {
		fmt.Printf("--- chunk %d ---\n%s", i, chunk)
	}
}
```

## Pick a split point yourself

```go
// FindSplitPoint returns the byte offset to cut at, never past limit.
idx := mdsplit.FindSplitPoint(text, 2000)
head, tail := text[:idx], text[idx:]
```
