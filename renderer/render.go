// Package renderer is the headless server-HTML renderer over the decoded Node
// tree — a pure string-HTML walk that emits the reference fuaran-* class
// vocabulary so the byte-copied content/fuaran-reference.css styles the output
// exactly as it styles the sibling hosts' output.
//
// Server semantics mirror the reference SSR precedent: no runtime, no
// dispatch. Action-bearing nodes render inert (a Button is dead until a client
// hydrates it; a Link is a real crawlable <a href>). Static bindings resolve
// to their value; other bindings resolve from a host-supplied BindingSources
// map or fall back to the em-dash placeholder. A visualisation this host does
// not paint (Map, a Chart that reached here un-lowered) renders a deterministic
// placeholder, never a blank.
//
// Bound-grid posture (Phase 668) — COMPLETENESS, matching Phase 651's model for
// the rest of this host's static emission: a data-bound DataGrid whose columns
// declare a declarative projection renders its resolved rows as a real table
// rather than degrading to a row-count placeholder. The boundary that remains is
// declared rather than incidental — see dataGrid below.
//
// The renderer emits the BODY FRAGMENT only — the host owns <html> / <head> /
// the <link> to ReferenceCSS.
package renderer

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/fuaran-ui/fuaran-go/dataframe"
	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/wire"
	"github.com/fuaran-ui/fuaran-go/wire/idl"
)

// emDash is the unresolved-binding placeholder (matches the reference SSR).
const emDash = "—"

// asNode coerces a child value to a node envelope. Typed-decoded layout
// children arrive as wire.Node; structurally-decoded layouts keep their
// children as raw tagged Objs — both render uniformly.
func asNode(value wire.Value) (wire.Node, bool) {
	switch t := value.(type) {
	case wire.Node:
		return t, true
	case wire.Obj:
		id, idOK := t.Fields["id"].(wire.Str)
		kind, kindOK := t.Fields["kind"].(wire.Obj)
		if !idOK || !kindOK {
			return wire.Node{}, false
		}
		extras := make(map[string]wire.Value)
		for _, key := range []string{"state", "style", "accessibility"} {
			if v, ok := t.Fields[key]; ok {
				extras[key] = v
			}
		}
		return wire.Node{ID: string(id), Kind: kind, Extras: extras}, true
	}
	return wire.Node{}, false
}

func childNodesOf(fields map[string]wire.Value) []wire.Node {
	arr, ok := fields["children"].(wire.Arr)
	if !ok {
		return nil
	}
	var out []wire.Node
	for _, item := range arr {
		if n, ok := asNode(item); ok {
			out = append(out, n)
		}
	}
	return out
}

// collectFragments walks the tree registering FragmentDecl bodies by name,
// through the fragment scope (ops.ReachFragmentScope, the reference's registry
// walk): every ordered child list, every arm (an ErrorBoundary's child AND its
// fallback, every Switch case and the default, a fragment's own body) and the
// two state alternatives. Slot arguments and the envelope fallback are outside
// it: an argument belongs to the scope it is passed into.
func collectFragments(node wire.Node, acc map[string]wire.Node) {
	kind := node.Kind
	if kind.Tag == "FragmentDecl" {
		if name, ok := kind.Fields["name"].(wire.Str); ok {
			if body, ok := asNode(kind.Fields["body"]); ok {
				acc[string(name)] = body
			}
		}
	}
	for _, child := range ops.Children(node, ops.ReachFragmentScope) {
		collectFragments(child, acc)
	}
}

// renderer holds the per-render context: host binding sources, the fragment
// registry, the island markers (empty on a plain render), and the ambient
// destination policy.
type renderer struct {
	sources   BindingSources
	fragments map[string]wire.Node
	islands   map[string]string // node id → island id
	// egress is the AMBIENT destination policy (WIRE_FORMAT.md §14.1) every URL
	// this render emits is checked against — the Link href, the Image src, and
	// the markdown body's links and images.
	//
	// THE DEFAULT AT EVERY CONVENIENCE ENTRY POINT IS DenyNonLocalEgress: a
	// decoded tree is untrusted input, an emission cannot declare its own
	// egress, so absent a host's declaration it gets none. PermissiveEgress is
	// reached BY NAME (RenderHTMLWithEgress / RenderWithIslandsAndEgress), so a
	// grep for `permissive` finds every host that has widened it, in that
	// host's own source rather than inherited silently.
	//
	// It is a FIELD on the per-render context rather than a package-level
	// variable because a mutable global is non-reentrant under concurrent
	// server renders, which is the one thing a headless host does all the time.
	// A zero renderer therefore denies non-local egress by construction (the
	// zero EgressPolicy allows nothing at all, not even local), so a
	// construction site that forgets to name a policy fails closed.
	egress EgressPolicy
	// err is the FIRST binding-resolution error this render met (Phase 1667),
	// held rather than returned at the point of failure so the render still
	// produces a whole document: the exported entry point hands the caller both
	// what could be rendered and the reason the rest could not.
	//
	// First and not last, and never a list: the sentence is about the DOCUMENT
	// (a decoded Computed has no wire projection, wherever it appears), so the
	// second occurrence adds nothing a reader needs, and a growing slice on the
	// per-node hot path would cost every render for a case almost no document
	// has. Sticky like a bufio.Writer's error, for the same reason — a check at
	// every one of ~90 render functions would be a check somebody forgets.
	err error
	// §21 per-render recursion depth, expanded fragment counters, active fragment
	// cycle stack and cumulative Skeleton row count.
	depth         int
	idPrefix      string
	expanding     map[string]bool
	expandedNodes int
	skeletonRows  int
	themeScope    map[string]string
}

// note records a resolution error, first one wins. Nil is the ordinary case and
// costs one comparison.
func (r *renderer) note(err error) {
	if err != nil && r.err == nil {
		r.err = err
	}
}

// resolve is the renderer's own view of the binding seam: resolve against this
// render's sources and RECORD any error on the render. Every render function
// reaches the seam through this rather than through resolveBinding directly, so
// no call site can drop an error by forgetting to look at it.
func (r *renderer) resolve(binding wire.Value) wire.Value {
	v, err := resolveBinding(binding, r.sources)
	r.note(err)
	return v
}

// egressAttrPairs adapts the exported seam's (name, value) pairs to this
// package's internal attribute type. Emitted LAST on the element so the diff
// against the pre-policy bytes is a pure suffix — every attribute that was
// there is still where it was.
func egressAttrPairs(pairs [][2]string) []attr {
	if len(pairs) == 0 {
		return nil
	}
	out := make([]attr, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, attr{p[0], p[1]})
	}
	return out
}

func (r *renderer) text(ts wire.Value) string {
	s, err := renderText(ts, r.sources)
	r.note(err)
	return s
}

// scalarNumber / figure / scalarText / scalarBool / source are the renderer's
// views of the derived seams, on `resolve`'s pattern: resolve, record, hand back the
// value the ~40 markup-splicing call sites already expect. The seams themselves
// return the error so a NON-renderer caller (the islands emission, a host
// embedding this package) still sees it.
func (r *renderer) scalarNumber(binding wire.Value) wire.Value {
	v, err := resolveScalarNumber(binding, r.sources)
	r.note(err)
	return v
}

func (r *renderer) figure(binding wire.Value) figure {
	read, err := resolveFigure(binding, r.sources)
	r.note(err)
	return read
}

func (r *renderer) scalarText(binding wire.Value) (string, bool) {
	v, ok, err := resolveScalarText(binding, r.sources)
	r.note(err)
	return v, ok
}

func (r *renderer) scalarBool(binding wire.Value) (bool, bool) {
	v, ok, err := resolveScalarBool(binding, r.sources)
	r.note(err)
	return v, ok
}

func (r *renderer) source(binding wire.Value) wire.Value {
	v, err := resolveSource(binding, r.sources)
	r.note(err)
	return v
}

func (r *renderer) nodeVisible(node wire.Node) bool {
	visible, err := isNodeVisible(node, r.sources)
	r.note(err)
	return visible
}

func (r *renderer) switchCase(cases wire.Value, selector string, selectorResolved bool) (wire.Node, bool) {
	child, ok, err := selectSwitchCase(cases, selector, selectorResolved, r.sources)
	r.note(err)
	return child, ok
}

func (r *renderer) stateLoading(node wire.Node) (wire.Node, bool) {
	if state, ok := node.Extras["state"].(wire.Obj); ok {
		return asNode(state.Fields["onLoading"])
	}
	return wire.Node{}, false
}

// a11yAttrs projects the structural accessibility section best-effort, in the
// slot order every reference host emits: label, labelledby, describedby, role,
// live, hidden. The projection is meant to be ONE function ported to every
// host, so a slot missing here is a silent per-host divergence in the emitted
// DOM — which is what `hidden` was until it was added.
func (r *renderer) a11yAttrs(node wire.Node) []attr {
	a11y, ok := node.Extras["accessibility"].(wire.Obj)
	if !ok {
		return nil
	}
	var out []attr
	// `label` is a Binding<string> (WIRE_FORMAT §3.1; schema.json maps
	// Accessibility.label to $ref: Binding), so the canonical form is
	// {"$type":"Static","value":"Home"} and it resolves through the host
	// sources exactly as the reference tiers do. The non-empty filter is
	// theirs too: an empty accessible name is worse than none, because it
	// silences the content that would otherwise have named the node.
	label, hasLabel, labelErr := a11yName(a11y.Fields["label"], r.sources)
	r.note(labelErr)
	if hasLabel && label != "" {
		out = append(out, attr{"aria-label", label})
	}
	if labelledBy, ok := a11y.Fields["labelledBy"].(wire.Str); ok {
		out = append(out, attr{"aria-labelledby", string(labelledBy)})
	}
	if describedBy, ok := a11y.Fields["describedBy"].(wire.Str); ok {
		out = append(out, attr{"aria-describedby", string(describedBy)})
	}
	// `role` is an OPEN vocabulary — the named ARIA roles and the custom escape
	// both travel as the raw string, so a host cannot tell them apart and the
	// reference tiers all emit what they were given. Case-folding it here would
	// rewrite a custom role the author cased deliberately; the named vocabulary
	// is lower-case already, so folding bought nothing and cost fidelity.
	if role, ok := a11y.Fields["role"].(wire.Str); ok {
		out = append(out, attr{"role", string(role)})
	}
	// `liveRegion` is the opposite case — a CLOSED lower-case vocabulary
	// (polite | assertive | off) a typed host rejects at decode. Folding it is
	// a no-op for every valid tree and keeps this structural renderer from
	// emitting an invalid `aria-live` for a tree a typed host would refuse, so
	// it stays.
	if live, ok := a11y.Fields["liveRegion"].(wire.Str); ok {
		out = append(out, attr{"aria-live", strings.ToLower(string(live))})
	}
	// `hidden` is a Binding<bool>: emit `aria-hidden="true"` only when it
	// resolves TRUE. False and unresolved both emit NOTHING — `aria-hidden`
	// is not a tri-state, and emitting "false" on an unresolved binding would
	// be a claim the tree never made.
	//
	// Phase 1535 — through the SCALAR resolver. resolveBinding's Transform arm is
	// row-shaped, so a pipeline yielding the 1x1 bool cell an author obviously
	// meant here ("hide it when the grid is empty") could never resolve.
	// resolveScalarBool reads the lone cell through the same seam every other
	// scalar slot uses; every other binding case resolves exactly as before.
	if hidden, ok := r.scalarBool(a11y.Fields["hidden"]); ok && hidden {
		out = append(out, attr{"aria-hidden", "true"})
	}
	return out
}

// a11yName resolves an accessibility name slot to its display string.
//
// The canonical form is a Binding<string>, resolved through the host sources
// (Static inline, every keyed case from the map, an unwritten Selection/Filter
// from its declared defaultValue) and then rendered by the same displayString
// the text slots use — so a number or bool that reaches a name slot reads the
// way it reads everywhere else, and a structured value yields "" and is
// dropped by the caller's non-empty filter.
//
// A BARE STRING is ALSO accepted, deliberately, as a LENIENT SHORTHAND: it is
// NOT canonical wire and no encoder emits it. It is kept because this host's
// own fixtures have authored the slot that way since it landed, and refusing
// it would break them without moving a single byte of anything an encoder
// produces. Stated here rather than left ambiguous — the decision is "lenient
// on the way in, canonical on the way out", the least breaking of the two.
// Phase 1665 — the SCALAR path. This read resolveBinding + displayString
// directly, which is what resolveScalarText does for every binding case EXCEPT
// Transform and Expr — so a pipeline yielding the one cell an author obviously
// meant ("name this region after what is in it") resolved to the rows list,
// which has no display form, and this host emitted no aria-label at all. The
// reference host and the erased host each got it wrong differently (a caught
// cast error; the rows array in the attribute), and on the one trait with no
// visible output none of the three was reported. Delegating here rather than
// adding a Transform arm keeps the trio (text / number / bool) the one place
// the 1x1 law lives. WIRE_FORMAT's accessibility-trait render obligations state
// the rule; nodes/a11y-wrapper-transform-label and a11y-contract.json's
// behaviour vectors pin it.
func a11yName(value wire.Value, sources BindingSources) (string, bool, error) {
	if bare, ok := value.(wire.Str); ok {
		return string(bare), true, nil
	}
	return resolveScalarText(value, sources)
}

// forwardsToSemanticElement reports whether this kind renders a body that IS
// the node's semantic element — so the a11y projection belongs on the body, not
// on the wrapper <div>.
//
// Three conditions, all required: the body is a SINGLE root element (not a
// container of siblings, not a label-wrapped control); that element carries
// native semantics of its own (an interactive role, or a graphic), so role /
// aria-* on an ancestor <div> is announced against the wrong node; and the
// element IS the node, with nothing else in the body competing for the
// accessible name. Link (<a>), Button (<button>), Image (<img>) and Media
// (<video> / <audio> — a transport a user focuses and operates) satisfy all
// three. The form-field kinds deliberately do not: a Select's control sits
// inside a <label> that already names it.
//
// Kind-level by construction — the wrapper must decide before the body is
// rendered, and the only thing it has then is the kind tag. Where an arm has a
// runtime branch (the protected-email Link), the arm owns placement within its
// own body.
func forwardsToSemanticElement(node wire.Node) bool {
	switch node.Kind.Tag {
	// Phase 1111 — `Embed` satisfies the same three tests `Media` does: the
	// `<iframe>` IS the body root, a frame carries native interactive semantics
	// (it is a focus container a reader tabs into), and nothing else in the body
	// competes for the name. A node-level `accessibility.label` therefore
	// overrides the spec's own `title`, which is what a node-level slot is for.
	case "Link", "Button", "Image", "Media", "Embed":
		return true
	}
	return false
}

// tooltipRidesSemanticElement — does a node-level tooltip's `aria-describedby`
// ride the kind's own semantic element rather than the wrapper? True exactly
// when the projection forwards AND the forwarded-to element is a NATIVE FOCUS
// STOP, because the description and the focus stop are ONE decision:
//
//   - A description on an element the keyboard never reaches is announced on no
//     interaction at all; a description on a control while a different element
//     is the focus stop is the same failure with the parts swapped.
//   - A node whose body is not a focus stop therefore needs one —
//     `tabindex="0"` on the wrapper — or the hint is pointer-only (WCAG 2.1.1).
//
// `Image` is the case that shows why this is not simply forwardsToSemanticElement:
// it forwards, and `<img>` takes no focus, so an image with a hint needs the
// wrapper stop AND the wrapper description — the pair, or neither.
//
// A narrow allow-list rather than an exhaustive switch, deliberately: the
// DEFAULT answer (describe the wrapper, give the wrapper a focus stop) is always
// reachable and correct, at worst one redundant tab stop. The opposite default
// silently loses the keyboard route, which nothing downstream would report.
func tooltipRidesSemanticElement(node wire.Node) bool {
	if !forwardsToSemanticElement(node) {
		return false
	}
	switch node.Kind.Tag {
	// <button>, <a href>, <video controls> / <audio controls> and <iframe> are
	// each a native focus stop.
	case "Button", "Link", "Media", "Embed":
		return true
	}
	return false
}

// tooltipHintID is the DOM id of the hint element a node's tooltip renders as.
// Derived from the node id so every renderer, and any host reading the emitted
// markup, computes the same string without carrying a second identifier on the
// wire.
func tooltipHintID(nodeID string) string { return nodeID + "-tooltip" }

// withTooltipDescribedBy merges a hint id into an attribute list's
// `aria-describedby`.
//
// APPENDED, never substituted: `aria-describedby` is an ID LIST, and a node that
// declares `accessibility.describedBy` AND carries a hint has said two different
// things a reader is owed both of. Overwriting would silently drop whichever the
// renderer happened to apply second.
func withTooltipDescribedBy(hintID string, attrs []attr) []attr {
	for i, a := range attrs {
		if a.name == "aria-describedby" {
			out := append([]attr(nil), attrs...)
			out[i].value = a.value + " " + hintID
			return out
		}
	}
	return append(append([]attr(nil), attrs...), attr{"aria-describedby", hintID})
}

// renderNode emits a single node to an HTML string (convenience wrapper over
// renderNodeInto for islands and rare fallback arms).
func (r *renderer) renderNode(node wire.Node) string {
	var sb strings.Builder
	sb.Grow(4096)
	r.renderNodeInto(&sb, node)
	return sb.String()
}

// renderNodeInto streams the node wrapper <div> plus the kind body into sb —
// and, when the node is marked as an island, the boundary wrapper around it
// (whose children are exactly this node's static HTML, so client hydration is
// mismatch-free).
func (r *renderer) renderNodeInto(sb *strings.Builder, node wire.Node) {
	rawID := node.ID
	if r.idPrefix != "" && rawID != "" {
		node.ID = r.idPrefix + "." + rawID
	}
	nextDepth := r.depth + 1
	if nextDepth > wire.MaxNodeDepth {
		writeTextElement(sb, "div", []attr{
			{"id", node.ID},
			{"data-fuaran-node-id", node.ID},
			{"data-fuaran-depth-exceeded", strconv.Itoa(wire.MaxNodeDepth)},
			{"class", "fuaran-depth-exceeded"},
			{"role", "note"},
		}, "[subtree omitted: nesting exceeds the wire limit MaxDepth = "+strconv.Itoa(wire.MaxNodeDepth)+"]")
		return
	}
	if len(r.expanding) > 0 {
		r.expandedNodes++
		if r.expandedNodes > wire.MaxNodes {
			writeTextElement(sb, "div", []attr{
				{"id", node.ID},
				{"data-fuaran-node-id", node.ID},
				{"data-fuaran-fragment-budget", "exceeded"},
				{"class", "fuaran-depth-exceeded"},
				{"role", "note"},
			}, "[subtree omitted: expanded fragment budget exceeds MaxNodes = "+strconv.Itoa(wire.MaxNodes)+"]")
			return
		}
	}
	prevDepth := r.depth
	r.depth = nextDepth
	defer func() { r.depth = prevDepth }()

	// Phase 1535 — CONDITIONAL PRESENCE, before anything else is computed.
	if !r.nodeVisible(node) {
		return
	}

	// Phase 1112 — the node-level tooltip trait.
	tooltipText := ""
	if raw, ok := node.Extras["tooltip"]; ok {
		if t := strings.TrimSpace(r.text(raw)); t != "" {
			tooltipText = t
		}
	}

	className := nodeClassName(node)
	if tooltipText != "" {
		className += " fuaran-has-tooltip"
	}

	islandID, isIsland := r.islands[node.ID]
	if isIsland {
		sb.WriteString(`<div class="fuaran-island" data-fuaran-island="`)
		writeEscapedAttr(sb, islandID)
		sb.WriteString(`">`)
	}

	dir := declaredDirection(styleOf(node))
	_, hasA11y := node.Extras["accessibility"].(wire.Obj)

	// Fast path: ordinary nodes without direction, accessibility, or tooltip write
	// their wrapper tag directly into sb with zero []attr slice allocation.
	if dir == "" && !hasA11y && tooltipText == "" {
		sb.WriteString(`<div id="`)
		writeEscapedAttr(sb, node.ID)
		sb.WriteString(`" data-fuaran-node-id="`)
		writeEscapedAttr(sb, node.ID)
		sb.WriteString(`" class="`)
		writeEscapedAttr(sb, className)
		sb.WriteString(`">`)
		r.renderKindInto(sb, node, nil)
		sb.WriteString("</div>")
		if isIsland {
			sb.WriteString("</div>")
		}
		return
	}

	attrs := []attr{
		{"id", node.ID},
		{"data-fuaran-node-id", node.ID},
		{"class", className},
	}
	if dir != "" {
		attrs = append(attrs, attr{"dir", dir})
	}
	var semanticAttrs []attr
	if forwardsToSemanticElement(node) {
		semanticAttrs = r.a11yAttrs(node)
	} else {
		attrs = append(attrs, r.a11yAttrs(node)...)
	}
	if tooltipText != "" {
		hintID := tooltipHintID(node.ID)
		if tooltipRidesSemanticElement(node) {
			semanticAttrs = withTooltipDescribedBy(hintID, semanticAttrs)
		} else {
			attrs = append(withTooltipDescribedBy(hintID, attrs), attr{"tabindex", "0"})
		}
	}
	writeOpenTag(sb, "div", attrs)
	r.renderKindInto(sb, node, semanticAttrs)
	if tooltipText != "" {
		writeTextElement(sb, "span", []attr{
			{"id", tooltipHintID(node.ID)},
			{"class", "fuaran-tooltip"},
			{"role", "tooltip"},
		}, tooltipText)
	}
	sb.WriteString("</div>")
	if isIsland {
		sb.WriteString("</div>")
	}
}

