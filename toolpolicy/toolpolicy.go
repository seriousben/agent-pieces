// Package toolpolicy decides which tools a profile declares to the model and
// which tools a script may call.
//
// Exposure is explicit configuration per profile, per tool. A tool is:
//
//   - direct: declared to the model, and callable from a script;
//   - deferred: not declared, found by pi's `tool_search`, callable from a
//     script;
//   - script: not declared directly, callable from the pi script runner;
//   - hidden: neither (also the value for any name no entry matches).
//
// A profile's block also carries per-surface overrides, the same four values
// keyed by the surface a session runs on, so a tool reaches a chat session
// and not a control run (ToolsConfig.Surfaces).
//
// A tool property, not configuration, marks a tool model-only: it is declared,
// and no script may call it.
package toolpolicy

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// legacyWarnOnce keeps the plain-list warning to one line per process.
var legacyWarnOnce sync.Once

// Exposure is a tool's exposure value.
type Exposure string

const (
	// Direct declares the tool to the model and makes it callable from a
	// script.
	Direct Exposure = "direct"

	// Deferred keeps the tool out of the declared set and lets pi's tool_search
	// load it on demand. It never widens a name: a name no entry matches is
	// hidden, not deferred.
	Deferred Exposure = "deferred"

	// Script keeps the tool out of the direct tool list and lets the pi script
	// runner call it.
	Script Exposure = "script"

	// Hidden exposes the tool nowhere. It is also the value for any tool name
	// that matches no configured entry.
	Hidden Exposure = "hidden"
)

// restrictiveRank orders values by restrictiveness: a lower rank is more
// restrictive. It breaks a tie between two globs of equal specificity.
func (e Exposure) restrictiveRank() int {
	switch e {
	case Hidden:
		return 0
	case Script:
		return 1
	case Deferred:
		return 2
	case Direct:
		return 3
	}
	return 0
}

// The surfaces a tools block may name. It is a closed set, matching the surface
// a session records and the terminal's own resolve, so a typo fails the config
// load instead of matching no session at all.
const (
	// SurfaceDiscord is a session a Discord adapter owns.
	SurfaceDiscord = "discord"
	// SurfaceControl is a session the server owns with no adapter drawing it.
	SurfaceControl = "control"
	// SurfaceTerminal is pi running in a person's own pane.
	SurfaceTerminal = "terminal"
)

// SurfaceNames lists every surface a block may name, sorted.
func SurfaceNames() []string {
	return []string{SurfaceControl, SurfaceDiscord, SurfaceTerminal}
}

// ToolsConfig is a profile's `tools` block: the tool names and globs that make
// the tools direct, deferred, script, and hidden.
//
//	profiles:
//	  coder:
//	    tools:
//	      direct: [read, write, edit, bash, grep, find, ls]
//	      deferred: ["mcp__linear__list_*"]
//	      script: [fetch, web_search]
//	      hidden: ["mcp__linear__delete_*"]
//	      surfaces:
//	        discord:
//	          direct: [show_file]
//
// An entry is an exact tool name or a glob, where `*` matches any run of
// characters. A name that matches no entry is hidden. An empty or missing
// block is a validation error: exposure is explicit.
//
// Surfaces adds entries for one session surface. They sit on top of the base
// block: a surface entry wins for the names it matches, and every other name
// keeps its base exposure. Writing a name under a surface's `hidden` is how a
// base `direct` tool is taken away on that surface.
type ToolsConfig struct {
	Direct   []string `yaml:"direct,omitempty" json:"direct,omitempty"`
	Script   []string `yaml:"script,omitempty" json:"script,omitempty"`
	Deferred []string `yaml:"deferred,omitempty" json:"deferred,omitempty"`
	Hidden   []string `yaml:"hidden,omitempty" json:"hidden,omitempty"`
	// Surfaces holds one block per session surface. A block cannot carry
	// Surfaces itself: surfaces do not nest.
	Surfaces map[string]ToolsConfig `yaml:"surfaces,omitempty" json:"surfaces,omitempty"`

	// legacy records that the block was decoded from the old `tools: [a, b]`
	// list. It is not configuration.
	legacy bool
}

// Block is one tools block with the surface it applies to: "" for the base
// block, else the surface name.
type Block struct {
	Surface string
	Config  ToolsConfig
}

// Blocks lists the base block first, then each surface block, surfaces sorted.
// It is the reading a caller walks to check every block a session can use.
func (c ToolsConfig) Blocks() []Block {
	out := []Block{{Config: c}}
	surfaces := make([]string, 0, len(c.Surfaces))
	for surface := range c.Surfaces {
		surfaces = append(surfaces, surface)
	}
	sort.Strings(surfaces)
	for _, surface := range surfaces {
		out = append(out, Block{Surface: surface, Config: c.Surfaces[surface]})
	}
	return out
}

// Empty reports whether the block names no tool at all.
func (c ToolsConfig) Empty() bool {
	return len(c.Direct) == 0 && len(c.Script) == 0 && len(c.Deferred) == 0 &&
		len(c.Hidden) == 0 && len(c.Surfaces) == 0
}

// entryGroup is one value of the block: the entries that carry one exposure.
type entryGroup struct {
	names    []string
	exposure Exposure
}

