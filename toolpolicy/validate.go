package toolpolicy

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// ValidateShape checks the parts of a tools block that need no process catalog:
// the block exists, names no empty entry, never names one name under two
// values, and names only real surfaces.
// Config load runs it for every profile; Validate adds the checks that
// need the tool set the process built.
func ValidateShape(profile string, cfg ToolsConfig) error {
	if cfg.Empty() {
		return fmt.Errorf("profile %q: a tools block is required (no entry means no tool is exposed), for example:\n%s", profile, legacyMapping(DefaultDirect()))
	}
	if err := validateShapeBlock(profile, "tools", cfg); err != nil {
		return err
	}
	// Surfaces sort so a config with two bad surface blocks fails the same way
	// on every run.
	surfaces := make([]string, 0, len(cfg.Surfaces))
	for surface := range cfg.Surfaces {
		surfaces = append(surfaces, surface)
	}
	sort.Strings(surfaces)
	for _, surface := range surfaces {
		if !slices.Contains(SurfaceNames(), surface) {
			return fmt.Errorf("profile %q: tools.surfaces: unknown surface %q (expected %s)",
				profile, surface, strings.Join(SurfaceNames(), ", "))
		}
		if err := validateShapeBlock(profile, "tools.surfaces."+surface, cfg.Surfaces[surface]); err != nil {
			return err
		}
	}
	return nil
}

// validateShapeBlock checks one block, the base one or a surface's: no empty
// entry, and no name under two values.
func validateShapeBlock(profile, path string, cfg ToolsConfig) error {
	seen := make(map[string]Exposure, len(cfg.Direct)+len(cfg.Script)+len(cfg.Deferred)+len(cfg.Hidden))
	for _, e := range cfg.groups() {
		for _, entry := range e.names {
			if entry == "" {
				return fmt.Errorf("profile %q: %s.%s: empty entry", profile, path, e.exposure)
			}
			if strings.Contains(entry, "*") {
				continue
			}
			if prev, ok := seen[entry]; ok && prev != e.exposure {
				return fmt.Errorf("profile %q: %s.%s: %q is already %s", profile, path, e.exposure, entry, prev)
			}
			seen[entry] = e.exposure
		}
	}
	return nil
}