// renderKindInto dispatches on the kind tag and streams markup directly into sb.
// semanticAttrs carries the node's a11y projection for the kinds that emit it
// on their own semantic element (Link / Button / Image / Media / Embed); it is
// nil for every other kind.
func (r *renderer) renderKindInto(sb *strings.Builder, node wire.Node, semanticAttrs []attr) {
	fields := node.Kind.Fields
	switch node.Kind.Tag {
	case "Box":
		r.boxInto(sb, node, fields)
		return
	case "SplitPanel":
		r.splitPanelInto(sb, fields)
		return
	case "Tabs":
		r.tabsInto(sb, node, fields)
		return
	case "SummaryList":
		r.summaryListInto(sb, fields)
		return
	case "Disclosure":
		r.disclosureInto(sb, fields)
		return
	case "Stepper":
		r.stepperInto(sb, fields)
		return
	case "Modal":
		r.modalInto(sb, fields)
		return
	case "ScrollArea":
		r.scrollAreaInto(sb, fields)
		return
	case "Heading":
		sb.WriteString(r.heading(node, fields))
		return
	case "Markdown":
		sb.WriteString(r.markdown(fields))
		return
	case "Text":
		sb.WriteString(r.plainText(fields))
		return
	case "Metric":
		sb.WriteString(r.metric(node, fields))
		return
	case "Fact":
		sb.WriteString(r.fact(node, fields))
		return
	case "Badge":
		sb.WriteString(r.badge(node, fields))
		return
	case "Callout":
		sb.WriteString(r.callout(node, fields))
		return
	case "Progress":
		sb.WriteString(r.progress(node, fields))
		return
	case "Skeleton":
		sb.WriteString(r.skeleton(fields))
		return
	case "Icon":
		sb.WriteString(renderIcon(node, fields))
		return
	case "Divider":
		sb.WriteString(r.divider(fields))
		return
	case "Sparkline":
		sb.WriteString(r.sparkline(fields))
		return
	case "LabelValueRow":
		sb.WriteString(r.labelValueRow(node, fields))
		return
	case "Link":
		sb.WriteString(r.link(fields, semanticAttrs))
		return
	case "Image":
		sb.WriteString(r.image(fields, semanticAttrs))
		return
	case "Media":
		sb.WriteString(r.media(fields, semanticAttrs))
		return
	case "Embed":
		sb.WriteString(r.embed(fields, semanticAttrs))
		return
	case "Tree":
		sb.WriteString(r.tree(fields))
		return
	case "List":
		sb.WriteString(r.list(fields))
		return
	case "Toast":
		sb.WriteString(r.toast(node, fields))
		return
	case "CodeBlock":
		sb.WriteString(r.codeBlock(fields))
		return
	case "Math":
		sb.WriteString(r.math(fields))
		return
	case "Drawing":
		sb.WriteString(r.drawing(fields))
		return
	case "Button":
		sb.WriteString(r.button(node, fields, semanticAttrs))
		return
	case "Toggle":
		sb.WriteString(r.toggleControl(fields))
		return
	case "Select":
		sb.WriteString(r.selectControl(fields))
		return
	case "Form":
		sb.WriteString(r.form(fields))
		return
	case "Filters":
		sb.WriteString(r.filters(fields))
		return
	case "FileUpload":
		sb.WriteString(r.fileUpload(fields))
		return
	case "DataGrid":
		r.dataGridInto(sb, fields)
		return
	case "Chart":
		sb.WriteString(r.chart(fields))
		return
	case "Map":
		sb.WriteString(r.mapVis(node, fields))
		return
	case "ErrorBoundary":
		if child, ok := asNode(fields["child"]); ok {
			r.renderNodeInto(sb, child)
		}
		return
	case "Switch":
		r.switchKindInto(sb, fields)
		return
	case "FragmentDecl":
		return // zero-paint — the decl is a template, not visible output.
	case "FragmentRef":
		r.fragmentRefInto(sb, node.ID, fields)
		return
	case "Custom":
		sb.WriteString(r.custom(fields))
		return
	case "Mount":
		r.mountInto(sb, fields)
		return
	}
	// Recognised-but-unhandled kind: render any children so the subtree is
	// never silently dropped (the wrapper already carries the kind class).
	r.childrenInto(sb, fields)
}

// ── Layouts ─────────────────────────────────────────────────────────────────

func (r *renderer) childrenInto(sb *strings.Builder, fields map[string]wire.Value) {
	arr, ok := fields["children"].(wire.Arr)
	if !ok {
		return
	}
	for _, item := range arr {
		if n, ok := asNode(item); ok {
			r.renderNodeInto(sb, n)
		}
	}
}

// box is the unified container: role + layout mode drive the emitted element
// + classes so each retired kind's HTML/a11y is byte-identical.
// printBreakClasses is the paged-medium class pair for a container's two
// declarations, WIRE_FORMAT.md §21 (`keepTogether` / `breakBefore`).
//
// The declarations are CSS in an `@media print` block and need no script, so a
// server-rendered page with no hydration carries the same paged behaviour as a
// fully interactive one — this is the whole of the floor, not a tier a static
// host may defer. The scoping to the paged medium, and the rule that nothing
// else may be derived from these flags, both live in the stylesheet these
// classes hook, so a continuous (screen) rendering is unchanged.
//
// This host decoded both booleans and emitted neither until Phase 1653: the
// byte-copied reference stylesheet already carried the rules, so the CSS was
// shipped and nothing ever selected it.
func printBreakClasses(fields map[string]wire.Value) string {
	flag := func(name string) bool {
		v, ok := fields[name].(wire.Bool)
		return ok && bool(v)
	}
	out := ""
	if flag("keepTogether") {
		out += " fuaran-break-inside-avoid"
	}
	if flag("breakBefore") {
		out += " fuaran-break-before-page"
	}
	return out
}

func (r *renderer) boxInto(sb *strings.Builder, _ wire.Node, fields map[string]wire.Value) {
	role, _ := fields["role"].(wire.Str)
	roleTag, roleClass := boxRoleTagAndClass(string(role))
	layout, _ := fields["layout"].(wire.Obj)
	brk := printBreakClasses(fields)

	var layoutClass string
	var inlineStyle string
	var extraAttrs []attr

	switch layout.Tag {
	case "Auto":
		layoutClass = "fuaran-layout-dashboard"
	case "Grid":
		template := ""
		fact := ""
		if t, ok := layout.Fields["templateColumns"].(wire.Str); ok {
			template = string(t)
			fact = " fuaran-layout-grid-declared"
		} else {
			cols := int64(1)
			if c, ok := layout.Fields["cols"].(wire.Int); ok {
				cols = int64(c)
			}
			template = "repeat(" + strconv.FormatInt(cols, 10) + ", 1fr)"
			if cols == 1 {
				fact = " fuaran-layout-grid-single"
			}
		}
		template, extraAttrs = sanitizeCSSValueForSlot("grid-template-columns", template)
		style := "grid-template-columns:" + template
		if gap, ok := layout.Fields["gap"].(wire.Int); ok {
			style += ";gap:" + strconv.FormatInt(int64(gap), 10) + "px"
		}
		layoutClass = "fuaran-layout-grid" + fact
		inlineStyle = style
	case "Masonry":
		cols := int64(1)
		if c, ok := layout.Fields["cols"].(wire.Int); ok {
			cols = int64(c)
		}
		style := "column-count:" + strconv.FormatInt(cols, 10)
		if gap, ok := layout.Fields["gap"].(wire.Int); ok {
			style += ";gap:" + strconv.FormatInt(int64(gap), 10) + "px"
		}
		layoutClass = "fuaran-layout-masonry"
		if cols == 1 {
			layoutClass += " fuaran-layout-masonry-single"
		}
		inlineStyle = style
	default:
		dirClass := "fuaran-stack-vertical"
		if d, ok := layout.Fields["direction"].(wire.Str); ok && d == "Horizontal" {
			dirClass = "fuaran-stack-horizontal"
		}
		wrap := ""
		if w, ok := layout.Fields["wrap"].(wire.Bool); ok && bool(w) {
			wrap = " fuaran-stack-wrap"
		}
		layoutClass = "fuaran-layout-stack " + dirClass + wrap
		if gap, ok := layout.Fields["gap"].(wire.Int); ok {
			inlineStyle = "gap:" + strconv.FormatInt(int64(gap), 10) + "px"
		}
	}

	themeStyle, themeAttrs := sanitizeThemeScope(fields["themeScope"])
	keyAttrs := boxKeyBindingAttrs(fields["keyBindings"])

	prevScope := r.themeScope
	if themeStyle != "" {
		r.themeScope = mergeThemeScopeFromStyle(prevScope, themeStyle)
		defer func() { r.themeScope = prevScope }()
	}

	if heading, ok := fields["heading"]; ok {
		outerAttrs := []attr{{"class", roleClass + brk}}
		if themeStyle != "" {
			outerAttrs = append(outerAttrs, attr{"style", themeStyle})
		}
		outerAttrs = append(outerAttrs, themeAttrs...)
		outerAttrs = append(outerAttrs, keyAttrs...)
		writeOpenTag(sb, roleTag, outerAttrs)
		writeTextElement(sb, "header", []attr{{"class", "fuaran-card-heading"}}, r.text(heading))
		bodyAttrs := []attr{{"class", "fuaran-card-body " + layoutClass}}
		if inlineStyle != "" {
			bodyAttrs = append(bodyAttrs, attr{"style", inlineStyle})
		}
		bodyAttrs = append(bodyAttrs, extraAttrs...)
		writeOpenTag(sb, "div", bodyAttrs)
		r.childrenInto(sb, fields)
		sb.WriteString("</div>")
		writeCloseTag(sb, roleTag)
		return
	}

	combinedStyle := inlineStyle
	if themeStyle != "" {
		if combinedStyle != "" {
			combinedStyle = themeStyle + ";" + combinedStyle
		} else {
			combinedStyle = themeStyle
		}
	}
	attrs := []attr{{"class", roleClass + " " + layoutClass + brk}}
	if combinedStyle != "" {
		attrs = append(attrs, attr{"style", combinedStyle})
	}
	attrs = append(attrs, extraAttrs...)
	attrs = append(attrs, themeAttrs...)
	attrs = append(attrs, keyAttrs...)
	writeOpenTag(sb, roleTag, attrs)
	r.childrenInto(sb, fields)
	writeCloseTag(sb, roleTag)
}

// flexWeight renders a pane weight with six decimal places (host parity).
func flexWeight(w float64) string {
	return strconv.FormatFloat(w, 'f', 6, 64)
}

func (r *renderer) splitPanelInto(sb *strings.Builder, fields map[string]wire.Value) {
	weightKey, hasWeightKey := fields["weightStateKey"].(wire.Str)
	collapsedKey, hasCollapsedKey := fields["collapsedStateKey"].(wire.Str)
	isInteractive := hasWeightKey || hasCollapsedKey
	children := childNodesOf(fields)

	if !isInteractive {
		leftW := 0.5
		if w, ok := numericValue(fields["weight"]); ok {
			leftW = max(0.0, min(1.0, w))
		}
		rightW := 1.0 - leftW
		sb.WriteString(`<div class="fuaran-layout-split-panel">`)
		writeOpenTag(sb, "div", []attr{
			{"class", "fuaran-split-pane fuaran-split-pane-left"},
			{"style", "flex:" + flexWeight(leftW) + " 1 0"},
		})
		if len(children) > 0 {
			r.renderNodeInto(sb, children[0])
		}
		sb.WriteString("</div>")
		writeOpenTag(sb, "div", []attr{
			{"class", "fuaran-split-pane fuaran-split-pane-right"},
			{"style", "flex:" + flexWeight(rightW) + " 1 0"},
		})
		for _, c := range children[min(1, len(children)):] {
			r.renderNodeInto(sb, c)
		}
		sb.WriteString("</div></div>")
		return
	}

	rawMin := 0.05
	if v, ok := numericValue(fields["minWeight"]); ok && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0.05 && v <= 0.95 {
		rawMin = v
	}
	rawMax := 0.95
	if v, ok := numericValue(fields["maxWeight"]); ok && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0.05 && v <= 0.95 {
		rawMax = v
	}
	minW, maxW := rawMin, rawMax
	if minW > maxW {
		minW, maxW = 0.05, 0.95
	}

	fallbackW := 0.5
	if w, ok := numericValue(fields["weight"]); ok && !math.IsNaN(w) && !math.IsInf(w, 0) {
		fallbackW = w
	}
	rawW := fallbackW
	if hasWeightKey {
		if sv, present := r.sources.Values[string(weightKey)]; present {
			if sw, ok := numericValue(sv); ok && !math.IsNaN(sw) && !math.IsInf(sw, 0) {
				rawW = sw
			}
		}
	}
	effW := max(minW, min(maxW, rawW))

	collapsed := false
	if hasCollapsedKey {
		if sv, present := r.sources.Values[string(collapsedKey)]; present {
			if sbVal, ok := sv.(wire.Bool); ok {
				collapsed = bool(sbVal)
			}
		}
	}

	leftW := effW
	rightW := 1.0 - effW
	if collapsed {
		leftW = 0.0
		rightW = 1.0
	}
	pctMin := int(math.Floor(minW*100.0 + 0.5))
	pctMax := int(math.Floor(maxW*100.0 + 0.5))
	pctNow := int(math.Floor(effW*100.0 + 0.5))
	if collapsed {
		pctNow = 0
	}

	outerClass := "fuaran-layout-split-panel fuaran-split-interactive"
	outerAttrs := []attr{{"class", outerClass}}
	if collapsed {
		outerAttrs[0].value = "fuaran-layout-split-panel fuaran-split-interactive fuaran-split-collapsed"
		outerAttrs = append(outerAttrs, attr{"data-collapsed", "true"})
	}
	writeOpenTag(sb, "div", outerAttrs)

	leftClass := "fuaran-split-pane fuaran-split-pane-left"
	if collapsed {
		leftClass = "fuaran-split-pane fuaran-split-pane-left fuaran-split-pane-collapsed"
	}
	leftAttrs := []attr{
		{"class", leftClass},
		{"style", "flex:" + flexWeight(leftW) + " 1 0"},
	}
	if collapsed {
		leftAttrs = append(leftAttrs, attr{"aria-hidden", "true"})
	}
	writeOpenTag(sb, "div", leftAttrs)
	if len(children) > 0 {
		r.renderNodeInto(sb, children[0])
	}
	sb.WriteString("</div>")

	writeOpenTag(sb, "div", []attr{
		{"class", "fuaran-split-divider"},
		{"role", "separator"},
		{"aria-orientation", "vertical"},
		{"aria-valuemin", strconv.Itoa(pctMin)},
		{"aria-valuemax", strconv.Itoa(pctMax)},
		{"aria-valuenow", strconv.Itoa(pctNow)},
		{"aria-label", "Resize panes"},
		{"tabindex", "0"},
	})
	sb.WriteString("</div>")

	if hasCollapsedKey {
		expandedStr := "true"
		labelStr := "Collapse pane"
		glyph := "\u25c2"
		if collapsed {
			expandedStr = "false"
			labelStr = "Expand pane"
			glyph = "\u25b8"
		}
		writeOpenTag(sb, "button", []attr{
			{"class", "fuaran-split-collapse-toggle"},
			{"type", "button"},
			{"aria-expanded", expandedStr},
			{"aria-label", labelStr},
		})
		sb.WriteString(glyph)
		sb.WriteString("</button>")
	}

	writeOpenTag(sb, "div", []attr{
		{"class", "fuaran-split-pane fuaran-split-pane-right"},
		{"style", "flex:" + flexWeight(rightW) + " 1 0"},
	})
	for _, c := range children[min(1, len(children)):] {
		r.renderNodeInto(sb, c)
	}
	sb.WriteString("</div></div>")
}

// tabLabel: a Box with a heading names its tab.
func (r *renderer) tabLabel(child wire.Node) string {
	if child.Kind.Tag == "Box" {
		if heading, ok := child.Kind.Fields["heading"]; ok {
			return r.text(heading)
		}
	}
	return child.ID
}

func (r *renderer) tabsInto(sb *strings.Builder, node wire.Node, fields map[string]wire.Value) {
	children := childNodesOf(fields)
	vertical := false
	if o, ok := fields["orientation"].(wire.Str); ok && o == "Vertical" {
		vertical = true
	}
	orientationClass := "fuaran-tabs-horizontal"
	ariaOrientation := "horizontal"
	if vertical {
		orientationClass = "fuaran-tabs-vertical"
		ariaOrientation = "vertical"
	}
	activeIndex := 0
	if v, ok := r.resolve(fields["activeIndex"]).(wire.Int); ok {
		activeIndex = int(v)
	}
	activeIndex = max(0, min(activeIndex, max(0, len(children)-1)))

	writeOpenTag(sb, "div", []attr{{"class", "fuaran-layout-tabs " + orientationClass}})
	writeOpenTag(sb, "div", []attr{
		{"class", "fuaran-tabs-bar"},
		{"role", "tablist"},
		{"aria-orientation", ariaOrientation},
	})
	for i, child := range children {
		isActive := i == activeIndex
		cls := "fuaran-tab"
		selected := "false"
		if isActive {
			cls += " fuaran-tab-active"
			selected = "true"
		}
		idxStr := strconv.Itoa(i)
		writeOpenTag(sb, "button", []attr{
			{"id", node.ID + "-tab-" + idxStr},
			{"class", cls},
			{"role", "tab"},
			{"aria-selected", selected},
			{"aria-controls", node.ID + "-panel-" + idxStr},
			{"data-tab-index", idxStr},
		})
		writeTextElement(sb, "span", []attr{{"class", "fuaran-tab-label"}}, r.tabLabel(child))
		sb.WriteString("</button>")
	}
	sb.WriteString(`</div><div class="fuaran-tabs-panels">`)
	if len(children) > 0 {
		activeStr := strconv.Itoa(activeIndex)
		writeOpenTag(sb, "div", []attr{
			{"id", node.ID + "-panel-" + activeStr},
			{"role", "tabpanel"},
			{"aria-labelledby", node.ID + "-tab-" + activeStr},
			{"class", "fuaran-tabs-panel"},
		})
		r.renderNodeInto(sb, children[activeIndex])
		sb.WriteString("</div>")
	}
	sb.WriteString("</div></div>")
}

func (r *renderer) summaryListInto(sb *strings.Builder, fields map[string]wire.Value) {
	sb.WriteString(`<section class="fuaran-layout-summary-list">`)
	if heading, ok := fields["heading"]; ok {
		writeTextElement(sb, "header", []attr{{"class", "fuaran-summary-list-heading"}}, r.text(heading))
	}
	sb.WriteString(`<div class="fuaran-summary-list-body">`)
	r.childrenInto(sb, fields)
	sb.WriteString("</div></section>")
}

