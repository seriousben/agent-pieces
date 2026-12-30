package skill

// Follows the Agent Skills standard: https://agentskills.io/specification

import (
	"bytes"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/seriousben/agent-pieces/skill/definition"
)

// Skill represents a parsed SKILL.md file.
type Skill struct {
	Name        string
	Description string
	FilePath    string // absolute path to SKILL.md
	DirPath     string // absolute path to skill directory (parent of SKILL.md)

	// DisableModelInvocation keeps the skill out of the <available_skills>
	// prompt block. The skill stays discovered: a /skill: directive still
	// expands it. Set by `disable-model-invocation: true` in
	// the frontmatter, matching pi (packages/coding-agent/src/core/skills.ts:
	// Skill.disableModelInvocation, formatSkillsForPrompt).
	DisableModelInvocation bool
}

// Tier names an artifact source. Which tier wins a name is the order its caller
// passes the tier sets in, not the order declared here.
type Tier string

const (
	// TierConfig is the skills/ directory of a shared configuration checkout.
	// It is the only tier the name filter applies to.
	TierConfig Tier = "config"
	// TierProject is .agents/skills and .pi/skills from cwd up to the git root.
	TierProject Tier = "project"
	// TierAgent is ~/.agents/skills.
	TierAgent Tier = "agent"
	// TierPi is ~/.pi/agent/skills.
	TierPi Tier = "pi"
	// TierClaude is ~/.claude/skills.
	TierClaude Tier = "claude"
)

// globalTiers names the user-global tiers in precedence order, the order
// GlobalPaths returns its roots in.
var globalTiers = []Tier{TierAgent, TierPi, TierClaude}

// GlobalPaths returns the user-global skill roots in tier order: agent
// (~/.agents/skills), pi (~/.pi/agent/skills), claude (~/.claude/skills). It
// returns nil when the home directory cannot be resolved, so a caller treats
// the three tiers as absent rather than reading a bare ".agents/skills".
func GlobalPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".agents", "skills"),
		filepath.Join(home, ".pi", "agent", "skills"),
		filepath.Join(home, ".claude", "skills"),
	}
}

// Conflict is a name several tiers define. Winner is the skill the session
// uses; Losers are the shadowed copies, in tier order.
type Conflict struct {
	Name   string
	Winner *Skill
	Losers []*Skill
}

// ConflictSuffix marks a name several tiers define, wherever it is shown.
const ConflictSuffix = " (conflicts)"

// Labels renders names for a list, marking each one a conflict reports. Every
// caller labels a conflicted name the same way, so the marker is one decision
// rather than two that can drift.
func Labels(names []string, conflicts []Conflict) []string {
	if len(conflicts) == 0 {
		return names
	}
	conflicted := make(map[string]bool, len(conflicts))
	for _, c := range conflicts {
		conflicted[c.Name] = true
	}
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = name
		if conflicted[name] {
			out[i] = name + ConflictSuffix
		}
	}
	return out
}

// frontmatterData holds the YAML frontmatter fields we care about.
type frontmatterData struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// DisableModelInvocation is any so a non-boolean value reads as false, as
	// in pi (`frontmatter["disable-model-invocation"] === true`), instead of
	// failing the whole skill.
	DisableModelInvocation any `yaml:"disable-model-invocation"`
}

// Parse reads a SKILL.md file, extracts YAML frontmatter, and returns a Skill.
func Parse(path string) (*Skill, error) {
	s, _, err := parseFile(path)
	return s, err
}

