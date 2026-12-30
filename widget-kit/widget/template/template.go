// Package template implements the named widget template registry.
// A template is a widget spec with {{param}} placeholders plus a small
// manifest of declared params. A
// caller calls Expand with a template name and a param map; the registry
// substitutes the params into the template and returns a spec string, which
// the caller then feeds through the ordinary widget.ParseSpec compiler.
//
// Safety is by construction. Substitution is structured, not textual: the
// template body is parsed into a generic tree, then only string leaves are
// rewritten. A param value can only land in the field position its placeholder
// occupies; it can never introduce new keys, change the kind, or otherwise
// alter the spec structure. Whatever the result, it is always re-parsed by the
// widget compiler, which enforces the catalog gate and the resource caps. A
// hostile param value at worst yields a compile error or a harmless string; it
// cannot bypass the compiler.
//
// Dual source. Templates ship as embedded defaults (go:embed defaults/*.yaml)
// so they work out of the box and stay versioned and testable. A directory on
// disk overrides a template of the same name, so a template can be edited
// without a rebuild. Templates are read from disk at call time, so an edit
// applies without a restart.
package template

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DirName is the subdirectory that overrides embedded templates.
const DirName = "widget-templates"

//go:embed defaults/*.yaml
var defaults embed.FS

// maxTemplateSize bounds a template file so a malformed or hostile override
// file cannot exhaust memory. Templates are small; this is generous.
const maxTemplateSize = 64 * 1024

// Param declares one template parameter (fixed named params). Required params
// must be supplied; optional params fall back to Default when absent.
type Param struct {
	Name     string `yaml:"name"`
	Required bool   `yaml:"required"`
	// Default is used for an optional param the caller omits. Its YAML type
	// (string, list, ...) is preserved through structured substitution.
	Default any `yaml:"default"`
	// Description documents the param for error messages.
	Description string `yaml:"description"`
}

// Template is one named, parameterized spec. Params is the fixed manifest;
// Spec is the widget spec body with {{name}} placeholders.
type Template struct {
	Name   string  `yaml:"-"`
	Params []Param `yaml:"params"`
	// Spec is the authored widget spec with placeholders. It is stored as a
	// generic tree (map[string]any) so substitution is structured, never
	// textual. YAML decodes it here; Expand walks it.
	Spec any `yaml:"spec"`
}

// Registry loads and expands templates from the embedded defaults and an
// optional override directory. The zero value is not usable; call
// New.
type Registry struct {
	// dir is the override directory. Empty disables the override and uses
	// embedded defaults only.
	dir string
}

// New builds a registry. dir is the override directory; pass "" to
// use embedded defaults only (nil-safe wiring: no config dir -> defaults).
func New(dir string) *Registry { return &Registry{dir: dir} }