func (r *renderer) disclosureInto(sb *strings.Builder, fields map[string]wire.Value) {
	isOpen := false
	if resolved, ok := r.resolve(fields["open"]).(wire.Bool); ok {
		isOpen = bool(resolved)
	} else if d, ok := fields["defaultOpen"].(wire.Bool); ok && bool(d) {
		isOpen = true
	}
	attrs := []attr{{"class", "fuaran-layout-disclosure"}}
	if isOpen {
		attrs = append(attrs, attr{"open", ""})
	}
	writeOpenTag(sb, "details", attrs)
	writeTextElement(sb, "summary", []attr{{"class", "fuaran-disclosure-summary"}}, r.text(fields["heading"]))
	sb.WriteString(`<div class="fuaran-disclosure-body">`)
	r.childrenInto(sb, fields)
	sb.WriteString("</div></details>")
}

func (r *renderer) stepperInto(sb *strings.Builder, fields map[string]wire.Value) {
	children := childNodesOf(fields)
	activeIndex := 0
	if v, ok := r.resolve(fields["activeStep"]).(wire.Int); ok {
		activeIndex = int(v)
	}
	sb.WriteString(`<div class="fuaran-layout-stepper"><ol class="fuaran-stepper-numbers">`)
	for i := range children {
		cls := "fuaran-stepper-step"
		if i == activeIndex {
			cls += " fuaran-stepper-step-active"
		}
		writeOpenTag(sb, "li", []attr{
			{"class", cls},
			{"data-step-index", strconv.Itoa(i)},
		})
		sb.WriteString(strconv.Itoa(i + 1))
		sb.WriteString("</li>")
	}
	sb.WriteString(`</ol><div class="fuaran-stepper-body">`)
	if activeIndex >= 0 && activeIndex < len(children) {
		r.renderNodeInto(sb, children[activeIndex])
	}
	sb.WriteString("</div></div>")
}

// modalInto: the overlay render-fidelity contract's server half — the overlay is
// ALWAYS emitted (no portal), positioned + z-indexed by CSS; closed = the
// hidden attribute. role="dialog" + aria-modal, byte-identical structure to
// the client renderer so hydration finds the DOM it expects.
func (r *renderer) modalInto(sb *strings.Builder, fields map[string]wire.Value) {
	isOpen := false
	if v, ok := r.resolve(fields["open"]).(wire.Bool); ok {
		isOpen = bool(v)
	}
	writeSurface := func(headingClass, dismissClass, bodyClass string) {
		if heading, ok := fields["heading"]; ok {
			writeTextElement(sb, "h2", []attr{{"class", headingClass}}, r.text(heading))
		}
		if d, ok := fields["dismissable"].(wire.Bool); ok && bool(d) {
			writeTextElement(sb, "button", []attr{
				{"class", dismissClass}, {"type", "button"}, {"aria-label", "Close"},
			}, "×")
		}
		writeOpenTag(sb, "div", []attr{{"class", bodyClass}})
		r.childrenInto(sb, fields)
		sb.WriteString("</div>")
	}

	overlayThemeStyle := formatThemeScopeStyle(r.themeScope)

	if m, ok := fields["modality"].(wire.Str); ok && m == "Popover" {
		attrs := []attr{{"class", "fuaran-popover"}}
		if !isOpen {
			attrs = append(attrs, attr{"hidden", ""})
		}
		if a, ok := fields["anchor"].(wire.Str); ok {
			attrs = append(attrs, attr{"data-fuaran-popover-anchor", string(a)})
		}
		if overlayThemeStyle != "" {
			attrs = append(attrs, attr{"style", overlayThemeStyle})
		}
		writeOpenTag(sb, "div", attrs)
		sb.WriteString(`<div class="fuaran-popover-surface" role="dialog">`)
		writeSurface("fuaran-popover-heading", "fuaran-popover-dismiss", "fuaran-popover-body")
		sb.WriteString("</div></div>")
		return
	}

	overlayAttrs := []attr{{"class", "fuaran-modal-overlay"}}
	if !isOpen {
		overlayAttrs = append(overlayAttrs, attr{"hidden", ""})
	}
	if overlayThemeStyle != "" {
		overlayAttrs = append(overlayAttrs, attr{"style", overlayThemeStyle})
	}
	writeOpenTag(sb, "div", overlayAttrs)
	sb.WriteString(`<div class="fuaran-modal-dialog" role="dialog" aria-modal="true">`)
	writeSurface("fuaran-modal-heading", "fuaran-modal-dismiss", "fuaran-modal-body")
	sb.WriteString("</div></div>")
}

func (r *renderer) scrollAreaInto(sb *strings.Builder, fields map[string]wire.Value) {
	axis := "vertical"
	if o, ok := fields["orientation"].(wire.Str); ok {
		switch o {
		case "Horizontal":
			axis = "horizontal"
		case "Both":
			axis = "both"
		}
	}
	attrs := []attr{
		{"class", "fuaran-scrollarea fuaran-scrollarea-" + axis},
		{"tabindex", "0"},
	}
	if fe, ok := fields["followEnd"].(wire.Bool); ok && bool(fe) {
		attrs = append(attrs, attr{"data-fuaran-follow-end", "true"})
	}
	var styleParts []string
	if h, ok := fields["maxHeight"].(wire.Int); ok {
		styleParts = append(styleParts, "max-height:"+strconv.FormatInt(int64(h), 10)+"px")
	}
	if w, ok := fields["maxWidth"].(wire.Int); ok {
		styleParts = append(styleParts, "max-width:"+strconv.FormatInt(int64(w), 10)+"px")
	}
	if len(styleParts) > 0 {
		attrs = append(attrs, attr{"style", strings.Join(styleParts, ";")})
	}
	writeOpenTag(sb, "div", attrs)
	r.childrenInto(sb, fields)
	sb.WriteString("</div>")
}

// ── Displays ────────────────────────────────────────────────────────────────

func (r *renderer) heading(node wire.Node, fields map[string]wire.Value) string {
	suffix := ""
	if v, ok := styleOf(node).Fields["role"].(wire.Str); ok {
		switch v {
		case "Eyebrow":
			suffix = " fuaran-heading-eyebrow"
		case "Caption":
			suffix = " fuaran-heading-caption"
		case "Lede":
			suffix = " fuaran-heading-lead"
		}
	}
	level := 6
	if l, ok := fields["level"].(wire.Int); ok && l >= 1 && l <= 6 {
		level = int(l)
	}
	return textElement("h"+strconv.Itoa(level), []attr{{"class", "fuaran-heading" + suffix}}, r.text(fields["text"]))
}

// markdown renders the body through the POLICY-TAKING markdown entry point, so
// every link and image destination the body names is checked against the
// render's ambient policy. The pure MarkdownToHTML is the permissive case and
// is no longer reachable from a node render — a decoded markdown body is the
// easiest place in the whole tree to hide an exfiltrating image.
func (r *renderer) markdown(fields map[string]wire.Value) string {
	var cited []Citation
	if citations, ok := fields["citations"].(wire.Arr); ok {
		for _, item := range citations {
			entry, ok := item.(wire.Obj)
			if !ok {
				continue
			}
			name, _ := entry.Fields["name"].(wire.Str)
			reference, _ := entry.Fields["reference"].(wire.Str)
			citation := Citation{Name: string(name), Reference: string(reference)}
			if label, ok := entry.Fields["label"]; ok {
				citation.Label = r.text(label)
			}
			cited = append(cited, citation)
		}
	}
	return element("div", []attr{{"class", "fuaran-markdown"}},
		MarkdownToHTMLCited(r.egress, cited, r.text(fields["text"])))
}

// metricValueText is the TEXT a Metric's numeric value slot reads — the
// resolved number in the slot's declared format, or the em-dash when the
// binding does not resolve (WIRE_FORMAT.md §24.8, which a bare State now
// reaches).
//
// Extracted from metric below in Phase 1690 so the render-text conformance leg
// asserts the same projection this renderer emits rather than a second copy of
// it: a checker that restates the projection agrees with the renderer on the
// day it is written and never again.
// It takes the ALREADY-RESOLVED value rather than resolving again, so the one
// call site that also needs the resolution for its loading branch does not
// resolve twice (and does not report the same diagnostic twice). The unit of the
// field the value was read from follows the figure (WIRE_FORMAT §3.6.27, site 3),
// and never the em-dash, which read no value.
func metricValueText(fields map[string]wire.Value, read figure) string {
	if read.value == nil {
		return emDash
	}
	text := formatNumber(fields["format"], read.value)
	if unit := figureUnit(fields["format"], read.field); unit != "" {
		text += " " + unit
	}
	return text
}

func (r *renderer) metric(node wire.Node, fields map[string]wire.Value) string {
	read := r.figure(fields["value"])
	if read.value == nil {
		if loading, ok := r.stateLoading(node); ok {
			return r.renderNode(loading)
		}
	}
	tone := lowerEnum(styleOf(node).Fields["tone"], "Default")
	valueText := metricValueText(fields, read)
	caption := r.text(fields["label"])
	if caption == "" {
		caption = fieldCaption(read.field)
	}
	var parts strings.Builder
	parts.WriteString(textElement("div", []attr{{"class", "fuaran-metric-label"}}, caption))
	parts.WriteString(textElement("div", []attr{{"class", "fuaran-metric-value"}}, valueText))
	// Phase 668 sweep — the trend slot is a SCALAR-BOUND slot exactly like the
	// value, and this host was dropping it entirely: a Metric declaring a trend
	// emitted no trend div at all, so a bound trend rendered nothing and the
	// markup diverged from every other host. Emitted only when declared (a
	// Metric without one keeps its bytes), resolved through the same Phase 651
	// scalar path, formatted through `trendFormat`, and empty rather than
	// em-dashed when unresolved — the reference host's shape.
	if trendBinding, ok := fields["trend"]; ok {
		// Phase 867 — the trend carries a SENTIMENT, not an unconditional class.
		// Before this, `.fuaran-metric-trend` carried exactly one class and the
		// reference stylesheet painted it success-green in both directions, so a
		// falling error rate read green (accidentally right) and falling revenue
		// read green (confidently wrong) — on every host, this one included.
		//
		// It resolves SERVER-SIDE, which is this host's standing posture rather
		// than a choice made here: static emission is complete (Phase 651), so a
		// resolved trend's sentiment is settled in the emitted bytes and a no-JS
		// surface reads correctly before any hydration. An UNRESOLVED trend keeps
		// the bare div byte-for-byte — there is no sentiment to state about a
		// number the host does not have, and emitting "unchanged" would assert
		// one.
		trend := r.scalarNumber(trendBinding)
		num, numeric := numericValue(trend)
		switch {
		case trend != nil && numeric:
			sentiment, glyph := trendSentiment(strValue(fields["trendPolarity"]), num)
			glyphSpan := textElement("span", []attr{
				{"class", "fuaran-metric-trend-glyph"},
				{"role", "img"},
				{"aria-label", sentiment},
			}, glyph)
			parts.WriteString(element("div",
				[]attr{{"class", "fuaran-metric-trend fuaran-metric-trend-" + sentiment}},
				glyphSpan+escapeText(formatNumber(fields["trendFormat"], trend))))
		default:
			// Unresolved, or resolved to something with no sign to reason about.
			// The second case keeps this host's established behaviour rather than
			// acquiring 867's markup: `formatNumber` falls back to the display
			// string, and a sentiment class over a value that is not a number
			// would be a judgement nothing licenses.
			parts.WriteString(textElement("div", []attr{{"class", "fuaran-metric-trend"}},
				formatNumber(fields["trendFormat"], trend)))
		}
	}
	// fuaran#2472 — each further comparison is one more trend line after the
	// primary one, under its OWN polarity, with its label after the figure. The
	// reference host's bytes, including the bare div an unresolved value leaves.
	if comparisons, ok := fields["comparisons"].(wire.Arr); ok {
		for _, item := range comparisons {
			entry, ok := item.(wire.Obj)
			if !ok {
				continue
			}
			figure := r.scalarNumber(entry.Fields["value"])
			num, numeric := numericValue(figure)
			if figure == nil || !numeric {
				parts.WriteString(textElement("div", []attr{{"class", "fuaran-metric-trend"}}, ""))
				continue
			}
			sentiment, glyph := trendSentiment(strValue(entry.Fields["polarity"]), num)
			glyphSpan := textElement("span", []attr{
				{"class", "fuaran-metric-trend-glyph"},
				{"role", "img"},
				{"aria-label", sentiment},
			}, glyph)
			line := formatNumber(entry.Fields["format"], figure) + " " + r.text(entry.Fields["label"])
			parts.WriteString(element("div",
				[]attr{{"class", "fuaran-metric-trend fuaran-metric-trend-" + sentiment}},
				glyphSpan+escapeText(line)))
		}
	}
	if subtext, ok := fields["subtext"]; ok {
		parts.WriteString(textElement("div", []attr{{"class", "fuaran-metric-subtext"}}, r.text(subtext)))
	}
	return element("div", []attr{{"class", "fuaran-metric fuaran-metric-" + tone}}, parts.String())
}

// fact — the labeled TEXT fact tile ("Patient: Alice Smith"). Mirrors the
// reference server renderer's markup: label + value (with optional icon span)
// + optional help, tone class suffix, emphasis modifier.
func (r *renderer) fact(node wire.Node, fields map[string]wire.Value) string {
	style := styleOf(node)
	tone := lowerEnum(style.Fields["tone"], "Default")
	emphasis := ""
	if v, ok := style.Fields["emphasis"].(wire.Str); ok && v == "Loud" {
		emphasis = " fuaran-fact-emphasis"
	}
	var value strings.Builder
	if icon, ok := fields["icon"].(wire.Str); ok {
		value.WriteString(textElement("span", []attr{{"class", "fuaran-fact-icon"}}, string(icon)))
	}
	value.WriteString(textElement("span", nil, r.text(fields["value"])))
	var parts strings.Builder
	parts.WriteString(textElement("div", []attr{{"class", "fuaran-fact-label"}}, r.text(fields["label"])))
	parts.WriteString(element("div", []attr{{"class", "fuaran-fact-value"}}, value.String()))
	if help, ok := fields["help"]; ok {
		parts.WriteString(textElement("div", []attr{{"class", "fuaran-fact-help"}}, r.text(help)))
	}
	attrs := []attr{{"class", "fuaran-fact fuaran-fact-" + tone + emphasis}}
	if reference, ok := fields["reference"].(wire.Str); ok {
		// WIRE_FORMAT 3.6.31 — the citation, through the ordinary attribute encoder.
		attrs = append(attrs, attr{"data-fact", string(reference)})
	}
	return element("div", attrs, parts.String())
}

func lowerEnum(v wire.Value, def string) string {
	if s, ok := v.(wire.Str); ok {
		return strings.ToLower(string(s))
	}
	return strings.ToLower(def)
}

// plainText renders the Text kind (Phase 2536, WIRE_FORMAT §3.6.38): running
// text with no parse, the resolved words escaped into one inline <span>. The
// node wrapper carries fuaran-kind-text, so the span carries no class.
func (r *renderer) plainText(fields map[string]wire.Value) string {
	return textElement("span", nil, r.text(fields["text"]))
}

func (r *renderer) badge(node wire.Node, fields map[string]wire.Value) string {
	variant := "neutral"
	if t, ok := styleOf(node).Fields["tone"].(wire.Str); ok && t != "Default" && t != "Subdued" {
		variant = strings.ToLower(string(t))
	}
	return textElement("span", []attr{{"class", "fuaran-badge fuaran-badge-" + variant}}, r.text(fields["label"]))
}

func (r *renderer) callout(node wire.Node, fields map[string]wire.Value) string {
	tone := lowerEnum(styleOf(node).Fields["tone"], "Default")
	var parts strings.Builder
	if heading, ok := fields["heading"]; ok {
		parts.WriteString(textElement("div", []attr{{"class", "fuaran-callout-heading"}}, r.text(heading)))
	}
	parts.WriteString(textElement("div", []attr{{"class", "fuaran-callout-body"}}, r.text(fields["body"])))
	return element("div", []attr{{"class", "fuaran-callout fuaran-callout-" + tone}}, parts.String())
}

func (r *renderer) progress(node wire.Node, fields map[string]wire.Value) string {
	resolved := r.resolveAt(fields["fraction"], idl.TFloat)
	if resolved == nil {
		if loading, ok := r.stateLoading(node); ok {
			return r.renderNode(loading)
		}
	}
	fraction := 0.0
	if f, ok := numericValue(resolved); ok {
		fraction = f
	}
	tone := lowerEnum(styleOf(node).Fields["tone"], "Default")
	indeterminate := ""
	if v, ok := fields["indeterminate"].(wire.Bool); ok && bool(v) {
		indeterminate = " fuaran-progress-indeterminate"
	}
	var parts strings.Builder
	if label, ok := fields["label"]; ok {
		parts.WriteString(textElement("div", []attr{{"class", "fuaran-progress-label"}}, r.text(label)))
	}
	fill := element("div", []attr{
		{"class", "fuaran-progress-fill"},
		{"style", "width:" + flexWeight(fraction*100.0) + "%"},
	}, "")
	parts.WriteString(element("div", []attr{{"class", "fuaran-progress-bar"}}, fill))
	return element("div", []attr{{"class", "fuaran-progress fuaran-progress-" + tone + indeterminate}}, parts.String())
}

func (r *renderer) skeleton(fields map[string]wire.Value) string {
	rows := 1
	if v, ok := fields["rows"].(wire.Int); ok && v > 0 {
		rows = int(v)
	}
	remaining := wire.MaxSkeletonRows - r.skeletonRows
	if remaining < 0 {
		remaining = 0
	}
	allowed := rows
	truncated := false
	if allowed > remaining {
		allowed = remaining
		truncated = true
	}
	r.skeletonRows += allowed
	var body strings.Builder
	for range allowed {
		body.WriteString(element("div", []attr{{"class", "fuaran-skeleton-row"}}, ""))
	}
	attrs := []attr{{"class", "fuaran-skeleton"}}
	if truncated {
		attrs = append(attrs, attr{"data-fuaran-skeleton-truncated", "true"})
	}
	return element("div", attrs, body.String())
}

// renderIcon — Phase 821, the standalone icon-only display kind. The glyph
// NAME rides `data-icon` (the uniform icon-hook contract — no text content,
// hosts map it to glyphs); size + tone are modifier classes. A11y: decorative
// (no label) emits `aria-hidden="true"`; labelled emits `role="img"` +
// `aria-label`. Mirrors the reference SSR renderer byte-for-byte.
func renderIcon(node wire.Node, fields map[string]wire.Value) string {
	size := lowerEnum(fields["size"], "Medium")
	tone := lowerEnum(styleOf(node).Fields["tone"], "Default")
	attrs := []attr{
		{"class", "fuaran-icon fuaran-icon--" + size + " fuaran-icon-" + tone},
		{"data-icon", strValue(fields["icon"])},
	}
	if label, ok := fields["label"].(wire.Str); ok {
		attrs = append(attrs, attr{"role", "img"}, attr{"aria-label", string(label)})
	} else {
		attrs = append(attrs, attr{"aria-hidden", "true"})
	}
	return element("span", attrs, "")
}

func (r *renderer) divider(fields map[string]wire.Value) string {
	isVertical := strValue(fields["orientation"]) == "Vertical"
	label, hasLabel := fields["label"]
	if !hasLabel && !isVertical {
		return voidElement("hr", []attr{{"class", "fuaran-divider fuaran-divider-horizontal"}})
	}
	if !hasLabel {
		return element("div", []attr{
			{"class", "fuaran-divider fuaran-divider-vertical"},
			{"role", "separator"},
			{"aria-orientation", "vertical"},
		}, "")
	}
	dirClass := ""
	if isVertical {
		dirClass = " fuaran-divider-vertical"
	}
	attrs := []attr{
		{"class", "fuaran-divider fuaran-divider-labelled" + dirClass},
		{"role", "separator"},
	}
	if isVertical {
		attrs = append(attrs, attr{"aria-orientation", "vertical"})
	}
	return element("div", attrs, textElement("span", []attr{{"class", "fuaran-divider-label"}}, r.text(label)))
}

func (r *renderer) labelValueRow(node wire.Node, fields map[string]wire.Value) string {
	emphasis := ""
	if v, ok := styleOf(node).Fields["emphasis"].(wire.Str); ok && v == "Loud" {
		emphasis = " fuaran-label-value-row-emphasis"
	}
	value := r.scalarNumber(fields["value"])
	valueText := emDash
	if value != nil {
		valueText = formatNumber(fields["format"], value)
	}
	label := textElement("span", []attr{{"class", "fuaran-label-value-row-label"}}, r.text(fields["label"]))
	val := textElement("span", []attr{{"class", "fuaran-label-value-row-value"}}, valueText)
	return element("div", []attr{{"class", "fuaran-label-value-row" + emphasis}}, label+val)
}

