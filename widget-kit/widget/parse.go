package widget

import (
	"encoding/json"
	"fmt"
	"slices"
)

// maxInt bounds int-width conversions on platforms with narrow ints.
const maxInt = int(^uint(0) >> 1)

// buildSpec maps the decoded generic tree onto the narrow Spec struct.
//
// Validation is compilation: a spec compiles if it
// names a known, non-reserved renderable kind, stays within the caps, and is
// declarative. Unknown keywords are ignored, not rejected: the kit is
// trusted and CSP-locked, so a key it does not understand renders nothing.
// The compiler branches on kind after the catalog gate.
func buildSpec(tree any) (*Spec, error) {
	// compileCtx bounds the recursive container compile: it counts total
	// nodes across the whole tree and tracks container nesting depth so a
	// hostile spec cannot exhaust memory or stack. Seeded once here.
	ctx := &compileCtx{}
	return buildSpecCtx(tree, ctx, 0)
}

// compileCtx carries the whole-tree bounds shared across the recursive
// container compile. nodes is the running total-node count; it is checked
// against MaxTotalNodes as each spec node is admitted.
type compileCtx struct {
	nodes int
}

// buildSpecCtx compiles one spec node within the recursive container walk.
// containerDepth is the number of stack/columns ancestors above this node;
// leaf kinds ignore it, containers bound it with MaxContainerDepth. Every
// node (leaf or container) counts against MaxTotalNodes.
func buildSpecCtx(tree any, ctx *compileCtx, containerDepth int) (*Spec, error) {
	ctx.nodes++
	if ctx.nodes > MaxTotalNodes {
		return nil, fmt.Errorf("spec tree has more than %d nodes", MaxTotalNodes)
	}

	obj, ok := tree.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("spec must be a JSON object")
	}

	kind, err := requireString(obj, "kind")
	if err != nil {
		return nil, err
	}
	catalog := DefaultCatalog()
	comp, found := catalog.Lookup(kind)
	if !found {
		return nil, fmt.Errorf("unknown component type %q", kind)
	}
	if comp.Reserved {
		return nil, fmt.Errorf("component type %q is reserved for a later phase", kind)
	}

	spec := &Spec{Component: kind}
	if spec.Title, err = optionalString(obj, "title"); err != nil {
		return nil, err
	}
	if len([]rune(spec.Title)) > MaxTitleLen {
		return nil, fmt.Errorf("title is %d runes, limit is %d", len([]rune(spec.Title)), MaxTitleLen)
	}
	if spec.Description, err = optionalString(obj, "description"); err != nil {
		return nil, err
	}

	switch {
	case kind == KindForm:
		return buildFormSpec(obj, spec)
	case isContainer(kind):
		return buildContainerSpec(kind, obj, spec, ctx, containerDepth)
	default:
		return buildCatalogSpec(kind, obj, spec)
	}
}

// buildContainerSpec compiles a stack or columns container: the shared header
// (title, description) is already read, and children is a list of full nested
// specs compiled recursively through buildSpecCtx. Lenient by design:
// multiple interactive children are allowed (the kit completes on the first
// terminal action). The hard safety caps still apply: this node is
// one deeper in container nesting (MaxContainerDepth), the direct child count
// is bounded (MaxChildren), and every descendant counts against the
// whole-tree MaxTotalNodes through ctx.
func buildContainerSpec(kind string, obj map[string]any, spec *Spec, ctx *compileCtx, containerDepth int) (*Spec, error) {
	depth := containerDepth + 1
	if depth > MaxContainerDepth {
		return nil, fmt.Errorf("%s nests containers deeper than %d levels", kind, MaxContainerDepth)
	}

	raw, ok := obj["children"]
	if !ok || raw == nil {
		return nil, fmt.Errorf("%s requires a non-empty children list", kind)
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s children must be an array of specs", kind)
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("%s requires a non-empty children list", kind)
	}
	if len(arr) > MaxChildren {
		return nil, fmt.Errorf("%s has %d children, limit is %d", kind, len(arr), MaxChildren)
	}

	children := make([]*Spec, 0, len(arr))
	for i, c := range arr {
		child, err := buildSpecCtx(c, ctx, depth)
		if err != nil {
			return nil, fmt.Errorf("%s child %d: %w", kind, i, err)
		}
		children = append(children, child)
	}
	spec.Children = children
	return spec, nil
}

