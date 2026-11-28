// Package validator is the pre-emit validation surface (default-deny by
// shape). The decoder already rejects malformed WIRE input; this surface
// validates a CONSTRUCTED tree before it is emitted or driven, catching the
// structural defects an author is most likely to introduce — empty node ids,
// duplicate ids, unrecognised node kinds, missing required slots, and
// out-of-domain bounded primitives — and returning structured findings rather
// than panicking. It mirrors the sibling hosts' decoded-tree validator
// surfaces: the shared codes and $-rooted paths agree case-for-case.
package validator

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// Severity classifies a finding: an Error is a shape defect (default-deny —
// do not emit the tree); a Warning is advisory.
type Severity string

const (
	SeverityError   Severity = "Error"
	SeverityWarning Severity = "Warning"
)

// Finding is a structural validation finding at a $-rooted path.
type Finding struct {
	Code     string
	Path     string
	Message  string
	Severity Severity
}

var (
	knownKinds     map[string]bool
	requiredFields map[string][]string
)

func init() {
	knownKinds = make(map[string]bool)
	for _, k := range wire.KnownNodeKinds() {
		knownKinds[k] = true
	}
	requiredFields = wire.RequiredKindFields()
}

// ValidateNode walks a node tree, returning any structural findings (an empty
// slice means the tree is clean).
//
// The rules read the tree WITHOUT its kept members (WIRE_FORMAT §15.8): a member
// an object's shape does not declare is never read, so no rule can fire on what
// one holds. Each kept member is reported once, as FUARAN175.
func ValidateNode(node wire.Node) []Finding {
	var findings []Finding
	seen := make(map[string]bool)
	kept, err := wire.KeptMembers(node)
	if err == nil {
		node = wire.WithoutKept(node, kept)
	}
	walk(node, "$", &findings, seen)
	checkFilterEdges(node, &findings)
	reportKeptMembers(kept, &findings)
	return findings
}

// reportKeptMembers reports each member the tree carries that its object's shape
// does not declare (WIRE_FORMAT §15.8): kept on re-encode and never read, so an
// author's misspelt or misplaced member would otherwise round-trip unremarked.
// FUARAN175 is a Warning, never an Error: keeping is the format's rule. (A tree
// that does not encode and decode has no declared shape to measure against, and
// the decoder's own refusal is the finding for it.)
func reportKeptMembers(kept []wire.KeptMember, findings *[]Finding) {
	for _, m := range kept {
		*findings = append(*findings, Finding{
			Code: "FUARAN175", Path: m.NodePath + strings.TrimPrefix(m.Path, "$"),
			Message: fmt.Sprintf("node '%s' carries '%s', a member its shape does not declare — it is kept on re-encode "+
				"and never read here (WIRE_FORMAT 15.8); drop it, or check the spelling against the declared members "+
				"(Phase 2880)", m.NodeID, m.Path),
			Severity: SeverityWarning,
		})
	}
}

func walk(node wire.Node, path string, findings *[]Finding, seen map[string]bool) {
	switch {
	case node.ID == "":
		*findings = append(*findings, Finding{
			Code: "FUARAN-EMPTY-ID", Path: path + ".id",
			Message: "node id is empty", Severity: SeverityError,
		})
	case seen[node.ID]:
		*findings = append(*findings, Finding{
			Code: "FUARAN-DUP-ID", Path: path + ".id",
			Message: fmt.Sprintf("duplicate node id '%s'", node.ID), Severity: SeverityError,
		})
	default:
		seen[node.ID] = true
	}

	kindPath := path + ".kind"
	if !knownKinds[node.Kind.Tag] {
		*findings = append(*findings, Finding{
			Code: "UNKNOWN_NODE_KIND", Path: kindPath + ".$type",
			Message: fmt.Sprintf("unrecognised node kind '%s'", node.Kind.Tag), Severity: SeverityError,
		})
	} else if required, ok := requiredFields[node.Kind.Tag]; ok {
		// Required-slot check: a constructed tree missing a wire-required
		// field would fail decode on every conformant host — surface it
		// before emit instead.
		for _, field := range required {
			if _, present := node.Kind.Fields[field]; !present {
				*findings = append(*findings, Finding{
					Code: "MISSING_REQUIRED_FIELD", Path: kindPath + "." + field,
					Message:  fmt.Sprintf("kind '%s' requires field '%s'", node.Kind.Tag, field),
					Severity: SeverityError,
				})
			}
		}
	}
	// Phase 1962 — the Select `value` rule is a relation between two sibling
	// slots the IDL row cannot state (it marks `value` optional): a single-select
	// requires `value`; a multi-select carries its selection in `values` and no
	// `value`. The decoder refuses the former MISSING_FIELD on every conformant
	// host, so a constructed tree is told before emit.
	if node.Kind.Tag == "Select" && !isMultiSelect(node.Kind) {
		if _, present := node.Kind.Fields["value"]; !present {
			*findings = append(*findings, Finding{
				Code: "MISSING_REQUIRED_FIELD", Path: kindPath + ".value",
				Message:  "kind 'Select' requires field 'value' unless multiple is true",
				Severity: SeverityError,
			})
		}
	}

	switch node.Kind.Tag {
	case "Switch":
		checkSwitch(node.Kind, kindPath, findings)
	case "Progress":
		checkProgressFraction(node.Kind, kindPath, findings)
	}

	checkInertControl(node, node.Kind, kindPath, findings)
	checkFieldRules(node, node.Kind, kindPath, findings)

	for _, slot := range childSlots(node) {
		walk(slot.Node, path+slot.JSONPath(), findings, seen)
	}
}