func (r *renderer) link(fields map[string]wire.Value, semanticAttrs []attr) string {
	href := ""
	if h, ok := r.resolve(fields["href"]).(wire.Str); ok {
		href = string(h)
	}
	// The href passes through the ambient destination policy: the scheme floor
	// blocks javascript:/vbscript:/raw data:, and the origin allowlist then
	// decides whether this tree may point at that host AT ALL. A refused href
	// renders as about:blank#fuaran-egress-refused carrying the class + host,
	// so the refusal is visible in the document rather than only in the logs.
	//
	// EgressHyperlink is deliberately the class even when `download` is set:
	// the class names the SINK the browser reaches, and a download anchor is
	// still a hyperlink the user must act on. Scoping it separately would let a
	// policy that denied hyperlinks admit the same destination by flipping one
	// boolean on the tree.
	safeHref, egressPairs := r.egress.SanitizeURLForEgress(EgressHyperlink, href)
	// A refused mailto: never reaches the protected arm — safeHref is the
	// refusal URL by then, so the prefix test fails and the ordinary anchor
	// below carries the marker. That ordering is the reference host's.
	if p, ok := fields["protection"].(wire.Str); ok && string(p) == "email" && strings.HasPrefix(safeHref, "mailto:") {
		// Phase 812 — protected email link. Every UTF-16 code unit of the
		// sanitised href AND the label is emitted as a decimal HTML entity: the
		// browser decodes entities in both positions, so the anchor is a working
		// mailto: with no JavaScript while the raw source carries no scrapeable
		// address. Encoding every character makes the fragment injection-proof
		// by construction, which is why the anchor is built as a raw string
		// below the attribute-escaping floor (escapeAttr would re-escape the
		// entities). Byte-identical to the reference server renderers.
		anchor := `<a class="fuaran-link fuaran-link-protected" href="` +
			entityEncode(safeHref) + `">` + entityEncode(r.text(fields["label"])) + `</a>`
		// The anchor here is an entity-encoded opaque string, so the projection
		// lands on the wrap <span>: the only element this arm owns in every
		// tier, and cross-tier parity outranks reaching one tier's anchor.
		return element("span", append([]attr{{"class", "fuaran-link-protected-wrap"}}, semanticAttrs...), anchor)
	}
	attrs := []attr{{"class", "fuaran-link"}, {"href", safeHref}}
	// `rel` and `target` were emitted VERBATIM, so a decoded tree could write
	// rel="opener" on a _blank link and re-enable window.opener, or name an
	// arbitrary browsing context in `target`. Both are closed token sets now,
	// resolved TOGETHER because the rel rule depends on the sanitised target:
	// `noopener noreferrer` is FORCED on _blank whether or not the document
	// asked. Same grammar, same order, same bytes as every other host.
	relDeclared := ""
	if rel, ok := fields["rel"].(wire.Str); ok {
		relDeclared = string(rel)
	}
	targetDeclared := ""
	if target, ok := fields["target"].(wire.Str); ok {
		targetDeclared = string(target)
	}
	safeTarget, safeRel := sanitizeLinkAnchor(targetDeclared, relDeclared)
	if safeRel != "" {
		attrs = append(attrs, attr{"rel", safeRel})
	}
	if safeTarget != "" {
		attrs = append(attrs, attr{"target", safeTarget})
	}
	if d, ok := fields["download"].(wire.Bool); ok && bool(d) {
		attrs = append(attrs, attr{"download", ""})
	}
	// The node's a11y projection lands on the anchor.
	attrs = append(attrs, semanticAttrs...)
	// The refusal marker rides the element that carries the refused href, so a
	// reader of the DOM sees WHY this anchor points at about:blank. Empty on an
	// allow.
	attrs = append(attrs, egressAttrPairs(egressPairs)...)
	return textElement("a", attrs, r.text(fields["label"]))
}

func (r *renderer) image(fields map[string]wire.Value, semanticAttrs []attr) string {
	src := ""
	if s, ok := r.resolve(fields["src"]).(wire.Str); ok {
		src = string(s)
	}
	cls := "fuaran-image"
	if v, ok := fields["variant"].(wire.Str); ok {
		switch v {
		case "Avatar":
			cls = "fuaran-image fuaran-image-avatar"
		case "Rounded":
			cls = "fuaran-image fuaran-image-rounded"
		}
	}
	// `src` is the Media class, and it is the one that matters most: the
	// browser fetches it with NO user act, so RENDERING the tree IS the
	// request. https://collector.example/?s=<bound state> passes every scheme
	// check — allowlisted scheme, well-formed host, no script anywhere — and
	// exfiltrates on sight. Only the origin allowlist closes it, which is why
	// the ambient default denies rather than waiting to be asked.
	safeSrc, egressPairs := r.egress.SanitizeURLForEgress(EgressMedia, src)
	// Phase 1077 — the presentation tokens map to CLASSES and nothing else: no
	// value from the tree ever reaches a style attribute. `Natural` emits no
	// class on either axis, so a pre-phase tree's class attribute is
	// byte-identical to what it was.
	cls += imageFitClass(fields["fit"]) + imageAspectClass(fields["aspectRatio"])
	// The a11y projection lands on the <img> itself.
	attrs := []attr{{"class", cls}, {"src", safeSrc}, {"alt", r.text(fields["alt"])}}
	attrs = append(attrs, r.imageSrcSetAttrs(fields["srcSet"])...)
	// Phase 1077 — `Eager` emits no attribute at all (the browser's own
	// default stays in place); only `Lazy` is a positive declaration. A host
	// MUST NOT infer laziness from position, viewport, or anything else the
	// tree does not say.
	if v, ok := fields["loading"].(wire.Str); ok && v == "Lazy" {
		attrs = append(attrs, attr{"loading", "lazy"})
	}
	attrs = append(attrs, semanticAttrs...)
	img := voidElement("img", append(attrs, egressAttrPairs(egressPairs)...))

	// Phase 1079 — the expansion affordance. THE BASELINE IS A REAL LINK, not
	// a marked-up control waiting for script: a reader with no JavaScript — a
	// crawler, a text browser, a locked-down client, a hydration that has not
	// finished — clicks the thumbnail and gets the full-size asset in the
	// browser's own viewer. The `data-fuaran-expandable` marker is VALUELESS
	// (the slot is a bool whose `false` is the attribute's absence) and marks a
	// WORKING link; the overlay a client tier may add is a refinement of it,
	// never the mechanism. Nothing crosses the dispatch gate — no Action, no
	// handler, no onClick reaches the emitted markup.
	//
	// A REFUSED `src` EMITS NO ANCHOR. The <img>'s src must exist, so it
	// collapses to the refusal URL; an anchor has no such obligation, and a
	// link to the refusal URL is exactly the dead affordance this shape exists
	// to avoid. The image still renders, carrying its refusal marker, and the
	// reader is simply not offered an expansion that could not work.
	if e, ok := fields["expandable"].(wire.Bool); ok && bool(e) && safeSrc != "" && len(egressPairs) == 0 {
		img = element("a", []attr{
			{"class", "fuaran-image-expand"}, {"href", safeSrc}, {"data-fuaran-expandable", ""},
		}, img)
	}

	// Phase 1078 — the caption. Absent returns the emission UNTOUCHED: there
	// is no wrapper to be byte-identical to, because there is no wrapper. The
	// claim a host must honour is the BINDING — the caption is presented as
	// the image's caption, so assistive technology announces the two together
	// rather than reading the text as the next paragraph.
	//
	// Phase 1079 — the nesting is <figure> wraps <a> wraps <img>: the caption
	// sits OUTSIDE the link target. A <figcaption> inside the anchor would make
	// prose a reader selects and quotes into a second click surface, and would
	// put interactive content inside the element whose job is to LABEL the
	// image.
	caption, hasCaption := fields["caption"]
	if !hasCaption {
		return img
	}
	return element("figure", []attr{{"class", "fuaran-image-figure"}},
		img+textElement("figcaption", []attr{{"class", "fuaran-image-figure-caption"}}, r.text(caption)))
}

func imageFitClass(v wire.Value) string {
	switch s, _ := v.(wire.Str); s {
	case "Cover":
		return " fuaran-image-fit-cover"
	case "Contain":
		return " fuaran-image-fit-contain"
	}
	return ""
}

func imageAspectClass(v wire.Value) string {
	switch s, _ := v.(wire.Str); s {
	case "Square":
		return " fuaran-image-aspect-square"
	case "FourThree":
		return " fuaran-image-aspect-four-three"
	case "ThreeTwo":
		return " fuaran-image-aspect-three-two"
	case "SixteenNine":
		return " fuaran-image-aspect-sixteen-nine"
	}
	return ""
}

// imageSrcSetAttrs — Phase 1080's candidate list. Three properties, each
// load-bearing:
//
// SANITISED PER ENTRY. Every candidate's src goes through the SAME Media-class
// egress seam the primary src does. A srcset entry is a URL the browser
// fetches with no user act — exactly what the floor exists for — so routing
// only the primary through it would make this slot a documented way around the
// one rule this node has.
//
// A FAILING ENTRY IS DROPPED, not neutered. The primary src collapses to the
// refusal URL because an <img> must have one; a candidate has no such
// obligation, and offering the browser a rendition guaranteed to fail is worse
// than offering it one fewer. The primary src remains the fallback the whole
// mechanism rests on. The refusal is read from the seam's own marker list, not
// by comparing against whatever URL it substitutes.
//
// ASCENDING BY WIDTH, sorted HERE. The wire preserves authored array order, so
// canonical output is the RENDERER's obligation, not the codec's. The sort is
// stable, so two entries declaring the same width keep their authored order
// rather than swapping on a re-render.
func (r *renderer) imageSrcSetAttrs(v wire.Value) []attr {
	raw, ok := v.(wire.Arr)
	if !ok || len(raw) == 0 {
		return nil
	}
	entries := append(wire.Arr(nil), raw...)
	sort.SliceStable(entries, func(i, j int) bool {
		return srcSetWidth(entries[i]) < srcSetWidth(entries[j])
	})
	candidates := make([]string, 0, len(entries))
	for _, e := range entries {
		obj, ok := e.(wire.Obj)
		if !ok {
			continue
		}
		url := ""
		if s, ok := r.resolve(obj.Fields["src"]).(wire.Str); ok {
			url = string(s)
		}
		safe, refusal := r.egress.SanitizeURLForEgress(EgressMedia, url)
		if safe == "" || len(refusal) > 0 {
			continue
		}
		candidates = append(candidates, safe+" "+strconv.FormatInt(srcSetWidth(e), 10)+"w")
	}
	if len(candidates) == 0 {
		return nil
	}
	// `sizes` is BOUNDED, and 100vw is the only value the tree can justify:
	// nothing in the document says how wide this element will be laid out, and
	// the language has no media-query slot for an author to say so.
	return []attr{{"srcset", strings.Join(candidates, ", ")}, {"sizes", "100vw"}}
}

func srcSetWidth(v wire.Value) int64 {
	obj, ok := v.(wire.Obj)
	if !ok {
		return 0
	}
	if n, ok := obj.Fields["width"].(wire.Int); ok {
		return int64(n)
	}
	return 0
}

// media — Phase 1076's playback surface. Deterministic, script-free markup: a
// real <video> / <audio> a browser plays with no runtime, exactly as Image
// emits a real <img>. Four things here are CONTRACT rather than choice, and
// each is stated normatively in the wire spec because a host that got any of
// them wrong would still round-trip the bytes perfectly:
//
//   - `aria-label` ALWAYS. The label is mandatory on the wire and there is no
//     decorative case, so unlike Image's `alt` there is no branch — a media
//     element is a TRANSPORT, and a <video> with no accessible name is
//     announced as "video" and nothing more.
//   - `autoplay` NEVER WITHOUT `muted`. The pairing is not a default a caller
//     overrides; it is what the declaration MEANS, which is why the wire
//     carries no separate muted slot to get out of step with it. Every
//     mainstream browser blocks unmuted autoplay, so emitting it alone would
//     produce a player that silently never starts — the declaration would mean
//     nothing and the failure would be invisible. The converse holds too: no
//     muted attribute where autoplay is absent.
//   - NO AUTOPLAY PATHWAY ON AUDIO, at all. Not "off by default" — the Audio
//     case carries no slot to read, so this arm has nothing to branch on and
//     cannot acquire one by a later edit here.
//   - BOTH URLS THROUGH THE EGRESS FLOOR. src and poster are each fetched by
//     the browser with no user act. They differ in what a REFUSAL means: an
//     element must have a source, so src collapses to the refusal URL and
//     carries the marker, while a poster simply LEAVES — a <video> with no
//     poster shows its first frame, which is a working rendering, whereas a
//     poster at the refusal URL is a broken image painted over the player.
func (r *renderer) media(fields map[string]wire.Value, semanticAttrs []attr) string {
	src := ""
	if s, ok := r.resolve(fields["src"]).(wire.Str); ok {
		src = string(s)
	}
	safeSrc, egressPairs := r.egress.SanitizeURLForEgress(EgressMedia, src)

	kind, _ := fields["kind"].(wire.Obj)
	tag, variantClass := "audio", "fuaran-media-audio"
	if kind.Tag != "Audio" {
		tag, variantClass = "video", "fuaran-media-video"
	}

	attrs := []attr{
		{"class", "fuaran-media " + variantClass},
		{"src", safeSrc},
		{"aria-label", r.text(fields["label"])},
	}
	// `controls` is omitted at TRUE on the wire, so its ABSENCE is the
	// affirmative: a media element without a transport cannot be paused,
	// seeked or muted by a keyboard user at all.
	if c, ok := fields["controls"].(wire.Bool); !ok || bool(c) {
		attrs = append(attrs, attr{"controls", ""})
	}
	if l, ok := fields["loop"].(wire.Bool); ok && bool(l) {
		attrs = append(attrs, attr{"loop", ""})
	}
	if tag == "video" {
		if poster, ok := kind.Fields["poster"]; ok {
			url := ""
			if s, ok := r.resolve(poster).(wire.Str); ok {
				url = string(s)
			}
			safe, refusal := r.egress.SanitizeURLForEgress(EgressMedia, url)
			if safe != "" && len(refusal) == 0 {
				attrs = append(attrs, attr{"poster", safe})
			}
		}
		// The pairing, on the tier where it governs playback.
		if a, ok := kind.Fields["autoplay"].(wire.Bool); ok && bool(a) {
			attrs = append(attrs, attr{"autoplay", ""}, attr{"muted", ""})
		}
	}
	attrs = append(attrs, semanticAttrs...)
	attrs = append(attrs, egressAttrPairs(egressPairs)...)
	return r.withTranscript(fields, element(tag, attrs, r.trackChildren(fields)))
}

// trackKindToken maps a wire `TrackKind` case to the lower-case HTML token
// (§3.6.6 render obligation 1). A closed mapping rather than a lower-casing of
// whatever arrived: the decoder has already refused every token outside the set,
// and spelling them here keeps the emission readable beside the obligation.
func trackKindToken(v wire.Value) (string, bool) {
	s, ok := v.(wire.Str)
	if !ok {
		return "", false
	}
	switch string(s) {
	case "Subtitles":
		return "subtitles", true
	case "Captions":
		return "captions", true
	case "Descriptions":
		return "descriptions", true
	case "Chapters":
		return "chapters", true
	}
	return "", false
}

// trackChildren emits the `<track>` children of a media element (Phase 1110).
//
// Three obligations meet here and each is a decision the bytes cannot carry:
//
//   - AUTHORED ORDER IS PRESERVED. This is the OPPOSITE of §3.6.4's `srcSet`
//     rule and the difference is not an inconsistency: a browser picks ONE
//     candidate from a srcset by an algorithm, so ordering it is
//     canonicalisation, while a reader picks a track from a menu the user agent
//     builds in DOCUMENT order, so ordering it would be rewriting someone
//     else's menu.
//
//   - AT MOST ONE `default` PER KIND, FIRST ELECTION WINS. Two default captions
//     tracks are legal bytes — the decoder does not refuse them, because a
//     lenient host would render them anyway and HTML leaves the case undefined
//     — so the host resolves it, and every host resolves it the same way. The
//     later track is still EMITTED; only its claim on the menu is dropped. The
//     election is per KIND, so a captions default and a subtitles default
//     coexist.
//
//   - A REFUSED TRACK SOURCE DROPS THE TRACK. It takes the POSTER's disposition
//     rather than the source's: an element must have a source, but it need not
//     have this track, and a `<track>` pointing at the refusal URL is a menu
//     entry that opens onto nothing. A dropped track also forfeits its
//     election, so a refused default does not silently spend the kind's slot.
func (r *renderer) trackChildren(fields map[string]wire.Value) string {
	tracks, ok := fields["tracks"].(wire.Arr)
	if !ok {
		return ""
	}
	claimed := make(map[string]bool, len(tracks))
	var sb strings.Builder
	for _, t := range tracks {
		entry, ok := t.(wire.Obj)
		if !ok {
			continue
		}
		token, ok := trackKindToken(entry.Fields["kind"])
		if !ok {
			continue
		}
		url := ""
		if s, ok := r.resolve(entry.Fields["src"]).(wire.Str); ok {
			url = string(s)
		}
		safe, refusal := r.egress.SanitizeURLForEgress(EgressMedia, url)
		if safe == "" || len(refusal) > 0 {
			continue
		}
		attrs := []attr{
			{"kind", token},
			{"src", safe},
			{"srclang", strValue(entry.Fields["srcLang"])},
			{"label", r.text(entry.Fields["label"])},
		}
		if d, ok := entry.Fields["default"].(wire.Bool); ok && bool(d) && !claimed[token] {
			claimed[token] = true
			attrs = append(attrs, attr{"default", ""})
		}
		sb.WriteString(voidElement("track", attrs))
	}
	return sb.String()
}

// withTranscript wraps a media element when the spec carries a transcript
// (Phase 1110).
//
// The disclosure sits BESIDE the transport, never inside it: `<video>` and
// `<audio>` admit only source-ish children, so a transcript placed there would
// be fallback content a browser never shows — which is why a present transcript
// is the one case where the emission gains a wrapper. Absent, the emission is
// the bare element it would otherwise be.
//
// The `<details>` carries the MEDIA's resolved label as its own accessible name,
// so a reader meeting the disclosure out of context is told which recording it
// transcribes. The summary text is renderer chrome (the `Toast` dismiss
// precedent); the transcript itself is the document's.
func (r *renderer) withTranscript(fields map[string]wire.Value, el string) string {
	transcript, ok := fields["transcript"]
	if !ok {
		return el
	}
	summary := textElement("summary", []attr{{"class", "fuaran-media-transcript-summary"}}, "Transcript")
	body := textElement("div", []attr{{"class", "fuaran-media-transcript-body"}}, r.text(transcript))
	details := element("details", []attr{
		{"class", "fuaran-media-transcript"},
		{"aria-label", r.text(fields["label"])},
	}, summary+body)
	return element("div", []attr{{"class", "fuaran-media-group"}}, el+details)
}

// embedAspectClass maps a declared `ImageAspect` to the frame's CLASS. No value
// from the tree ever reaches a style attribute — the `Image` presentation rule
// (§3.6.2) applied unchanged.
func embedAspectClass(v wire.Value) string {
	s, ok := v.(wire.Str)
	if !ok {
		return ""
	}
	switch string(s) {
	case "Square":
		return " fuaran-embed-aspect-square"
	case "FourThree":
		return " fuaran-embed-aspect-four-three"
	case "ThreeTwo":
		return " fuaran-embed-aspect-three-two"
	case "SixteenNine":
		return " fuaran-embed-aspect-sixteen-nine"
	}
	return ""
}