// Validate checks one profile's tools block against a catalog's actual tool
// set. Every error names the profile and the entry. Config load checks the
// shape on its own with ValidateShape.
//
// The checks run on every reading a session can have: the base block when the
// profile has no surface block, else each surface. A surface block can add a
// script tool with the shell the base block lacks, and that is fine.
func Validate(profile string, cfg ToolsConfig, cat Catalog) error {
	if err := ValidateShape(profile, cfg); err != nil {
		return err
	}

	for _, surface := range validateSurfaces(cfg) {
		res := New(cfg, cat.Known, cat.ModelOnly, ForSurface(surface))
		path, block := "tools", cfg
		if surface != "" {
			path, block = "tools.surfaces."+surface, cfg.Surfaces[surface]
		}
		if err := validateExposure(profile, path, block, res, cat); err != nil {
			return err
		}
	}

	for _, entry := range blockEntries(cfg) {
		if err := validateMCPServer(profile, "tools", entry.name, entry.exposure, cat); err != nil {
			return err
		}
	}
	for _, surface := range sortedSurfaces(cfg) {
		for _, entry := range blockEntries(cfg.Surfaces[surface]) {
			if err := validateMCPServer(profile, "tools.surfaces."+surface, entry.name, entry.exposure, cat); err != nil {
				return err
			}
		}
	}

	for _, e := range cfg.groups() {
		for _, entry := range e.names {
			if err := validateEntry(profile, "tools", entry, e.exposure, cat); err != nil {
				return err
			}
		}
	}
	for _, surface := range sortedSurfaces(cfg) {
		for _, e := range cfg.Surfaces[surface].groups() {
			for _, entry := range e.names {
				if err := validateEntry(profile, "tools.surfaces."+surface, entry, e.exposure, cat); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// validateSurfaces returns the readings to check: the base block when the
// profile has no surface block, else every surface, since that is all a session
// can be.
func validateSurfaces(cfg ToolsConfig) []string {
	if len(cfg.Surfaces) == 0 {
		return []string{""}
	}
	return SurfaceNames()
}

// sortedSurfaces lists the surfaces the block names, sorted.
func sortedSurfaces(cfg ToolsConfig) []string {
	out := make([]string, 0, len(cfg.Surfaces))
	for surface := range cfg.Surfaces {
		out = append(out, surface)
	}
	sort.Strings(out)
	return out
}

// namedEntry is one entry of a block with its exposure, for the checks that
// depend only on the name.
type namedEntry struct {
	name     string
	exposure Exposure
}

// blockEntries lists every entry of one block in its declared order.
func blockEntries(cfg ToolsConfig) []namedEntry {
	var out []namedEntry
	for _, e := range cfg.groups() {
		for _, entry := range e.names {
			out = append(out, namedEntry{name: entry, exposure: e.exposure})
		}
	}
	return out
}

// validateExposure checks the rules that depend on how one reading resolves: a
// model-only tool is never a script tool, and a script tool needs code mode and
// a shell.
func validateExposure(profile, path string, block ToolsConfig, res *Resolver, cat Catalog) error {
	for _, name := range cat.ModelOnly {
		if res.Resolve(name) != Script {
			continue
		}
		if slices.Contains(block.Script, name) {
			return fmt.Errorf("profile %q: %s.script: %q is model-only, so a script cannot call it: put it under direct", profile, path, name)
		}
		return fmt.Errorf("profile %q: %s.script: a glob makes model-only tool %q a script tool: put it under direct", profile, path, name)
	}

	script := res.Script()
	if len(script) == 0 {
		return nil
	}
	if !cat.CodemodeEnabled {
		return fmt.Errorf("profile %q: %s.script: script tools need code mode: set codemode.enabled: true, or move %s under direct", profile, path, describeEntries(script))
	}
	if !res.Declares("bash") {
		return fmt.Errorf("profile %q: %s.script: a script calls tools from a shell, so bash must be direct: add bash under %s.direct, or move %s under direct", profile, path, path, describeEntries(script))
	}
	return nil
}

// validateMCPServer checks an MCP entry names a server this process knows and
// the profile can reach.
func validateMCPServer(profile, path, entry string, exposure Exposure, cat Catalog) error {
	server, ok := MCPServer(entry)
	if !ok {
		return nil
	}
	if !slices.Contains(cat.MCPServers, server) {
		return fmt.Errorf("profile %q: %s.%s: %q names MCP server %q, which is not configured under mcp_servers", profile, path, exposure, entry, server)
	}
	if !slices.Contains(cat.ReachableMCPServers, server) {
		return fmt.Errorf("profile %q: %s.%s: %q names MCP server %q, which this profile cannot reach: add the server's credential to the profile's credentials", profile, path, exposure, entry, server)
	}
	return nil
}

// validateEntry checks one entry: an exact name is a known tool, and a glob
// matches one. An mcp__<server>__ name or glob passes here; validateMCPServer
// checks its server.
func validateEntry(profile, path, entry string, exposure Exposure, cat Catalog) error {
	if _, ok := MCPServer(entry); ok {
		return nil
	}
	if strings.Contains(entry, "*") {
		if slices.ContainsFunc(cat.Known, func(name string) bool { return MatchGlob(entry, name) }) {
			return nil
		}
		return fmt.Errorf("profile %q: %s.%s: %q matches no known tool", profile, path, exposure, entry)
	}
	if !slices.Contains(cat.Known, entry) {
		return fmt.Errorf("profile %q: %s.%s: %q is not a known tool", profile, path, exposure, entry)
	}
	// pi's tool_search loads a deferred tool only when it is an MCP server's:
	// pi registers a server's tools itself, and a built-in tool is registered by
	// an installer that declares it directly or not at all.
	if exposure == Deferred {
		if _, ok := MCPServer(entry); !ok {
			return fmt.Errorf("profile %q: %s.deferred: %q is not an MCP tool, and only an MCP tool can be deferred: pi's tool_search loads a server's tools, and no installer registers one deferred yet", profile, path, entry)
		}
	}
	return nil
}

// describeEntries quotes entries for an error message, sorted.
func describeEntries(entries []string) string {
	quoted := make([]string, len(entries))
	for i, e := range entries {
		quoted[i] = fmt.Sprintf("%q", e)
	}
	sort.Strings(quoted)
	return strings.Join(quoted, ", ")
}