// parseFile is Parse plus the name the file is listed under, returned even when
// the file cannot be loaded. The name is the frontmatter name, or the directory
// name when the file declares none.
func parseFile(path string) (*Skill, string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, filepath.Base(filepath.Dir(path)), fmt.Errorf("resolving path: %w", err)
	}
	dirName := filepath.Base(filepath.Dir(absPath))

	data, err := os.ReadFile(absPath) //nolint:gosec // G304: reads a skill file discovered on disk
	if err != nil {
		return nil, dirName, fmt.Errorf("reading %s: %w", absPath, err)
	}

	fm, _, err := splitFrontmatter(string(data))
	if err != nil {
		return nil, dirName, fmt.Errorf("parsing frontmatter in %s: %w", absPath, err)
	}

	var meta frontmatterData
	if err := yaml.Unmarshal([]byte(fm), &meta); err != nil {
		return nil, dirName, fmt.Errorf("unmarshaling frontmatter in %s: %w", absPath, err)
	}

	name := meta.Name
	if name == "" {
		name = dirName
	}
	if meta.Description == "" {
		return nil, name, fmt.Errorf("no description in %s", absPath)
	}

	return &Skill{
		Name:                   name,
		Description:            meta.Description,
		FilePath:               absPath,
		DirPath:                filepath.Dir(absPath),
		DisableModelInvocation: meta.DisableModelInvocation == true,
	}, name, nil
}

// Discover walks each path recursively looking for SKILL.md files.
// It logs warnings for parse errors, skips skills with empty description,
// deduplicates by name (last wins by file path order), and returns
// results sorted by file path.
func Discover(paths []string) []*Skill {
	skills, _ := discoverWithErrors(paths)
	return skills
}

// discoverWithErrors is Discover plus one definition.Error per SKILL.md it
// dropped.
func discoverWithErrors(paths []string) ([]*Skill, []definition.Error) {
	byName := make(map[string]*Skill)
	var errs []definition.Error

	// Collect all discovered file paths first for deterministic ordering.
	var filePaths []string
	for _, root := range paths {
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(resolved, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil // skip inaccessible entries
			}
			if !d.IsDir() && d.Name() == "SKILL.md" {
				filePaths = append(filePaths, path)
			}
			return nil
		})
		if err != nil {
			slog.Warn("walking skill directory", "path", root, "error", err)
		}
	}

	sort.Strings(filePaths)

	for _, fp := range filePaths {
		s, name, err := parseFile(fp)
		if err != nil {
			slog.Warn("skipping skill", "path", fp, "error", err)
			errs = append(errs, definition.Error{Kind: definition.Skill, Name: name, Detail: err.Error()})
			continue
		}
		byName[s.Name] = s
	}

	result := make([]*Skill, 0, len(byName))
	for _, s := range byName {
		result = append(result, s)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].FilePath < result[j].FilePath
	})

	return result, errs
}

// FormatForPrompt generates XML for system prompt injection. Skills with
// DisableModelInvocation are left out (pi's formatSkillsForPrompt does the
// same); they stay reachable through /skill:name. Returns empty string if no
// skill is visible.
func FormatForPrompt(skills []*Skill) string {
	visible := make([]*Skill, 0, len(skills))
	for _, s := range skills {
		if !s.DisableModelInvocation {
			visible = append(visible, s)
		}
	}
	if len(visible) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("The following skills provide specialized instructions for specific tasks.\n")
	b.WriteString("Use the read tool to load a skill's file when the task matches its description.\n")
	b.WriteString("When a skill file references a relative path, resolve it against the skill directory (parent of SKILL.md / dirname of the path) and use that absolute path in tool commands.\n")
	b.WriteString("\n<available_skills>\n")

	for _, s := range visible {
		b.WriteString("  <skill>\n")
		b.WriteString("    <name>")
		b.WriteString(escapeXML(s.Name))
		b.WriteString("</name>\n")
		b.WriteString("    <description>")
		b.WriteString(escapeXML(s.Description))
		b.WriteString("</description>\n")
		b.WriteString("    <location>")
		b.WriteString(escapeXML(s.FilePath))
		b.WriteString("</location>\n")
		b.WriteString("  </skill>\n")
	}

	b.WriteString("</available_skills>")
	return b.String()
}