// embed renders the sandboxed third-party embed (Phase 1111, §3.6.8). Four
// obligations live here and every one is something the bytes cannot carry:
//
//   - SANDBOX BY DEFAULT. The attribute is emitted ALWAYS, and EMPTY when
//     nothing is granted, which is the maximally-restrictive value. Omitting it
//     on a permissionless embed produces the same markup as an unsandboxed
//     frame, so the emission is unconditional rather than derived from the list
//     being non-empty.
//
//   - DECLARATION ORDER, DE-DUPLICATED. The wire preserves whatever order the
//     document authored (the `tracks` rule, not `srcSet`'s), so the DETERMINISM
//     the markup needs is established at RENDER time instead: two documents
//     naming the same set produce byte-identical markup.
//
//   - FULLSCREEN IS NOT A SANDBOX TOKEN. It is a permissions-policy directive
//     riding `allow`, emitted only where declared — an empty `allow` is not the
//     same statement as an absent one. `embed-permissions-1.json` names
//     deliberately that permission, so a host that mapped the whole enum onto
//     sandbox tokens passes every other fixture and fails here.
//
//   - A REFUSED SOURCE OMITS THE ATTRIBUTE ENTIRELY. See
//     SanitizeEmbedSrcForEgress for why this one refusal does not substitute.
func (r *renderer) embed(fields map[string]wire.Value, semanticAttrs []attr) string {
	if rawDoc, hasDoc := fields["srcDoc"].(wire.Str); hasDoc {
		attrs := []attr{
			{"class", "fuaran-embed" + embedAspectClass(fields["aspectRatio"])},
			{"title", r.text(fields["title"])},
			{"sandbox", ""},
			{"loading", "lazy"},
			{"referrerpolicy", "strict-origin-when-cross-origin"},
			{"srcdoc", sanitizeEmbedSrcDoc(string(rawDoc))},
		}
		attrs = append(attrs, semanticAttrs...)
		return element("iframe", attrs, "")
	}

	src := ""
	if s, ok := r.resolve(fields["src"]).(wire.Str); ok {
		src = string(s)
	}
	safeSrc, srcOK, egressPairs := r.egress.SanitizeEmbedSrcForEgress(src)

	granted := make(map[string]bool)
	if perms, ok := fields["permissions"].(wire.Arr); ok {
		for _, p := range perms {
			if s, ok := p.(wire.Str); ok {
				granted[string(s)] = true
			}
		}
	}
	// Declaration order, and each token at most once — the map above is what
	// de-duplicates, this slice is what orders.
	var sandbox []string
	for _, pair := range [][2]string{
		{"AllowScripts", "allow-scripts"},
		{"AllowSameOrigin", "allow-same-origin"},
		{"AllowForms", "allow-forms"},
	} {
		if granted[pair[0]] {
			sandbox = append(sandbox, pair[1])
		}
	}

	attrs := []attr{
		{"class", "fuaran-embed" + embedAspectClass(fields["aspectRatio"])},
		{"title", r.text(fields["title"])},
		{"sandbox", strings.Join(sandbox, " ")},
		// Always lazy, and there is deliberately no slot to say otherwise: a
		// third-party document is the one subresource whose fetch is never
		// worth doing before the reader has scrolled to it.
		{"loading", "lazy"},
		// Conservative, but NOT `no-referrer`: several ubiquitous embed
		// providers restrict playback by referring domain, so stripping the
		// header outright breaks a legitimate embed. Sending the origin and
		// nothing else satisfies them while leaking no path and no query.
		{"referrerpolicy", "strict-origin-when-cross-origin"},
	}
	if srcOK {
		attrs = append(attrs, attr{"src", safeSrc})
	}
	if granted["AllowFullscreen"] {
		attrs = append(attrs, attr{"allow", "fullscreen"})
	}
	attrs = append(attrs, semanticAttrs...)
	return element("iframe", append(attrs, egressAttrPairs(egressPairs)...), "")
}

// treeState reads the two named State slots (§3.6.12).
//
// A value of any shape other than the declared one reads as EMPTY / NONE rather
// than as an error: this is a host's own state slot, not a wire document, so
// there is nothing here to refuse, and refusing would blank a tree over a value
// the reader never authored.
func (r *renderer) treeState(fields map[string]wire.Value) (expandedKeyNamed bool, expanded map[string]bool, selected string, selects bool) {
	expanded = make(map[string]bool)
	if key, ok := fields["expandedStateKey"].(wire.Str); ok {
		expandedKeyNamed = true
		// An array of ROW IDS — set membership, and a set has one spelling
		// where a map of booleans has two for "closed".
		if rows, ok := r.sources.Values[string(key)].(wire.Arr); ok {
			for _, row := range rows {
				if id, ok := row.(wire.Str); ok {
					expanded[string(id)] = true
				}
			}
		}
	}
	if key, ok := fields["selectionStateKey"].(wire.Str); ok {
		selects = true
		if id, ok := r.sources.Values[string(key)].(wire.Str); ok {
			selected = string(id)
		}
	}
	return
}

// treeItemOpen — a row is open when no expansion key is named (the tree renders
// FULLY EXPANDED and does not toggle, which is the same reading that lets a grid
// honour a declared initial order while offering no interactive sorting), or
// when the named set holds its id.
func treeItemOpen(expandedKeyNamed bool, expanded map[string]bool, id string) bool {
	return !expandedKeyNamed || expanded[id]
}

// focusableTreeItem picks the widget's ONE tab stop: the selected row when it is
// VISIBLE, else the first visible row. Computed over the same visibility the
// emission uses, so a server rendering and a client's first frame agree.
func focusableTreeItem(expandedKeyNamed bool, expanded map[string]bool, selected string, items wire.Arr) (string, bool) {
	var first string
	var haveFirst, haveSelected bool
	var walk func(wire.Arr)
	walk = func(rows wire.Arr) {
		for _, raw := range rows {
			row, ok := raw.(wire.Obj)
			if !ok {
				continue
			}
			id := strValue(row.Fields["id"])
			if !haveFirst {
				first, haveFirst = id, true
			}
			if selected != "" && id == selected {
				haveSelected = true
			}
			if children, ok := row.Fields["children"].(wire.Arr); ok && treeItemOpen(expandedKeyNamed, expanded, id) {
				walk(children)
			}
		}
	}
	walk(items)
	if haveSelected {
		return selected, true
	}
	return first, haveFirst
}

// tree renders the §3.6.12 SSR floor, and it is NORMATIVE: nested lists carrying
// the full ARIA tree vocabulary, `aria-expanded` reflecting the
// statically-resolvable expanded state, and exactly one row carrying
// `tabindex="0"`. There is NO SCRIPT at any point, so this is what a reader with
// JavaScript off — or a client that has not hydrated yet — actually gets: a
// complete, navigable, correctly-announced hierarchy that simply does not toggle.
func (r *renderer) tree(fields map[string]wire.Value) string {
	items, _ := fields["items"].(wire.Arr)
	expandedKeyNamed, expanded, selected, selects := r.treeState(fields)
	focusable, haveFocusable := focusableTreeItem(expandedKeyNamed, expanded, selected, items)

	var renderRows func(level int, rows wire.Arr) string
	renderRows = func(level int, rows wire.Arr) string {
		var sb strings.Builder
		setSize := len(rows)
		for i, raw := range rows {
			row, ok := raw.(wire.Obj)
			if !ok {
				continue
			}
			id := strValue(row.Fields["id"])
			label := r.text(row.Fields["label"])
			children, hasChildren := row.Fields["children"].(wire.Arr)
			hasChildren = hasChildren && len(children) > 0
			isOpen := treeItemOpen(expandedKeyNamed, expanded, id)

			attrs := []attr{
				{"class", "fuaran-tree-item"},
				{"role", "treeitem"},
				// The accessible name is STATED rather than computed from
				// contents: a treeitem OWNS its child group, so a name derived
				// from its subtree would read the whole branch out as the row's
				// own name. The string is byte-identical to the visible label,
				// so "label in name" holds.
				{"aria-label", label},
				{"aria-level", strconv.Itoa(level)},
				{"aria-setsize", strconv.Itoa(setSize)},
				{"aria-posinset", strconv.Itoa(i + 1)},
				{"data-fuaran-tree-item", id},
			}
			tabIndex := "-1"
			if haveFocusable && id == focusable {
				tabIndex = "0"
			}
			attrs = append(attrs, attr{"tabindex", tabIndex})
			// `aria-expanded` on a row that HAS children and on no others: on a
			// leaf the attribute asserts a collapsed subtree that does not
			// exist, and assistive technology announces such a row as closed —
			// a reader told there is more when there is not.
			if hasChildren {
				if isOpen {
					attrs = append(attrs, attr{"aria-expanded", "true"})
				} else {
					attrs = append(attrs, attr{"aria-expanded", "false"})
				}
			}
			// `aria-selected` only where a selection key is named. Emitting
			// `false` on every row of a tree that has no selection at all would
			// declare a selectable widget with nothing selected, rather than a
			// tree that does not select.
			if selects {
				if id == selected && selected != "" {
					attrs = append(attrs, attr{"aria-selected", "true"})
				} else {
					attrs = append(attrs, attr{"aria-selected", "false"})
				}
			}

			inner := textElement("span", []attr{{"class", "fuaran-tree-label"}}, label)
			if hasChildren && isOpen {
				inner += element("ul", []attr{
					{"class", "fuaran-tree-group"},
					{"role", "group"},
				}, renderRows(level+1, children))
			}
			sb.WriteString(element("li", attrs, inner))
		}
		return sb.String()
	}

	return element("ul", []attr{
		{"class", "fuaran-tree"},
		{"role", "tree"},
	}, renderRows(1, items))
}

func (r *renderer) list(fields map[string]wire.Value) string {
	var items strings.Builder
	if raw, ok := fields["items"].(wire.Arr); ok {
		for _, item := range raw {
			items.WriteString(textElement("li", []attr{{"class", "fuaran-list-item"}}, r.text(item)))
		}
	}
	if ordered, ok := fields["ordered"].(wire.Bool); ok && bool(ordered) {
		return element("ol", []attr{{"class", "fuaran-list fuaran-list-ordered"}}, items.String())
	}
	return element("ul", []attr{{"class", "fuaran-list fuaran-list-unordered"}}, items.String())
}

// toast: the overlay render-fidelity contract's server half — always emitted;
// closed = the hidden attribute; role="status" + aria-live="polite".
func (r *renderer) toast(node wire.Node, fields map[string]wire.Value) string {
	isOpen := false
	if v, ok := r.resolve(fields["open"]).(wire.Bool); ok {
		isOpen = bool(v)
	}
	tone := lowerEnum(styleOf(node).Fields["tone"], "Default")
	var parts strings.Builder
	parts.WriteString(textElement("span", []attr{{"class", "fuaran-toast-message"}}, r.text(fields["message"])))
	if d, ok := fields["dismissable"].(wire.Bool); ok && bool(d) {
		parts.WriteString(textElement("button", []attr{
			{"class", "fuaran-toast-dismiss"}, {"type", "button"}, {"aria-label", "Dismiss"},
		}, "×"))
	}
	attrs := []attr{
		{"class", "fuaran-toast fuaran-toast-" + tone},
		{"role", "status"},
		{"aria-live", "polite"},
	}
	if !isOpen {
		attrs = append(attrs, attr{"hidden", ""})
	}
	return element("div", attrs, parts.String())
}

// codeBlock: deterministic <pre><code> (HTML-escaped, no markdown library);
// syntax highlighting is a client-only enhancement targeting .language-{x},
// outside the parity output.
func (r *renderer) codeBlock(fields map[string]wire.Value) string {
	language := strValue(fields["language"])
	containerClass := "fuaran-codeblock"
	if v, ok := fields["lineNumbers"].(wire.Bool); ok && bool(v) {
		containerClass = "fuaran-codeblock fuaran-codeblock-numbered"
	}
	attrs := []attr{{"class", containerClass}, {"data-language", language}}
	if highlight, ok := fields["highlightLines"].(wire.Arr); ok && len(highlight) > 0 {
		nums := make([]string, 0, len(highlight))
		for _, n := range highlight {
			if i, ok := n.(wire.Int); ok {
				nums = append(nums, strconv.FormatInt(int64(i), 10))
			}
		}
		attrs = append(attrs, attr{"data-highlight-lines", strings.Join(nums, ",")})
	}
	var parts strings.Builder
	if v, ok := fields["copyable"].(wire.Bool); ok && bool(v) {
		parts.WriteString(textElement("button", []attr{
			{"class", "fuaran-codeblock-copy"}, {"type", "button"}, {"aria-label", "Copy"},
		}, "Copy"))
	}
	codeEl := textElement("code", []attr{{"class", "fuaran-codeblock-code language-" + language}}, strValue(fields["code"]))
	parts.WriteString(element("pre", []attr{{"class", "fuaran-codeblock-pre"}}, codeEl))
	return element("div", attrs, parts.String())
}

// math: deterministic escaped-source fallback; KaTeX is a client-only
// enhancement targeting .fuaran-math-source, outside the parity output.
func (r *renderer) math(fields map[string]wire.Value) string {
	sourceSpan := textElement("span", []attr{{"class", "fuaran-math-source"}}, strValue(fields["source"]))
	if v, ok := fields["display"].(wire.Str); ok && v == "Inline" {
		return element("span", []attr{
			{"class", "fuaran-math fuaran-math-inline"}, {"data-math-display", "inline"},
		}, sourceSpan)
	}
	return element("div", []attr{
		{"class", "fuaran-math fuaran-math-block"}, {"data-math-display", "block"},
	}, sourceSpan)
}

// ── Inputs (inert — no dispatch server-side) ────────────────────────────────

func buttonVariantClass(style wire.Obj) string {
	appearance := strValue(style.Fields["appearance"])
	tone := strValue(style.Fields["tone"])
	if appearance == "Solid" {
		if tone == "Critical" {
			return "destructive"
		}
		return "primary"
	}
	if appearance == "Plain" {
		return "tertiary"
	}
	return "secondary"
}

func (r *renderer) button(node wire.Node, fields map[string]wire.Value, semanticAttrs []attr) string {
	variant := buttonVariantClass(styleOf(node))
	baseBtnClass := "fuaran-button fuaran-button-" + variant
	isDisabled := false
	if v, ok := r.resolve(fields["disabled"]).(wire.Bool); ok && bool(v) {
		isDisabled = true
	}
	tooltip, hasTooltip := fields["tooltip"]
	labelText := r.text(fields["label"])
	menuItems, _ := fields["menu"].(wire.Arr)

	if len(menuItems) == 0 {
		attrs := []attr{{"class", baseBtnClass}}
		if hasTooltip {
			attrs = append(attrs, attr{"title", r.text(tooltip)})
		}
		// Before disabled, matching the reference server renderer's order.
		attrs = append(attrs, semanticAttrs...)
		if isDisabled {
			attrs = append(attrs, attr{"disabled", ""})
		}
		return textElement("button", attrs, labelText)
	}

	// Phase 3341 (D118; WIRE_FORMAT §3.6.54) — deterministic zero-JS <details>
	// disclosure floor matching F# ElementPlan.InputPlan.button.
	iconSpan := func(v wire.Value) string {
		if ic, ok := v.(wire.Str); ok && string(ic) != "" {
			return element("span", []attr{
				{"class", "fuaran-icon fuaran-button-icon"},
				{"data-icon", string(ic)},
				{"aria-hidden", "true"},
			}, "")
		}
		return ""
	}

	chevronHTML := textElement("span", []attr{
		{"class", "fuaran-button-menu-chevron"},
		{"aria-hidden", "true"},
	}, "▾")

	var itemsHTML strings.Builder
	for idx, rawItem := range menuItems {
		item, ok := rawItem.(wire.Obj)
		if !ok {
			continue
		}
		ifields := item.Fields
		itemLabel := r.text(ifields["label"])
		itemDisabled := isDisabled
		if d, ok := ifields["disabled"].(wire.Bool); ok && bool(d) {
			itemDisabled = true
		}
		itemClass := "fuaran-button-menu-item"
		if tone, ok := ifields["tone"].(wire.Str); ok && string(tone) != "" && string(tone) != "Default" {
			itemClass += " fuaran-button-menu-item-" + strings.ToLower(string(tone))
		}
		itemAttrs := []attr{
			{"class", itemClass},
			{"type", "button"},
			{"role", "menuitem"},
			{"data-menu-index", strconv.Itoa(idx)},
		}
		if act, ok := ifields["action"].(wire.Obj); ok && act.Tag == "CommitLocal" {
			if commitID, ok := act.Fields["nodeId"].(wire.Str); ok {
				itemAttrs = append(itemAttrs, attr{"data-fuaran-commit", string(commitID)})
			}
		}
		if itemDisabled {
			itemAttrs = append(itemAttrs, attr{"aria-disabled", "true"}, attr{"disabled", "true"})
		}
		if icHTML := iconSpan(ifields["icon"]); icHTML != "" {
			itemsHTML.WriteString(element("button", itemAttrs, icHTML+escapeText(itemLabel)))
		} else {
			itemsHTML.WriteString(textElement("button", itemAttrs, itemLabel))
		}
	}

	menuListHTML := element("div", []attr{
		{"class", "fuaran-button-menu-list"},
		{"role", "menu"},
	}, itemsHTML.String())

	onClick, hasOnClick := fields["onClick"]
	if hasOnClick {
		if _, isNull := onClick.(wire.Null); isNull {
			hasOnClick = false
		}
	}
	btnIconHTML := iconSpan(fields["icon"])

	if !hasOnClick {
		detailsClass := "fuaran-button-menu"
		if isDisabled {
			detailsClass += " fuaran-button-menu-disabled"
		}
		detailsAttrs := []attr{{"class", detailsClass}}
		if isDisabled {
			detailsAttrs = append(detailsAttrs, attr{"aria-disabled", "true"})
		}

		summaryAttrs := []attr{{"class", baseBtnClass + " fuaran-button-menu-trigger"}}
		if hasTooltip {
			summaryAttrs = append(summaryAttrs, attr{"title", r.text(tooltip)})
		}
		summaryAttrs = append(summaryAttrs, semanticAttrs...)
		if isDisabled {
			summaryAttrs = append(summaryAttrs, attr{"aria-disabled", "true"}, attr{"tabindex", "-1"})
		}

		summaryInner := btnIconHTML + escapeText(labelText) + chevronHTML
		return element("details", detailsAttrs, element("summary", summaryAttrs, summaryInner)+menuListHTML)
	}

	primaryAttrs := []attr{
		{"class", baseBtnClass + " fuaran-button-split-primary"},
		{"type", "button"},
	}
	if hasTooltip {
		primaryAttrs = append(primaryAttrs, attr{"title", r.text(tooltip)})
	}
	if act, ok := onClick.(wire.Obj); ok && act.Tag == "CommitLocal" {
		if commitID, ok := act.Fields["nodeId"].(wire.Str); ok {
			primaryAttrs = append(primaryAttrs, attr{"data-fuaran-commit", string(commitID)})
		}
	}
	primaryAttrs = append(primaryAttrs, semanticAttrs...)
	if isDisabled {
		primaryAttrs = append(primaryAttrs, attr{"disabled", "true"})
	}
	var primaryHTML string
	if btnIconHTML != "" {
		primaryHTML = element("button", primaryAttrs, btnIconHTML+escapeText(labelText))
	} else {
		primaryHTML = textElement("button", primaryAttrs, labelText)
	}

	moreLabel := "More actions"
	if strings.TrimSpace(labelText) != "" {
		moreLabel = "More actions for " + labelText
	}
	summaryAttrs := []attr{
		{"class", baseBtnClass + " fuaran-button-menu-trigger fuaran-button-split-trigger"},
		{"aria-label", moreLabel},
	}
	if isDisabled {
		summaryAttrs = append(summaryAttrs, attr{"aria-disabled", "true"}, attr{"tabindex", "-1"})
	}

	detailsAttrs := []attr{{"class", "fuaran-button-menu"}}
	if isDisabled {
		detailsAttrs = append(detailsAttrs, attr{"aria-disabled", "true"})
	}
	disclosureHTML := element("details", detailsAttrs, element("summary", summaryAttrs, chevronHTML)+menuListHTML)

	splitClass := "fuaran-button-split"
	if isDisabled {
		splitClass += " fuaran-button-menu-disabled"
	}
	splitAttrs := []attr{{"class", splitClass}, {"role", "group"}}
	if isDisabled {
		splitAttrs = append(splitAttrs, attr{"aria-disabled", "true"})
	}
	return element("div", splitAttrs, primaryHTML+disclosureHTML)
}

