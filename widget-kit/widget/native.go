package widget

// Native renderability: a spec is native-renderable when it can be answered
// with buttons, toggles, and selection alone, no free-text entry. A surface
// calls NativeRenderable to decide whether to render the widget inline or fall
// back to the browser form. This is the single source of that decision so the
// surfaces never drift.

// NativeRenderable reports whether spec can be rendered and answered with only
// buttons, toggles, and selection (no text input), so a terminal or other
// non-browser surface can present it inline. A nil spec is not renderable.
//
// The rule by kind:
//   - notice, confirm, choose, actions, review: always native (button/selection).
//   - checklist: always native. NativeRenderable is surface-agnostic: it only
//     checks the response shape, and checkboxes, per-item selects and footer
//     buttons are all button/selection controls.
//   - form: native only when every property is a boolean toggle, a string enum
//     (pick one), or an array-of-enum (multi-select). Any free-text, number,
//     or formatted field (email, date, uri) needs the browser.
//   - stack, columns: native only when every child is native (recursive).
//   - html: never (reserved, and rejected at parse anyway).
func NativeRenderable(spec *Spec) bool {
	if spec == nil {
		return false
	}
	switch spec.Component {
	case KindNotice, KindConfirm, KindChoose, KindActions, KindReview, KindChecklist:
		return true
	case KindForm:
		if len(spec.Properties) == 0 {
			return false
		}
		for i := range spec.Properties {
			if !nativeProp(&spec.Properties[i]) {
				return false
			}
		}
		return true
	case KindStack, KindColumns:
		if len(spec.Children) == 0 {
			return false
		}
		for _, child := range spec.Children {
			if !NativeRenderable(child) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// nativeProp reports whether a single form property can be answered without
// text input: a boolean toggle, a string enum (pick one), or an array whose
// items are a string enum (multi-select).
func nativeProp(p *Property) bool {
	switch p.Type {
	case "boolean":
		return true
	case "string":
		// A string enum is a pick-one control. A plain or formatted string
		// (email, date, uri) is free text and needs the browser.
		return len(p.Enum) > 0 && p.Format == ""
	case "array":
		// Multi-select checkboxes: the items must be a string enum.
		return p.Items != nil && len(p.Items.Enum) > 0
	default:
		// integer, number, or anything else: free entry, not native.
		return false
	}
}
