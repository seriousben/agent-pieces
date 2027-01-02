package toolpolicy

import (
	"sort"
	"strings"
)

// MatchGlob matches a pattern against a string where * matches any sequence of
// characters, including /. An empty pattern matches everything.
func MatchGlob(pattern, s string) bool {
	if pattern == "" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == s
	}

	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]

	last := parts[len(parts)-1]
	if !strings.HasSuffix(s, last) {
		return false
	}
	s = s[:len(s)-len(last)]

	for _, part := range parts[1 : len(parts)-1] {
		if part == "" {
			continue
		}
		idx := strings.Index(s, part)
		if idx < 0 {
			return false
		}
		s = s[idx+len(part):]
	}
	return true
}

// literalLen counts the characters of a pattern that are not `*`. It is the
// specificity score for two globs that both match a name.
func literalLen(pattern string) int {
	return len(pattern) - strings.Count(pattern, "*")
}

// surfaceTier ranks the two blocks a resolver reads: a base entry is 0 and a
// surface entry is 1. A surface pattern beats a base pattern of the same
// specificity, so a surface block narrows one surface without repeating the
// whole base block.
const (
	baseTier    = 0
	surfaceTier = 1
)

// globEntry is one glob entry of a tools block.
type globEntry struct {
	pattern  string
	exposure Exposure
	tier     int
}

// outranks reports whether a beats b for a name both match: more literal
// characters wins, then the surface block, then the more restrictive value.
func (a globEntry) outranks(b globEntry) bool {
	if al, bl := literalLen(a.pattern), literalLen(b.pattern); al != bl {
		return al > bl
	}
	if a.tier != b.tier {
		return a.tier > b.tier
	}
	return a.exposure.restrictiveRank() < b.exposure.restrictiveRank()
}

// Resolver answers the exposure of a tool name from one profile's tools block,
// read for one session surface. Build it once from the live configuration; it
// does not change afterwards.
type Resolver struct {
	exact map[string]Exposure
	globs []globEntry
	// surfaceExact holds the session surface's block. Its names beat the base
	// block outright, so a surface can hand back a tool the base declares.
	surfaceExact map[string]Exposure
	known        []string
	// modelOnly is the set of tools that must be called as tools, never from a
	// script.
	modelOnly map[string]bool
	// scriptUnavailable hides every script entry.
	scriptUnavailable bool
	// surface is the session surface whose block applies, or "" for none.
	surface string
}

// Option adjusts a Resolver at construction.
type Option func(*Resolver)

// WithoutControlServer resolves every `script` entry as hidden. A process that
// owns no session cannot dispatch a script call, so the tool is not callable
// and is not listed.
func WithoutControlServer() Option {
	return func(r *Resolver) { r.scriptUnavailable = true }
}

// ForSurface applies the block a session surface names. A surface no block
// names leaves the base block as it is, which is why an unknown surface fails
// closed: it loses no tool and gains none.
func ForSurface(surface string) Option {
	return func(r *Resolver) { r.surface = surface }
}

// New builds a Resolver from a tools block, the known tool names, and the
// names of the model-only tools. The precedence lives in Resolve.
func New(cfg ToolsConfig, known, modelOnly []string, opts ...Option) *Resolver {
	r := &Resolver{
		exact:        make(map[string]Exposure, len(cfg.Direct)+len(cfg.Script)+len(cfg.Deferred)+len(cfg.Hidden)),
		surfaceExact: make(map[string]Exposure),
		known:        known,
		modelOnly:    make(map[string]bool, len(modelOnly)),
	}
	for _, name := range modelOnly {
		r.modelOnly[name] = true
	}
	for _, opt := range opts {
		opt(r)
	}

	r.load(cfg, baseTier, r.exact)
	if r.surface != "" {
		if block, ok := cfg.Surfaces[r.surface]; ok {
			r.load(block, surfaceTier, r.surfaceExact)
		}
	}
	return r
}