// buildFormSpec compiles a form: the original schema-form path. type:object
// is accepted but ignored for back-compat; a missing or non-object
// type no longer rejects. Unknown top-level keys are ignored.
func buildFormSpec(obj map[string]any, spec *Spec) (*Spec, error) {
	props, err := parseProperties(obj["properties"])
	if err != nil {
		return nil, err
	}
	spec.Properties = props

	if raw, ok := obj["required"]; ok && raw != nil {
		req, err := parseRequired(raw, props)
		if err != nil {
			return nil, err
		}
		spec.Required = req
	}

	if raw, ok := obj["hints"]; ok && raw != nil {
		hints, err := parseHints(raw, props)
		if err != nil {
			return nil, err
		}
		spec.Hints = hints
	}

	return spec, nil
}

// buildCatalogSpec compiles the lightweight catalog kinds (notice, confirm,
// choose, actions, review, checklist). Each reads only the fields it needs; unknown
// keys are ignored. Body/label strings and the option/action/item lists are
// the only inputs, all declarative.
func buildCatalogSpec(kind string, obj map[string]any, spec *Spec) (*Spec, error) {
	var err error
	if spec.Body, err = optionalString(obj, "body"); err != nil {
		return nil, err
	}
	switch kind {
	case KindNotice:
		// Display only: title + body, nothing else to compile.
	case KindConfirm:
		if err := parseDecisionFlags(obj, spec); err != nil {
			return nil, err
		}
		if err := parseConfirmLabels(obj, spec); err != nil {
			return nil, err
		}
	case KindChoose:
		spec.Options, err = parseOptions(obj["options"])
		if err != nil {
			return nil, err
		}
		if len(spec.Options) == 0 {
			return nil, fmt.Errorf("choose requires a non-empty options list")
		}
		if err := parseDecisionFlags(obj, spec); err != nil {
			return nil, err
		}
	case KindActions:
		spec.Actions, err = parseStringList(obj, "actions")
		if err != nil {
			return nil, err
		}
		if len(spec.Actions) == 0 {
			return nil, fmt.Errorf("actions requires a non-empty actions list")
		}
		if err := parseDecisionFlags(obj, spec); err != nil {
			return nil, err
		}
	case KindReview:
		if spec.Items, err = parseReviewItems(obj["items"]); err != nil {
			return nil, err
		}
		if len(spec.Items) == 0 {
			return nil, fmt.Errorf("review requires a non-empty items list")
		}
		if err := parseDecisionFlags(obj, spec); err != nil {
			return nil, err
		}
		if err := parseConfirmLabels(obj, spec); err != nil {
			return nil, err
		}
	case KindChecklist:
		if spec.ChecklistItems, err = parseChecklistItems(obj["items"]); err != nil {
			return nil, err
		}
		if len(spec.ChecklistItems) == 0 {
			return nil, fmt.Errorf("checklist requires a non-empty items list")
		}
		// Footer buttons: optional, defaulting to a single Submit in the kit.
		spec.Actions, err = parseStringList(obj, "actions")
		if err != nil {
			return nil, err
		}
	default:
		// Unreachable: the catalog gate already accepted the kind.
		return nil, fmt.Errorf("unhandled component type %q", kind)
	}
	return spec, nil
}

// parseConfirmLabels reads the optional confirm/cancel button labels shared
// by confirm and review. Empty means the kit uses its defaults.
func parseConfirmLabels(obj map[string]any, spec *Spec) error {
	var err error
	if spec.Confirm, err = optionalString(obj, "confirm"); err != nil {
		return err
	}
	if spec.Cancel, err = optionalString(obj, "cancel"); err != nil {
		return err
	}
	if len([]rune(spec.Confirm)) > MaxTitleLen {
		return fmt.Errorf("confirm label is %d runes, limit is %d", len([]rune(spec.Confirm)), MaxTitleLen)
	}
	if len([]rune(spec.Cancel)) > MaxTitleLen {
		return fmt.Errorf("cancel label is %d runes, limit is %d", len([]rune(spec.Cancel)), MaxTitleLen)
	}
	return nil
}

