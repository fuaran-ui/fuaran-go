// Package ops is the tree-op apply engine — the reducer half of "the op-stream
// is a journal". Apply folds one of the 11 TreeOp cases over a decoded Node
// tree, returning either the new tree or a typed, recoverable *ApplyError — it
// never panics on any path, and on any error the input tree is returned
// untouched (revert is implicit; wrap an op list in Batch for all-or-nothing
// atomicity).
//
// This is a sibling implementation of the reference engines, built to match
// their semantics: structural child ops (InsertChild / RemoveNode / MoveNode /
// ReorderChildren) address layout kinds only (every layout spec carries an
// ordered children list); UpdateProp paths follow the WIRE_FORMAT.md §3.4
// grammar, traversed through the same per-kind nested surface; ReplaceRoot is
// the only op that may change the root id; Batch is recursive and
// all-or-nothing.
package ops

import (
	"fmt"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// ApplyErrorCode is one of the canonical apply-error codes (parity with the
// sibling engines).
type ApplyErrorCode string

const (
	CodeNodeNotFound        ApplyErrorCode = "NodeNotFound"
	CodeParentNotFound      ApplyErrorCode = "ParentNotFound"
	CodeChildlessKind       ApplyErrorCode = "ChildlessKind"
	CodePositionOutOfRange  ApplyErrorCode = "PositionOutOfRange"
	CodeDuplicateNodeID     ApplyErrorCode = "DuplicateNodeId"
	CodeFieldNotFound       ApplyErrorCode = "FieldNotFound"
	CodeSlotNotFound        ApplyErrorCode = "SlotNotFound"
	CodeKindMismatch        ApplyErrorCode = "KindMismatch"
	CodePathInvalid         ApplyErrorCode = "PathInvalid"
	CodePathNotSupportedYet ApplyErrorCode = "PathNotSupportedYet"
	CodeOrderingMismatch    ApplyErrorCode = "OrderingMismatch"
	CodeBatchAborted        ApplyErrorCode = "BatchAborted"
	// CodeLimitExceeded is declared in limits.go beside the guard that emits it.
)

// ApplyError is a structured, recoverable apply failure (never panicked).
// BatchIndex is the failing inner-op index when Code is BatchAborted, else -1.
type ApplyError struct {
	Code       ApplyErrorCode
	Message    string
	BatchIndex int
}

func (e *ApplyError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func apErr(code ApplyErrorCode, message string) *ApplyError {
	return &ApplyError{Code: code, Message: message, BatchIndex: -1}
}

// Apply applies a single decoded TreeOp to tree, returning the new tree, or
// the ORIGINAL tree plus a typed *ApplyError. Never panics on a decoded op;
// fold across an op list to apply many, or wrap them in a Batch op for
// atomicity.
func Apply(op wire.Obj, tree wire.Node) (wire.Node, error) {
	result, applyErr := applyOne(op, tree)
	if applyErr != nil {
		return tree, applyErr
	}
	// The §21 apply-time guard (limits.go). Only the ops that can grow the tree
	// pay for it, and it runs on the RESULT because the op alone does not
	// determine the figures.
	if opCanGrow(op) {
		if limitErr := checkTreeLimits(result); limitErr != nil {
			return tree, limitErr
		}
	}
	// The §8.1 id-uniqueness guard, AFTER the limits: an op breaching both
	// reports LimitExceeded (the limitsApply corpus pins that order).
	if dupErr := checkInstalledIDs(InsertedNodes(op), result); dupErr != nil {
		return tree, dupErr
	}
	return result, nil
}

// checkInstalledIDs refuses a result in which an id the op installed is held
// by more than one node (WIRE_FORMAT §8.1).
//
// Every op addresses its target by id alone, so a tree that repeats one makes
// every later id-addressed op ambiguous. The decoder accepts a repeated id, and
// an apply could BUILD one from parts that each decoded cleanly: a ReplaceRoot
// whose payload repeats an id, an EditNode or UpdateState whose new nodes
// collide with the rest of the tree, an InsertChild whose subtree repeats one
// (Phase 2172).
//
// It reads the RESULT and charges the op only for the ids it installed. That
// is what lets an EditNode restate the children it replaces and an UpdateState
// replace an alternative with one of the same id: the old node leaves as the
// new one arrives. A duplicate already present before the op is not the op's
// to refuse - the decoder admits such a tree, and refusing every later edit to
// it would strand a document the op did not break, the posture the limits
// guard takes toward a tree already over a limit. A Batch is checked once, on
// the tree it produces.
//
// Cost: one walk of the result to count ids and one of the installed subtrees,
// paid only by an op that installs nodes. This host keeps no id index, so the
// rest of the tree must be walked to know what an installed id could collide
// with.
func checkInstalledIDs(installed []wire.Node, result wire.Node) *ApplyError {
	if len(installed) == 0 {
		return nil
	}
	counts := make(map[string]int)
	for _, id := range allIDs(result) {
		counts[id]++
	}
	for _, n := range installed {
		for _, id := range allIDs(n) {
			if counts[id] > 1 {
				return apErr(CodeDuplicateNodeID, fmt.Sprintf(
					"NodeId '%s' is already present in the tree; ids must be unique.", id))
			}
		}
	}
	return nil
}

// CanApply is the dry-run: it reports whether op would apply cleanly to tree,
// without mutating anything. It CALLS Apply (Apply is pure), so the law
// canApply ≡ apply success holds by construction - the §21 limit and §8.1
// id guards included, which a dry-run over applyOne alone skipped (Phase 1925).
func CanApply(op wire.Obj, tree wire.Node) bool {
	_, err := Apply(op, tree)
	return err == nil
}

// ── Narrowing helpers (the decoded op fields are typed Value) ───────────────
//
// A decoded op guarantees these shapes; a hand-constructed op that violates
// one surfaces a KindMismatch rather than a panic (the totality contract).

var errBadShape = apErr(CodeKindMismatch, "op field has an unexpected shape (not a decoded TreeOp)")

func asStr(v wire.Value) (string, bool) {
	s, ok := v.(wire.Str)
	return string(s), ok
}

func asInt(v wire.Value) (int, bool) {
	i, ok := v.(wire.Int)
	return int(i), ok
}

// patchStyle applies a Phase 2291 StyleDelta over a node's CURRENT style (an
// absent slot is the default record): every declared member the delta names
// replaces the node's value and every other member is carried through, the
// node's kept style members included. A member the delta carries undeclared
// stays on the op and is moved onto no node (WIRE_FORMAT §15.8, ruled
// 2026-11-29).
func patchStyle(n wire.Node, delta wire.Obj) wire.Node {
	identity := wire.StyleIdentity()
	merged := make(map[string]wire.Value)
	if current, ok := n.Extras["style"].(wire.Obj); ok {
		for k, v := range current.Fields {
			merged[k] = v
		}
	}
	for k, v := range delta.Fields {
		if _, declared := identity[k]; declared {
			merged[k] = v
		}
	}
	return storeStyle(n, merged)
}

// storeStyle stores a style record in the decoder's omitted-when-default form:
// every declared member at its identity is dropped, and a record left with no
// member is stored as the ABSENT slot (WIRE_FORMAT §3.1), never an empty
// `style` object. A kept member (§15.8) is stored as it is, so a style holding
// one is written with it. UpdateStyle (whose value brings its own kept members,
// in place of the node's) and PatchStyle both store through it.
func storeStyle(n wire.Node, members map[string]wire.Value) wire.Node {
	identity := wire.StyleIdentity()
	kept := make(map[string]wire.Value, len(members))
	for k, v := range members {
		id, declared := identity[k]
		if s, ok := asStr(v); !declared || !ok || s != id {
			kept[k] = v
		}
	}
	extras := make(map[string]wire.Value, len(n.Extras)+1)
	for k, v := range n.Extras {
		extras[k] = v
	}
	if len(kept) == 0 {
		delete(extras, "style")
	} else {
		extras["style"] = wire.Obj{Fields: kept}
	}
	return wire.Node{ID: n.ID, Kind: n.Kind, Extras: extras}
}

// ── Single-op apply ─────────────────────────────────────────────────────────

func applyOne(op wire.Obj, root wire.Node) (wire.Node, *ApplyError) {
	fields := op.Fields

	switch op.Tag {
	case "EditNode":
		newKind, kindOK := fields["newKind"].(wire.Obj)
		target, targetOK := asStr(fields["target"])
		if !kindOK || !targetOK {
			return root, errBadShape
		}
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			return wire.Node{ID: n.ID, Kind: newKind, Extras: n.Extras}
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "UpdateProp":
		return applyUpdateProp(fields, root)

	case "ReplaceBinding":
		target, targetOK := asStr(fields["target"])
		slot, slotOK := asStr(fields["slot"])
		if !targetOK || !slotOK || fields["binding"] == nil {
			return root, errBadShape
		}
		return applyReplaceBinding(target, slot, fields["binding"], root)

	case "UpdateStyle":
		// The whole record replaces the node's style; a record equal to the
		// default is stored as the ABSENT slot (Phase 2313), as PatchStyle stores it.
		target, ok := asStr(fields["target"])
		style, styleOK := fields["style"].(wire.Obj)
		if !ok || !styleOK {
			return root, errBadShape
		}
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			return storeStyle(n, style.Fields)
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "PatchStyle":
		target, ok := asStr(fields["target"])
		delta, deltaOK := fields["style"].(wire.Obj)
		if !ok || !deltaOK {
			return root, errBadShape
		}
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			return patchStyle(n, delta)
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "UpdateState":
		target, ok := asStr(fields["target"])
		if !ok || fields["state"] == nil {
			return root, errBadShape
		}
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			return setExtra(n, "state", fields["state"])
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "UpdateAccessibility":
		// The whole record replaces the trait; a record setting no member is
		// stored as the ABSENT slot, which is how the trait is removed (Phase 2527).
		target, ok := asStr(fields["target"])
		accessibility, accessibilityOK := fields["accessibility"].(wire.Obj)
		if !ok || !accessibilityOK {
			return root, errBadShape
		}
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			if len(accessibility.Fields) == 0 {
				return dropExtra(n, "accessibility")
			}
			return setExtra(n, "accessibility", accessibility)
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "UpdateTooltip":
		// An absent tooltip member clears the trait (Phase 2527).
		target, ok := asStr(fields["target"])
		if !ok {
			return root, errBadShape
		}
		tooltip, hasTooltip := fields["tooltip"]
		tree, found := mapNode(target, func(n wire.Node) wire.Node {
			if !hasTooltip {
				return dropExtra(n, "tooltip")
			}
			return setExtra(n, "tooltip", tooltip)
		}, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		return tree, nil

	case "AppendText":
		// Phase 2537 — append a string delta to the literal text of a Text or
		// Markdown node; any other kind or non-literal text source is KindMismatch.
		target, targetOK := asStr(fields["target"])
		delta, deltaOK := asStr(fields["delta"])
		if !targetOK || !deltaOK {
			return root, errBadShape
		}
		node, found := FindNode(root, target)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		if node.Kind.Tag != "Text" && node.Kind.Tag != "Markdown" {
			return root, apErr(CodeKindMismatch, fmt.Sprintf(
				"AppendText on node '%s' (%s): AppendText targets only Text and Markdown nodes.",
				target, node.Kind.Tag))
		}
		existing, isLit := asStr(node.Kind.Fields["text"])
		if !isLit {
			return root, apErr(CodeKindMismatch, fmt.Sprintf(
				"AppendText on node '%s' (%s): target node does not carry a Literal text source.",
				target, node.Kind.Tag))
		}
		nextFields := make(map[string]wire.Value, len(node.Kind.Fields))
		for k, v := range node.Kind.Fields {
			nextFields[k] = v
		}
		nextFields["text"] = wire.Str(existing + delta)
		newKind := wire.Obj{Tag: node.Kind.Tag, Fields: nextFields}
		tree, _ := mapNode(target, func(n wire.Node) wire.Node {
			return wire.Node{ID: n.ID, Kind: newKind, Extras: n.Extras}
		}, root)
		return tree, nil

	case "InsertChild":
		parentID, parentOK := asStr(fields["parentId"])
		child, childOK := fields["child"].(wire.Node)
		if !parentOK || !childOK {
			return root, errBadShape
		}
		parent, found := FindNode(root, parentID)
		if !found {
			return root, apErr(CodeParentNotFound, fmt.Sprintf("Parent node '%s' not found in tree.", parentID))
		}
		children, isLayout := OrderedChildren(parent)
		if !isLayout {
			return root, apErr(CodeChildlessKind, fmt.Sprintf(
				"Node '%s' (kind=%s) has no children field — only layout kinds accept structural child ops.",
				parentID, parent.Kind.Tag))
		}
		existing := make(map[string]bool)
		for _, id := range allIDs(root) {
			existing[id] = true
		}
		for _, id := range allIDs(child) {
			if existing[id] {
				return root, apErr(CodeDuplicateNodeID, fmt.Sprintf(
					"NodeId '%s' is already present in the tree; ids must be unique.", id))
			}
		}
		// 0.4.0: InsertChild APPENDS. Placing a node anywhere else is
		// Batch [InsertChild, ReorderChildren] — order is stated by naming ids.
		newChildren := make([]wire.Node, 0, len(children)+1)
		newChildren = append(newChildren, children...)
		newChildren = append(newChildren, child)
		tree, _ := mapNode(parentID, func(n wire.Node) wire.Node {
			return withLayoutChildren(n, newChildren)
		}, root)
		return tree, nil

	case "RemoveNode":
		target, ok := asStr(fields["target"])
		if !ok {
			return root, errBadShape
		}
		if root.ID == target {
			return root, apErr(CodeKindMismatch, "Cannot RemoveNode the root.")
		}
		parent, found := findLayoutParent(target, root)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		children, _ := OrderedChildren(parent)
		kept := make([]wire.Node, 0, len(children))
		for _, c := range children {
			if c.ID != target {
				kept = append(kept, c)
			}
		}
		tree, _ := mapNode(parent.ID, func(n wire.Node) wire.Node {
			return withLayoutChildren(n, kept)
		}, root)
		return tree, nil

	case "MoveNode":
		target, targetOK := asStr(fields["target"])
		newParentID, parentOK := asStr(fields["newParentId"])
		if !targetOK || !parentOK {
			return root, errBadShape
		}
		if target == newParentID {
			return root, apErr(CodeKindMismatch, "Cannot move a node into itself.")
		}
		if isAncestor(target, newParentID, root) {
			return root, apErr(CodeKindMismatch, "Cannot move a node into its own descendant (would create a cycle).")
		}
		moving, found := FindNode(root, target)
		if !found {
			return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
		}
		newParent, found := FindNode(root, newParentID)
		if !found {
			return root, apErr(CodeParentNotFound, fmt.Sprintf("Parent node '%s' not found in tree.", newParentID))
		}
		if _, isLayout := OrderedChildren(newParent); !isLayout {
			return root, apErr(CodeChildlessKind, fmt.Sprintf(
				"Node '%s' (kind=%s) has no children field.", newParentID, newParent.Kind.Tag))
		}
		afterRemove, removeErr := applyOne(wire.Obj{Tag: "RemoveNode", Fields: map[string]wire.Value{
			"target": wire.Str(target),
		}}, root)
		if removeErr != nil {
			return root, removeErr
		}
		return applyOne(wire.Obj{Tag: "InsertChild", Fields: map[string]wire.Value{
			"child":    moving,
			"parentId": wire.Str(newParentID),
		}}, afterRemove)

	case "ReorderChildren":
		parentID, parentOK := asStr(fields["parentId"])
		orderArr, orderOK := fields["newOrder"].(wire.Arr)
		if !parentOK || !orderOK {
			return root, errBadShape
		}
		newOrder := make([]string, len(orderArr))
		for i, v := range orderArr {
			id, ok := asStr(v)
			if !ok {
				return root, errBadShape
			}
			newOrder[i] = id
		}
		parent, found := FindNode(root, parentID)
		if !found {
			return root, apErr(CodeParentNotFound, fmt.Sprintf("Parent node '%s' not found in tree.", parentID))
		}
		children, isLayout := OrderedChildren(parent)
		if !isLayout {
			return root, apErr(CodeChildlessKind, fmt.Sprintf(
				"Node '%s' (kind=%s) has no children field.", parentID, parent.Kind.Tag))
		}
		if !sameIDMultiset(children, newOrder) {
			return root, apErr(CodeOrderingMismatch, fmt.Sprintf(
				"ReorderChildren for '%s' did not list exactly the current child ids.", parentID))
		}
		byID := make(map[string]wire.Node, len(children))
		for _, c := range children {
			byID[c.ID] = c
		}
		reordered := make([]wire.Node, len(newOrder))
		for i, id := range newOrder {
			reordered[i] = byID[id]
		}
		tree, _ := mapNode(parentID, func(n wire.Node) wire.Node {
			return withLayoutChildren(n, reordered)
		}, root)
		return tree, nil

	case "ReplaceRoot":
		// The whole-tree swap: the only op that legally changes the root id.
		node, ok := fields["node"].(wire.Node)
		if !ok {
			return root, errBadShape
		}
		return node, nil

	case "Batch":
		opsArr, ok := fields["ops"].(wire.Arr)
		if !ok {
			return root, errBadShape
		}
		state := root
		for i, item := range opsArr {
			inner, ok := item.(wire.Obj)
			if !ok {
				return root, errBadShape
			}
			next, innerErr := applyOne(inner, state)
			if innerErr != nil {
				// All-or-nothing: discard partial state, surface the inner failure.
				return root, &ApplyError{
					Code:       CodeBatchAborted,
					Message:    fmt.Sprintf("Batch aborted at inner op #%d: %s", i, innerErr.Message),
					BatchIndex: i,
				}
			}
			state = next
		}
		return state, nil
	}

	return root, apErr(CodeKindMismatch, fmt.Sprintf("unrecognised op kind '%s'", op.Tag))
}

func sameIDMultiset(children []wire.Node, order []string) bool {
	if len(children) != len(order) {
		return false
	}
	counts := make(map[string]int, len(children))
	for _, c := range children {
		counts[c.ID]++
	}
	for _, id := range order {
		counts[id]--
		if counts[id] < 0 {
			return false
		}
	}
	return true
}

// applyReplaceBinding replaces the binding at a node's slot: a kind's slots are
// exactly its binding-typed fields (§3.4). UpdateProp at a binding-typed member
// applies through it, so the two ops are two spellings of one edit.
func applyReplaceBinding(target, slot string, binding wire.Value, root wire.Node) (wire.Node, *ApplyError) {
	node, found := FindNode(root, target)
	if !found {
		return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
	}
	newKind, camel, slotFound := replaceBindingSlot(slot, binding, node.Kind)
	// A multi-select carries `values` and no `value` (§3.2), so it has no
	// `Value` slot, whatever the binding (§3.4, ruled 2026-12-03, Phase 2954).
	if multiple, ok := node.Kind.Fields["multiple"].(wire.Bool); ok && bool(multiple) &&
		node.Kind.Tag == "Select" && slot == "Value" {
		slotFound = false
	}
	if !slotFound {
		return root, apErr(CodeSlotNotFound, fmt.Sprintf("Binding slot '%s' not found on node '%s'.", slot, target))
	}
	newKind, why := readStatic(binding, wire.Node{ID: node.ID, Kind: newKind, Extras: node.Extras}, camel)
	if why != "" {
		return root, apErr(CodeKindMismatch, fmt.Sprintf(
			"Binding inner value does not match %s.%s expected type: %s", node.Kind.Tag, slot, why))
	}
	tree, _ := mapNode(target, func(n wire.Node) wire.Node {
		return wire.Node{ID: n.ID, Kind: newKind, Extras: n.Extras}
	}, root)
	return tree, nil
}

func applyUpdateProp(fields map[string]wire.Value, root wire.Node) (wire.Node, *ApplyError) {
	path, pathOK := asStr(fields["path"])
	target, targetOK := asStr(fields["target"])
	value := fields["value"]
	if !pathOK || !targetOK || value == nil {
		return root, errBadShape
	}
	segs, reason := parsePath(path)
	if reason != "" {
		return root, apErr(CodePathInvalid, fmt.Sprintf("Path '%s' is structurally invalid: %s.", path, reason))
	}
	node, found := FindNode(root, target)
	if !found {
		return root, apErr(CodeNodeNotFound, fmt.Sprintf("Node '%s' not found in tree.", target))
	}

	finish := func(newKind wire.Obj) (wire.Node, *ApplyError) {
		tree, _ := mapNode(target, func(n wire.Node) wire.Node {
			return wire.Node{ID: n.ID, Kind: newKind, Extras: n.Extras}
		}, root)
		return tree, nil
	}

	if len(segs) == 1 && !segs[0].hasIndex {
		// Top-level path — the per-kind flat field dispatch answers first; a
		// member it does not name is reached by §3.4's derived rule.
		outcome := updateField(path, value, node.Kind)
		if outcome.tag == outcomeUnknownField || outcome.tag == outcomeNotSupported {
			if row, reached := reachedMember(node.Kind.Tag, path); reached {
				if _, isNull := value.(wire.Null); isBindingType(row.Type) && !isNull {
					tree, err := applyReplaceBinding(target, path, asBinding(value), root)
					if err != nil && err.Code == CodeSlotNotFound {
						return root, apErr(CodeFieldNotFound, fmt.Sprintf(
							"Field '%s' not found on node '%s': %s", path, target, err.Message))
					}
					return tree, err
				}
				outcome = writeReached(row, value, node)
			} else if _, declared := declaredMember(node.Kind.Tag, path); declared {
				// A declared member the rule does not reach (a closure, or one
				// that holds a node) is PathNotSupportedYet (ruled Phase 2950).
				outcome = fieldOutcome{tag: outcomeNotSupported}
			} else {
				// An undeclared name is an unknown root field (§3.4).
				outcome = fieldOutcome{tag: outcomeUnknownField}
			}
		}
		switch outcome.tag {
		case outcomeUpdated:
			return finish(outcome.kind)
		case outcomeUnknownField:
			return root, apErr(CodeFieldNotFound, fmt.Sprintf("Field '%s' not found on node '%s'.", path, target))
		case outcomeNotSupported:
			return root, apErr(CodePathNotSupportedYet, fmt.Sprintf(
				"Path '%s' on node '%s' is not yet supported by the apply engine.", path, target))
		case outcomeOverLimit:
			return root, apErr(CodeLimitExceeded, fmt.Sprintf(
				"UpdateProp value for '%s' on '%s' is past a wire limit: %s", path, target, outcome.detail))
		default:
			return root, apErr(CodeKindMismatch, fmt.Sprintf(
				"UpdateProp value for '%s' on '%s' does not match the field's expected type: %s",
				path, target, outcome.detail))
		}
	}

	// Nested path (WIRE_FORMAT.md §3.4) — the per-kind typed traversal.
	nested := updateNested(segs, value, node.Kind)
	switch nested.tag {
	case nestedUpdated:
		return finish(nested.kind)
	case nestedMissingIndex:
		return root, apErr(CodePathInvalid, fmt.Sprintf(
			"Field '%s' on node '%s' is a list — address an element with a 0-based index (the list has %d element(s)).",
			nested.listField, target, nested.count))
	case nestedIndexOutOfRange:
		bounds := "the list is empty"
		if nested.count > 0 {
			bounds = fmt.Sprintf("valid: 0..%d", nested.count-1)
		}
		return root, apErr(CodePositionOutOfRange, fmt.Sprintf(
			"Index %d is out of range for '%s' on node '%s' (%s).",
			nested.requested, nested.listField, target, bounds))
	case nestedFieldNotFound:
		return root, apErr(CodeFieldNotFound, fmt.Sprintf(
			"Field '%s' (in path '%s') not found on node '%s'. Available at this segment: %s.",
			nested.segment, path, target, joinComma(nested.available)))
	case nestedNotSupported:
		return root, apErr(CodePathNotSupportedYet, fmt.Sprintf(
			"Path '%s' on node '%s' is not yet supported by the apply engine.", path, target))
	default:
		return root, apErr(CodeKindMismatch, fmt.Sprintf(
			"UpdateProp value for '%s' on '%s' does not match the field's expected type: %s",
			path, target, nested.detail))
	}
}

func joinComma(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += ", "
		}
		out += item
	}
	return out
}