// checkSwitch runs the Switch-specific structural checks: a missing selector
// (one of stateKey / on is required — Phase 768 widened the selector to any
// Binding), duplicate match values (dead cases, FUARAN082) and an empty state
// key (FUARAN083).
func checkSwitch(kind wire.Obj, path string, findings *[]Finding) {
	if _, hasKey := kind.Fields["stateKey"]; !hasKey {
		if _, hasOn := kind.Fields["on"]; !hasOn {
			*findings = append(*findings, Finding{
				Code: "MISSING_REQUIRED_FIELD", Path: path + ".stateKey",
				Message:  "kind 'Switch' requires a selector — field 'stateKey' or 'on'",
				Severity: SeverityError,
			})
		}
	}
	if key, ok := kind.Fields["stateKey"].(wire.Str); ok && key == "" {
		*findings = append(*findings, Finding{
			Code: "FUARAN083", Path: path + ".stateKey",
			Message: "switch has an empty stateKey — it can never resolve a case and is stuck on its " +
				"default; name the state key the switch selects on",
			// A Warning, as the vocabulary fixes it: the switch renders its
			// default, so the page is stuck rather than refused.
			Severity: SeverityWarning,
		})
	}
	cases, ok := kind.Fields["cases"].(wire.Arr)
	if !ok {
		return
	}
	seen := make(map[string]bool)
	for index, item := range cases {
		caseObj, ok := item.(wire.Obj)
		if !ok {
			continue
		}
		// Phase 1535 — FUARAN147: a case selects on a string `match` XOR a
		// `when` predicate. The PRE-EMIT twin of the decoder's own refusal, and
		// it exists for the reason every pre-emit shape rule does: a tree
		// authored in Go never passes through the decoder, so without it the one
		// shape the wire refuses is reachable by construction.
		_, hasMatch := caseObj.Fields["match"]
		_, hasWhen := caseObj.Fields["when"]
		switch {
		case hasMatch && hasWhen:
			*findings = append(*findings, Finding{
				Code: "FUARAN147", Path: fmt.Sprintf("%s.cases[%d]", path, index),
				Message: "switch case carries both 'match' and 'when' — exactly one selects a case; " +
					"'match' compares the switch's `on` selector against a literal, 'when' evaluates " +
					"a Binding<bool> and needs no selector",
				Severity: SeverityError,
			})
		case !hasMatch && !hasWhen:
			*findings = append(*findings, Finding{
				Code: "FUARAN147", Path: fmt.Sprintf("%s.cases[%d]", path, index),
				Message: "switch case carries neither 'match' nor 'when' — a case that names no " +
					"condition can never be selected; give it a literal 'match' against the switch's " +
					"`on` selector, or a 'when' Binding<bool> predicate",
				Severity: SeverityError,
			})
		}
		// FUARAN082 is over the MATCH cases only (Phase 1535). Two predicate
		// cases are not duplicates of each other: `when` carries a binding, two
		// bindings equal today may resolve differently tomorrow, and structural
		// equality of two predicates is not the question this rule asks.
		match, ok := caseObj.Fields["match"].(wire.Str)
		if !ok {
			continue
		}
		// One finding at EACH case after the first that repeats the value,
		// located at that case (WIRE_FORMAT 27.8.2): each is a dead case.
		if seen[string(match)] {
			*findings = append(*findings, Finding{
				Code: "FUARAN082", Path: fmt.Sprintf("%s.cases[%d].match", path, index),
				Message: fmt.Sprintf(
					"switch case %d matches '%s', which an earlier case already matches — "+
						"first-match-wins makes this case dead; give each case a distinct match value",
					index, string(match)),
				Severity: SeverityError,
			})
		}
		seen[string(match)] = true
	}
}

