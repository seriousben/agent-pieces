package widget

import "encoding/json"

// schemaDoc renders the spec as a JSON Schema document for payload
// validation. additionalProperties:false is what rejects unknown answer
// fields. Minimums/maximums are converted to float64 because the
// compiler reads native Go numbers, not json.Number.
//
// allowPartial drops the required list, so a form answer that deliberately
// leaves required fields empty validates: the `partial` marker (a deliberate
// submit) or `deferred` ("not now") says so, which a schema keyword cannot
// express. The marker keys a
// form response may carry are always declared, because additionalProperties:
// false would otherwise reject them.
func (s *Spec) schemaDoc(allowPartial bool) map[string]any {
	props := make(map[string]any, len(s.Properties)+2)
	for _, p := range s.Properties {
		props[p.Name] = propertyDoc(p)
	}
	props[responseDeferred] = map[string]any{"type": "boolean"}
	props[responsePartial] = map[string]any{"type": "boolean"}
	doc := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if s.Title != "" {
		doc["title"] = s.Title
	}
	if s.Description != "" {
		doc["description"] = s.Description
	}
	if len(s.Required) > 0 && !allowPartial {
		doc["required"] = stringsToAny(s.Required)
	}
	return doc
}

func propertyDoc(p Property) map[string]any {
	doc := map[string]any{"type": p.Type}
	if p.Title != "" {
		doc["title"] = p.Title
	}
	if p.Description != "" {
		doc["description"] = p.Description
	}
	switch p.Type {
	case "string":
		if p.Format != "" {
			doc["format"] = p.Format
		}
		if p.Enum != nil {
			doc["enum"] = stringsToAny(p.Enum)
		}
		if p.MinLength != nil {
			doc["minLength"] = *p.MinLength
		}
		if p.MaxLength != nil {
			doc["maxLength"] = *p.MaxLength
		}
	case "integer", "number":
		if p.Minimum != nil {
			doc["minimum"] = numAsFloat(p.Minimum)
		}
		if p.Maximum != nil {
			doc["maximum"] = numAsFloat(p.Maximum)
		}
	case "array":
		if p.Items != nil {
			items := map[string]any{"type": "string"}
			if p.Items.Enum != nil {
				items["enum"] = stringsToAny(p.Items.Enum)
			}
			doc["items"] = items
		}
		if p.MinItems != nil {
			doc["minItems"] = *p.MinItems
		}
		if p.MaxItems != nil {
			doc["maxItems"] = *p.MaxItems
		}
	}
	return doc
}