func (r *renderer) toggleControl(fields map[string]wire.Value) string {
	current := false
	if v, ok := r.resolve(fields["value"]).(wire.Bool); ok && bool(v) {
		current = true
	}
	isSwitch := true
	if app, ok := fields["appearance"].(wire.Str); ok && string(app) == "Checkbox" {
		isSwitch = false
	}
	appearanceClass := "fuaran-toggle-switch"
	if !isSwitch {
		appearanceClass = "fuaran-toggle-checkbox"
	}
	inputAttrs := []attr{
		{"class", "fuaran-toggle-input"},
		{"type", "checkbox"},
	}
	if isSwitch {
		checkedStr := "false"
		if current {
			checkedStr = "true"
		}
		inputAttrs = append(inputAttrs, attr{"role", "switch"}, attr{"aria-checked", checkedStr})
	}
	if current {
		inputAttrs = append(inputAttrs, attr{"checked", ""})
	}
	if v, ok := r.resolve(fields["disabled"]).(wire.Bool); ok && bool(v) {
		inputAttrs = append(inputAttrs, attr{"disabled", ""})
	}
	input := voidElement("input", inputAttrs)
	label := element("span", []attr{{"class", "fuaran-toggle-label"}}, escapeText(r.text(fields["label"])))
	return element("label", []attr{{"class", "fuaran-toggle " + appearanceClass}}, input+label)
}

func (r *renderer) selectControl(fields map[string]wire.Value) string {
	label := element("span", []attr{{"class", "fuaran-select-label"}}, escapeText(r.text(fields["label"])))
	options := r.renderGroupedOptions(fields["source"], fields["placeholder"], fields["groups"])
	selectAttrs := []attr{{"class", "fuaran-select-control"}}
	// A multi-select emits the multiple attribute; a controlled
	// <select multiple> rejects a scalar value, so none is emitted here.
	if v, ok := fields["multiple"].(wire.Bool); ok && bool(v) {
		selectAttrs = append(selectAttrs, attr{"multiple", ""})
	}
	if v, ok := r.resolve(fields["disabled"]).(wire.Bool); ok && bool(v) {
		selectAttrs = append(selectAttrs, attr{"disabled", ""})
	}
	control := element("select", selectAttrs, options)
	return element("label", []attr{{"class", "fuaran-select"}}, label+control)
}

// renderGroupedOptions draws a Select's options under its Phase 2571 `groups`
// (WIRE_FORMAT.md §3.6.30): the placeholder first, then one <optgroup label> per
// group in list order holding the options it names in `source` order, then the
// options no group names. No groups: renderOptions exactly.
func (r *renderer) renderGroupedOptions(source, placeholder, groups wire.Value) string {
	gs, _ := groups.(wire.Arr)
	if len(gs) == 0 {
		return r.renderOptions(source, placeholder)
	}
	var items strings.Builder
	if placeholder != nil {
		items.WriteString(textElement("option", []attr{{"value", ""}}, r.text(placeholder)))
	}
	opts, _ := r.options(source)
	named := map[string]bool{}
	for _, g := range gs {
		group, _ := g.(wire.Obj)
		members := map[string]bool{}
		if values, ok := group.Fields["values"].(wire.Arr); ok {
			for _, v := range values {
				members[strValue(v)] = true
				named[strValue(v)] = true
			}
		}
		var inner strings.Builder
		for _, o := range opts {
			if members[o.value] {
				inner.WriteString(o.element(false))
			}
		}
		items.WriteString(element("optgroup", []attr{{"label", strValue(group.Fields["label"])}}, inner.String()))
	}
	for _, o := range opts {
		if !named[o.value] {
			items.WriteString(o.element(false))
		}
	}
	return items.String()
}

func (r *renderer) renderOptions(source, placeholder wire.Value) string {
	var items strings.Builder
	if placeholder != nil {
		items.WriteString(textElement("option", []attr{{"value", ""}}, r.text(placeholder)))
	}
	opts, _ := r.options(source)
	return items.String() + optionElements(opts, "")
}

// optionElements are a list's options in order, those of the chosen value selected.
// An empty chosen value selects none.
func optionElements(opts []selectOption, chosen string) string {
	var items strings.Builder
	for _, o := range opts {
		items.WriteString(o.element(chosen != "" && o.value == chosen))
	}
	return items.String()
}

// selectOption is one option of an options source: the value it submits, and the
// text it shows, which is the value where the option states no label.
type selectOption struct{ value, label string }

// element is the option as a <select> and a <datalist> hold it.
func (o selectOption) element(selected bool) string {
	attrs := []attr{{"value", o.value}}
	if selected {
		attrs = append(attrs, attr{"selected", ""})
	}
	return textElement("option", attrs, o.label)
}

// opaqueOption is the value and the label of the §5 placeholder option, which stands
// for a source that could not cross the wire.
const opaqueOption = "<opaque>"

// options reads the options a source resolves to, for every control that offers a
// choice. It is false where the source resolves to no list at all. The placeholder is
// no option.
func (r *renderer) options(source wire.Value) ([]selectOption, bool) {
	resolved, ok := r.resolve(source).(wire.Arr)
	if !ok {
		return nil, false
	}
	opts := make([]selectOption, 0, len(resolved))
	for _, raw := range resolved {
		obj, ok := raw.(wire.Obj)
		if !ok {
			continue
		}
		value := strValue(obj.Fields["value"])
		label := value
		if l, ok := obj.Fields["label"]; ok {
			if value == opaqueOption && strValue(l) == opaqueOption {
				continue
			}
			label = r.text(l)
		}
		opts = append(opts, selectOption{value, label})
	}
	return opts, true
}

func (r *renderer) form(fields map[string]wire.Value) string {
	var fieldHTML strings.Builder
	if raw, ok := fields["fields"].(wire.Arr); ok {
		for _, f := range raw {
			if fieldObj, ok := f.(wire.Obj); ok {
				fieldHTML.WriteString(r.formField(fieldObj))
			}
		}
	}
	submit := textElement("button", []attr{
		{"class", "fuaran-form-submit"}, {"type", "submit"},
	}, r.text(fields["submitLabel"]))
	return element("form", []attr{{"class", "fuaran-form"}}, fieldHTML.String()+submit)
}

func (r *renderer) isDisabledBinding(v wire.Value) bool {
	if v == nil {
		return false
	}
	b, ok := r.resolve(v).(wire.Bool)
	return ok && bool(b)
}

func (r *renderer) filters(fields map[string]wire.Value) string {
	items, _ := fields["items"].(wire.Arr)
	if len(items) == 0 {
		return `<div class="fuaran-filters"></div>`
	}
	var sb strings.Builder
	for _, raw := range items {
		item, ok := raw.(wire.Obj)
		if !ok {
			continue
		}
		name := strValue(item.Fields["name"])
		labelText := r.text(item.Fields["label"])
		isDisabled := r.isDisabledBinding(item.Fields["disabled"])
		chipClass := "fuaran-filter"
		if isDisabled {
			chipClass = "fuaran-filter fuaran-filter-disabled"
		}
		fieldObj := wire.Obj{
			Fields: map[string]wire.Value{
				"id":       wire.Str("filter-" + name),
				"label":    item.Fields["label"],
				"kind":     item.Fields["kind"],
				"disabled": item.Fields["disabled"],
			},
		}
		control := r.renderFieldControl(fieldObj, "filter-"+name, isDisabled)
		sb.WriteString(element("label", []attr{{"class", chipClass}},
			textElement("span", []attr{{"class", "fuaran-filter-label"}}, labelText)+control))
	}
	return element("div", []attr{{"class", "fuaran-filters"}}, sb.String())
}

func (r *renderer) renderFieldControl(field wire.Obj, fieldID string, isDisabled bool) string {
	kind, _ := field.Fields["kind"].(wire.Obj)
	switch kind.Tag {
	case "Combobox":
		return r.combobox(field, fieldID, kind, isDisabled)
	case "Choice":
		return r.choiceField(field, fieldID, kind, isDisabled)
	case "SegmentedChoice":
		return r.segmentedChoiceField(fieldID, kind, isDisabled)
	case "Rating":
		return r.ratingField(field, fieldID, kind, isDisabled)
	case "Color":
		return r.colorField(field, fieldID, kind, isDisabled)
	case "Tokens":
		return r.tokensField(field, fieldID, kind, isDisabled)
	// Phase 2755 — the curve input's floor: the drawing and the table of knots.
	case "Curve":
		return r.curveField(fieldID, r.text(field.Fields["label"]),
			[]attr{{"id", fieldID}, {"data-fuaran-field", fieldID}}, kind, fieldValueBinding(kind, fieldID), isDisabled)
	case "Slider":
		return r.sliderField(field, fieldID, kind, isDisabled)
	default:
		inputAttrs := []attr{
			{"class", "fuaran-form-field-control"}, {"id", fieldID}, {"data-fuaran-field", fieldID},
		}
		if kind.Tag == "Text" {
			if ruleObj, ok := field.Fields["rule"].(wire.Obj); ok {
				if fmtStr, ok := ruleObj.Fields["format"].(wire.Str); ok && string(fmtStr) == "password" {
					inputAttrs = append(inputAttrs,
						attr{"type", "password"},
						attr{"autocomplete", "off"},
						attr{"spellcheck", "false"},
					)
				}
			}
		}
		if isDisabled {
			inputAttrs = append(inputAttrs, attr{"disabled", ""})
		}
		return voidElement("input", inputAttrs)
	}
}

func (r *renderer) formField(field wire.Obj) string {
	fieldID := strValue(field.Fields["id"])
	isDisabled := r.isDisabledBinding(field.Fields["disabled"])
	// Phase 2391 — the reference host's ruled field shape (its 0.98.0 R4):
	// `div.fuaran-form-field > label.fuaran-form-label[for] + control[id,
	// data-fuaran-field] + help`, the label reading "Label *" when required.
	labelText := r.text(field.Fields["label"])
	if isRequired(field) {
		labelText += " *"
	}
	label := textElement("label", []attr{{"class", "fuaran-form-label"}, {"for", fieldID}}, labelText)
	control := r.renderFieldControl(field, fieldID, isDisabled)
	help := ""
	if h, ok := field.Fields["help"]; ok && h != nil {
		help = textElement("div", []attr{{"class", "fuaran-form-help"}}, r.text(h))
	}
	fieldClass := "fuaran-form-field"
	if isDisabled {
		fieldClass = "fuaran-form-field fuaran-field-disabled"
	}
	return element("div", []attr{{"class", fieldClass}}, label+control+help)
}

// combobox is THE SSR FLOOR for §3.6.9, and the whole point of it is that it is
// not an approximation of a client's ARIA widget: a native `<input list>` bound
// to a `<datalist>` IS a combobox to the user agent, which supplies the popup,
// the filtering, the keyboard interaction and the accessibility semantics
// itself, with no script.
//
// NO HAND-WRITTEN ARIA IS EMITTED HERE, deliberately (obligation 3). Adding
// `role="combobox"` + `aria-expanded` to an `<input list>` would REPLACE the
// user agent's own correct semantics with a static claim this inert markup can
// never keep true — an `aria-expanded="false"` that never becomes `true` is
// worse than the native role it overwrote. The client tier owns the full pattern
// precisely because it owns the state that makes those attributes honest.
//
// RECORDED KNOWN LIMIT (obligation 4) — `allowFreeText = false` is NOT enforced
// here and cannot be: a `<datalist>` is a suggestion list, not a constraint, and
// HTML offers no native membership check for one. The declaration is emitted as
// `data-fuaran-combobox-constrained` so a reader can see it was not silently
// dropped, and it is NOT claimed as coverage — nothing in this host reads that
// attribute. Enforcement is the server-side re-check §22 requires of any host
// that accepts submissions, which is where a constraint a client can type past
// belongs anyway.
func (r *renderer) combobox(field wire.Obj, fieldID string, kind wire.Obj, isDisabled bool) string {
	listID := fieldID + "-options"
	constrained := "true"
	if v, ok := kind.Fields["allowFreeText"].(wire.Bool); ok && bool(v) {
		constrained = "false"
	}
	value := ""
	if v, ok := r.resolve(kind.Fields["value"]).(wire.Str); ok {
		value = string(v)
	}
	inputAttrs := []attr{
		{"class", "fuaran-form-field-control fuaran-combobox-input"},
		{"id", fieldID},
		{"data-fuaran-field", fieldID},
		{"type", "text"},
		{"list", listID},
		// The browser's own history dropdown would compete with the datalist
		// popup for the same gesture.
		{"autocomplete", "off"},
		{"data-fuaran-combobox-constrained", constrained},
	}
	inputAttrs = append(inputAttrs, requiredAttr(field)...)
	inputAttrs = append(inputAttrs, attr{"value", value})
	if isDisabled {
		inputAttrs = append(inputAttrs, attr{"disabled", ""})
	}
	wrapperAttrs := []attr{{"class", "fuaran-combobox"}}
	if isDisabled {
		wrapperAttrs = append(wrapperAttrs, attr{"aria-disabled", "true"})
	}
	return element("span", wrapperAttrs,
		voidElement("input", inputAttrs)+
			element("datalist", []attr{{"id", listID}}, r.renderOptions(kind.Fields["options"], nil)))
}

func (r *renderer) fileUpload(fields map[string]wire.Value) string {
	label := element("span", []attr{{"class", "fuaran-file-upload-label"}}, escapeText(r.text(fields["label"])))
	control := voidElement("input", []attr{{"class", "fuaran-file-upload-input"}, {"type", "file"}})
	labelAttrs := []attr{{"class", "fuaran-file-upload"}}
	// Phase 1548 — one read-marker per declared ceiling (WIRE_FORMAT §3.6.23
	// obligation 4, on the §3.6.10 marker shape). This floor degrades entirely:
	// HTML has no attribute for a byte ceiling, and `multiple` is a boolean
	// rather than a count, so there is nothing a static emission could enforce.
	// The marker therefore records only THAT a ceiling was declared and never
	// its VALUE — nothing on this path can act on the number, so emitting it
	// would invite a reader to believe this tier enforces it.
	for _, m := range []struct{ member, marker string }{
		{"maxBytes", "data-fuaran-upload-max-bytes"},
		{"maxFiles", "data-fuaran-upload-max-files"},
	} {
		if _, ok := fields[m.member].(wire.Int); ok {
			labelAttrs = append(labelAttrs, attr{m.marker, "declared"})
		}
	}
	return element("label", labelAttrs, label+control)
}

// ── Visualisations ──────────────────────────────────────────────────────────

func (r *renderer) staticTableInto(sb *strings.Builder, fields map[string]wire.Value) {
	attrs := []attr{{"class", "fuaran-table"}}
	if sortable, ok := fields["sortable"].(wire.Bool); ok {
		if bool(sortable) {
			attrs = append(attrs, attr{"data-fuaran-sortable", "true"})
		} else {
			attrs = append(attrs, attr{"data-fuaran-sortable", "false"})
		}
	}
	if ds, ok := fields["defaultSort"].(wire.Obj); ok {
		column, colOK := ds.Fields["column"].(wire.Int)
		direction, dirOK := ds.Fields["direction"].(wire.Str)
		if colOK && dirOK {
			attrs = append(attrs, attr{"data-fuaran-sort-column", strconv.FormatInt(int64(column), 10)})
			attrs = append(attrs, attr{"data-fuaran-sort-direction", string(direction)})
		}
	}
	writeOpenTag(sb, "table", attrs)
	sb.WriteString("<thead><tr>")
	rowActions, hasRowAction := fields["rowAction"].(wire.Arr)
	if headers, ok := fields["headers"].(wire.Arr); ok {
		for _, h := range headers {
			sb.WriteString(`<th class="fuaran-table-header">`)
			writeEscapedText(sb, r.text(h))
			sb.WriteString("</th>")
		}
	}
	if hasRowAction {
		sb.WriteString(`<th class="fuaran-table-header"></th>`)
	}
	sb.WriteString("</tr></thead><tbody>")

	var cited map[[2]int64]wire.Obj
	if citations, ok := fields["citations"].(wire.Arr); ok && len(citations) > 0 {
		cited = make(map[[2]int64]wire.Obj, len(citations))
		for _, c := range citations {
			if citation, ok := c.(wire.Obj); ok {
				row, _ := citation.Fields["row"].(wire.Int)
				column, _ := citation.Fields["column"].(wire.Int)
				cited[[2]int64{int64(row), int64(column)}] = citation
			}
		}
	}
	if rows, ok := fields["rows"].(wire.Arr); ok {
		for i, row := range rows {
			rowArr, ok := row.(wire.Arr)
			if !ok {
				continue
			}
			sb.WriteString(`<tr class="fuaran-table-row">`)
			for j, c := range rowArr {
				var citation wire.Obj
				isCited := false
				if cited != nil {
					citation, isCited = cited[[2]int64{int64(i), int64(j)}]
				}
				if !isCited {
					sb.WriteString(`<td class="fuaran-table-cell">`)
					writeEscapedText(sb, r.text(c))
					sb.WriteString("</td>")
					continue
				}
				reference, _ := citation.Fields["reference"].(wire.Str)
				var labelText string
				if l, ok := citation.Fields["label"]; ok {
					labelText = r.text(l)
				}
				cellText := r.text(c)
				writeOpenTag(sb, "td", []attr{{"class", "fuaran-table-cell"}, {"data-fact", string(reference)}})
				if labelText != "" {
					sb.WriteString(`<span class="fuaran-cited-label">`)
					writeEscapedText(sb, labelText+" ")
					sb.WriteString("</span>")
				}
				writeEscapedText(sb, cellText)
				sb.WriteString("</td>")
			}
			if hasRowAction && i < len(rowActions) {
				if ra, ok := rowActions[i].(wire.Obj); ok {
					btnAttrs := []attr{{"class", "fuaran-grid-cell-button"}, {"type", "button"}}
					if act, ok := ra.Fields["action"].(wire.Obj); ok {
						if t, _ := act.Fields["$type"].(wire.Str); string(t) == "CommitLocal" {
							if nodeId, ok := act.Fields["nodeId"].(wire.Str); ok {
								btnAttrs = append(btnAttrs, attr{"data-fuaran-commit", string(nodeId)})
							}
						}
					}
					sb.WriteString(`<td class="fuaran-table-cell">`)
					writeTextElement(sb, "button", btnAttrs, r.text(ra.Fields["label"]))
					sb.WriteString("</td>")
				}
			}
			sb.WriteString("</tr>")
		}
	}
	sb.WriteString("</tbody></table>")
}

func seqLen(v wire.Value) int {
	if arr, ok := v.(wire.Arr); ok {
		return len(arr)
	}
	return 0
}

// gridColumns is the decoded columns list as column objects (non-objects
// dropped).
func gridColumns(v wire.Value) []wire.Obj {
	arr, ok := v.(wire.Arr)
	if !ok {
		return nil
	}
	out := make([]wire.Obj, 0, len(arr))
	for _, item := range arr {
		if col, ok := item.(wire.Obj); ok {
			out = append(out, col)
		}
	}
	return out
}

// anyFieldProjected reports whether at least one column projects its cell
// DECLARATIVELY (by `field`) rather than through a host closure.
func anyFieldProjected(columns []wire.Obj) bool {
	for _, col := range columns {
		if _, ok := col.Fields["field"].(wire.Str); ok {
			return true
		}
	}
	return false
}

// gridCellText renders one bound-grid cell, mirroring the reference host's
// renderCellValue. A column projects its cell either declaratively (`field` — a
// row property name that rides the wire) or through a host closure (`value`);
// the closure does NOT survive serialisation, so a closure-projected column has
// no server-side cell value and renders empty — exactly what the reference
// renderer does with a decoded grid, for the same reason.
func gridCellText(column wire.Obj, row wire.Obj) string {
	field, ok := column.Fields["field"].(wire.Str)
	if !ok {
		return ""
	}
	value, present := row.Fields[string(field)]
	if !present {
		return ""
	}
	switch value.(type) {
	case wire.Int, wire.Float:
		return formatNumber(column.Fields["format"], value)
	}
	return displayString(value)
}

