package template

import (
	"fmt"
	"strings"
)

// placeholder is the substitution marker: {{name}}. Names match the manifest
// param names and validName's charset.
//
// Two substitution modes, both structured (never textual over the whole spec):
//
//   - Whole-value: a string leaf that is exactly "{{name}}" is replaced by the
//     param's value with its native type preserved. This lets a list param
//     (choose options, actions) or an object param (review items) land as real
//     structure in the one field its placeholder occupies.
//   - Interpolation: a string leaf that contains "{{name}}" among other text
//     has each occurrence replaced by the param's string form. Non-string
//     params in this mode are rendered with fmt so the result stays a string.
//
// Because substitution only ever rewrites values that already exist in the
// authored template tree, a param can never add a key, change the kind, or
// alter the structure. The authored template fixes the shape; params fill
// leaves. The result is then re-parsed by widget.ParseSpec, which is the final
// safety gate.
func substitute(node any, values map[string]any) (any, error) {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			sub, err := substitute(child, values)
			if err != nil {
				return nil, err
			}
			out[k] = sub
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(v))
		for _, child := range v {
			sub, err := substitute(child, values)
			if err != nil {
				return nil, err
			}
			out = append(out, sub)
		}
		return out, nil
	case string:
		return substituteString(v, values), nil
	default:
		// Numbers, bools, nil: no placeholders possible, pass through.
		return node, nil
	}
}

// substituteString applies the two substitution modes to one string leaf.
func substituteString(s string, values map[string]any) any {
	// Whole-value: the leaf is exactly one placeholder. Preserve the param's
	// native type so list/object params become real structure.
	if name, ok := wholePlaceholder(s); ok {
		if val, present := values[name]; present {
			return val
		}
		// Undeclared or omitted optional with no default: drop the placeholder
		// to an empty string. The compiler then treats the field as absent,
		// which its lenient rules allow, rather than leaking the raw marker.
		return ""
	}
	// Interpolation: replace every {{name}} occurrence with the value's string
	// form, leaving surrounding text intact.
	return interpolate(s, values)
}

// wholePlaceholder reports whether s is exactly "{{name}}" and returns name.
func wholePlaceholder(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "{{") || !strings.HasSuffix(t, "}}") {
		return "", false
	}
	inner := strings.TrimSpace(t[2 : len(t)-2])
	if inner == "" || strings.Contains(inner, "{{") || strings.Contains(inner, "}}") {
		return "", false
	}
	if !validName(inner) {
		return "", false
	}
	return inner, true
}

// interpolate replaces every {{name}} in s with the string form of values[name].
// An unknown placeholder becomes empty so no raw marker leaks into the spec.
func interpolate(s string, values map[string]any) string {
	var b strings.Builder
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			b.WriteString(s)
			break
		}
		end := strings.Index(s[start:], "}}")
		if end < 0 {
			b.WriteString(s)
			break
		}
		end += start
		b.WriteString(s[:start])
		name := strings.TrimSpace(s[start+2 : end])
		if validName(name) {
			b.WriteString(stringForm(values[name]))
		}
		// An invalid name inside the markers is dropped silently.
		s = s[end+2:]
	}
	return b.String()
}

// stringForm renders a param value for interpolation. Strings pass through;
// other scalars use fmt. A missing value renders empty.
func stringForm(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

// normalizeKeys converts a YAML-decoded tree (which may carry
// map[interface{}]interface{} and typed scalars) into the string-keyed generic
// tree the rest of the package and JSON marshaling expect. Non-string map keys
// are an authoring error.
func normalizeKeys(node any) (any, error) {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			nv, err := normalizeKeys(child)
			if err != nil {
				return nil, err
			}
			out[k] = nv
		}
		return out, nil
	case map[any]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			ks, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("template map keys must be strings, got %T", k)
			}
			nv, err := normalizeKeys(child)
			if err != nil {
				return nil, err
			}
			out[ks] = nv
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(v))
		for _, child := range v {
			nv, err := normalizeKeys(child)
			if err != nil {
				return nil, err
			}
			out = append(out, nv)
		}
		return out, nil
	default:
		return node, nil
	}
}