// parseDecisionFlags reads the two flags shared by the decision kinds:
// destructive (style the confirm as dangerous) and allow_other (let the user
// answer in their own words). allow_other defaults to true: a fixed list can
// never cover every reasonable answer, and a user who has to abandon the card
// to add one word has paid the interruption for nothing.
func parseDecisionFlags(obj map[string]any, spec *Spec) error {
	var err error
	if spec.Destructive, err = optionalBool(obj, "destructive"); err != nil {
		return err
	}
	spec.AllowOther = true
	if _, ok := obj["allow_other"]; ok {
		if spec.AllowOther, err = optionalBool(obj, "allow_other"); err != nil {
			return err
		}
	}
	return nil
}

// parseOptions reads a choose widget's options. Each entry is a bare string
// (value and display text are the same) or an object {value, label?,
// description?}: value is the answer, label the short text the surface shows,
// description an optional one-line help. A short label beside a description is
// how a surface keeps a choice readable without a sentence-length option. The
// list is capped at MaxEnumOptions.
func parseOptions(raw any) ([]Option, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("options must be an array of strings or {value, label, description} objects")
	}
	if len(arr) > MaxEnumOptions {
		return nil, fmt.Errorf("options has %d entries, limit is %d", len(arr), MaxEnumOptions)
	}
	out := make([]Option, 0, len(arr))
	for i, o := range arr {
		if s, ok := o.(string); ok {
			out = append(out, Option{Value: s})
			continue
		}
		m, ok := o.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("options entry %d must be a string or an object", i)
		}
		value, err := optionalString(m, "value")
		if err != nil {
			return nil, fmt.Errorf("options entry %d: %w", i, err)
		}
		if value == "" {
			return nil, fmt.Errorf("options entry %d: value is required", i)
		}
		label, err := optionalString(m, "label")
		if err != nil {
			return nil, fmt.Errorf("options entry %d: %w", i, err)
		}
		description, err := optionalString(m, "description")
		if err != nil {
			return nil, fmt.Errorf("options entry %d: %w", i, err)
		}
		recommended, err := optionalBool(m, "recommended")
		if err != nil {
			return nil, fmt.Errorf("options entry %d: %w", i, err)
		}
		out = append(out, Option{Value: value, Label: label, Description: description, Recommended: recommended})
	}
	if err := checkRecommended(out); err != nil {
		return nil, err
	}
	return out, nil
}

// checkRecommended reports whether more than one option claims to be the
// recommended one. Two recommendations are no recommendation: a surface shows
// the first, so the second would silently disagree with the card.
func checkRecommended(options []Option) error {
	seen := false
	for _, o := range options {
		if !o.Recommended {
			continue
		}
		if seen {
			return fmt.Errorf("options: only one option may set recommended")
		}
		seen = true
	}
	return nil
}

// parseStringList reads a []string field (action labels),
// capped at MaxEnumOptions. A missing field yields nil; callers enforce
// non-empty where required.
func parseStringList(obj map[string]any, key string) ([]string, error) {
	raw, ok := obj[key]
	if !ok || raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of strings", key)
	}
	if len(arr) > MaxEnumOptions {
		return nil, fmt.Errorf("%s has %d entries, limit is %d", key, len(arr), MaxEnumOptions)
	}
	out := make([]string, 0, len(arr))
	for _, o := range arr {
		s, ok := o.(string)
		if !ok {
			return nil, fmt.Errorf("%s entries must be strings", key)
		}
		out = append(out, s)
	}
	return out, nil
}

// parseReviewItems reads a review widget's key-value summary. Each item is a
// {label, value} object; unknown keys are ignored. The list is capped at
// MaxEnumOptions.
func parseReviewItems(raw any) ([]ReviewItem, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("items must be an array of {label, value} objects")
	}
	if len(arr) > MaxEnumOptions {
		return nil, fmt.Errorf("items has %d entries, limit is %d", len(arr), MaxEnumOptions)
	}
	out := make([]ReviewItem, 0, len(arr))
	for _, o := range arr {
		m, ok := o.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("items entries must be {label, value} objects")
		}
		label, err := optionalString(m, "label")
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		value, err := optionalString(m, "value")
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		out = append(out, ReviewItem{Label: label, Value: value})
	}
	return out, nil
}