// evalRowButton evaluates Phase 3363 (D107) declarative row-field predicates
// (whenField, whenEquals, disabledField, labelField) for one action button
// against a single resolved row — parity-locked with .NET GridModel.evalRowButton.
func evalRowButton(row wire.Obj, fallbackLabel string, fields map[string]wire.Value) (visible bool, disabled bool, label string) {
	visible = true
	if wf, ok := fields["whenField"].(wire.Str); ok {
		val, present := row.Fields[string(wf)]
		if we, hasEq := fields["whenEquals"].(wire.Str); hasEq {
			if !present || val == nil {
				visible = false
			} else if _, isNull := val.(wire.Null); isNull {
				visible = false
			} else {
				visible = displayString(val) == string(we)
			}
		} else {
			b, isBool := val.(wire.Bool)
			visible = present && isBool && bool(b)
		}
	}

	if df, ok := fields["disabledField"].(wire.Str); ok {
		if val, present := row.Fields[string(df)]; present {
			if b, isBool := val.(wire.Bool); isBool && bool(b) {
				disabled = true
			}
		}
	}

	label = fallbackLabel
	if lf, ok := fields["labelField"].(wire.Str); ok {
		if val, present := row.Fields[string(lf)]; present {
			if s, isStr := val.(wire.Str); isStr && string(s) != "" {
				label = string(s)
			}
		}
	}
	return visible, disabled, label
}

func writeRowButton(sb *strings.Builder, disabled bool, label string) {
	if disabled {
		sb.WriteString(`<button class="fuaran-grid-cell-button" disabled="">`)
	} else {
		sb.WriteString(`<button class="fuaran-grid-cell-button">`)
	}
	writeEscapedText(sb, label)
	sb.WriteString(`</button>`)
}

// boundGridInto emits the resolved rows as the reference grid's own <table> markup.
// The element shape and class vocabulary match the reference renderer's
// simple-table grid path exactly (fuaran-grid / -header / -row / -cell, a <span>
// inside each cell), which is what keeps the islands contract's mismatch-freedom
// property true for a bound grid: the client re-renders into markup it already
// agrees with rather than replacing a foreign placeholder.
//
// Phase 3363 (D107): Button and ButtonGroup cells evaluate optional declarative
// row-field predicates (whenField, whenEquals, disabledField, labelField) per row.
//
// Phase 1912 — the rows drawn are the window's. Where a window is in effect each
// carries its aria-rowindex in the whole range, and the table its aria-rowcount.
type treeGridRow struct {
	row         wire.Obj
	key         string
	level       int
	hasChildren bool
	isExpanded  bool
}

func usableTreeKey(k string) bool {
	return k != "" && k != "<closure>"
}

func projectTreeKey(row wire.Obj, field string) string {
	if field == "" {
		return ""
	}
	val, present := row.Fields[field]
	if !present || val == nil {
		return ""
	}
	if _, isNull := val.(wire.Null); isNull {
		return ""
	}
	return displayString(val)
}

func (r *renderer) readTreeGridExpandedOverride(key string, hasKey bool) (map[string]bool, bool) {
	if !hasKey {
		return nil, false
	}
	held, present := r.sources.Values[key]
	if !present {
		return nil, false
	}
	openSet := make(map[string]bool)
	if arr, ok := held.(wire.Arr); ok {
		for _, item := range arr {
			if s, ok := item.(wire.Str); ok && string(s) != "" {
				openSet[string(s)] = true
			}
		}
	}
	return openSet, true
}

func flattenTreeGridRows(rowKeyField, parentKeyField string, openSet map[string]bool, hasOverride bool, ordered []wire.Obj) []treeGridRow {
	n := len(ordered)
	if n == 0 {
		return nil
	}
	keys := make([]string, n)
	parentKeys := make([]string, n)
	keyToFirst := make(map[string]int, n)
	for i, row := range ordered {
		k := projectTreeKey(row, rowKeyField)
		p := projectTreeKey(row, parentKeyField)
		keys[i] = k
		parentKeys[i] = p
		if usableTreeKey(k) {
			if _, exists := keyToFirst[k]; !exists {
				keyToFirst[k] = i
			}
		}
	}
	rawParent := make([]int, n)
	for i, p := range parentKeys {
		rawParent[i] = -1
		if usableTreeKey(p) {
			if idx, ok := keyToFirst[p]; ok {
				rawParent[i] = idx
			}
		}
	}
	effectiveParent := make([]int, n)
	for i := 0; i < n; i++ {
		curr := rawParent[i]
		steps := 0
		onCycle := false
		for curr >= 0 && !onCycle && steps <= n {
			if curr == i {
				onCycle = true
			} else {
				curr = rawParent[curr]
				steps++
			}
		}
		if onCycle {
			effectiveParent[i] = -1
		} else {
			effectiveParent[i] = rawParent[i]
		}
	}
	childrenBuckets := make([][]int, n)
	var roots []int
	for i, pIdx := range effectiveParent {
		if pIdx < 0 {
			roots = append(roots, i)
		} else {
			childrenBuckets[pIdx] = append(childrenBuckets[pIdx], i)
		}
	}
	hasChildren := make([]bool, n)
	isExpanded := make([]bool, n)
	for i := 0; i < n; i++ {
		hc := len(childrenBuckets[i]) > 0
		hasChildren[i] = hc
		if !hasOverride {
			isExpanded[i] = hc
		} else {
			isExpanded[i] = hc && usableTreeKey(keys[i]) && openSet[keys[i]]
		}
	}
	out := make([]treeGridRow, 0, n)
	var visit func(idx, level int)
	visit = func(idx, level int) {
		out = append(out, treeGridRow{
			row:         ordered[idx],
			key:         keys[idx],
			level:       level,
			hasChildren: hasChildren[idx],
			isExpanded:  isExpanded[idx],
		})
		if isExpanded[idx] {
			for _, childIdx := range childrenBuckets[idx] {
				visit(childIdx, level+1)
			}
		}
	}
	for _, r := range roots {
		visit(r, 1)
	}
	return out
}

func (r *renderer) boundGridInto(sb *strings.Builder, columns []wire.Obj, hasRowAction bool, window presentedWindow, treeRows []treeGridRow, isTreeGrid bool, rowOffset int, hasExpandedKey bool) {
	sb.WriteString(`<table class="fuaran-grid"`)
	if count, ok := window.rowCount(); ok {
		sb.WriteString(` aria-rowcount="`)
		sb.WriteString(strconv.Itoa(count))
		sb.WriteByte('"')
	}
	if isTreeGrid {
		sb.WriteString(` role="treegrid"`)
	}
	sb.WriteString(`><thead><tr>`)
	for _, col := range columns {
		sb.WriteString(`<th class="fuaran-grid-header">`)
		writeEscapedText(sb, strValue(col.Fields["label"]))
		sb.WriteString("</th>")
	}
	sb.WriteString("</tr></thead><tbody>")
	rowClass := "fuaran-grid-row" + gridRowInteractiveClass(hasRowAction)
	for rowIndex, row := range window.rows {
		sb.WriteString(`<tr class="`)
		sb.WriteString(rowClass)
		sb.WriteByte('"')
		if index, ok := window.rowIndex(rowIndex); ok {
			sb.WriteString(` aria-rowindex="`)
			sb.WriteString(strconv.Itoa(index))
			sb.WriteByte('"')
		}
		var treeMeta *treeGridRow
		if isTreeGrid && rowOffset+rowIndex < len(treeRows) {
			treeMeta = &treeRows[rowOffset+rowIndex]
		}
		if treeMeta != nil {
			sb.WriteString(` role="row" aria-level="`)
			sb.WriteString(strconv.Itoa(treeMeta.level))
			sb.WriteByte('"')
			if treeMeta.hasChildren {
				if treeMeta.isExpanded {
					sb.WriteString(` aria-expanded="true"`)
				} else {
					sb.WriteString(` aria-expanded="false"`)
				}
				if hasExpandedKey {
					sb.WriteString(` tabindex="0"`)
				}
			}
		}
		sb.WriteByte('>')
		for colIndex, col := range columns {
			isLead := treeMeta != nil && colIndex == 0
			tdOpen := `<td class="fuaran-grid-cell">`
			if isLead {
				tdOpen = `<td class="fuaran-grid-cell fuaran-grid-cell-tree-lead">`
			}
			leadPrefix := ""
			if isLead && hasExpandedKey {
				if treeMeta.hasChildren {
					if treeMeta.isExpanded {
						leadPrefix = `<button class="fuaran-grid-tree-toggle" type="button" aria-label="Collapse row">` + "\u25BE" + `</button>`
					} else {
						leadPrefix = `<button class="fuaran-grid-tree-toggle" type="button" aria-label="Expand row">` + "\u25B8" + `</button>`
					}
				} else {
					leadPrefix = `<span class="fuaran-grid-tree-spacer" aria-hidden="true"></span>`
				}
			}
			kindObj, hasKind := col.Fields["kind"].(wire.Obj)
			ktype := ""
			if hasKind {
				ktype = kindObj.Tag
				if ktype == "" {
					ktype = strValue(kindObj.Fields["$type"])
				}
			}
			switch ktype {
			case "Button":
				sb.WriteString(tdOpen)
				sb.WriteString(leadPrefix)
				visible, disabled, label := evalRowButton(row, r.text(kindObj.Fields["label"]), kindObj.Fields)
				if visible {
					writeRowButton(sb, disabled, label)
				}
				sb.WriteString("</td>")
			case "ButtonGroup":
				sb.WriteString(tdOpen)
				sb.WriteString(leadPrefix)
				sb.WriteString(`<span class="fuaran-grid-cell-button-group">`)
				if arr, ok := kindObj.Fields["buttons"].(wire.Arr); ok {
					for _, rawItem := range arr {
						item, ok := rawItem.(wire.Obj)
						if !ok {
							continue
						}
						visible, disabled, label := evalRowButton(row, r.text(item.Fields["label"]), item.Fields)
						if visible {
							writeRowButton(sb, disabled, label)
						}
					}
				}
				sb.WriteString("</span></td>")
			default:
				sb.WriteString(tdOpen)
				sb.WriteString(leadPrefix)
				sb.WriteString(`<span>`)
				writeEscapedText(sb, gridCellText(col, row))
				sb.WriteString("</span></td>")
			}
		}
		sb.WriteString("</tr>")
	}
	sb.WriteString("</tbody></table>")
}

// ─── The row window (Phase 1892 contract; this host's adoption, Phase 1912) ──
//
// WIRE_FORMAT.md, "Row window and declared total". A DataGrid naming a
// windowStateKey presents a WINDOW of its rows; the pieces below decide which,
// in the fixed order sort → page → window, transcribed from the specification
// (and from the reference host's gridWindow / presentWindow / gridPage) so the
// corpus's grid-window/ behaviour vectors run through exactly the functions the
// renderer calls. This host is a static renderer: it performs the slice the
// seeded State determines and writes nothing back.

// gridObjRows is the resolved rows as row objects (non-objects dropped).
func gridObjRows(rows wire.Arr) []wire.Obj {
	out := make([]wire.Obj, 0, len(rows))
	for _, v := range rows {
		if row, ok := v.(wire.Obj); ok {
			out = append(out, row)
		}
	}
	return out
}

// gridJSONInt reads a JSON integer from either spelling a store holds: an Int,
// or a finite Float with no fractional part (2.0 is 2).
func gridJSONInt(v wire.Value) (int, bool) {
	switch n := v.(type) {
	case wire.Int:
		if int64(n) <= math.MaxInt32 && int64(n) >= math.MinInt32 {
			return int(n), true
		}
	case wire.Float:
		f := float64(n)
		if !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Trunc(f) && math.Abs(f) <= math.MaxInt32 {
			return int(f), true
		}
	}
	return 0, false
}

// gridSortDescriptor validates a {column, direction} descriptor: a column
// index >= 0 and a direction of asc / desc. Anything else is no sort.
func gridSortDescriptor(v wire.Value) (int, string, bool) {
	obj, ok := v.(wire.Obj)
	if !ok {
		return 0, "", false
	}
	column, colOK := gridJSONInt(obj.Fields["column"])
	direction, _ := obj.Fields["direction"].(wire.Str)
	if colOK && column >= 0 && (direction == "asc" || direction == "desc") {
		return column, string(direction), true
	}
	return 0, "", false
}

// effectiveGridSort is the grid's order: the sortStateKey slot decides, and a
// declared defaultSort fills only the not-yet-sorted case (nothing held at the
// key). A key holding something that is not a usable descriptor is the
// AUTHORED order.
func (r *renderer) effectiveGridSort(fields map[string]wire.Value) (int, string, bool) {
	column, direction, declared := gridSortDescriptor(fields["defaultSort"])
	key, ok := fields["sortStateKey"].(wire.Str)
	if !ok {
		return column, direction, declared
	}
	held, present := r.sources.Values[string(key)]
	if !present {
		return column, direction, declared
	}
	return gridSortDescriptor(held)
}

// gridCellRank orders cell kinds: numbers, booleans, text; anything else
// (absent, null, a structure) is EMPTY and sorts last in both directions.
func gridCellRank(v wire.Value) int {
	switch v.(type) {
	case wire.Int, wire.Float:
		return 0
	case wire.Bool:
		return 1
	case wire.Str:
		return 3
	}
	return 4
}

// gridSortKey is what a row sorts by, read once per sort: its cell's rank and a
// number that orders the cells of one rank.
type gridSortKey struct {
	rank   int
	number float64
}

// gridSortKeys is the key of each row's cell under field.
func gridSortKeys(rows []wire.Obj, field string) []gridSortKey {
	keys := make([]gridSortKey, len(rows))
	var texts []dataframe.Cell
	var textRows []int
	for i, row := range rows {
		cell := row.Fields[field]
		keys[i].rank = gridCellRank(cell)
		switch v := cell.(type) {
		case wire.Int:
			keys[i].number = float64(v)
		case wire.Float:
			keys[i].number = float64(v)
		case wire.Bool:
			if v {
				keys[i].number = 1
			}
		case wire.Str:
			texts, textRows = append(texts, dataframe.CellStr(string(v))), append(textRows, i)
		}
	}
	if len(texts) > 0 {
		for i, place := range textRanks(texts) {
			keys[textRows[i]].number = float64(place.Value.(int64))
		}
	}
	return keys
}

// textRanks is the place of each text in the order of their lower-cased values,
// equal ones sharing a place. The evaluator lowers and orders them, so a pipeline
// that derives `lower` and sorts by it gives the grid's order. It refuses no column
// whose cells are all text, so a refusal is a defect in the pipeline below.
func textRanks(texts []dataframe.Cell) []dataframe.Cell {
	ranked, err := dataframe.EvalPipeline([]dataframe.Transform{
		dataframe.Derive{Name: "lower", Expr: dataframe.ApplyFn{Fn: "lower", Args: []dataframe.ColExpr{dataframe.Col{Name: "text"}}}},
		dataframe.Window{Spec: dataframe.WindowSpec{OrderBy: []dataframe.OrderKey{{Col: "lower", Dir: "asc"}}, Fn: "rank", Of: "lower", As: "rank"}},
	}, dataframe.Table{
		Schema:  dataframe.Schema{{Name: "text", Type: dataframe.TypeString}},
		Columns: []dataframe.Column{{Name: "text", Type: dataframe.TypeString, Cells: texts}},
	})
	if err != nil {
		panic("the grid's order of text was refused: " + err.Error())
	}
	return ranked.Columns[len(ranked.Columns)-1].Cells
}

func sortGridOrder(columns []wire.Obj, column int, direction string, rows []wire.Obj) ([]int, bool) {
	if column >= len(columns) {
		return nil, false
	}
	field, ok := columns[column].Fields["field"].(wire.Str)
	if !ok {
		return nil, false
	}
	sign := 1
	if direction == "desc" {
		sign = -1
	}
	keys := gridSortKeys(rows, string(field))
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := keys[order[i]], keys[order[j]]
		switch {
		case a.rank == 4 || b.rank == 4:
			return a.rank < b.rank
		case a.rank != b.rank:
			return sign*(a.rank-b.rank) < 0
		case sign < 0:
			return a.number > b.number
		}
		return a.number < b.number
	})
	return order, true
}

// sortGridRows sorts rows STABLY by a descriptor over the columns' field names.
// A column index outside the set, or a column with no field, leaves the
// authored order standing; empty cells sort last in both directions.
func sortGridRows(columns []wire.Obj, column int, direction string, rows []wire.Obj) []wire.Obj {
	order, ok := sortGridOrder(columns, column, direction, rows)
	if !ok {
		return append([]wire.Obj(nil), rows...)
	}
	out := make([]wire.Obj, len(rows))
	for i, from := range order {
		out[i] = rows[from]
	}
	return out
}

// sourceHostSlicesOn reports whether this source slices HOST-side on key: a
// Query whose dependsOn names it re-runs on a change and returns the slice (the
// page rule, and the window rule on the other key).
func sourceHostSlicesOn(source wire.Value, key string) bool {
	query, ok := source.(wire.Obj)
	if !ok || query.Tag != "Query" {
		return false
	}
	deps, _ := query.Fields["dependsOn"].(wire.Arr)
	for _, d := range deps {
		if s, ok := d.(wire.Str); ok && string(s) == key {
			return true
		}
	}
	return false
}

// gridPageCountOf is how many pages a row count divides into — at least one.
func gridPageCountOf(pageSize, rowCount int) int {
	if pageSize <= 0 {
		return 1
	}
	return max(1, (rowCount+pageSize-1)/pageSize)
}

// sliceGridRowsToPage is the rows on page (1-based) at pageSize, after
// clamping to the last page.
func sliceGridRowsToPage(pageSize, page int, rows []wire.Obj) []wire.Obj {
	if pageSize <= 0 {
		return rows
	}
	clamped := min(max(1, page), gridPageCountOf(pageSize, len(rows)))
	start := min(len(rows), (clamped-1)*pageSize)
	end := min(len(rows), start+pageSize)
	return rows[start:end]
}

// gridPageState is the page a paged grid shows and the last page it can name
// (hasLast false where a host-paged grid declares no total, so its pager keeps
// to previous/next).
type gridPageState struct {
	size, page int
	hostPages  bool
	lastPage   int
	hasLast    bool
}

// gridPage is the page rule plus the declared total. A client-paged grid
// counts its own rows; a host-paged grid clamps and states a page count only
// when the document declares rowTotal. ok is false for a grid that does not
// page.
func (r *renderer) gridPage(fields map[string]wire.Value, rowCount int) (gridPageState, bool) {
	key, keyOK := fields["pageStateKey"].(wire.Str)
	size, sizeOK := gridJSONInt(fields["pageSize"])
	if !keyOK || !sizeOK || size <= 0 {
		return gridPageState{}, false
	}
	requested := 1
	if held, ok := r.sources.Values[string(key)].(wire.Obj); ok {
		if p, ok := gridJSONInt(held.Fields["page"]); ok && p >= 1 {
			requested = p
		}
	}
	st := gridPageState{size: size, hostPages: sourceHostSlicesOn(fields["source"], string(key))}
	if st.hostPages {
		if total, ok := r.resolveRowTotal(fields["rowTotal"]); ok {
			st.lastPage, st.hasLast = gridPageCountOf(size, total), true
		}
	} else {
		st.lastPage, st.hasLast = gridPageCountOf(size, rowCount), true
	}
	st.page = max(1, requested)
	if st.hasLast {
		st.page = min(st.page, st.lastPage)
	}
	return st, true
}

// gridRowWindow is a validated window descriptor.
type gridRowWindow struct{ offset, count int }

// gridWindowOfValue validates a window descriptor: usable only as an object
// whose offset is an integer >= 0 and whose count an integer >= 1. Every other
// shape is NO window, so no malformed value can hide a row.
func gridWindowOfValue(v wire.Value) (gridRowWindow, bool) {
	obj, ok := v.(wire.Obj)
	if !ok {
		return gridRowWindow{}, false
	}
	offset, offOK := gridJSONInt(obj.Fields["offset"])
	count, countOK := gridJSONInt(obj.Fields["count"])
	if offOK && countOK && offset >= 0 && count >= 1 {
		return gridRowWindow{offset, count}, true
	}
	return gridRowWindow{}, false
}

// resolveRowTotal resolves a declared rowTotal: an integer >= 0, or ok false —
// no declared total, so the total is unknown rather than guessed. A fractional
// or negative value is refused.
func (r *renderer) resolveRowTotal(binding wire.Value) (int, bool) {
	if binding == nil {
		return 0, false
	}
	n, ok := gridJSONInt(r.scalarNumber(binding))
	if !ok || n < 0 {
		return 0, false
	}
	return n, true
}

// presentedWindow is the window a grid presents: its rows, the index of the
// first in the range, the range's size (hasTotal false where it is unknown),
// and whether a window is in effect at all.
type presentedWindow struct {
	rows     []wire.Obj
	offset   int
	total    int
	hasTotal bool
	windowed bool
}