// groups lists the block's three values in a fixed order, so resolution and
// validation behave the same on every run.
func (c ToolsConfig) groups() []entryGroup {
	return []entryGroup{
		{c.Direct, Direct},
		{c.Script, Script},
		{c.Deferred, Deferred},
		{c.Hidden, Hidden},
	}
}

// Declares reports whether the block makes name direct, resolving globs the
// same way a Resolver does. It needs no process catalog, so a config check can
// ask the question without building one.
func (c ToolsConfig) Declares(name string) bool {
	return New(c, nil, nil).Declares(name)
}

// Legacy reports whether the block was decoded from a plain list of tool
// names, which reads as `direct: [a, b]`.
func (c ToolsConfig) Legacy() bool { return c.legacy }

// legacyMapping renders the new-shape block for a legacy list, for the
// migration warning and the validation error.
func legacyMapping(direct []string) string {
	return "tools:\n  direct: [" + strings.Join(direct, ", ") + "]"
}

// UnmarshalYAML decodes both shapes: a plain list of names (read as direct,
// with one warning) and the exposure block (`direct`, `script`, `hidden`).
// Unknown keys are rejected here so a typo inside the block fails like any
// other unknown field.
func (c *ToolsConfig) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		// `tools:` with no value. Leave the block empty; validation reports it.
		if node.Tag != "!!null" {
			return fmt.Errorf("tools must be a list (legacy) or a mapping with direct, script, and hidden")
		}
		*c = ToolsConfig{}
		return nil
	case yaml.SequenceNode:
		var names []string
		if err := node.Decode(&names); err != nil {
			return err
		}
		*c = ToolsConfig{Direct: names, legacy: true}
		// One warning per process: config is decoded at startup (local and
		// remote) and again on every reload, and the message never changes.
		legacyWarnOnce.Do(func() {
			slog.Warn("legacy tools list: read as direct exposure; replace it with the tools block", "replacement", legacyMapping(names))
		})
		return nil
	case yaml.MappingNode:
		var block ToolsConfig
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if seen[key] {
				return fmt.Errorf("tools: duplicate key %q", key)
			}
			seen[key] = true
			if key == "surfaces" {
				var blocks map[string]ToolsConfig
				if err := node.Content[i+1].Decode(&blocks); err != nil {
					return fmt.Errorf("tools.surfaces: %w", err)
				}
				for name, surfaceBlock := range blocks {
					if len(surfaceBlock.Surfaces) != 0 {
						return fmt.Errorf("tools.surfaces.%s: surfaces cannot nest", name)
					}
				}
				block.Surfaces = blocks
				continue
			}
			var names []string
			if err := node.Content[i+1].Decode(&names); err != nil {
				return fmt.Errorf("tools.%s: %w", key, err)
			}
			switch key {
			case "direct":
				block.Direct = names
			case "script":
				block.Script = names
			case "deferred":
				block.Deferred = names
			case "hidden":
				block.Hidden = names
			default:
				return fmt.Errorf("tools: unknown field %q (expected direct, script, deferred, hidden, or surfaces)", key)
			}
		}
		*c = block
		return nil
	default:
		return fmt.Errorf("tools must be a list (legacy) or a mapping with direct, script, and hidden")
	}
}

// DefaultDirect is the direct list of the built-in default profile, the one
// used when no configuration defines `default`. It is explicit, so a
// new built-in tool reaches nobody until a profile names it.
func DefaultDirect() []string {
	return []string{
		"read", "write", "edit", "bash", "grep", "find", "ls", "fetch",
		"web_search", "agent", "session_inspect", "session_search",
		"show_widget",
	}
}

// DefaultToolsConfig returns the tools block of the built-in default profile.
func DefaultToolsConfig() ToolsConfig {
	return ToolsConfig{Direct: DefaultDirect()}
}

// MCPToolPrefix is the name prefix of every MCP tool. A call whose name starts
// with it belongs to an MCP server, not to the static registry.
const MCPToolPrefix = "mcp__"

// MCPServer returns the server of an mcp__<server>__<tool> name or glob, and
// reports false for any other name. It is the one split of an MCP tool name, so
// validation, the exposure side, and the client cannot disagree about where a
// server name ends.
func MCPServer(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, MCPToolPrefix)
	if !ok {
		return "", false
	}
	server, _, ok := strings.Cut(rest, "__")
	if !ok || server == "" {
		return "", false
	}
	return server, true
}

// MCPDisplayName is the name a person reads for an MCP tool: `server/tool`. The
// wire name stays `mcp__server__tool` because a provider needs that shape. A name
// that is not an MCP name comes back unchanged.
func MCPDisplayName(name string) string {
	rest, ok := strings.CutPrefix(name, MCPToolPrefix)
	if !ok {
		return name
	}
	server, tool, ok := strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return name
	}
	return server + "/" + tool
}

// Catalog is what the running process knows about its tools, for validation
// and for expanding globs into names.
type Catalog struct {
	// Known is every tool name a profile may reference: built-in tools,
	// runtime-injected tools, and MCP tools (mcp__<server>__<tool>).
	Known []string
	// ModelOnly names the known tools that must be called as tools, never from a
	// script.
	ModelOnly []string
	// MCPServers names the configured MCP servers.
	MCPServers []string
	// ReachableMCPServers names the MCP servers the profile's credentials can
	// use. An MCP server outside this list is an error for that profile.
	ReachableMCPServers []string
	// CodemodeEnabled reports whether code mode is on. A script entry without
	// it is unreachable.
	CodemodeEnabled bool
}