// parseChecklistItems reads a checklist widget's items. Each item is an
// object: {id?, label, checked?, options?, selected?}. label is required;
// id defaults to the label; options turns the row into a per-item
// single-select (the row still carries a checkbox). selected must name a
// declared option when set. The list is capped at MaxEnumOptions.
func parseChecklistItems(raw any) ([]ChecklistItem, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("items must be an array of checklist item objects")
	}
	if len(arr) > MaxEnumOptions {
		return nil, fmt.Errorf("items has %d entries, limit is %d", len(arr), MaxEnumOptions)
	}
	out := make([]ChecklistItem, 0, len(arr))
	seen := map[string]bool{}
	for i, o := range arr {
		m, ok := o.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("items entry %d must be an object", i)
		}
		label, err := optionalString(m, "label")
		if err != nil {
			return nil, fmt.Errorf("items entry %d: %w", i, err)
		}
		if label == "" {
			return nil, fmt.Errorf("items entry %d: label is required", i)
		}
		if len([]rune(label)) > MaxTitleLen {
			return nil, fmt.Errorf("items entry %d: label is %d runes, limit is %d", i, len([]rune(label)), MaxTitleLen)
		}
		id, err := optionalString(m, "id")
		if err != nil {
			return nil, fmt.Errorf("items entry %d: %w", i, err)
		}
		if id == "" {
			id = label
		}
		if len([]rune(id)) > 100 {
			return nil, fmt.Errorf("items entry %d: id exceeds 100 characters", i)
		}
		if seen[id] {
			return nil, fmt.Errorf("items entry %d: duplicate id %q", i, id)
		}
		seen[id] = true
		item := ChecklistItem{ID: id, Label: label}
		if b, ok := m["checked"].(bool); ok {
			item.Checked = b
		}
		if rawOpts, ok := m["options"]; ok && rawOpts != nil {
			opts, err := parseStringList(m, "options")
			if err != nil {
				return nil, fmt.Errorf("items entry %d: %w", i, err)
			}
			if len(opts) == 0 {
				return nil, fmt.Errorf("items entry %d: options must be a non-empty string list", i)
			}
			item.Options = opts
		}
		if sel, err := optionalString(m, "selected"); err != nil {
			return nil, fmt.Errorf("items entry %d: %w", i, err)
		} else if sel != "" {
			if len(item.Options) == 0 {
				return nil, fmt.Errorf("items entry %d: selected requires options", i)
			}
			if !slices.Contains(item.Options, sel) {
				return nil, fmt.Errorf("items entry %d: selected %q is not one of the declared options", i, sel)
			}
			item.Selected = sel
		}
		out = append(out, item)
	}
	return out, nil
}

// parseProperties validates and converts the properties object. JSON map
// decoding loses authoring order, so properties are stored in sorted-name
// order; display order comes from hints (see PropertyNames).
func parseProperties(raw any) ([]Property, error) {
	if raw == nil {
		return nil, fmt.Errorf("properties is required")
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("properties must be an object")
	}
	if len(m) > MaxProperties {
		return nil, fmt.Errorf("spec has %d properties, limit is %d", len(m), MaxProperties)
	}

	// Deterministic order: sorted by name. JSON map decoding loses author
	// order anyway; hints.order owns display order.
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)

	props := make([]Property, 0, len(m))
	for _, name := range names {
		if name == "" {
			return nil, fmt.Errorf("property names must be non-empty")
		}
		if len([]rune(name)) > 100 {
			return nil, fmt.Errorf("property name %q exceeds 100 characters", name)
		}
		p, err := parseProperty(name, m[name])
		if err != nil {
			return nil, err
		}
		props = append(props, p)
	}
	return props, nil
}