// Resolve checks if text is a /skill:name directive and expands it by reading
// the named skill's SKILL.md and returning its full content as the prompt. If
// text doesn't start with /skill:, it is returned unchanged. Text after the
// name is appended as a user instruction. This injects the skill immediately
// rather than instructing the agent to read it, so behavior is deterministic
// and identical for every caller.
//
// skills is the caller's list: this reads the chosen skill file and nothing
// else from disk.
func Resolve(text string, skills []*Skill) (string, error) {
	rest, ok := strings.CutPrefix(text, "/skill:")
	if !ok {
		return text, nil
	}
	if rest == "" {
		return "", fmt.Errorf("empty skill name in /skill: directive")
	}
	name, args, _ := strings.Cut(rest, " ")

	var sk *Skill
	for _, s := range skills {
		if s.Name == name {
			sk = s
			break
		}
	}
	if sk == nil {
		return "", fmt.Errorf("skill %q not found", name)
	}

	content, err := os.ReadFile(sk.FilePath)
	if err != nil {
		return "", fmt.Errorf("reading skill %q: %w", name, err)
	}

	resolved := string(content)
	if args = strings.TrimSpace(args); args != "" {
		resolved += "\n\nUser: " + args
	}
	return resolved, nil
}

// DefaultPaths returns the project-level skill discovery paths: .agents/skills/
// and .pi/skills/ in cwd and ancestor directories up to the git root (or
// filesystem root).
//
// The user-global roots are not here: GlobalPaths returns them, and a caller
// passes them after the project paths, so a skill the person installed for every
// project is shadowed by a project's own copy of the same name. DiscoverAll
// merges all five tiers.
func DefaultPaths(cwd string) []string {
	var paths []string

	abs, err := filepath.Abs(cwd)
	if err == nil {
		dir := abs
		for {
			paths = append(paths,
				filepath.Join(dir, ".agents", "skills"),
				filepath.Join(dir, ".pi", "skills"),
			)

			// Stop at git root.
			if isGitRoot(dir) {
				break
			}

			parent := filepath.Dir(dir)
			if parent == dir {
				// Filesystem root reached.
				break
			}
			dir = parent
		}
	}

	return paths
}

// RemoteConfigPath returns the skill path from a remote config directory.
// Returns empty if remoteDir is empty or the skills dir doesn't exist.
func RemoteConfigPath(remoteDir string) string {
	if remoteDir == "" {
		return ""
	}
	path := filepath.Join(remoteDir, "skills")
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return path
	}
	return ""
}

// DiscoverAll discovers the skills a session may use, from every tier. The
// names filter applies only to the config tier: nil means all, empty
// slice means none, non-empty selects by name. On a name several tiers define,
// the first tier wins.
func DiscoverAll(cwd, remoteDir string, profileSkills []string) []*Skill {
	skills, _, _ := DiscoverAllReport(cwd, remoteDir, profileSkills)
	return skills
}

// DiscoverAllWithErrors is DiscoverAll plus the skills it dropped. The names
// filter applies to config-tier errors only; a project or user-global skill
// always reports.
func DiscoverAllWithErrors(cwd, remoteDir string, profileSkills []string) ([]*Skill, []definition.Error) {
	skills, errs, _ := DiscoverAllReport(cwd, remoteDir, profileSkills)
	return skills, errs
}

// DiscoverAllReport is DiscoverAll plus the shadowed copies a tier order hides
// and the skills it dropped. A name whose copies are byte-identical reports no
// conflict: a skill installed twice by two tools is one skill, and marking it
// would turn the list into noise.
//
// Precedence is explicit, config first: a repository can write a project skill
// directory, so an unfiltered project tier must not be able to take a name the
// caller selects from the config tier.
func DiscoverAllReport(cwd, remoteDir string, profileSkills []string) ([]*Skill, []definition.Error, []Conflict) {
	return discoverAllReport(cwd, remoteDir, profileSkills, GlobalPaths())
}