// load reads one block into an exact map and the glob list. Validation rejects
// a name under two values. Until it runs, the more restrictive value wins, so a
// duplicate never widens access.
func (r *Resolver) load(cfg ToolsConfig, tier int, exact map[string]Exposure) {
	for _, e := range cfg.groups() {
		for _, entry := range e.names {
			if strings.Contains(entry, "*") {
				r.globs = append(r.globs, globEntry{pattern: entry, exposure: e.exposure, tier: tier})
				continue
			}
			if prev, ok := exact[entry]; !ok || e.exposure.restrictiveRank() < prev.restrictiveRank() {
				exact[entry] = e.exposure
			}
		}
	}
}

// Resolve returns the exposure of name: an exact surface entry beats everything,
// then an exact base entry, then the glob with more non-`*` characters, with the
// surface block winning a tie and the more restrictive value winning what is
// still tied (hidden, then script, then deferred, then direct). A name that
// matches no entry is hidden.
func (r *Resolver) Resolve(name string) Exposure {
	if e, ok := r.surfaceExact[name]; ok {
		return r.effective(e)
	}
	if e, ok := r.exact[name]; ok {
		return r.effective(e)
	}
	best, found := globEntry{}, false
	for _, g := range r.globs {
		if !MatchGlob(g.pattern, name) {
			continue
		}
		if !found || g.outranks(best) {
			best, found = g, true
		}
	}
	if !found {
		return Hidden
	}
	return r.effective(best.exposure)
}

// effective folds in the process-level rule that a script entry is hidden
// where no session can dispatch it.
func (r *Resolver) effective(e Exposure) Exposure {
	if e == Script && r.scriptUnavailable {
		return Hidden
	}
	return e
}

// Declares reports whether name goes to the model in every request.
func (r *Resolver) Declares(name string) bool {
	return r.Resolve(name) == Direct
}

// Callable reports whether a script may call name through the script runner. A
// model-only tool is never callable from a script, even when it is direct.
func (r *Resolver) Callable(name string) bool {
	return !r.ModelOnly(name) && r.Resolve(name) != Hidden
}

// ModelOnly reports whether name is a tool that must be called as a tool, not
// from a script.
func (r *Resolver) ModelOnly(name string) bool {
	return r.modelOnly[name]
}

// Direct returns the names the model receives, sorted. It is the known tools
// whose exposure is direct, plus any exact direct entry the process does not
// know how to build.
func (r *Resolver) Direct() []string { return r.namesWith(Direct) }

// Script returns the names a script may call, sorted.
func (r *Resolver) Script() []string { return r.namesWith(Script) }

// namesWith returns the known names plus literal entries with the given
// exposure, sorted and deduplicated.
func (r *Resolver) namesWith(want Exposure) []string {
	seen := make(map[string]bool, len(r.known)+len(r.exact)+len(r.surfaceExact))
	out := make([]string, 0, len(r.known))
	add := func(name string) {
		if seen[name] || r.Resolve(name) != want {
			return
		}
		// A declared model-only tool is in Direct(), which is what the prompt
		// lists; a script call to it is refused elsewhere.
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range r.known {
		add(name)
	}
	for name := range r.exact {
		add(name)
	}
	for name := range r.surfaceExact {
		add(name)
	}
	sort.Strings(out)
	return out
}

// Glob is one wildcard entry with its resolved exposure.
type Glob struct {
	Pattern  string
	Exposure Exposure
}

// OrderedGlobs returns the wildcard entries in the order Resolve considers them
// for this session, one entry per pattern. A consumer that meets a name this
// resolver never saw (an MCP tool) picks the first match and gets the same
// answer Resolve would give.
func (r *Resolver) OrderedGlobs() []Glob {
	globs := make([]globEntry, len(r.globs))
	copy(globs, r.globs)
	sort.SliceStable(globs, func(i, j int) bool {
		return globs[i].outranks(globs[j])
	})
	seen := make(map[string]bool, len(globs))
	out := make([]Glob, 0, len(globs))
	for _, g := range globs {
		// A pattern written in the base block and again in the surface block is
		// one entry here: the surface's reading comes first and is the answer.
		if seen[g.pattern] {
			continue
		}
		seen[g.pattern] = true
		out = append(out, Glob{Pattern: g.pattern, Exposure: g.exposure})
	}
	return out
}