// checkProgressFraction is the bounded-primitive check (FUARAN050, advisory):
// a Progress fraction has the known closed domain [0, 1]; a statically-known
// literal outside it is almost always a unit error (a 0..100 percentage or a
// raw count) the renderer would silently clamp. Only a Static number binding
// carries a checkable value — every other binding case is left alone.
func checkProgressFraction(kind wire.Obj, path string, findings *[]Finding) {
	binding, ok := kind.Fields["fraction"].(wire.Obj)
	if !ok || binding.Tag != "Static" {
		return
	}
	var v float64
	switch t := binding.Fields["value"].(type) {
	case wire.Int:
		v = float64(t)
	case wire.Float:
		v = float64(t)
	default:
		return
	}
	if v < 0 || v > 1 {
		*findings = append(*findings, Finding{
			Code: "FUARAN050", Path: path + ".fraction",
			Message: fmt.Sprintf(
				"Progress fraction literal %g is outside the known-bounded domain [0, 1] — "+
					"use an honest 0..1 value, or indeterminate=true with a caveat", v),
			Severity: SeverityWarning,
		})
	}
}

// childSlots is every position node holds another node in (ops.ReachKeyed,
// the surface id uniqueness quantifies over), in wire-document order: the
// node object's members in their canonical (Ordinal) order, so the envelope
// `fallback` comes before the kind's positions and `state.onEmpty`,
// `state.onLoading` after them, with the kind's positions in ops.Slots' order.
// The walk is pre-order over this, so "the first occurrence" of a repeated id
// is the first in the document (WIRE_FORMAT 27.8.2), and a finding's $-rooted
// path names where the node sits.
func childSlots(node wire.Node) []ops.Slot {
	slots := ops.Slots(node, ops.ReachKeyed)
	sort.SliceStable(slots, func(i, j int) bool {
		pi, pj := slots[i].Path(), slots[j].Path()
		if pi[0] != pj[0] {
			return pi[0] < pj[0]
		}
		if pi[0] == "kind" {
			return false
		}
		return strings.Join(pi, ".") < strings.Join(pj, ".")
	})
	return slots
}

// ── FUARAN069 — the inert-control rule (Phase 426 write-back doctrine) ───────

// writableBindingTags are the binding kinds the write-back default can write TO.
// Everything else — Static, Query, Computed, Transform, Selection — is a read.
var writableBindingTags = map[string]bool{"State": true, "Local": true}

// isWriteBackTarget mirrors the reference host's predicate. `Filter` is writable
// only WITHOUT a default: a defaulted filter is a read of a computed value, not a
// slot the renderer can commit a change to.
func isWriteBackTarget(v wire.Value) bool {
	obj, ok := v.(wire.Obj)
	if !ok {
		return false
	}
	if writableBindingTags[obj.Tag] {
		return true
	}
	if obj.Tag != "Filter" {
		return false
	}
	_, hasDefault := obj.Fields["default"]
	return !hasDefault
}

// inert reports the FUARAN069 condition: no handler AND no writable slot, so
// nothing can carry the interaction.
//
// An omitted handler is the DECLARATIVE shape, not a defect — the write-back
// default is meant to carry it. The defect is omitting the handler *and* pointing
// the value at something unwritable, which leaves a control that looks interactive
// and does nothing.
func inert(kind wire.Obj, handler, slot string) bool {
	if _, hasHandler := kind.Fields[handler]; hasHandler {
		return false
	}
	return !isWriteBackTarget(kind.Fields[slot])
}

// ── FUARAN100 — the unhonourable rule slot (Phase 864 field-rule vocabulary) ──

