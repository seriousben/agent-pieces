# toolpolicy

Decides which tools a profile declares to the model, which a script may call, and which stay hidden, with per-surface overrides.

## Resolve a profile's tool exposure

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/toolpolicy"
)

func main() {
	// The same block a profile's config holds: names and globs per exposure.
	cfg := toolpolicy.ToolsConfig{
		Direct:   []string{"read", "bash", "grep"},
		Script:   []string{"fetch", "web_search"},
		Hidden:   []string{"mcp__linear__delete_*"},
		Surfaces: map[string]toolpolicy.ToolsConfig{
			// A chat session gets a file-sharing tool the base block lacks,
			// and loses the shell.
			"discord": {Direct: []string{"show_file"}, Hidden: []string{"bash"}},
		},
	}

	known := []string{"read", "bash", "grep", "fetch", "web_search", "show_file"}
	res := toolpolicy.New(cfg, known, nil, toolpolicy.ForSurface("discord"))

	// A name no entry matches is hidden, so a new tool reaches nobody until a
	// profile names it.
	fmt.Println(res.Resolve("bash"))       // hidden
	fmt.Println(res.Declares("show_file")) // true
	fmt.Println(res.Direct())              // [grep read show_file]
}
```

## Validate a block against the tool set

```go
cat := toolpolicy.Catalog{
	Known:               []string{"read", "bash"},
	MCPServers:          []string{"linear"},
	ReachableMCPServers: []string{"linear"},
}

// Reports the profile name and the entry that broke a rule.
err := toolpolicy.Validate("coder", cfg, cat)
```

## Decode a tools block from YAML

```go
var block toolpolicy.ToolsConfig
err := yaml.Unmarshal([]byte("direct: [read, bash]\nhidden: ['mcp__*__delete_*']\n"), &block)
```
