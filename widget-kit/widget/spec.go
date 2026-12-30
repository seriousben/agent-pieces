// Package widget implements the widget spec contract: the agent-authored spec
// language (an allowlisted subset of JSON Schema draft 2020-12), the component
// catalog, and payload validation. The token, HTTP service, and kit compose
// against these types and must not re-declare them.
package widget

import "encoding/json"

// Caps enforced at parse time: unbounded specs are a DoS vector.
// Generous by design: they bound runaway or hostile specs, not intent. Raise
// them, do not route around them.
const (
	MaxSpecSize    = 32 * 1024 // bytes of YAML/JSON source
	MaxProperties  = 128       // properties per spec
	MaxEnumOptions = 500       // options per enum property, and the shared cap
	// for the option/action/item lists of the catalog kinds
	MaxTitleLen = 200 // runes

	// Container caps. The kit
	// only renders what compiled, so these compile-time bounds also bound
	// the kit's recursion depth and node count: a hostile deep or wide
	// container tree is rejected before any renderer sees it. The 32KB source
	// cap and yamlMaxDepth (16) still apply on top of these.
	MaxContainerDepth = 6   // nesting levels of stack/columns containers
	MaxChildren       = 32  // direct children per container
	MaxTotalNodes     = 256 // total spec nodes in the whole tree (root + all descendants)
)

// Component kinds. form is the original schema-form; notice, confirm,
// choose, actions, review, and checklist are the lightweight catalog kinds.
// html is reserved and still parses to a clear error.
const (
	KindForm      = "form"
	KindNotice    = "notice"
	KindConfirm   = "confirm"
	KindChoose    = "choose"
	KindActions   = "actions"
	KindReview    = "review"
	KindChecklist = "checklist"
	KindStack     = "stack"
	KindColumns   = "columns"
	KindHTML      = "html"
)

// isContainer reports whether kind composes child specs with layout.
// Containers carry Children; every other kind is a leaf.
func isContainer(kind string) bool {
	return kind == KindStack || kind == KindColumns
}

// allowedFormats are the string formats the validator supports. Anything
// else is rejected at parse time: the JSON Schema library silently ignores
// unknown format names, so the parse-time allowlist is the only gate.
var allowedFormats = map[string]bool{
	"email":     true,
	"date":      true,
	"time":      true,
	"date-time": true,
	"uri":       true,
}

// Component is one entry in the component catalog.
type Component struct {
	Name        string
	Description string
	Reserved    bool
}

// ComponentCatalog is the allowlist of component types a spec may declare.
type ComponentCatalog struct {
	components map[string]Component
}

// DefaultCatalog returns the catalog: the lightweight catalog kinds plus
// form are active; html stays reserved.
func DefaultCatalog() *ComponentCatalog {
	return &ComponentCatalog{components: map[string]Component{
		KindForm: {
			Name:        KindForm,
			Description: "A form rendered from a JSON Schema subset. The submit re-enters the session as a summarized payload.",
		},
		KindNotice: {
			Name:        KindNotice,
			Description: "A titled message or info panel. Display only; the user dismisses it and an empty response re-enters the session.",
		},
		KindConfirm: {
			Name:        KindConfirm,
			Description: "Context text with confirm and cancel buttons. Returns the choice.",
		},
		KindChoose: {
			Name:        KindChoose,
			Description: "Pick one from a list of options. Returns the picked option.",
		},
		KindActions: {
			Name:        KindActions,
			Description: "A list of labeled actions. Returns which action was clicked.",
		},
		KindReview: {
			Name:        KindReview,
			Description: "A key-value summary with confirm and cancel buttons. Returns the choice.",
		},
		KindChecklist: {
			Name:        KindChecklist,
			Description: "A checkbox list with per-item choices and footer action buttons. Returns the checked ids, the per-item choices, and the clicked action.",
		},
		KindStack: {
			Name:        KindStack,
			Description: "A container that stacks child widgets vertically. Compose display context with one decision; the first terminal action completes the widget.",
		},
		KindColumns: {
			Name:        KindColumns,
			Description: "A container that lays child widgets side by side on wide screens, collapsing to stacked on narrow screens. Compose display context with one decision; the first terminal action completes the widget.",
		},
		KindHTML: {
			Name:        KindHTML,
			Description: "Reserved: hand-written HTML widget with capability grants. Not permitted yet.",
			Reserved:    true,
		},
	}}
}

// Lookup returns the component by name.
func (c *ComponentCatalog) Lookup(name string) (Component, bool) {
	comp, ok := c.components[name]
	return comp, ok
}

// IsReserved reports whether the named component is catalogued but not yet
// permitted. Unknown names are not reserved; they are simply absent.
func (c *ComponentCatalog) IsReserved(name string) bool {
	comp, ok := c.components[name]
	return ok && comp.Reserved
}

// WidgetHints carry uischema-style layout hints for named properties.
type WidgetHints struct {
	// Order lists property names in the desired display order. Every name
	// must exist in the spec's properties.
	Order []string
	// MultiSelect renders checkboxes instead of a select for enum
	// properties.
	MultiSelect bool
}