// discoverAllReport is DiscoverAllReport with the user-global roots supplied by
// the caller, in tier order. A caller that needs fixed roots passes them here
// rather than reading the real home, so the result does not depend on what the
// machine happens to have installed.
func discoverAllReport(cwd, remoteDir string, profileSkills, globalRoots []string) ([]*Skill, []definition.Error, []Conflict) {
	sets, errs := tierSkillSets(cwd, remoteDir, profileSkills, globalRoots)
	return mergeTiers(sets, errs)
}

// mergeTiers folds tier sets into one winner per name. Tiers come first to last,
// so an earlier tier wins a name; a name whose copies are byte-identical is one
// skill and reports no conflict. It is the one copy of the tier rule, shared by
// DiscoverAllReport's order and DiscoverLayered's.
func mergeTiers(sets [][]*Skill, errs []definition.Error) ([]*Skill, []definition.Error, []Conflict) {
	winner := make(map[string]*Skill, len(sets)*2)
	shadowed := make(map[string][]*Skill, 2)
	var order []*Skill
	for _, set := range sets {
		for _, s := range set {
			if _, ok := winner[s.Name]; ok {
				shadowed[s.Name] = append(shadowed[s.Name], s)
				continue
			}
			winner[s.Name] = s
			order = append(order, s)
		}
	}

	sort.Slice(order, func(i, j int) bool {
		return order[i].FilePath < order[j].FilePath
	})

	names := slices.Sorted(maps.Keys(shadowed))

	var conflicts []Conflict
	for _, name := range names {
		w, losers := winner[name], shadowed[name]
		if anyDiffers(w, losers) {
			conflicts = append(conflicts, Conflict{Name: name, Winner: w, Losers: losers})
		}
	}

	return order, errs, conflicts
}

// tierSkillSets reads every tier in precedence order: config, project, then the
// global roots (agent, pi, claude). Precedence is the position in the returned
// slice: mergeTiers reads the order and nothing else. A missing root is not an
// error; a root that exists but does not parse reports a definition.Error.
func tierSkillSets(cwd, remoteDir string, profileSkills, globalRoots []string) ([][]*Skill, []definition.Error) {
	var sets [][]*Skill
	var errs []definition.Error

	if rcp := RemoteConfigPath(remoteDir); rcp != "" {
		discovered, tierErrs := discoverWithErrors([]string{rcp})
		sets = append(sets, Filter(discovered, profileSkills))
		errs = append(errs, definition.Filter(tierErrs, profileSkills)...)
	}

	project, projectErrs := discoverWithErrors(DefaultPaths(cwd))
	sets = append(sets, project)
	errs = append(errs, projectErrs...)

	for i := range min(len(globalRoots), len(globalTiers)) {
		discovered, tierErrs := discoverWithErrors([]string{globalRoots[i]})
		sets = append(sets, discovered)
		errs = append(errs, tierErrs...)
	}

	return sets, errs
}

// DiscoverLayered discovers the skills in the project-first order: the project
// directory, then the config directory, then the user level, and within it
// ~/.agents/skills, then ~/.pi/agent/skills, then ~/.claude/skills. An earlier
// tier wins a name.
//
// The names filter applies only to the config tier: nil means all, empty
// means none, non-empty selects by name. A name whose copies are byte-identical
// reports no conflict, which keeps the startup output quiet.
//
// It is a separate order from DiscoverAllReport's on purpose: DiscoverAllReport
// puts config first so a repository cannot take a name the caller selects, and
// this one puts the project first so a repository's own skill is the one that
// runs.
//
// A project tier is read from cwd up to the git root, the same roots
// DefaultPaths walks, so both orders see one project tree.
func DiscoverLayered(cwd, remoteDir string, profileSkills, globalRoots []string) ([]*Skill, []definition.Error, []Conflict) {
	project, projectErrs := discoverWithErrors(DefaultPaths(cwd))
	sets := [][]*Skill{project}
	errs := append([]definition.Error(nil), projectErrs...)

	if rcp := RemoteConfigPath(remoteDir); rcp != "" {
		discovered, tierErrs := discoverWithErrors([]string{rcp})
		sets = append(sets, Filter(discovered, profileSkills))
		errs = append(errs, definition.Filter(tierErrs, profileSkills)...)
	}

	for i := range min(len(globalRoots), len(globalTiers)) {
		discovered, tierErrs := discoverWithErrors([]string{globalRoots[i]})
		sets = append(sets, discovered)
		errs = append(errs, tierErrs...)
	}

	return mergeTiers(sets, errs)
}

