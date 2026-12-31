# approval-sanitize

Flattens untrusted text so it cannot forge a line, a label, or a terminal escape in an approval prompt.

## Flatten a value before it is shown

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/approval-sanitize"
)

func main() {
	// A newline becomes a space, so the value stays on one line.
	fmt.Println(event.SanitizeApprovalValue("ok\nTarget: x", 0))

	// A CSI escape is removed, and the text is cut to 8 runes without
	// splitting one.
	fmt.Println(event.SanitizeApprovalValue("\x1b[31mred\x1b[0m and more text", 8))
}
```