// ruleSlotHonour records, per form-control discriminator, which FieldRule slots
// that control can honour. It mirrors the reference host's table case-for-case.
//
// `compare` is absent on purpose, in both hosts: it compares the field's VALUE,
// which every control has, so there is no control that cannot honour it. The
// name in the map key is the WIRE discriminator, because that is the name a
// message shows the author.
//
// This table is the whole reason this rule is portable here where its two
// siblings are not. FUARAN099 and FUARAN101 reason about what the rest of the
// TREE does — which keys a form owns, what writes them — and this host's walk
// holds no such projection (see validator-coverage.json). FUARAN100 reasons
// about one field against a fixed table, and that is decidable with the field in
// hand. It is also a statement about the LANGUAGE's control semantics ("a
// pattern on a Checkbox") rather than about any renderer's capability, which is
// why a host with a thinner form projection than the reference still owes it.
var ruleSlotHonour = map[string]struct{ format, textBounds bool }{
	"Text":            {format: true, textBounds: true},
	"TextArea":        {format: false, textBounds: true},
	"Number":          {},
	"Checkbox":        {},
	"Toggle":          {},
	"Choice":          {},
	"RangedNumber":    {},
	"Range":           {},
	"SegmentedChoice": {},
	"DateTime":        {},
	"DateTimeRange":   {},
}

// checkFieldRules raises FUARAN100 (Warning) for each FieldRule slot the
// declaring field's control cannot honour: dead intent, where the author
// declared a constraint, the tree carries it, and no renderer has anywhere to
// put it. Warning rather than Error because the projection is a host's — a
// native surface may honour a length bound on a control an HTML renderer cannot.
func checkFieldRules(node wire.Node, kind wire.Obj, path string, findings *[]Finding) {
	if kind.Tag != "Form" {
		return
	}
	fields, ok := kind.Fields["fields"].(wire.Arr)
	if !ok {
		return
	}
	for i, item := range fields {
		field, ok := item.(wire.Obj)
		if !ok {
			continue
		}
		rule, ok := field.Fields["rule"].(wire.Obj)
		if !ok {
			continue
		}
		fieldKind, ok := field.Fields["kind"].(wire.Obj)
		if !ok {
			continue
		}
		// An unrecognised control is left alone rather than reported: this rule
		// says a KNOWN control cannot honour a slot, and "I do not know this
		// control" is not that claim.
		honour, known := ruleSlotHonour[fieldKind.Tag]
		if !known {
			continue
		}
		fieldID := "?"
		if s, ok := field.Fields["id"].(wire.Str); ok {
			fieldID = string(s)
		}
		fieldPath := fmt.Sprintf("%s.fields[%d].rule", path, i)

		report := func(slot string) {
			*findings = append(*findings, Finding{
				Code: "FUARAN100", Path: fieldPath + "." + slot,
				Message: fmt.Sprintf(
					"form '%s' field '%s' declares rule.%s on a %s control, which cannot honour it — "+
						"the constraint is carried and never applied (dead intent); move the rule to a "+
						"text control, or drop the slot. If a host you target DOES honour it, this "+
						"warning is expected and can be ignored",
					node.ID, fieldID, slot, fieldKind.Tag),
				Severity: SeverityWarning,
			})
		}
		// Declaration order, matching the reference's emission order so a tree
		// with several unhonourable slots reports them in the same sequence.
		if _, has := rule.Fields["format"]; has && !honour.format {
			report("format")
		}
		for _, slot := range [...]string{"pattern", "minLength", "maxLength"} {
			if _, has := rule.Fields[slot]; has && !honour.textBounds {
				report(slot)
			}
		}
	}
}

// checkInertControl raises FUARAN069 (Warning) for a control that cannot act,
// with a short descriptor naming which one — matching the reference host's sites:
// Tabs, Disclosure, Modal, Select and Form fields.
func checkInertControl(node wire.Node, kind wire.Obj, path string, findings *[]Finding) {
	report := func(control string) {
		*findings = append(*findings, Finding{
			Code: "FUARAN069", Path: path,
			Message: fmt.Sprintf(
				"%s on '%s' has no event handler and no writable value binding — bind its value to "+
					"$state.<key> or $filters.<name>, or supply the handler", control, node.ID),
			Severity: SeverityWarning,
		})
	}

	switch kind.Tag {
	case "Tabs":
		// The tag overlay is a second way to be live: `activeTag` over a populated
		// `tabTags` carries the selection when `activeIndex` does not.
		_, hasSelectTag := kind.Fields["onSelectTag"]
		_, hasTabTags := kind.Fields["tabTags"]
		tagLive := hasSelectTag || (hasTabTags && isWriteBackTarget(kind.Fields["activeTag"]))
		if inert(kind, "onSelect", "activeIndex") && !tagLive {
			report("Tabs")
		}
	case "Disclosure":
		if inert(kind, "onToggle", "open") {
			report("Disclosure")
		}
	case "Modal":
		// Only a DISMISSABLE modal is defective: one that cannot be dismissed by
		// design is not inert, it is modal.
		if dismissable, ok := kind.Fields["dismissable"].(wire.Bool); ok && bool(dismissable) &&
			inert(kind, "onDismiss", "open") {
			report("Modal")
		}
	case "Select":
		if multiple, ok := kind.Fields["multiple"].(wire.Bool); ok && bool(multiple) {
			if inert(kind, "onChangeMulti", "values") {
				report("Select(multiple)")
			}
		} else if inert(kind, "onChange", "value") {
			report("Select")
		}
	case "Form":
		fields, ok := kind.Fields["fields"].(wire.Arr)
		if !ok {
			return
		}
		for _, item := range fields {
			fieldObj, ok := item.(wire.Obj)
			if !ok {
				continue
			}
			fieldKind, ok := fieldObj.Fields["kind"].(wire.Obj)
			if !ok {
				continue
			}
			if inert(fieldKind, "onChange", "value") {
				id := "?"
				if s, ok := fieldObj.Fields["id"].(wire.Str); ok {
					id = string(s)
				}
				report(fmt.Sprintf("FormField(%s)", id))
			}
		}
	}
}