// anyDiffers reports whether a losing copy's SKILL.md differs from the
// winner's. Content decides, not path: two tools installing the same skill in
// two directories is the normal case and is not a conflict. A copy that cannot
// be read is reported, because its sameness cannot be shown.
func anyDiffers(winner *Skill, losers []*Skill) bool {
	want, err := os.ReadFile(winner.FilePath)
	if err != nil {
		return true
	}
	for _, l := range losers {
		got, err := os.ReadFile(l.FilePath)
		if err != nil || !bytes.Equal(want, got) {
			return true
		}
	}
	return false
}

// DiscoverRemoteOnly discovers skills exclusively from the config directory,
// applying the names filter. Returns nil if remoteDir is empty
// or no skills match. Use this when host skill directories are
// not available.
func DiscoverRemoteOnly(remoteDir string, profileSkills []string) []*Skill {
	skills, _ := DiscoverRemoteOnlyWithErrors(remoteDir, profileSkills)
	return skills
}

// DiscoverRemoteOnlyWithErrors is DiscoverRemoteOnly plus the skills it
// dropped, narrowed by the names filter.
func DiscoverRemoteOnlyWithErrors(remoteDir string, profileSkills []string) ([]*Skill, []definition.Error) {
	rcp := RemoteConfigPath(remoteDir)
	if rcp == "" {
		return nil, nil
	}
	discovered, errs := discoverWithErrors([]string{rcp})
	return Filter(discovered, profileSkills), definition.Filter(errs, profileSkills)
}

// Filter returns only the skills matching the given names.
// If names is nil (not specified by the caller), returns all skills.
// If names is an empty slice (explicitly []), returns no skills.
func Filter(skills []*Skill, names []string) []*Skill {
	if names == nil {
		return skills
	}
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}
	var out []*Skill
	for _, s := range skills {
		if wanted[s.Name] {
			out = append(out, s)
		}
	}
	return out
}

// isGitRoot checks whether dir contains a .git entry (file or directory).
func isGitRoot(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// splitFrontmatter extracts YAML frontmatter from content.
// Frontmatter is delimited by --- fences at the start of the file.
func splitFrontmatter(content string) (frontmatter, body string, err error) {
	content = strings.TrimPrefix(content, "\xef\xbb\xbf")

	content = strings.ReplaceAll(content, "\r\n", "\n")

	trimmed := strings.TrimLeft(content, "\n")
	if !strings.HasPrefix(trimmed, "---") {
		return "", "", fmt.Errorf("no opening frontmatter fence")
	}

	afterOpener := trimmed[3:]
	nlIdx := strings.Index(afterOpener, "\n")
	if nlIdx < 0 {
		return "", "", fmt.Errorf("no closing frontmatter fence")
	}
	// afterOpener[:nlIdx] should be empty or whitespace (the rest of the --- line).
	fmStart := nlIdx + 1
	rest := afterOpener[fmStart:]

	before, after, ok := strings.Cut(rest, "\n---")
	if !ok {
		if strings.HasPrefix(rest, "---") {
			return "", rest[3:], nil
		}
		return "", "", fmt.Errorf("no closing frontmatter fence")
	}

	frontmatter = before
	// after starts at the rest of the closing --- line; the body follows its
	// newline.
	afterClose := after
	// Skip the rest of the closing fence line.
	_, after0, ok0 := strings.Cut(afterClose, "\n")
	if !ok0 {
		body = ""
	} else {
		body = after0
	}

	return frontmatter, body, nil
}

var xmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

func escapeXML(s string) string {
	return xmlEscaper.Replace(s)
}