func parseProperty(name string, raw any) (Property, error) {
	p := Property{Name: name}
	m, ok := raw.(map[string]any)
	if !ok {
		return p, fmt.Errorf("property %s must be an object", name)
	}
	// Unknown property keywords are ignored, not rejected
	// the kit renders only what it understands.
	// Type validation below still runs so the property means something.

	p.Type, ok = m["type"].(string)
	if !ok || p.Type == "" {
		return p, fmt.Errorf("property %s: type is required", name)
	}
	p.Title, _ = optionalString(m, "title")
	p.Description, _ = optionalString(m, "description")

	switch p.Type {
	case "string":
		if err := parseStringProperty(m, &p); err != nil {
			return p, err
		}
	case "integer", "number":
		if err := parseNumberProperty(m, &p); err != nil {
			return p, err
		}
	case "boolean":
		// Nothing to read beyond title/description; other keywords ignored.
	case "array":
		if err := parseArrayProperty(m, &p); err != nil {
			return p, err
		}
	default:
		return p, fmt.Errorf("property %s: unsupported type %q", name, p.Type)
	}

	if raw, ok := m["default"]; ok && raw != nil {
		if err := checkDefault(p, raw); err != nil {
			return p, err
		}
		p.Default = raw
	}
	return p, nil
}

func parseStringProperty(m map[string]any, p *Property) error {
	if raw, ok := m["enum"]; ok && raw != nil {
		opts, err := parseEnum(raw)
		if err != nil {
			return fmt.Errorf("property %s: %w", p.Name, err)
		}
		p.Enum = opts
	}
	if raw, ok := m["format"]; ok && raw != nil {
		f, ok := raw.(string)
		if !ok {
			return fmt.Errorf("property %s: format must be a string", p.Name)
		}
		if !allowedFormats[f] {
			return fmt.Errorf("property %s: unsupported format %q (allowed: email, date, time, date-time, uri)", p.Name, f)
		}
		p.Format = f
	}
	if p.Format != "" && p.Enum != nil {
		return fmt.Errorf("property %s: enum and format are mutually exclusive", p.Name)
	}
	ml, err := optionalPositiveInt(m, "minLength")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.MinLength = ml
	xl, err := optionalPositiveInt(m, "maxLength")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.MaxLength = xl
	if p.MinLength != nil && p.MaxLength != nil && *p.MinLength > *p.MaxLength {
		return fmt.Errorf("property %s: minLength exceeds maxLength", p.Name)
	}
	return nil
}

func parseNumberProperty(m map[string]any, p *Property) error {
	minv, err := optionalNumber(m, "minimum")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.Minimum = minv
	maxv, err := optionalNumber(m, "maximum")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.Maximum = maxv
	if p.Minimum != nil && p.Maximum != nil {
		a, _ := p.Minimum.Float64()
		b, _ := p.Maximum.Float64()
		if a > b {
			return fmt.Errorf("property %s: minimum exceeds maximum", p.Name)
		}
	}
	return nil
}

func parseArrayProperty(m map[string]any, p *Property) error {
	raw, ok := m["items"]
	if !ok || raw == nil {
		return fmt.Errorf("property %s: array properties require items with a string enum", p.Name)
	}
	im, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("property %s: items must be an object", p.Name)
	}
	it, _ := im["type"].(string)
	if it != "string" {
		return fmt.Errorf("property %s: items type must be \"string\"", p.Name)
	}
	enumRaw, ok := im["enum"]
	if !ok || enumRaw == nil {
		return fmt.Errorf("property %s: items require an enum", p.Name)
	}
	opts, err := parseEnum(enumRaw)
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.Items = &Property{Name: p.Name + "[]", Type: "string", Title: stringOrEmpty(im["title"]), Description: stringOrEmpty(im["description"]), Enum: opts}

	mi, err := optionalPositiveInt(m, "minItems")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.MinItems = mi
	ma, err := optionalPositiveInt(m, "maxItems")
	if err != nil {
		return fmt.Errorf("property %s: %w", p.Name, err)
	}
	p.MaxItems = ma
	if p.MinItems != nil && p.MaxItems != nil && *p.MinItems > *p.MaxItems {
		return fmt.Errorf("property %s: minItems exceeds maxItems", p.Name)
	}
	return nil
}