// Names lists the available template names, config-dir overrides merged over
// embedded defaults, sorted. Read from disk at call time.
func (r *Registry) Names() []string {
	set := map[string]struct{}{}
	for _, n := range embeddedNames() {
		set[n] = struct{}{}
	}
	for _, n := range r.overrideNames() {
		set[n] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Expand loads the named template, validates params against its manifest,
// substitutes, and returns the expanded spec as a JSON string ready for
// widget.ParseSpec. The config-dir override wins over the embedded default.
//
// Errors are model-facing and actionable: an unknown template lists the
// available names; a missing required param names it. Extra params the
// template does not declare are ignored (lenient, matching the compiler's
// philosophy), not an error.
func (r *Registry) Expand(name string, params map[string]any) (string, error) {
	tmpl, err := r.load(name)
	if err != nil {
		return "", err
	}
	if err := checkParams(tmpl, params); err != nil {
		return "", err
	}
	values := mergeDefaults(tmpl, params)
	substituted, err := substitute(tmpl.Spec, values)
	if err != nil {
		return "", err
	}
	// Marshal to JSON: the substituted tree holds only maps, lists, strings,
	// bools, and numbers, all of which JSON represents unambiguously. ParseSpec
	// accepts JSON, and JSON removes any YAML-quoting ambiguity a hostile value
	// might otherwise exploit before the compiler sees it.
	out, err := json.Marshal(substituted)
	if err != nil {
		return "", fmt.Errorf("template %q: encoding expanded spec: %w", name, err)
	}
	return string(out), nil
}

// load resolves a template by name: the config-dir override if present, else
// the embedded default. Read from disk at call time for hot-reload.
func (r *Registry) load(name string) (*Template, error) {
	if !validName(name) {
		return nil, r.unknownErr(name)
	}
	if data, ok := r.readOverride(name); ok {
		return parseTemplate(name, data)
	}
	data, err := defaults.ReadFile("defaults/" + name + ".yaml")
	if err != nil {
		return nil, r.unknownErr(name)
	}
	return parseTemplate(name, data)
}

// unknownErr builds the model-facing "unknown template" error listing the
// available names so the model can pick a valid one.
func (r *Registry) unknownErr(name string) error {
	return fmt.Errorf("unknown template %q; available: %s", name, strings.Join(r.Names(), ", "))
}

// readOverride reads a config-dir template file if it exists and is within the
// size cap. Returns ok=false when the override directory or file is absent.
func (r *Registry) readOverride(name string) ([]byte, bool) {
	if r.dir == "" {
		return nil, false
	}
	path := filepath.Join(r.dir, name+".yaml")
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxTemplateSize {
		return nil, false
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: reads an override template; name is validated by validName
	if err != nil {
		return nil, false
	}
	return data, true
}

func (r *Registry) overrideNames() []string {
	if r.dir == "" {
		return nil
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := strings.TrimSuffix(e.Name(), ".yaml")
		if n != e.Name() && validName(n) {
			out = append(out, n)
		}
	}
	return out
}

func embeddedNames() []string {
	entries, err := defaults.ReadDir("defaults")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		out = append(out, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	return out
}

// validName gates template names to a safe, path-traversal-proof charset so a
// name can never escape the override directory or the embedded FS.
func validName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}

// parseTemplate decodes a template file into a Template.
func parseTemplate(name string, data []byte) (*Template, error) {
	if len(data) > maxTemplateSize {
		return nil, fmt.Errorf("template %q is %d bytes, limit is %d", name, len(data), maxTemplateSize)
	}
	var t Template
	if err := yaml.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("template %q: invalid YAML: %w", name, err)
	}
	if t.Spec == nil {
		return nil, fmt.Errorf("template %q: missing spec body", name)
	}
	t.Name = name
	// YAML decodes into map[interface{}]interface{}; normalize to string keys
	// so substitution and JSON marshaling work.
	spec, err := normalizeKeys(t.Spec)
	if err != nil {
		return nil, fmt.Errorf("template %q: %w", name, err)
	}
	t.Spec = spec
	return &t, nil
}

// checkParams enforces the fixed manifest: every required param must be present
// and non-nil. Extra params are ignored (lenient). Unknown template handled by
// load.
func checkParams(t *Template, params map[string]any) error {
	var missing []string
	for _, p := range t.Params {
		if !p.Required {
			continue
		}
		v, ok := params[p.Name]
		if !ok || v == nil {
			missing = append(missing, p.Name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("template %q is missing required params: %s. %s",
			t.Name, strings.Join(missing, ", "), paramHelp(t))
	}
	return nil
}

// paramHelp lists the declared params for an error message.
func paramHelp(t *Template) string {
	if len(t.Params) == 0 {
		return "This template takes no params."
	}
	parts := make([]string, 0, len(t.Params))
	for _, p := range t.Params {
		tag := "optional"
		if p.Required {
			tag = "required"
		}
		if p.Description != "" {
			parts = append(parts, fmt.Sprintf("%s (%s: %s)", p.Name, tag, p.Description))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s)", p.Name, tag))
		}
	}
	return "Params: " + strings.Join(parts, ", ") + "."
}

// mergeDefaults builds the effective value map: provided params override the
// manifest defaults. Only declared params are consulted for defaults; extra
// provided params still pass through so a placeholder the manifest forgot to
// declare can still resolve (lenient), but that is an authoring bug.
func mergeDefaults(t *Template, params map[string]any) map[string]any {
	values := make(map[string]any, len(params)+len(t.Params))
	for _, p := range t.Params {
		if p.Default != nil {
			values[p.Name] = p.Default
		}
	}
	for k, v := range params {
		if v != nil {
			values[k] = v
		}
	}
	return values
}
