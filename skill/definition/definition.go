// Package definition describes a definition file that discovery could not
// parse: its kind, its name, and the parser's error.
//
// Discovery logs the failure at warn and drops the file. A caller that shows
// what it loaded also shows what it dropped, so a typo does not look like a
// deleted definition. One type keeps every caller saying the same thing.
package definition

import (
	"errors"
	"slices"
	"strings"
)

// Kind names a definition source.
type Kind string

const (
	Skill    Kind = "skill"
	Prompt   Kind = "prompt"
	Workflow Kind = "workflow"
)

// Error is one definition file that failed to parse.
type Error struct {
	// Kind is the definition source.
	Kind Kind
	// Name is the name the file would have been listed under: its declared
	// name when that much parsed, else its directory or file base name.
	Name string
	// Detail is the parser's error message, which carries the file's path.
	Detail string
}

// Label is the parenthetical a caller prints after the name. A workflow
// declares a comment header, not frontmatter.
func (k Kind) Label() string {
	if k == Workflow {
		return "header error"
	}
	return "frontmatter error"
}

// errInvalidName reports a name that is not a safe path segment.
var errInvalidName = errors.New("invalid name")

// ValidName checks that an artifact name is a safe single path segment
// (lowercase, digits, hyphens; no path separator). An artifact name becomes a
// directory or file name on disk, so anything else would address a different
// path.
func ValidName(name string) error {
	if name == "" || len(name) > 63 {
		return errInvalidName
	}
	if name[0] == '-' || name[len(name)-1] == '-' {
		return errInvalidName
	}
	for _, r := range name {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789-", r) {
			return errInvalidName
		}
	}
	return nil
}

// Filter narrows errors to the named definitions, with the list semantics of
// the parsed ones: nil keeps every error, empty keeps none. A caller is not
// told about a broken file it never lists.
func Filter(errs []Error, names []string) []Error {
	if names == nil {
		return errs
	}
	wanted := make(map[string]bool, len(names))
	for _, n := range names {
		wanted[n] = true
	}
	var out []Error
	for _, e := range errs {
		if wanted[e.Name] {
			out = append(out, e)
		}
	}
	return out
}

// Sort orders errors by name, then detail, so a caller prints them in a stable
// order.
func Sort(errs []Error) {
	slices.SortFunc(errs, func(a, b Error) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Detail, b.Detail)
	})
}
