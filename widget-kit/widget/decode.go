package widget

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ParseSpec parses a widget spec document (YAML or JSON) into a Spec.
// Validation is compilation: the spec compiles if it
// names a known non-reserved kind, stays within caps, and is declarative.
// Unknown keywords are ignored, not rejected; the caps and the format
// allowlist are still enforced.
func ParseSpec(data []byte) (*Spec, error) {
	if len(data) > MaxSpecSize {
		return nil, fmt.Errorf("spec is %d bytes, limit is %d", len(data), MaxSpecSize)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, fmt.Errorf("spec is empty")
	}

	tree, err := decodeTree(data)
	if err != nil {
		return nil, err
	}
	return buildSpec(tree)
}

// decodeTree sniffs the format and decodes into the one generic tree shape
// every later step works on: map[string]any, []any, string, bool, nil, and
// json.Number. JSON and YAML never diverge after this point.
func decodeTree(data []byte) (any, error) {
	if strings.HasPrefix(strings.TrimLeft(string(data), " \t\r\n"), "{") {
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("invalid JSON spec: %w", err)
		}
		return normalizeJSON(v)
	}

	// Duplicate keys: yaml.Unmarshal into a Node keeps only the last
	// occurrence silently, so enforcement is here via a strict decode
	// pass (the Decoder checks key uniqueness) before the Node walk.
	var strict any
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&strict); err != nil {
		return nil, fmt.Errorf("invalid YAML spec: %w", err)
	}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("invalid YAML spec: %w", err)
	}
	// A YAML document node wraps the real content.
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		return yamlToGeneric(root.Content[0], 0)
	}
	return yamlToGeneric(&root, 0)
}

// yamlMaxDepth bounds alias chasing and hostile nesting.
const yamlMaxDepth = 16

// yamlToGeneric converts a yaml.Node into the generic tree. Timestamps are
// rejected (they resolve eagerly in yaml.v3 and would smuggle a time.Time
// into a string field), non-string map keys are rejected, and numbers are
// normalized to json.Number so both decoders converge.
func yamlToGeneric(n *yaml.Node, depth int) (any, error) {
	if depth > yamlMaxDepth {
		return nil, fmt.Errorf("spec nests deeper than %d levels", yamlMaxDepth)
	}
	if n.Alias != nil {
		return yamlToGeneric(n.Alias, depth+1)
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, fmt.Errorf("spec is empty")
		}
		return yamlToGeneric(n.Content[0], depth+1)
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Tag != "!!str" {
				return nil, fmt.Errorf("map keys must be strings, got %s at %s", k.Tag, k.Value)
			}
			val, err := yamlToGeneric(v, depth+1)
			if err != nil {
				return nil, err
			}
			out[k.Value] = val
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			val, err := yamlToGeneric(item, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, val)
		}
		return out, nil
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!str":
			return n.Value, nil
		case "!!int", "!!float":
			clean := strings.ReplaceAll(n.Value, "_", "")
			if _, err := json.Number(clean).Float64(); err != nil {
				return nil, fmt.Errorf("invalid number %q", n.Value)
			}
			return json.Number(clean), nil
		case "!!bool":
			return strings.EqualFold(n.Value, "true"), nil
		case "!!null":
			return nil, nil
		case "!!timestamp":
			return nil, fmt.Errorf("timestamp values not allowed; quote the string")
		default:
			return nil, fmt.Errorf("unsupported YAML scalar tag %s", n.Tag)
		}
	default:
		return nil, fmt.Errorf("unsupported YAML node kind at %s", n.Value)
	}
}

// normalizeJSON walks the encoding/json output and rewrites any leftovers
// into json.Number. UseNumber already produces json.Number for numbers.
func normalizeJSON(v any) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			nv, err := normalizeJSON(val)
			if err != nil {
				return nil, err
			}
			out[k] = nv
		}
		return out, nil
	case []any:
		out := make([]any, 0, len(t))
		for _, val := range t {
			nv, err := normalizeJSON(val)
			if err != nil {
				return nil, err
			}
			out = append(out, nv)
		}
		return out, nil
	case float64:
		return json.Number(strconv.FormatFloat(t, 'f', -1, 64)), nil
	default:
		return v, nil
	}
}
