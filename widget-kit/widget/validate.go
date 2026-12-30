package widget

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// MaxFreeTextLen bounds the user's own-words answer (`free_text`). A free
// answer is a sentence or two, not a document: the model gets the gist, and a
// huge value must not push the framed prompt past its own bound.
const MaxFreeTextLen = 2000

// Response marker keys. Every decision kind accepts them, so a surface can
// express three answers a fixed set of choices cannot:
//
//   - free_text: the user replied in their own words.
//   - deferred: the user said "not now", which is neither confirm nor cancel.
//   - partial: a form answer that deliberately leaves required fields empty.
const (
	responseFreeText = "free_text"
	responseDeferred = "deferred"
	responsePartial  = "partial"
)

// ValidatePayload validates a widget response against the parsed spec.
//
// form runs the JSON-Schema validation (unknown fields rejected, formats
// asserted). The catalog kinds return a tiny response map (e.g.
// {choice: "confirm"} or {action: "rollback"}); their responses are checked
// with a lenient shape check that stays out of the JSON-Schema path.
// Every path keeps the payload-must-be-an-object
// resource bound.
func ValidatePayload(spec *Spec, payload any) error {
	if spec == nil {
		return fmt.Errorf("spec is nil")
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return fmt.Errorf("payload must be a JSON object")
	}

	if spec.Component != KindForm {
		return validateResponse(spec, m)
	}
	native, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("payload is not valid JSON: %w", err)
	}
	var v any
	if err := json.Unmarshal(native, &v); err != nil {
		return fmt.Errorf("payload is not valid JSON: %w", err)
	}

	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	// A deferral and a partial submit both answer without filling the form, so
	// neither is held to the required list.
	optional := answeredWithoutFields(m)
	if err := c.AddResource("urn:widget", spec.schemaDoc(optional)); err != nil {
		return fmt.Errorf("building schema: %w", err)
	}
	sch, err := c.Compile("urn:widget")
	if err != nil {
		return fmt.Errorf("building schema: %w", err)
	}
	if err := sch.Validate(v); err != nil {
		return formatValidationErrors(err)
	}
	return nil
}

// validateResponse checks the tiny response map of a catalog-kind widget
// without the JSON-Schema compiler. It accepts the known response shape and
// stays lenient: extra keys are ignored, an empty map is a display-only
// dismiss. choose and actions assert the value names a declared option.
//
// Every kind also accepts the response markers (see responseFreeText): a
// user's own words, a deferral, or (on a form) a partial answer. A marker is
// checked for shape, never for membership, because it is exactly the answer
// the declared choices could not hold.
func validateResponse(spec *Spec, m map[string]any) error {
	if err := validateMarkers(m); err != nil {
		return err
	}
	switch spec.Component {
	case KindNotice:
		// Display only: any response, including {}, is a dismiss.
		return nil
	case KindConfirm, KindReview:
		return validateChoiceField(m, "choice", []string{"confirm", "cancel"}, spec.AllowOther)
	case KindChoose:
		return validateChoiceField(m, "choice", OptionValues(spec.Options), spec.AllowOther)
	case KindActions:
		return validateChoiceField(m, "action", spec.Actions, spec.AllowOther)
	case KindChecklist:
		return validateChecklistResponse(spec, m)
	case KindStack, KindColumns:
		return validateContainerResponse(spec, m)
	default:
		return fmt.Errorf("unhandled component type %q", spec.Component)
	}
}

// answeredWithoutFields reports whether the answer deliberately leaves the
// form's fields alone: a deferral ("not now") or a partial submit. Both are
// complete answers to the card, so the required list does not apply.
func answeredWithoutFields(m map[string]any) bool {
	if deferred, _ := m[responseDeferred].(bool); deferred {
		return true
	}
	partial, _ := m[responsePartial].(bool)
	return partial
}

// validateMarkers checks the response marker keys every kind accepts. A
// free-text answer is bounded and non-empty (an empty one is a dismiss, not an
// answer); deferred and partial are booleans.
func validateMarkers(m map[string]any) error {
	if raw, ok := m[responseFreeText]; ok && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("%s must be a string", responseFreeText)
		}
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s must not be empty", responseFreeText)
		}
		if len([]rune(s)) > MaxFreeTextLen {
			return fmt.Errorf("%s is %d runes, limit is %d", responseFreeText, len([]rune(s)), MaxFreeTextLen)
		}
	}
	for _, key := range []string{responseDeferred, responsePartial} {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("%s must be a boolean", key)
		}
	}
	return nil
}

// validateContainerResponse checks a container's response. A container never
// aggregates: exactly one interactive child submits, and its flat response
// map is what arrives here. The wire carries no marker for which child
// submitted, so we cannot bind the payload
// to one specific child. We stay lenient: if the map
// matches the expected response of ANY interactive descendant, accept it;
// otherwise accept it as a bounded object (empty is a dismiss). Form
// descendants are not run through JSON-Schema validation here, since we do not
// know the response came from that form; the payload-is-a-small-object
// resource bound (already asserted by the caller) is the security guard.
func validateContainerResponse(spec *Spec, m map[string]any) error {
	if len(m) == 0 {
		return nil // a display-only container or a bare dismiss
	}
	if responseMatchesAnyDescendant(spec, m) {
		return nil
	}
	// No interactive descendant claims this shape. Accept leniently as a
	// bounded object: the resource bound (payload is a size-limited map) is
	// enforced upstream, and framing treats it as untrusted data regardless.
	return nil
}