// ── FUARAN075 — the dangling-filter-reference rule (fuaran#1800, Phase 1835) ──
//
// A node DECLARES a filter edge on a name no `Filters` chip in the tree
// declares. Two shapes carry such an edge: a `Query`'s `dependsOn` entry
// (fuaran#421), and a `Transform` / `Expr` param whose `from` is a `Filter`
// binding (fuaran#424 / #1534). A plain `Filter` binding VALUE read is exempt —
// a host may feed the filter bag without chips — and so is a chip's own
// self-read, which is a declaration rather than an edge.
//
// It is an Error because nothing downstream of the tree can notice: an
// undeclared chip resolves to nothing exactly as an unset one does, the lenient
// "unset filter ⇒ no constraint" prune drops the dependent step, and a
// `dependsOn` entry subscribes its consumer to a slot nothing can ever write.
// Both documents are legal wire and round-trip byte-identically, which is why
// the corpus carries each arm as a PAIR differing in one thing —
// `nodes/filters-dependson-{declared,undeclared}.json` and
// `nodes/filters-param-source-{declared,undeclared}.json`.
//
// Judged TREE-WIDE, after the per-node walk, because "names a chip this tree
// declares" is only answerable once the whole tree has been seen: a consumer may
// precede its `Filters` sibling in document order. Unlike the per-node rules
// above, this reads INTO binding values — which it can do soundly because both
// halves are positive facts over data the decoder retains (a declared name, a
// named edge); nothing here reasons from the absence of a writer, the
// projection FUARAN099/101/105/106/107/148 abstain for want of.
//
// Attribution is by NEAREST ENCLOSING NODE, which is what the reference host's
// binding walk calls the edge's reader. The walk covers a node's kind AND its
// extras (state branches, `visible`), because the reference's walk descends
// both.

// filterEdgeParamTags are the binding tags whose `params` may carry a `Filter`
// source — the DECLARED param edge.
var filterEdgeParamTags = map[string]bool{"Transform": true, "Expr": true}

// sortedKeys returns an object's field names in Ordinal order, so every walk
// below reports in a deterministic order.
func sortedKeys(fields map[string]wire.Value) []string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// declaredFilterNames collects every chip name a `Filters` node in the tree
// declares (`items[*].name`).
func declaredFilterNames(value wire.Value, out map[string]bool) {
	switch t := value.(type) {
	case wire.Node:
		if t.Kind.Tag == "Filters" {
			if items, ok := t.Kind.Fields["items"].(wire.Arr); ok {
				for _, item := range items {
					if spec, ok := item.(wire.Obj); ok {
						if name, ok := spec.Fields["name"].(wire.Str); ok {
							out[string(name)] = true
						}
					}
				}
			}
		}
		declaredFilterNames(t.Kind, out)
		for _, k := range sortedKeys(t.Extras) {
			declaredFilterNames(t.Extras[k], out)
		}
	case wire.Arr:
		for _, item := range t {
			declaredFilterNames(item, out)
		}
	case wire.Obj:
		for _, k := range sortedKeys(t.Fields) {
			declaredFilterNames(t.Fields[k], out)
		}
	}
}