// stringsToAny converts a []string for schema-doc use: the jsonschema
// compiler validates documents against the metaschema, which rejects []string.
func stringsToAny(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func numAsFloat(n *json.Number) float64 {
	f, err := n.Float64()
	if err != nil {
		return 0
	}
	return f
}

// MarshalJSON renders the spec in its authored shape for the kit to render
// and for the /w/<id>/spec endpoint to serve. Every kind emits its kind tag
// plus the shared header (title, description); the kind-specific fields
// follow. form keeps its JSON-Schema object/properties shape; the catalog
// kinds emit their own small fields.
func (s *Spec) MarshalJSON() ([]byte, error) {
	doc := map[string]any{"kind": s.Component}
	if s.Title != "" {
		doc["title"] = s.Title
	}
	if s.Description != "" {
		doc["description"] = s.Description
	}

	if s.Component == KindForm {
		s.marshalForm(doc)
		return json.Marshal(doc)
	}
	if isContainer(s.Component) {
		if err := s.marshalContainer(doc); err != nil {
			return nil, err
		}
		return json.Marshal(doc)
	}
	s.marshalCatalog(doc)
	return json.Marshal(doc)
}

// marshalContainer writes the container-kind fields onto doc: the children
// list, each child rendered through its own MarshalJSON so the whole tree
// round-trips (a nested container recurses here again). Recursion is bounded
// by construction: the tree was already bounded at compile time (depth,
// children, total nodes), and this walk only follows what compiled.
func (s *Spec) marshalContainer(doc map[string]any) error {
	children := make([]json.RawMessage, 0, len(s.Children))
	for _, child := range s.Children {
		b, err := child.MarshalJSON()
		if err != nil {
			return err
		}
		children = append(children, b)
	}
	doc["children"] = children
	return nil
}

// marshalCatalog writes the catalog-kind fields onto doc. Only the fields
// the kind uses are emitted; the rest stay absent.
func (s *Spec) marshalCatalog(doc map[string]any) {
	if s.Body != "" {
		doc["body"] = s.Body
	}
	switch s.Component {
	case KindConfirm:
		s.marshalDecisionFlags(doc)
		s.marshalConfirmLabels(doc)
	case KindChoose:
		doc["options"] = marshalOptions(s.Options)
		s.marshalDecisionFlags(doc)
	case KindActions:
		doc["actions"] = s.Actions
		s.marshalDecisionFlags(doc)
	case KindChecklist:
		items := make([]any, 0, len(s.ChecklistItems))
		for _, it := range s.ChecklistItems {
			im := map[string]any{"label": it.Label}
			if it.ID != it.Label {
				im["id"] = it.ID
			}
			if it.Checked {
				im["checked"] = true
			}
			if len(it.Options) > 0 {
				im["options"] = it.Options
			}
			if it.Selected != "" {
				im["selected"] = it.Selected
			}
			items = append(items, im)
		}
		doc["items"] = items
		if len(s.Actions) > 0 {
			doc["actions"] = s.Actions
		}
	case KindReview:
		items := make([]any, 0, len(s.Items))
		for _, it := range s.Items {
			items = append(items, map[string]any{"label": it.Label, "value": it.Value})
		}
		doc["items"] = items
		s.marshalDecisionFlags(doc)
		s.marshalConfirmLabels(doc)
	}
}

// marshalDecisionFlags writes the decision flags onto doc. allow_other is
// emitted only when off: it defaults to on, and the kit reads a missing key as
// on. destructive is emitted only when set.
func (s *Spec) marshalDecisionFlags(doc map[string]any) {
	if s.Destructive {
		doc["destructive"] = true
	}
	if !s.AllowOther {
		doc["allow_other"] = false
	}
}

// marshalOptions renders a choose option list in the authored shape: a bare
// string for an option with no separate display text, else a
// {value, label?, description?, recommended?} object. The kit renders both,
// and the native surfaces read the same fields.
func marshalOptions(options []Option) []any {
	out := make([]any, 0, len(options))
	for _, o := range options {
		if o.Label == "" && o.Description == "" && !o.Recommended {
			out = append(out, o.Value)
			continue
		}
		m := map[string]any{"value": o.Value}
		if o.Label != "" {
			m["label"] = o.Label
		}
		if o.Description != "" {
			m["description"] = o.Description
		}
		if o.Recommended {
			m["recommended"] = true
		}
		out = append(out, m)
	}
	return out
}

func (s *Spec) marshalConfirmLabels(doc map[string]any) {
	if s.Confirm != "" {
		doc["confirm"] = s.Confirm
	}
	if s.Cancel != "" {
		doc["cancel"] = s.Cancel
	}
}

// marshalForm writes the schema-form fields onto doc (type, properties,
// required, hints), preserving the original authored shape.
func (s *Spec) marshalForm(doc map[string]any) {
	props := make(map[string]any, len(s.Properties))
	for _, p := range s.Properties {
		pd := map[string]any{"type": p.Type}
		if p.Title != "" {
			pd["title"] = p.Title
		}
		if p.Description != "" {
			pd["description"] = p.Description
		}
		if p.Format != "" {
			pd["format"] = p.Format
		}
		if p.Enum != nil {
			pd["enum"] = p.Enum
		}
		if p.MinLength != nil {
			pd["minLength"] = *p.MinLength
		}
		if p.MaxLength != nil {
			pd["maxLength"] = *p.MaxLength
		}
		if p.Minimum != nil {
			pd["minimum"] = numAsFloat(p.Minimum)
		}
		if p.Maximum != nil {
			pd["maximum"] = numAsFloat(p.Maximum)
		}
		if p.Items != nil {
			items := map[string]any{"type": "string"}
			if p.Items.Title != "" {
				items["title"] = p.Items.Title
			}
			if p.Items.Description != "" {
				items["description"] = p.Items.Description
			}
			if p.Items.Enum != nil {
				items["enum"] = p.Items.Enum
			}
			pd["items"] = items
		}
		if p.MinItems != nil {
			pd["minItems"] = *p.MinItems
		}
		if p.MaxItems != nil {
			pd["maxItems"] = *p.MaxItems
		}
		if p.Default != nil {
			pd["default"] = p.Default
		}
		props[p.Name] = pd
	}
	doc["type"] = "object"
	doc["properties"] = props
	if len(s.Required) > 0 {
		doc["required"] = s.Required
	}
	if len(s.Hints) > 0 {
		hints := make(map[string]any, len(s.Hints))
		for name, h := range s.Hints {
			hd := map[string]any{}
			if len(h.Order) > 0 {
				hd["order"] = h.Order
			}
			if h.MultiSelect {
				hd["multiselect"] = true
			}
			hints[name] = hd
		}
		doc["hints"] = hints
	}
}
