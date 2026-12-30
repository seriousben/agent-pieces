# skill

Loads Agent Skills from project, config and user tiers, resolves which copy of a name wins, and renders the prompt catalog.

## Discover skills and render the catalog

```go
package main

import (
	"fmt"

	"github.com/seriousben/agent-pieces/skill"
)

func main() {
	// Tiers in precedence order: config directory, project directories up to
	// the git root, then the user-global roots (~/.agents, ~/.pi/agent,
	// ~/.claude). A nil names list means every config-tier skill.
	skills, errs, conflicts := skill.DiscoverAllReport("/work/project", "/config", nil)

	// A name two tiers define differently is reported, so a caller can warn
	// instead of silently running the shadowed copy.
	for _, c := range conflicts {
		fmt.Println("conflict:", c.Name, "from", c.Winner.FilePath)
	}
	for _, e := range errs {
		fmt.Println("dropped:", e.Name, e.Detail)
	}

	// The catalog block that goes into a system prompt.
	fmt.Println(skill.FormatForPrompt(skills))
}
```

## Expand a /skill: directive

```go
func expand(text string, skills []*skill.Skill) (string, error) {
	// "/skill:deploy to staging" reads deploy's SKILL.md and appends the
	// rest as the user instruction. Any other text comes back unchanged.
	return skill.Resolve(text, skills)
}
```

## Keep the project-first order

```go
// DiscoverLayered reads the project directories before the config directory,
// so a repository's own skill wins a name. Merging is the same either way:
// an earlier tier wins, and identical copies are not a conflict.
skills, errs, conflicts := skill.DiscoverLayered(cwd, configDir, names, skill.GlobalPaths())
```