// gridOwnStateKeys collects (gridNodeID, key) for every DataGrid's own
// `pageStateKey` and `windowStateKey` (Phase 1892). The page rule (Phase 862)
// and the window rule (Phase 1892) both have a host-slicing `Query` name that
// key in `dependsOn`, so an entry naming the READING grid's own key is that
// re-run edge and not a filter reference.
func gridOwnStateKeys(value wire.Value, out map[[2]string]bool) {
	switch t := value.(type) {
	case wire.Node:
		if t.Kind.Tag == "DataGrid" {
			for _, field := range []string{"pageStateKey", "windowStateKey"} {
				if key, ok := t.Kind.Fields[field].(wire.Str); ok {
					out[[2]string{t.ID, string(key)}] = true
				}
			}
		}
		gridOwnStateKeys(t.Kind, out)
		for _, k := range sortedKeys(t.Extras) {
			gridOwnStateKeys(t.Extras[k], out)
		}
	case wire.Arr:
		for _, item := range t {
			gridOwnStateKeys(item, out)
		}
	case wire.Obj:
		for _, k := range sortedKeys(t.Fields) {
			gridOwnStateKeys(t.Fields[k], out)
		}
	}
}

// filterEdge is one declared filter edge: the reading node, the filter it
// names, and the $-rooted path of the name.
type filterEdge struct {
	reader string
	name   string
	path   string
	// dependsOn marks a `Query.dependsOn` entry, the only edge shape a grid's
	// own page / window key can exempt.
	dependsOn bool
}

// filterEdgeUses collects every declared filter edge in document order.
func filterEdgeUses(value wire.Value, reader, path string, out *[]filterEdge) {
	switch t := value.(type) {
	case wire.Node:
		filterEdgeUses(t.Kind, t.ID, path+".kind", out)
		for _, k := range sortedKeys(t.Extras) {
			filterEdgeUses(t.Extras[k], t.ID, path+"."+k, out)
		}
	case wire.Arr:
		for i, item := range t {
			filterEdgeUses(item, reader, path+"["+strconv.Itoa(i)+"]", out)
		}
	case wire.Obj:
		if t.Tag == "Query" {
			if dependsOn, ok := t.Fields["dependsOn"].(wire.Arr); ok {
				for i, entry := range dependsOn {
					if name, ok := entry.(wire.Str); ok {
						*out = append(*out, filterEdge{reader, string(name), path + ".dependsOn[" + strconv.Itoa(i) + "]", true})
					}
				}
			}
		}
		if filterEdgeParamTags[t.Tag] {
			if params, ok := t.Fields["params"].(wire.Arr); ok {
				for i, param := range params {
					p, ok := param.(wire.Obj)
					if !ok {
						continue
					}
					// A param's `Filter` source is the DECLARED edge; a plain
					// `Filter` binding elsewhere is an ordinary value read.
					if source, ok := p.Fields["from"].(wire.Obj); ok && source.Tag == "Filter" {
						if name, ok := source.Fields["name"].(wire.Str); ok {
							*out = append(*out, filterEdge{reader, string(name), path + ".params[" + strconv.Itoa(i) + "].from", false})
						}
					}
				}
			}
		}
		for _, k := range sortedKeys(t.Fields) {
			filterEdgeUses(t.Fields[k], reader, path+"."+k, out)
		}
	}
}

// checkFilterEdges raises FUARAN075 (Error) for a declared filter edge grounded
// in no chip.
func checkFilterEdges(root wire.Node, findings *[]Finding) {
	declared := map[string]bool{}
	declaredFilterNames(root, declared)

	ownKeys := map[[2]string]bool{}
	gridOwnStateKeys(root, ownKeys)

	var uses []filterEdge
	filterEdgeUses(root, root.ID, "$", &uses)

	for _, use := range uses {
		if use.dependsOn && ownKeys[[2]string{use.reader, use.name}] {
			continue
		}
		if !declared[use.name] {
			*findings = append(*findings, Finding{
				Code: "FUARAN075", Path: use.path,
				Message: fmt.Sprintf("'%s' declares a filter edge on '%s' (dependsOn / Transform param "+
					"source) but no Filters chip declares that name", use.reader, use.name),
				Severity: SeverityError,
			})
		}
	}
}

// isMultiSelect reports a Select whose `multiple` is true (Phase 1962).
func isMultiSelect(kind wire.Obj) bool {
	if kind.Tag != "Select" {
		return false
	}
	multiple, ok := kind.Fields["multiple"].(wire.Bool)
	return ok && bool(multiple)
}
