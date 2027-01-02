package serverdriven

import (
	"encoding/json"
	"sort"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The authority gate — parity with the sibling Rust host's, which vets every op
// a handler produces before it can touch the tree.
//
// The structural checks (unknown node, illegitimate event) are the trust
// boundary on what the CLIENT sends. This is the boundary on what the HANDLER
// returns, and the two are not the same question: a handler is host code, but
// it routinely computes ops from client-supplied values, so "the host wrote
// this function" is not the same as "the host intended this particular mount".
// A Mount declares the capabilities its guest needs; the gate decides, per
// mount, whether the host granted them — denying by default anything not
// explicitly granted.
//
// The gate is OPT-IN on this host, which differs from the sibling's
// grant-nothing default, and the difference is deliberate rather than a
// weakening. Go's driver has shipped without a gate, so a zero-valued Session
// that suddenly denied every mount would break working hosts silently at
// runtime rather than at compile time. WithCapabilityGate is the act that turns
// it on; once on, it denies by default exactly as the sibling does.

// CapabilityGate is a host authority context: the set of capability ids the
// host grants. The zero value grants nothing.
type CapabilityGate struct {
	grants map[string]struct{}
}

// NewCapabilityGate builds a gate granting exactly the given capability ids.
func NewCapabilityGate(capabilities ...string) CapabilityGate {
	grants := make(map[string]struct{}, len(capabilities))
	for _, c := range capabilities {
		grants[c] = struct{}{}
	}
	return CapabilityGate{grants: grants}
}

// Grant adds one capability, returning the widened gate (builder-style).
func (g CapabilityGate) Grant(capability string) CapabilityGate {
	grants := make(map[string]struct{}, len(g.grants)+1)
	for c := range g.grants {
		grants[c] = struct{}{}
	}
	grants[capability] = struct{}{}
	return CapabilityGate{grants: grants}
}

// Allows reports whether this exact capability id is granted.
func (g CapabilityGate) Allows(capability string) bool {
	_, ok := g.grants[capability]
	return ok
}

// DecideMount returns the ungranted capabilities a Mount declares — empty when
// every one is granted. Deduped and sorted, so a refusal message is stable
// whatever order the document listed them in.
func (g CapabilityGate) DecideMount(mount wire.Obj) []string {
	return g.missingFrom(mount.Fields["capabilities"])
}

// AuditMounts returns, in document order, each Mount node's id paired with the
// capabilities the gate withholds from it — the "which guests are live, which
// are blocked" view.
func (g CapabilityGate) AuditMounts(tree wire.Node) []MountDecision {
	var out []MountDecision
	walkNodes(tree, func(n wire.Node) {
		if n.Kind.Tag == "Mount" {
			out = append(out, MountDecision{NodeID: n.ID, Missing: g.DecideMount(n.Kind)})
		}
	})
	return out
}

// MountDecision is one Mount's verdict: the node id and the capabilities the
// gate withholds (empty = allowed).
type MountDecision struct {
	NodeID  string
	Missing []string
}

// Allowed reports whether the mount is permitted.
func (d MountDecision) Allowed() bool { return len(d.Missing) == 0 }

// missingFrom reads a capabilities value — an array of strings on the wire —
// and returns the ungranted ids.
//
// A value that is not an array of strings contributes NOTHING rather than
// being treated as "no capabilities declared". The decoder has already refused
// a malformed Mount by the time an op reaches here, so this is a total-function
// tail rather than a check; making it silently permissive would be the one
// reading that turns a decode failure into a grant.
func (g CapabilityGate) missingFrom(value wire.Value) []string {
	arr, ok := value.(wire.Arr)
	if !ok {
		return nil
	}
	seen := make(map[string]struct{}, len(arr))
	var missing []string
	for _, item := range arr {
		id, ok := item.(wire.Str)
		if !ok {
			continue
		}
		if g.Allows(string(id)) {
			continue
		}
		if _, dup := seen[string(id)]; dup {
			continue
		}
		seen[string(id)] = struct{}{}
		missing = append(missing, string(id))
	}
	sort.Strings(missing)
	return missing
}

// opMissingCapabilities collects every capability an op's introduced nodes
// declare and the gate withholds — across InsertChild, ReplaceRoot, and
// recursively through Batch. Ops that introduce no gated surface contribute
// nothing.
func (g CapabilityGate) opMissingCapabilities(op wire.Obj) []string {
	seen := map[string]struct{}{}
	var collect func(value wire.Value)
	collect = func(value wire.Value) {
		if node, ok := asNode(value); ok {
			walkNodes(node, func(n wire.Node) {
				if n.Kind.Tag != "Mount" {
					return
				}
				for _, id := range g.DecideMount(n.Kind) {
					seen[id] = struct{}{}
				}
			})
			return
		}
	}

	var walkOp func(o wire.Obj)
	walkOp = func(o wire.Obj) {
		switch o.Tag {
		case "Batch":
			if inner, ok := o.Fields["ops"].(wire.Arr); ok {
				for _, item := range inner {
					if innerOp, ok := item.(wire.Obj); ok {
						walkOp(innerOp)
					}
				}
			}
		default:
			// The two op positions that INTRODUCE a node, per the op schema
			// (wire/op.go): InsertChild.child and ReplaceRoot.node. Every other
			// op addresses nodes already in the tree, which the gate
			// vetted when they arrived — re-vetting a move or a removal would
			// deny on a grant that was never at issue.
			for _, key := range []string{"child", "node"} {
				if v, ok := o.Fields[key]; ok {
					collect(v)
				}
			}
		}
	}
	walkOp(op)

	missing := make([]string, 0, len(seen))
	for id := range seen {
		missing = append(missing, id)
	}
	sort.Strings(missing)
	return missing
}

// walkNodes visits a node and every node it holds, through every position
// (ops.ReachKeyed): a Mount carried in another's slot input, a fragment's slot
// argument or an envelope fallback is introduced as surely as a child is.
func walkNodes(node wire.Node, visit func(wire.Node)) {
	visit(node)
	for _, child := range ops.Children(node, ops.ReachKeyed) {
		walkNodes(child, visit)
	}
}

// ── Inbound availability gate: shown + enabled checks (Phase 3354) ──────────
//
// Runs immediately after node existence (ops.FindNode) and before event
// legitimacy, matching the .NET server-driven gate order:
//   existence -> shown -> enabled -> event -> payload -> host policy.

func checkNodeAvailability(tree wire.Node, sources renderer.BindingSources, node wire.Node, ev Event) *Reject {
	if _, shown := tryFindShown(tree, sources, ev.NodeID); !shown {
		detail := hiddenDetail(tree, sources, ev.NodeID)
		if detail == "" {
			detail = "node is not shown"
		}
		return &Reject{
			Reason:  ReasonNodeUnavailable,
			NodeID:  ev.NodeID,
			Message: "node '" + ev.NodeID + "' is unavailable: " + detail,
		}
	}
	if detail := disabledDetail(node, sources, ev); detail != "" {
		return &Reject{
			Reason:  ReasonNodeUnavailable,
			NodeID:  ev.NodeID,
			Message: "node '" + ev.NodeID + "' is unavailable: " + detail,
		}
	}
	return nil
}

func isDisabledBinding(v wire.Value, sources renderer.BindingSources) bool {
	if v == nil {
		return false
	}
	b, ok, _ := renderer.ResolveBool(v, sources)
	return ok && b
}

func isDisclosureOpen(fields map[string]wire.Value, sources renderer.BindingSources) bool {
	if v, ok := fields["open"]; ok && v != nil {
		if b, resolved, _ := renderer.ResolveBool(v, sources); resolved {
			return b
		}
	}
	if d, ok := fields["defaultOpen"].(wire.Bool); ok {
		return bool(d)
	}
	return false
}

func isModalOpen(fields map[string]wire.Value, sources renderer.BindingSources) bool {
	if v, ok := fields["open"]; ok && v != nil {
		if b, resolved, _ := renderer.ResolveBool(v, sources); resolved {
			return b
		}
	}
	return false
}

func orderedChildren(fields map[string]wire.Value) []wire.Node {
	arr, ok := fields["children"].(wire.Arr)
	if !ok {
		return nil
	}
	out := make([]wire.Node, 0, len(arr))
	for _, item := range arr {
		if n, ok := asNode(item); ok {
			out = append(out, n)
		}
	}
	return out
}

func activeTabIndex(fields map[string]wire.Value, sources renderer.BindingSources, count int) int {
	if tags, ok := fields["tabTags"].(wire.Arr); ok {
		if activeTag, ok := fields["activeTag"]; ok && activeTag != nil {
			if tag, resolved, _ := renderer.ResolveScalarText(activeTag, sources); resolved {
				for i, item := range tags {
					if s, ok := item.(wire.Str); ok && string(s) == tag {
						return clampTabIndex(i, count)
					}
				}
			}
		}
	}
	idx := 0
	if activeIdx, ok := fields["activeIndex"]; ok && activeIdx != nil {
		if resolved, ok, _ := renderer.ResolveInt(activeIdx, sources); ok {
			idx = resolved
		}
	}
	return clampTabIndex(idx, count)
}

func clampTabIndex(idx, count int) int {
	if count <= 0 || idx < 0 {
		return 0
	}
	if idx >= count {
		return count - 1
	}
	return idx
}

func activeStepIndex(fields map[string]wire.Value, sources renderer.BindingSources) int {
	if activeStep, ok := fields["activeStep"]; ok && activeStep != nil {
		if resolved, ok, _ := renderer.ResolveInt(activeStep, sources); ok {
			return resolved
		}
	}
	return 0
}

func activeSwitchBranch(fields map[string]wire.Value, sources renderer.BindingSources) (wire.Node, bool) {
	sel, resolved := renderer.SwitchSelector(fields, sources)
	if child, matched, _ := renderer.SelectSwitchCase(fields["cases"], sel, resolved, sources); matched {
		return child, true
	}
	return asNode(fields["default"])
}

func envelopeAlternatives(node wire.Node) []wire.Node {
	return ops.Children(node, ops.ReachOf(ops.StateArm, ops.Fallback))
}

func shownChildrenOf(node wire.Node, sources renderer.BindingSources) []wire.Node {
	fields := node.Kind.Fields
	switch node.Kind.Tag {
	case "Disclosure":
		var out []wire.Node
		if isDisclosureOpen(fields, sources) {
			out = append(out, orderedChildren(fields)...)
		}
		return append(out, envelopeAlternatives(node)...)
	case "Modal":
		var out []wire.Node
		if isModalOpen(fields, sources) {
			out = append(out, orderedChildren(fields)...)
		}
		return append(out, envelopeAlternatives(node)...)
	case "Tabs":
		var out []wire.Node
		children := orderedChildren(fields)
		if len(children) > 0 {
			idx := activeTabIndex(fields, sources, len(children))
			out = append(out, children[idx])
		}
		return append(out, envelopeAlternatives(node)...)
	case "Stepper":
		var out []wire.Node
		children := orderedChildren(fields)
		idx := activeStepIndex(fields, sources)
		if idx >= 0 && idx < len(children) {
			out = append(out, children[idx])
		}
		return append(out, envelopeAlternatives(node)...)
	case "Switch":
		var out []wire.Node
		if branch, ok := activeSwitchBranch(fields, sources); ok {
			out = append(out, branch)
		}
		return append(out, envelopeAlternatives(node)...)
	case "FragmentDecl":
		return envelopeAlternatives(node)
	default:
		return ops.Children(node, ops.ReachKeyed)
	}
}

func tryFindShown(node wire.Node, sources renderer.BindingSources, targetID string) (wire.Node, bool) {
	visible, _ := renderer.IsNodeVisible(node, sources)
	if !visible {
		return wire.Node{}, false
	}
	if node.ID == targetID {
		return node, true
	}
	for _, child := range shownChildrenOf(node, sources) {
		if found, ok := tryFindShown(child, sources, targetID); ok {
			return found, true
		}
	}
	return wire.Node{}, false
}

func containsTarget(node wire.Node, targetID string) bool {
	_, found := ops.FindNode(node, targetID)
	return found
}

func anyContainsTarget(nodes []wire.Node, targetID string) bool {
	for _, n := range nodes {
		if containsTarget(n, targetID) {
			return true
		}
	}
	return false
}

func hiddenDetail(node wire.Node, sources renderer.BindingSources, targetID string) string {
	if !containsTarget(node, targetID) {
		return ""
	}
	visible, _ := renderer.IsNodeVisible(node, sources)
	if !visible {
		if node.ID == targetID {
			return "node is hidden (visible is false)"
		}
		return "ancestor '" + node.ID + "' is hidden (visible is false)"
	}
	if node.ID == targetID {
		return ""
	}

	fields := node.Kind.Fields
	switch node.Kind.Tag {
	case "Disclosure":
		children := orderedChildren(fields)
		if !isDisclosureOpen(fields, sources) && anyContainsTarget(children, targetID) {
			return "node is inside closed disclosure '" + node.ID + "'"
		}
	case "Modal":
		children := orderedChildren(fields)
		if !isModalOpen(fields, sources) && anyContainsTarget(children, targetID) {
			return "node is inside closed modal '" + node.ID + "'"
		}
	case "Tabs":
		children := orderedChildren(fields)
		if len(children) > 0 {
			idx := activeTabIndex(fields, sources, len(children))
			if !containsTarget(children[idx], targetID) && anyContainsTarget(children, targetID) {
				return "node is inside inactive tab of '" + node.ID + "'"
			}
		}
	case "Stepper":
		children := orderedChildren(fields)
		idx := activeStepIndex(fields, sources)
		inActive := idx >= 0 && idx < len(children) && containsTarget(children[idx], targetID)
		if !inActive && anyContainsTarget(children, targetID) {
			return "node is inside inactive step of '" + node.ID + "'"
		}
	case "Switch":
		if branch, ok := activeSwitchBranch(fields, sources); ok && containsTarget(branch, targetID) {
			return hiddenDetail(branch, sources, targetID)
		}
		if def, ok := asNode(fields["default"]); ok && containsTarget(def, targetID) {
			return "node is inside untaken switch branch of '" + node.ID + "'"
		}
		if cases, ok := fields["cases"].(wire.Arr); ok {
			for _, item := range cases {
				if c, ok := item.(wire.Obj); ok {
					if child, ok := asNode(c.Fields["child"]); ok && containsTarget(child, targetID) {
						return "node is inside untaken switch branch of '" + node.ID + "'"
					}
				}
			}
		}
	case "FragmentDecl":
		if body, ok := asNode(fields["body"]); ok && containsTarget(body, targetID) {
			return "node is inside unexpanded fragment declaration '" + node.ID + "'"
		}
	}

	for _, child := range shownChildrenOf(node, sources) {
		if detail := hiddenDetail(child, sources, targetID); detail != "" {
			return detail
		}
	}
	return "node is not shown"
}

func tabTargetIndex(fields map[string]wire.Value, payload string) (int, bool) {
	if payload == "" {
		return 0, false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return 0, false
	}
	if rawIdx, ok := obj["index"].(float64); ok {
		return int(rawIdx), true
	}
	if tag, ok := obj["value"].(string); ok {
		if tags, ok := fields["tabTags"].(wire.Arr); ok {
			for i, item := range tags {
				if s, ok := item.(wire.Str); ok && string(s) == tag {
					return i, true
				}
			}
		}
	}
	return 0, false
}

func buttonMenuTargetIndex(payload string) (int, bool) {
	if payload == "" {
		return 0, false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return 0, false
	}
	raw, exists := obj["menuIndex"]
	if !exists {
		return 0, false
	}
	f, ok := raw.(float64)
	if !ok || f != float64(int(f)) {
		return -1, true
	}
	return int(f), true
}

func disabledDetail(node wire.Node, sources renderer.BindingSources, ev Event) string {
	fields := node.Kind.Fields
	switch node.Kind.Tag {
	case "Button":
		if isDisabledBinding(fields["disabled"], sources) {
			return "control is disabled"
		}
		if idx, hasMenuIdx := buttonMenuTargetIndex(ev.Payload); hasMenuIdx {
			if menu, ok := fields["menu"].(wire.Arr); ok && idx >= 0 && idx < len(menu) {
				if item, ok := menu[idx].(wire.Obj); ok {
					if dis, ok := item.Fields["disabled"].(wire.Bool); ok && bool(dis) {
						return "menu item is disabled"
					}
				}
			}
		}
	case "Select", "Form", "FileUpload", "Toggle":
		if isDisabledBinding(fields["disabled"], sources) {
			return "control is disabled"
		}
	case "Tabs":
		headers, ok := fields["tabHeaders"].(wire.Arr)
		if !ok {
			return ""
		}
		idx, ok := tabTargetIndex(fields, ev.Payload)
		if !ok || idx < 0 || idx >= len(headers) {
			return ""
		}
		if header, ok := headers[idx].(wire.Obj); ok {
			if isDisabledBinding(header.Fields["disabled"], sources) {
				return "tab is disabled"
			}
		}
	}
	return ""
}
