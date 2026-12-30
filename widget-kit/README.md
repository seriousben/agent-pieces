# widget-kit

Declarative widget specs: a small JSON-Schema subset, answer validation, a browser form kit, and answer tokens bound to one widget and session.

## Parse a spec and validate an answer

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/widget-kit/widget"
)

func main() {
	// Specs are YAML or JSON, with caps on size, depth and node count.
	spec, err := widget.ParseSpec([]byte("kind: confirm\ntitle: Deploy\n"))
	if err != nil {
		panic(err)
	}

	// The answer a form submits is checked against the same spec.
	if err := widget.ValidatePayload(spec, map[string]any{"choice": "confirm"}); err != nil {
		panic(err)
	}
	fmt.Println("native:", widget.NativeRenderable(spec))
}
```

## Bind an answer to one widget and session

```go
package main

import (
	"time"

	"github.com/seriousben/agent-pieces/widget-kit/widget/token"
)

func bind(sessionID string) (string, string) {
	widgetID, err := token.WidgetID()
	if err != nil {
		panic(err)
	}
	iss := token.NewIssuer(token.DefaultTTL)

	// The token travels in the URL fragment and comes back in the
	// X-Widget-Token header, never in a form field.
	tok, err := iss.Mint(widgetID, sessionID)
	if err != nil {
		panic(err)
	}

	// Verify refuses a token minted for another widget, another session, or
	// past its TTL.
	if err := iss.Verify(tok, widgetID, sessionID, time.Now()); err != nil {
		panic(err)
	}
	return widgetID, tok
}
```

## Expand a named template

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/widget-kit/widget/template"
)

func main() {
	// Empty override directory: the embedded defaults only.
	reg := template.New("")

	// Params fill a leaf value; the result is still a spec, so it goes
	// through ParseSpec before anything renders it.
	spec, err := reg.Expand("confirm", map[string]any{"title": "Deploy?", "body": "This restarts the service."})
	if err != nil {
		panic(err)
	}
	fmt.Println(spec)
}
```
