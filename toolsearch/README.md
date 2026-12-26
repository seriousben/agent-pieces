# toolsearch

A zero-dependency BM25 ranker for an agent's tools, in the small, sharp style the rest of the harness is built in.

## Rank a tool query

```go
package main

import (
	"encoding/json"
	"fmt"

	"github.com/seriousben/agent-pieces/toolsearch"
)

func main() {
	docs := []toolsearch.Document{
		{
			Name:        "web_search",
			Description: "Search the web and return pages.",
			// The schema's property names and descriptions are indexed too.
			Parameters: json.RawMessage(`{"type":"object","properties":{
				"query":{"type":"string","description":"The search terms."}}}`),
		},
		{
			Name:        "read",
			Description: "Read a file from disk.",
		},
	}

	// Best match first; an empty, unmatched query returns no matches.
	for _, match := range toolsearch.Rank("search the web", docs, toolsearch.DefaultLimit) {
		fmt.Println(match.Name, match.Score)
	}
}
```