// Property is one form field. Only the allowlisted JSON Schema keywords are
// modelled; unknown keywords are ignored at parse time, not errors.
type Property struct {
	Name        string
	Type        string // string | integer | number | boolean | array
	Title       string
	Description string
	Enum        []string // for string enums and array-of-enum items
	Default     any      // JSON-shaped: string, json.Number, bool, []any
	Format      string   // email | date | time | date-time | uri
	MinLength   *int
	MaxLength   *int
	Minimum     *json.Number
	Maximum     *json.Number
	// Items is set only when Type == "array": an array-of-string-enum
	// multi-select.
	Items    *Property
	MinItems *int
	MaxItems *int
}

// ReviewItem is one label/value row in a review widget's key-value summary.
type ReviewItem struct {
	Label string
	Value string
}

// Option is one pickable value in a choose list. Value is the answer and the
// only part that leaves the widget; Label, Description, and Recommended are
// display-only card text. A short Label carries the choice and a Description
// carries the help, so a select stays readable while the context lives beside
// it. Empty Label means show Value; empty Description means no help line.
// Recommended marks the option a surface shows first and in the accent style,
// so the fastest path is also the visible one.
type Option struct {
	Value       string
	Label       string
	Description string
	Recommended bool
}

// DisplayLabel is the text a surface shows for the option: the short Label
// when set, else the Value.
func (o Option) DisplayLabel() string {
	if o.Label != "" {
		return o.Label
	}
	return o.Value
}

// OptionValues returns the answer values of a list, in declared order.
func OptionValues(options []Option) []string {
	values := make([]string, 0, len(options))
	for _, o := range options {
		values = append(values, o.Value)
	}
	return values
}

// ChecklistItem is one row in a checklist widget: a checkbox with a label,
// an optional id (defaults to the label), an optional pre-checked state,
// and an optional per-item single-select (options + a declared default).
type ChecklistItem struct {
	ID       string // response key; defaults to Label when empty
	Label    string
	Checked  bool     // pre-checked
	Options  []string // per-item single-select; empty = plain checkbox
	Selected string   // pre-selected option (must be in Options when set)
}

// Spec is a parsed widget spec document. Build one with ParseSpec; the zero
// value is not valid.
//
// A Spec is kind-tagged: Component names the kind and only the fields
// relevant to that kind are populated. The shared header (Component, Title,
// Description) applies to every kind. The rest are per-kind:
//
//   - form: Required, Properties, Hints (the original schema-form).
//   - notice: Body.
//   - confirm: Body, Confirm, Cancel.
//   - choose: Body, Options.
//   - actions: Body, Actions.
//   - review: Body, Items, Confirm, Cancel.
//   - checklist: Body, ChecklistItems, Actions (footer buttons).
//   - stack, columns: Children (each a full nested Spec of any kind).
//
// The compiler branches on Component after the catalog gate and leaves the
// unrelated fields at their zero values.
//
// Response markers a surface or a person may add to any answer: `free_text`
// (the answer is the user's own words, not a declared choice), `deferred`
// ("not now", distinct from cancel), and `partial` (a form answer that
// deliberately leaves required fields empty).
type Spec struct {
	Component   string
	Title       string
	Description string

	// form fields.
	Required   []string
	Properties []Property // sorted by name, capped at MaxProperties
	Hints      map[string]WidgetHints

	// Catalog-kind fields. Only the ones named for the kind are set.
	Body    string       // notice, confirm, choose, actions, review, checklist
	Options []Option     // choose
	Actions []string     // actions, checklist (footer buttons)
	Items   []ReviewItem // review
	Confirm string       // confirm, review (button label; "" means default)
	Cancel  string       // confirm, review (button label; "" means default)

	// Destructive styles the confirm button as dangerous on the surfaces that
	// draw one. Off by default: most decisions are not destructive, and an
	// always-red confirm trains the user to ignore the color.
	Destructive bool // confirm, review

	// AllowOther lets the user answer a decision with their own words instead
	// of one of the declared choices ("no, but do X instead"). It is on by
	// default for the decision kinds, because a fixed list can never cover
	// every reasonable answer; a spec turns it off with `allow_other: false`.
	AllowOther bool // confirm, choose, actions, review

	// checklist fields.
	ChecklistItems []ChecklistItem // checklist (checkbox rows + per-item selects)

	// Container-kind field. Set only for stack and columns: the ordered
	// child specs the container composes. Each child is a full Spec of any
	// kind, including a nested container. Bounded by MaxChildren,
	// MaxContainerDepth, and MaxTotalNodes at compile time.
	Children []*Spec // stack, columns
}

// PropertyNames returns the property names in display order: the hints
// order when valid, otherwise the sorted order.
func (s *Spec) PropertyNames() []string {
	if s.Hints != nil {
		if h, ok := s.Hints["*"]; ok && len(h.Order) > 0 {
			return h.Order
		}
	}
	names := make([]string, 0, len(s.Properties))
	for _, p := range s.Properties {
		names = append(names, p.Name)
	}
	return names
}