func parseEnum(raw any) ([]string, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("enum must be an array of strings")
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("enum must have at least one option")
	}
	if len(arr) > MaxEnumOptions {
		return nil, fmt.Errorf("enum has %d options, limit is %d", len(arr), MaxEnumOptions)
	}
	out := make([]string, 0, len(arr))
	for _, o := range arr {
		s, ok := o.(string)
		if !ok {
			return nil, fmt.Errorf("enum options must be strings")
		}
		out = append(out, s)
	}
	return out, nil
}

func parseRequired(raw any, props []Property) ([]string, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("required must be an array of property names")
	}
	known := map[string]bool{}
	for _, p := range props {
		known[p.Name] = true
	}
	out := make([]string, 0, len(arr))
	for _, r := range arr {
		s, ok := r.(string)
		if !ok {
			return nil, fmt.Errorf("required entries must be strings")
		}
		if !known[s] {
			return nil, fmt.Errorf("required references unknown property %q", s)
		}
		out = append(out, s)
	}
	return out, nil
}

func parseHints(raw any, props []Property) (map[string]WidgetHints, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("hints must be an object")
	}
	known := map[string]bool{}
	for _, p := range props {
		known[p.Name] = true
	}
	out := make(map[string]WidgetHints, len(m))
	for name, h := range m {
		// "*" is the wildcard display-order hint for the whole spec
		// (see Spec.PropertyNames); every other key must name a property.
		isWildcard := name == "*"
		if !isWildcard && !known[name] {
			return nil, fmt.Errorf("hints reference unknown property %q", name)
		}
		hm, ok := h.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("hints.%s must be an object", name)
		}
		hint := WidgetHints{MultiSelect: hm["multiselect"] == true}
		if raw, ok := hm["order"]; ok && raw != nil {
			arr, ok := raw.([]any)
			if !ok {
				return nil, fmt.Errorf("hints.%s.order must be an array of property names", name)
			}
			for _, o := range arr {
				s, ok := o.(string)
				if !ok || !known[s] {
					return nil, fmt.Errorf("hints.%s.order references unknown property %v", name, o)
				}
				hint.Order = append(hint.Order, s)
			}
		}
		out[name] = hint
	}
	return out, nil
}

func requireString(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", fmt.Errorf("%s is required", key)
	}
	s, ok := v.(string)
	if !ok || s == "" {
		return "", fmt.Errorf("%s must be a non-empty string", key)
	}
	return s, nil
}

func optionalString(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return s, nil
}

// optionalBool reads an optional boolean key. Absent means false, so a
// default-on flag reads the key separately (see parseDecisionFlags).
func optionalBool(m map[string]any, key string) (bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean", key)
	}
	return b, nil
}

func stringOrEmpty(v any) string {
	s, _ := v.(string)
	return s
}

func optionalPositiveInt(m map[string]any, key string) (*int, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	num, ok := v.(json.Number)
	if !ok {
		return nil, fmt.Errorf("%s must be a positive integer", key)
	}
	i64, err := num.Int64()
	if err != nil || i64 <= 0 || i64 > int64(maxInt) {
		return nil, fmt.Errorf("%s must be a positive integer", key)
	}
	i := int(i64)
	return &i, nil
}

func optionalNumber(m map[string]any, key string) (*json.Number, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	num, ok := v.(json.Number)
	if !ok {
		return nil, fmt.Errorf("%s must be a number", key)
	}
	if _, err := num.Float64(); err != nil {
		return nil, fmt.Errorf("%s must be a number", key)
	}
	return &num, nil
}

// checkDefault verifies the default value loosely matches the property type.
func checkDefault(p Property, v any) error {
	switch p.Type {
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("property %s: default must be a string", p.Name)
		}
	case "integer", "number":
		if _, ok := v.(json.Number); !ok {
			return fmt.Errorf("property %s: default must be a number", p.Name)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("property %s: default must be a boolean", p.Name)
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("property %s: default must be an array", p.Name)
		}
		for _, item := range arr {
			if _, ok := item.(string); !ok {
				return fmt.Errorf("property %s: default array items must be strings", p.Name)
			}
		}
	}
	return nil
}