// responseMatchesAnyDescendant reports whether m satisfies the expected
// response check of at least one interactive descendant (confirm, choose,
// actions, review, or a nested container). Form descendants are skipped: a
// form's response is an arbitrary field map with no single check to match, and
// running its JSON-Schema across a container response we cannot attribute to
// that form would wrongly reject a legitimate response from a sibling child.
func responseMatchesAnyDescendant(spec *Spec, m map[string]any) bool {
	for _, child := range spec.Children {
		switch child.Component {
		case KindNotice, KindForm:
			// notice returns {}; form returns a free field map. Neither
			// contributes a matchable choice/action shape.
		case KindConfirm, KindReview:
			if validateChoiceField(m, "choice", []string{"confirm", "cancel"}, child.AllowOther) == nil {
				return true
			}
		case KindChoose:
			if validateChoiceField(m, "choice", OptionValues(child.Options), child.AllowOther) == nil {
				return true
			}
		case KindActions:
			if validateChoiceField(m, "action", child.Actions, child.AllowOther) == nil {
				return true
			}
		case KindStack, KindColumns:
			if responseMatchesAnyDescendant(child, m) {
				return true
			}
		}
	}
	return false
}

// validateChoiceField requires field to be present, a string, and one of
// allowed. Three shapes pass without it: an empty map (a bare dismiss), a
// deferral, and (when the spec allows it) a free-text answer. Anything else
// must name a declared choice.
func validateChoiceField(m map[string]any, field string, allowed []string, allowOther bool) error {
	if len(m) == 0 {
		return nil // bare dismiss / ack
	}
	if deferred, _ := m[responseDeferred].(bool); deferred {
		return nil
	}
	if raw, ok := m[responseFreeText]; ok && raw != nil {
		if !allowOther {
			return fmt.Errorf("%s is not accepted: this widget does not allow a free answer", responseFreeText)
		}
		if _, ok := m[field]; ok {
			return fmt.Errorf("%s and %s cannot both be set", field, responseFreeText)
		}
		return nil // shape already checked by validateMarkers
	}
	raw, ok := m[field]
	if !ok {
		return fmt.Errorf("response must set %q", field)
	}
	s, ok := raw.(string)
	if !ok {
		return fmt.Errorf("%s must be a string", field)
	}
	if !slices.Contains(allowed, s) {
		return fmt.Errorf("%s %q is not one of the declared choices", field, s)
	}
	return nil
}

// validateChecklistResponse checks a checklist's response:
// {checked: [id...], choices: {id: option}, action: label}. All three keys
// are optional (a dismiss is an empty map); values are checked against the
// compiled spec: checked ids and choice ids must be declared items, choice
// values must be that item's declared options, and action must be one of the
// footer buttons (when none were declared, the kit submits no action).
func validateChecklistResponse(spec *Spec, m map[string]any) error {
	if len(m) == 0 {
		return nil // bare dismiss / ack
	}
	byID := make(map[string]ChecklistItem, len(spec.ChecklistItems))
	for _, it := range spec.ChecklistItems {
		byID[it.ID] = it
	}
	if raw, ok := m["checked"]; ok && raw != nil {
		arr, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("checked must be an array of item ids")
		}
		seen := map[string]bool{}
		for _, v := range arr {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("checked entries must be strings")
			}
			if _, declared := byID[s]; !declared {
				return fmt.Errorf("checked %q is not a declared item", s)
			}
			if seen[s] {
				return fmt.Errorf("checked %q appears twice", s)
			}
			seen[s] = true
		}
	}
	if raw, ok := m["choices"]; ok && raw != nil {
		cm, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("choices must be an object of {item id: option}")
		}
		for id, v := range cm {
			item, declared := byID[id]
			if !declared {
				return fmt.Errorf("choices %q is not a declared item", id)
			}
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("choices %s must be a string", id)
			}
			if len(item.Options) == 0 {
				return fmt.Errorf("choices %s: item has no declared options", id)
			}
			if !slices.Contains(item.Options, s) {
				return fmt.Errorf("choices %s: %q is not one of the declared options", id, s)
			}
		}
	}
	if raw, ok := m["action"]; ok && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("action must be a string")
		}
		if !slices.Contains(spec.Actions, s) {
			return fmt.Errorf("action %q is not one of the declared actions", s)
		}
	}
	return nil
}

// formatValidationErrors flattens the library's error tree into one
// "path: reason" line per leaf, joined with "; ".
func formatValidationErrors(err error) error {
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return fmt.Errorf("payload rejected: %w", err)
	}
	printer := message.NewPrinter(language.English)
	var lines []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			path := "/" + strings.Join(e.InstanceLocation, "/")
			if path == "/" {
				path = "/"
			}
			lines = append(lines, fmt.Sprintf("%s: %s", path, e.ErrorKind.LocalizedString(printer)))
			return
		}
		for _, cause := range e.Causes {
			walk(cause)
		}
	}
	walk(ve)
	return fmt.Errorf("payload rejected: %s", strings.Join(lines, "; "))
}
