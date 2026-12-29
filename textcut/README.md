# textcut

Truncates text by terminal cell width without cutting a character or counting ANSI escape codes.

## Cut styled text to fit

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/textcut"
)

func main() {
	// Prints "hello w…".
	fmt.Println(textcut.String("hello world", 8, "…"))

	// ANSI escape codes do not use any of the eight cells.
	styled := "\x1b[31mhello world\x1b[0m"
	fmt.Println(textcut.String(styled, 8, "…"))
}
```