// presentGridWindow is the window a grid presents over rows (the range it
// holds after sort and page). A host-windowed grid slices nothing: the rows ARE
// the window, its position is the descriptor's offset (0 where there is none
// yet) and its total the declared one. Otherwise the offset clamps to
// min(offset, max(0, n - count)) — a window past the end presents the last
// full window — and the total is the range's own row count.
func presentGridWindow(hostWindows bool, total int, hasTotal bool, window gridRowWindow, hasWindow bool, rows []wire.Obj) presentedWindow {
	if hostWindows {
		offset := 0
		if hasWindow {
			offset = window.offset
		}
		return presentedWindow{rows: rows, offset: offset, total: total, hasTotal: hasTotal, windowed: true}
	}
	n := len(rows)
	if !hasWindow {
		return presentedWindow{rows: rows, total: n, hasTotal: true}
	}
	offset := min(window.offset, max(0, n-window.count))
	end := min(n, offset+window.count)
	return presentedWindow{rows: rows[offset:end], offset: offset, total: n, hasTotal: true, windowed: true}
}

// rowCount is the table's aria-rowcount: the total plus the header row, -1
// where the total is unknown; ok false where no window is in effect.
func (w presentedWindow) rowCount() (int, bool) {
	if !w.windowed {
		return 0, false
	}
	if !w.hasTotal {
		return -1, true
	}
	return w.total + 1, true
}

// rowIndex is a presented row's aria-rowindex (its 0-based index in the range
// plus 2, the header being row 1); ok false where no window is in effect.
func (w presentedWindow) rowIndex(i int) (int, bool) {
	if !w.windowed {
		return 0, false
	}
	return w.offset + i + 2, true
}

// slicedGrid renders a bound grid's rows: sort (the effective order of
// sortStateKey over defaultSort), then page (only where the grid holds its whole
// set), then window (only for a grid naming a windowStateKey), all from the seeded
// State. A paged grid carries the pager, inert here (this host writes nothing
// back); a host-paged grid states its page count only when the document declares
// rowTotal. A grid declaring none of these renders its rows as they came. Phase
// 1912 built this for the windowed grid alone; Phase 3290 runs every bound grid
// through it, so a sorted or paged grid presents the rows the reference presents.
func (r *renderer) slicedGridInto(sb *strings.Builder, columns []wire.Obj, rows wire.Arr, fields map[string]wire.Value, hasRowAction bool) {
	ordered := gridObjRows(rows)
	if column, direction, ok := r.effectiveGridSort(fields); ok {
		if order, sorted := sortGridOrder(columns, column, direction, ordered); sorted {
			permuted := make([]wire.Obj, len(ordered))
			for i, from := range order {
				permuted[i] = ordered[from]
			}
			ordered = permuted
		}
	}
	var treeRows []treeGridRow
	parentKeyField, isTreeGrid := fields["parentKeyField"].(wire.Str)
	expandedKey, hasExpandedKey := fields["expandedStateKey"].(wire.Str)
	if isTreeGrid {
		rowKeyField, _ := fields["rowKeyField"].(wire.Str)
		openSet, hasOverride := r.readTreeGridExpandedOverride(string(expandedKey), hasExpandedKey)
		treeRows = flattenTreeGridRows(string(rowKeyField), string(parentKeyField), openSet, hasOverride, ordered)
		flattened := make([]wire.Obj, len(treeRows))
		for i, tr := range treeRows {
			flattened[i] = tr.row
		}
		ordered = flattened
	}
	windowKey, windowed := fields["windowStateKey"].(wire.Str)
	hostWindows := windowed && sourceHostSlicesOn(fields["source"], string(windowKey))
	page, paged := r.gridPage(fields, len(ordered))
	pageSliced := paged && !page.hostPages && !hostWindows
	pageRows := ordered
	pageOffset := 0
	if pageSliced {
		pageRows = sliceGridRowsToPage(page.size, page.page, ordered)
		pageOffset = (page.page - 1) * page.size
	}
	window := presentedWindow{rows: pageRows}
	if windowed {
		total, hasTotal := 0, false
		if hostWindows {
			total, hasTotal = r.resolveRowTotal(fields["rowTotal"])
		}
		descriptor, hasWindow := gridWindowOfValue(r.sources.Values[string(windowKey)])
		window = presentGridWindow(hostWindows, total, hasTotal, descriptor, hasWindow, pageRows)
	}
	rowOffset := pageOffset
	if windowed && !hostWindows {
		rowOffset += window.offset
	}
	if !paged {
		r.boundGridInto(sb, columns, hasRowAction, window, treeRows, isTreeGrid, rowOffset, hasExpandedKey)
		return
	}
	sb.WriteString(`<div class="fuaran-grid-paged">`)
	r.boundGridInto(sb, columns, hasRowAction, window, treeRows, isTreeGrid, rowOffset, hasExpandedKey)
	status := "Page " + strconv.Itoa(page.page)
	if page.hasLast {
		status += " of " + strconv.Itoa(page.lastPage)
	}
	sb.WriteString(`<nav class="fuaran-grid-pager" aria-label="Pagination"><button class="fuaran-grid-pager-step" type="button" disabled="">Previous</button>`)
	writeTextElement(sb, "span", []attr{{"class", "fuaran-grid-pager-status"}, {"aria-live", "polite"}}, status)
	sb.WriteString(`<button class="fuaran-grid-pager-step" type="button" disabled="">Next</button></nav></div>`)
}

// dataGridInto: a static read-only grid renders the semantic <table>.
func (r *renderer) dataGridInto(sb *strings.Builder, fields map[string]wire.Value) {
	if staticRows, ok := fields["staticRows"].(wire.Obj); ok {
		r.staticTableInto(sb, staticRows.Fields)
		return
	}
	resolved := r.source(fields["source"])
	columns := gridColumns(fields["columns"])
	if rows, ok := resolved.(wire.Arr); ok && anyFieldProjected(columns) {
		_, hasRowAction := fields["onRowClick"]
		r.slicedGridInto(sb, columns, rows, fields, hasRowAction)
		return
	}
	count := seqLen(resolved)
	writeTextElement(sb, "div", []attr{
		{"class", "fuaran-grid fuaran-grid-ssr-placeholder"},
		{"data-fuaran-ssr-placeholder", "DataGrid"},
		{"data-fuaran-row-count", strconv.Itoa(count)},
	}, "[Grid: "+strconv.Itoa(count)+" rows "+emDash+" hydrates client-side]")
}

// chart is the go host's Chart arm. Chart-lowering posture (Phase 551):
// fuaran-go is REQUIRE-PRE-LOWERED. A raw Chart node reaching this headless SSR
// boundary is NOT lowered in-host to a Drawing; it renders a documented typed
// passthrough — a marked client-hydration placeholder (a fuaran-chart-ssr-placeholder
// div carrying data-fuaran-ssr-placeholder="Chart" + a data-fuaran-row-count and a
// visible "[Chart: N rows — hydrates client-side]" fallback), never a silent empty
// region. The contract: a go SSR consumer that wants a rendered chart pre-lowers the
// Chart to a Drawing (which this renderer DOES lower — see drawing()), or a conformant
// client renders the emitted wire. This is the cheap posture, justified by the host's
// headless-orchestrator role: go emits static output but paints no client-library
// visualisation in-host (a chart hydrates client-side), so in-host Chart→Drawing
// lowering earns no rendered pixel here (unlike the fuaran-rs WASM client, which
// lowers in-host so its browser renderer reaches chart parity). Demand-gated per the
// phase: revisit if a go SSR consumer needs in-host lowering. Pinned by
// TestChartRequiresPreLoweredPosture in render_test.go.
//
// THE DATA TABLE (Phase 2804) IS A DECLARED GAP ON THIS HOST. The lowering hosts
// offer a lowered chart's values as a "View as table" disclosure the drawing names
// in aria-details (the reference's Phase 2776). This host offers none, for a
// structural reason rather than a deferred one: a PRE-LOWERED chart reaches it as a
// Drawing, which carries marks and their tip text, never the rows or the plotted
// fields a table is made of; and a raw Chart's rows reach only this placeholder,
// where a table would need the lowering's own value formatting (each cell is the
// hover tip's exact readout under the chart's declared format), which a
// require-pre-lowered host does not carry. A table drawn here would be a second,
// partial lowering. A consumer that needs the table renders the chart on a lowering
// host. The capability manifest has no member for renderer chrome, so the gap is
// declared here and pinned by TestChartDataTableIsADeclaredGap.
func (r *renderer) chart(fields map[string]wire.Value) string {
	count := seqLen(r.source(fields["source"]))
	titleHTML := ""
	if title, ok := fields["title"]; ok {
		titleHTML = textElement("div", []attr{{"class", "fuaran-chart-title"}}, r.text(title))
	}
	body := element("div", []attr{{"class", "fuaran-chart-placeholder"}},
		escapeText("[Chart: "+strconv.Itoa(count)+" rows "+emDash+" hydrates client-side]"))
	return element("div", []attr{
		{"class", "fuaran-chart fuaran-chart-ssr-placeholder"},
		{"data-fuaran-ssr-placeholder", "Chart"},
		{"data-fuaran-row-count", strconv.Itoa(count)},
	}, titleHTML+body)
}

// mapVis is the reference host's ruled Map (its 0.98.0 R12, Phase 2391): the
// loading slot while the source is unresolved, else the served placeholder,
// carrying one `li` per marker once the markers resolve.
func (r *renderer) mapVis(node wire.Node, fields map[string]wire.Value) string {
	resolved := r.source(fields["source"])
	if resolved == nil {
		if loading, ok := r.stateLoading(node); ok {
			return r.renderNode(loading)
		}
	}
	var markers []wire.Obj
	if arr, ok := resolved.(wire.Arr); ok {
		for _, m := range arr {
			if obj, ok := m.(wire.Obj); ok {
				markers = append(markers, obj)
			}
		}
	}
	count := strconv.Itoa(len(markers))
	inner := escapeText("[Map: " + count + " markers " + emDash + " hydrates client-side]")
	if len(markers) > 0 {
		var items strings.Builder
		for _, m := range markers {
			items.WriteString(textElement("li", []attr{{"class", "fuaran-map-marker"}}, markerText(m)))
		}
		inner += element("ul", []attr{{"class", "fuaran-map-marker-list"}}, items.String())
	}
	return element("div", []attr{
		{"class", "fuaran-map fuaran-map-ssr-placeholder"},
		{"data-fuaran-ssr-placeholder", "Map"},
		{"data-fuaran-marker-count", count},
	}, inner)
}

// markerText is one Map marker as the reference host serves it:
// `label @ (lat, lon)`, each coordinate to four decimal places.
func markerText(marker wire.Obj) string {
	coord := func(v wire.Value) string {
		f := 0.0
		switch n := v.(type) {
		case wire.Int:
			f = float64(n)
		case wire.Float:
			f = float64(n)
		}
		return strconv.FormatFloat(f, 'f', 4, 64)
	}
	label, _ := marker.Fields["label"].(wire.Str)
	return string(label) + " @ (" + coord(marker.Fields["latitude"]) + ", " + coord(marker.Fields["longitude"]) + ")"
}

// ── Structural ──────────────────────────────────────────────────────────────

// switchKind resolves the initial state value at stateKey from the host
// sources and renders the first case whose match equals its string form
// (first-match-wins), else the default. Server + client first render read the
// same initial state → hydration parity. Phase 768 — a non-State selector
// rides the `on` field and resolves through the shared binding resolver (an
// unwritten Selection falls back to its declared defaultValue), so SSR renders
// the branch the client's first render will.
func (r *renderer) switchKindInto(sb *strings.Builder, fields map[string]wire.Value) {
	valueStr := ""
	selectorResolved := false
	if key, ok := fields["stateKey"].(wire.Str); ok {
		if current, found := r.sources.Values[string(key)]; found {
			valueStr = displayString(current)
			selectorResolved = true
		}
	} else if on, ok := fields["on"]; ok {
		if resolved, ok := r.scalarText(on); ok {
			valueStr = resolved
			selectorResolved = true
		}
	}
	if child, ok := r.switchCase(fields["cases"], valueStr, selectorResolved); ok {
		r.renderNodeInto(sb, child)
		return
	}
	if def, ok := asNode(fields["default"]); ok {
		r.renderNodeInto(sb, def)
	}
}

func (r *renderer) fragmentRefInto(sb *strings.Builder, refID string, fields map[string]wire.Value) {
	name, ok := fields["name"].(wire.Str)
	if !ok {
		return
	}
	fragName := string(name)
	if r.expanding[fragName] {
		writeTextElement(sb, "div", []attr{
			{"class", "fuaran-fragment-cycle-placeholder"},
			{"data-fuaran-fragment-cycle", fragName},
		}, "[fuaran:fragment cycle '"+fragName+"']")
		return
	}
	if r.expandedNodes >= wire.MaxNodes {
		writeTextElement(sb, "div", []attr{
			{"class", "fuaran-depth-exceeded"},
			{"data-fuaran-fragment-budget", "exceeded"},
			{"role", "note"},
		}, "[subtree omitted: expanded fragment budget exceeds MaxNodes = "+strconv.Itoa(wire.MaxNodes)+"]")
		return
	}
	if body, found := r.fragments[fragName]; found {
		if r.expanding == nil {
			r.expanding = make(map[string]bool)
		}
		r.expanding[fragName] = true
		prevPrefix := r.idPrefix
		if refID != "" {
			r.idPrefix = refID
		}
		defer func() {
			delete(r.expanding, fragName)
			r.idPrefix = prevPrefix
		}()
		r.renderNodeInto(sb, body)
		return
	}
	writeTextElement(sb, "div", []attr{
		{"class", "fuaran-fragment-unresolved-placeholder"},
		{"data-fuaran-fragment-unresolved", fragName},
	}, "[fuaran:fragment unresolved '"+fragName+"']")
}

// custom is the identity-only placeholder (WIRE_FORMAT.md 25.7): the class
// fragment is sanitised as the kind class's is, the data attributes and the
// text keep the raw ids. Pinned by the corpus's custom-placeholder family.
func (r *renderer) custom(fields map[string]wire.Value) string {
	moduleID := strValue(fields["moduleId"])
	componentID := strValue(fields["componentId"])
	return textElement("div", []attr{
		{"class", "fuaran-kind-custom-placeholder fuaran-custom-" + sanitiseClassFragment(moduleID) + "-" + sanitiseClassFragment(componentID)},
		{"data-fuaran-custom-module", moduleID},
		{"data-fuaran-custom-component", componentID},
	}, "[fuaran:custom "+moduleID+"."+componentID+"]")
}

// RenderHTML renders a decoded Node tree to a body-fragment HTML string.
// Sources is an optional host-supplied binding map (binding key → value) used
// to resolve non-Static bindings; the headless baseline works with nil,
// resolving Static bindings and placeholdering the rest.
//
// The destination policy is the ambient DenyNonLocalEgress (WIRE_FORMAT.md
// §14.1): a decoded tree may point at its own origin and nowhere else, with
// no caller opt-in required. A host that needs a wider posture reaches for
// RenderHTMLWithEgress BY NAME.
//
// The error is the FIRST binding-resolution error the render met (Phase 1667) —
// a decoded Binding.Computed, whose whole payload is a host closure that erases
// on the wire, so WIRE_FORMAT.md §5 says it resolves to an error naming its
// replacements and never to a value. It is returned ALONGSIDE the HTML rather
// than instead of it: the render is a pure function of the tree and completes,
// and a caller gets both what could be rendered and the reason the rest could
// not. Classify it with errors.Is against ErrDecodedComputed.
func RenderHTML(node wire.Node, sources BindingSources) (string, error) {
	return RenderHTMLWithEgress(node, sources, DenyNonLocalEgress())
}

// RenderHTMLWithEgress is RenderHTML with an EXPLICIT destination policy — the
// named opt-out from the ambient default-deny (WIRE_FORMAT.md §14.1).
//
// A separate entry point rather than an optional parameter, and named rather
// than inferred, for the reason every posture inversion in this package is: a
// grep for this function (or for `permissive`) finds every host that has
// widened its egress, so the choice is visible in the host's own source instead
// of inherited silently. Passing DenyNonLocalEgress here is exactly RenderHTML.
//
// Three postures a host reaches for, in descending order of how much they
// should have to justify:
//
//   - renderer.DenyNonLocalEgress().AllowOrigin(renderer.HostSuffix("cdn.example"), renderer.EgressMedia)
//     — the shape to prefer. Declares WHAT may be reached and FOR WHAT, and
//     stays default-deny for everything else.
//   - DenyNonLocalEgress() with AllowNonNetwork set — the narrowest fix for a
//     surface whose only external destination is a mailto: / tel: link.
//   - PermissiveEgress() — every destination, for a HAND-AUTHORED tree where
//     the author is the trust boundary. Correct for a catalog or a sample;
//     wrong for anything that renders a decoded tree.
func RenderHTMLWithEgress(node wire.Node, sources BindingSources, policy EgressPolicy) (string, error) {
	fragments := make(map[string]wire.Node)
	collectFragments(node, fragments)
	// WIRE_FORMAT.md §24.4 — the whole tree's `Binding.State` declarations seed
	// their slots BEFORE any binding resolves, so a reader that carries no data
	// of its own reads what a sibling declared. Laid UNDER the caller's own
	// sources: a seed is never an override. See seeds.go.
	r := &renderer{sources: WithStateSeeds(node, sources), fragments: fragments, egress: policy}
	var sb strings.Builder
	sb.Grow(4096)
	r.renderNodeInto(&sb, node)
	return sb.String(), r.err
}

var (
	rootThemeOnce sync.Once
	rootThemeVars map[string]string
	rootBlockRe   = regexp.MustCompile(`(?s):root\s*\{(.*?)\n\}`)
	cssCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	rootDeclRe    = regexp.MustCompile(`(--fuaran-[a-z0-9-]+)\s*:\s*([^;]+);`)
)

func defaultRootThemeVars() map[string]string {
	rootThemeOnce.Do(func() {
		rootThemeVars = make(map[string]string, 191)
		m := rootBlockRe.FindStringSubmatch(ReferenceCSS())
		if len(m) < 2 {
			return
		}
		body := cssCommentRe.ReplaceAllString(m[1], "")
		for _, decl := range rootDeclRe.FindAllStringSubmatch(body, -1) {
			if len(decl) >= 3 {
				rootThemeVars[strings.TrimSpace(decl[1])] = strings.TrimSpace(decl[2])
			}
		}
	})
	return rootThemeVars
}

func rootAnchorVarName(name string) string {
	if strings.HasPrefix(name, "--fuaran-") {
		return "--fuaran-root-" + name[len("--fuaran-"):]
	}
	return name
}

func mergeThemeScopeFromStyle(outer map[string]string, themeStyle string) map[string]string {
	merged := make(map[string]string, len(outer)+4)
	for k, v := range outer {
		merged[k] = v
	}
	for _, part := range strings.Split(themeStyle, ";") {
		if idx := strings.IndexByte(part, ':'); idx > 0 {
			merged[part[:idx]] = part[idx+1:]
		}
	}
	return merged
}

func formatThemeScopeStyle(scope map[string]string) string {
	if len(scope) == 0 {
		return ""
	}
	keys := make([]string, 0, len(scope))
	for k := range scope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ":" + scope[k]
	}
	return strings.Join(parts, ";")
}

func formatMountReanchorStyle(scope map[string]string) string {
	if len(scope) == 0 {
		return ""
	}
	defaults := defaultRootThemeVars()
	keys := make([]string, 0, len(scope))
	for k := range scope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		if defVal, ok := defaults[k]; ok {
			parts[i] = k + ":var(" + rootAnchorVarName(k) + ", " + defVal + ")"
		} else {
			parts[i] = k + ":initial"
		}
	}
	return strings.Join(parts, ";")
}

func (r *renderer) mountInto(sb *strings.Builder, fields map[string]wire.Value) {
	scopeID := ""
	if s, ok := fields["scopeId"].(wire.Str); ok {
		scopeID = string(s)
	}
	attrs := []attr{
		{"class", "fuaran-mount-placeholder"},
		{"data-fuaran-mount-scope", scopeID},
	}
	if reanchor := formatMountReanchorStyle(r.themeScope); reanchor != "" {
		attrs = append(attrs, attr{"style", reanchor})
	}
	writeTextElement(sb, "div", attrs, "[fuaran:mount '"+scopeID+"' — guest loader not attached]")
}
