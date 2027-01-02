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
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/canonical"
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
	checkMainLandmarks(node, "$", &findings)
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
	case "Drawing":
		checkDrawingManipulation(node.ID, node.Kind, kindPath, findings)
		checkDrawingHandles(node.ID, node.Kind, kindPath, findings)
	case "Chart":
		checkChartHandles(node.ID, node.Kind, kindPath, findings)
		checkChartMarks(node.ID, node.Kind, kindPath, findings)
	case "Embed":
		checkEmbed(node.ID, node.Kind, kindPath, findings)
	case "Box":
		checkBoxThemeScope(node.ID, node.Kind, kindPath, findings)
		checkBoxKeyBindings(node.ID, node.Kind, kindPath, findings)
	case "Form":
		checkSliderControls(node.ID, node.Kind, "fields", kindPath, findings)
	case "Filters":
		checkSliderControls(node.ID, node.Kind, "items", kindPath, findings)
	case "DataGrid":
		checkTreeGrid(node.ID, node.Kind, kindPath, findings)
	case "SplitPanel":
		checkSplitPanel(node.ID, node.Kind, kindPath, findings)
	case "Button":
		checkButtonMenu(node.ID, node.Kind, kindPath, findings)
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
	"Slider":          {},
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

// checkSplitPanel enforces FUARAN228 (Phase 3342, D119): interactive SplitPanel field invariants.
func checkSplitPanel(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	emit := func(field, problem string) {
		*findings = append(*findings, Finding{
			Code:     "FUARAN228",
			Path:     kindPath + "." + field,
			Message:  fmt.Sprintf("splitPanel '%s' declares invalid %s: %s (Phase 3342, D119)", nodeID, field, problem),
			Severity: SeverityError,
		})
	}
	for _, keyField := range []string{"weightStateKey", "collapsedStateKey"} {
		if raw, present := kind.Fields[keyField]; present && raw != nil {
			s, ok := raw.(wire.Str)
			if !ok || strings.TrimSpace(string(s)) == "" {
				emit(keyField, keyField+" must be a non-empty state key")
			} else if strings.HasPrefix(string(s), "host.") {
				emit(keyField, fmt.Sprintf("%s ('%s') must not start with the reserved 'host.' prefix", keyField, string(s)))
			}
		}
	}
	readBound := func(field string) (float64, bool, bool) {
		raw, present := kind.Fields[field]
		if !present || raw == nil {
			return 0, false, true
		}
		var f float64
		switch n := raw.(type) {
		case wire.Float:
			f = float64(n)
		case wire.Int:
			f = float64(n)
		default:
			emit(field, field+" must be a finite number in [0.05, 0.95]")
			return 0, true, false
		}
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0.05 || f > 0.95 {
			emit(field, field+" must be a finite number in [0.05, 0.95]")
			return 0, true, false
		}
		return f, true, true
	}
	minV, hasMin, minOK := readBound("minWeight")
	maxV, hasMax, maxOK := readBound("maxWeight")
	if minOK && maxOK {
		effMin := 0.05
		if hasMin {
			effMin = minV
		}
		effMax := 0.95
		if hasMax {
			effMax = maxV
		}
		if effMin > effMax {
			emit("maxWeight", fmt.Sprintf("minWeight (%g) must not exceed maxWeight (%g)", effMin, effMax))
		}
	}
}

// checkTreeGrid enforces FUARAN226 (Phase 3340, D117): DataGrid hierarchical treegrid field invariants.
func checkTreeGrid(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	emit := func(field, problem string) {
		*findings = append(*findings, Finding{
			Code:     "FUARAN226",
			Path:     kindPath + "." + field,
			Message:  fmt.Sprintf("grid '%s' declares invalid treegrid %s: %s (Phase 3340, D117)", nodeID, field, problem),
			Severity: SeverityError,
		})
	}
	if rawPK, present := kind.Fields["parentKeyField"]; present && rawPK != nil {
		pk, pkOK := rawPK.(wire.Str)
		rk, rkOK := kind.Fields["rowKeyField"].(wire.Str)
		if !pkOK || strings.TrimSpace(string(pk)) == "" {
			emit("parentKeyField", "parentKeyField must be a non-empty, non-whitespace field name")
		} else if !rkOK || strings.TrimSpace(string(rk)) == "" {
			emit("parentKeyField", "parentKeyField requires a non-empty rowKeyField")
		} else if pk == rk {
			emit("parentKeyField", fmt.Sprintf("parentKeyField ('%s') must differ from rowKeyField", string(pk)))
		}
	}
	if rawEK, present := kind.Fields["expandedStateKey"]; present && rawEK != nil {
		ek, ekOK := rawEK.(wire.Str)
		if !ekOK || strings.TrimSpace(string(ek)) == "" {
			emit("expandedStateKey", "expandedStateKey must be a non-empty, non-whitespace State key")
		} else if strings.HasPrefix(string(ek), "host.") {
			emit("expandedStateKey", fmt.Sprintf("expandedStateKey ('%s') must not start with the reserved 'host.' prefix", string(ek)))
		}
	}
}

// checkButtonMenu enforces FUARAN227 (Phase 3341, D118): Button action-menu invariants.
func checkButtonMenu(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	emit := func(subpath, problem string) {
		*findings = append(*findings, Finding{
			Code:     "FUARAN227",
			Path:     subpath,
			Message:  fmt.Sprintf("button '%s' declares invalid action menu: %s (Phase 3341, D118)", nodeID, problem),
			Severity: SeverityError,
		})
	}

	hasOnClick := isPresentNonNull(kind.Fields, "onClick")
	var menuItems wire.Arr
	if arr, ok := kind.Fields["menu"].(wire.Arr); ok {
		menuItems = arr
	}

	if !hasOnClick && len(menuItems) == 0 {
		emit(kindPath, "button must declare either onClick or at least one menu item")
	}
	if len(menuItems) > wire.MaxButtonMenuItems {
		emit(
			kindPath+".menu",
			fmt.Sprintf("menu length %d exceeds the maximum of %d items (WIRE_FORMAT 21.13)", len(menuItems), wire.MaxButtonMenuItems),
		)
	}

	for i, rawItem := range menuItems {
		item, ok := rawItem.(wire.Obj)
		if !ok {
			continue
		}
		itemPath := fmt.Sprintf("%s.menu[%d]", kindPath, i)
		switch lbl := item.Fields["label"].(type) {
		case wire.Str:
			if strings.TrimSpace(string(lbl)) == "" {
				emit(itemPath+".label", fmt.Sprintf("menu[%d].label must be a non-empty, non-whitespace string", i))
			}
		case wire.Obj:
			if lbl.Tag == "Literal" {
				if txt, ok := lbl.Fields["text"].(wire.Str); ok && strings.TrimSpace(string(txt)) == "" {
					emit(itemPath+".label", fmt.Sprintf("menu[%d].label must be a non-empty, non-whitespace string", i))
				}
			}
		}
		if icon, hasIcon := item.Fields["icon"].(wire.Str); hasIcon && strings.TrimSpace(string(icon)) == "" {
			emit(itemPath+".icon", fmt.Sprintf("menu[%d].icon must be a non-empty, non-whitespace icon identifier", i))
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
			for _, field := range []string{"pageStateKey", "windowStateKey", "expandedStateKey"} {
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

// ── FUARAN184–FUARAN189 — DrawingSpec.Manipulation pre-emit invariants (Phase 3076) ──

func wireFiniteFloat(v wire.Value) (float64, bool) {
	switch t := v.(type) {
	case wire.Int:
		return float64(t), true
	case wire.Float:
		f := float64(t)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

func optAxisFloat(fields map[string]wire.Value, name string) (present bool, val float64, finite bool) {
	raw, ok := fields[name]
	if !ok {
		return false, 0, true
	}
	if _, isNull := raw.(wire.Null); isNull {
		return false, 0, true
	}
	f, fin := wireFiniteFloat(raw)
	return true, f, fin
}

// checkDrawingManipulation enforces the six Phase 3076 pre-emit Error rules
// (FUARAN184–FUARAN189) on a constructed Drawing carrying a manipulation slot.
func checkDrawingManipulation(nodeID string, kind wire.Obj, path string, findings *[]Finding) {
	rawManip, ok := kind.Fields["manipulation"]
	if !ok {
		return
	}
	if _, isNull := rawManip.(wire.Null); isNull {
		return
	}
	manip, ok := rawManip.(wire.Obj)
	if !ok {
		return
	}

	// FUARAN189: degenerate viewBox with manipulation present (coordinate inversion
	// would divide by zero or produce non-finite coordinates).
	vb, vbOK := kind.Fields["viewBox"].(wire.Obj)
	_, minXOK := wireFiniteFloat(vb.Fields["minX"])
	_, minYOK := wireFiniteFloat(vb.Fields["minY"])
	w, wOK := wireFiniteFloat(vb.Fields["width"])
	h, hOK := wireFiniteFloat(vb.Fields["height"])
	if !vbOK || !minXOK || !minYOK || !wOK || !hOK || w <= 0 || h <= 0 {
		*findings = append(*findings, Finding{
			Code: "FUARAN189", Path: path + ".viewBox",
			Message: fmt.Sprintf(
				"drawing '%s' declares manipulation on a degenerate viewBox (width and height must be finite and strictly positive)",
				nodeID),
			Severity: SeverityError,
		})
	}

	channelNames := [...]string{"x", "y", "panX", "panY", "zoom"}
	type declaredChannel struct {
		name string
		obj  wire.Obj
	}
	var declared []declaredChannel
	for _, ch := range channelNames {
		if raw, present := manip.Fields[ch]; present {
			if axis, isObj := raw.(wire.Obj); isObj {
				declared = append(declared, declaredChannel{name: ch, obj: axis})
			}
		}
	}

	// FUARAN184: manipulation present with all five channels absent.
	if len(declared) == 0 {
		*findings = append(*findings, Finding{
			Code: "FUARAN184", Path: path + ".manipulation",
			Message: fmt.Sprintf(
				"drawing '%s' declares manipulation with no channels (at least one of x, y, panX, panY, or zoom is required)",
				nodeID),
			Severity: SeverityError,
		})
		return
	}

	seenKeys := make(map[string][]string, len(declared))
	var seenOrder []string

	for _, dc := range declared {
		ch := dc.name
		fields := dc.obj.Fields
		chPath := path + ".manipulation." + ch

		// FUARAN185: stateKey empty/whitespace or starts with "host.".
		keyVal, keyOK := fields["stateKey"].(wire.Str)
		key := string(keyVal)
		switch {
		case !keyOK || strings.TrimSpace(key) == "":
			*findings = append(*findings, Finding{
				Code: "FUARAN185", Path: chPath + ".stateKey",
				Message: fmt.Sprintf(
					"drawing '%s' manipulation channel '%s' has an empty stateKey",
					nodeID, ch),
				Severity: SeverityError,
			})
		case strings.HasPrefix(key, "host."):
			*findings = append(*findings, Finding{
				Code: "FUARAN185", Path: chPath + ".stateKey",
				Message: fmt.Sprintf(
					"drawing '%s' manipulation channel '%s' stateKey '%s' must not start with 'host.'",
					nodeID, ch, key),
				Severity: SeverityError,
			})
		default:
			if _, exists := seenKeys[key]; !exists {
				seenOrder = append(seenOrder, key)
			}
			seenKeys[key] = append(seenKeys[key], ch)
		}

		// FUARAN186: non-finite min/max/initial, inverted bounds, initial outside
		// effective [min, max], or invalid zoom bounds.
		minPresent, minVal, minFinite := optAxisFloat(fields, "min")
		maxPresent, maxVal, maxFinite := optAxisFloat(fields, "max")
		initPresent, initVal, initFinite := optAxisFloat(fields, "initial")

		if minPresent && !minFinite {
			*findings = append(*findings, Finding{
				Code: "FUARAN186", Path: chPath + ".min",
				Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' min must be a finite number", nodeID, ch),
				Severity: SeverityError,
			})
		}
		if maxPresent && !maxFinite {
			*findings = append(*findings, Finding{
				Code: "FUARAN186", Path: chPath + ".max",
				Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' max must be a finite number", nodeID, ch),
				Severity: SeverityError,
			})
		}
		if initPresent && !initFinite {
			*findings = append(*findings, Finding{
				Code: "FUARAN186", Path: chPath + ".initial",
				Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' initial must be a finite number", nodeID, ch),
				Severity: SeverityError,
			})
		}

		if ch == "zoom" {
			minPosOK := true
			if minPresent && minFinite && minVal <= 0 {
				minPosOK = false
				*findings = append(*findings, Finding{
					Code: "FUARAN186", Path: chPath + ".min",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel 'zoom' min (%g) must be strictly positive", nodeID, minVal),
					Severity: SeverityError,
				})
			}
			maxPosOK := true
			if maxPresent && maxFinite && maxVal <= 0 {
				maxPosOK = false
				*findings = append(*findings, Finding{
					Code: "FUARAN186", Path: chPath + ".max",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel 'zoom' max (%g) must be strictly positive", nodeID, maxVal),
					Severity: SeverityError,
				})
			}
			if minFinite && maxFinite && minPosOK && maxPosOK {
				effMin := 0.25
				if minPresent {
					effMin = minVal
				}
				effMax := 4.0
				if maxPresent {
					effMax = maxVal
				}
				if effMin > effMax {
					*findings = append(*findings, Finding{
						Code: "FUARAN186", Path: chPath,
						Message:  fmt.Sprintf("drawing '%s' manipulation channel 'zoom' effective bounds [%g, %g] have min > max", nodeID, effMin, effMax),
						Severity: SeverityError,
					})
				} else if initPresent && initFinite && (initVal < effMin || initVal > effMax) {
					*findings = append(*findings, Finding{
						Code: "FUARAN186", Path: chPath + ".initial",
						Message:  fmt.Sprintf("drawing '%s' manipulation channel 'zoom' initial (%g) lies outside effective bounds [%g, %g]", nodeID, initVal, effMin, effMax),
						Severity: SeverityError,
					})
				}
			}
		} else {
			orderOK := true
			if minPresent && maxPresent && minFinite && maxFinite && minVal > maxVal {
				orderOK = false
				*findings = append(*findings, Finding{
					Code: "FUARAN186", Path: chPath,
					Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' min (%g) is greater than max (%g)", nodeID, ch, minVal, maxVal),
					Severity: SeverityError,
				})
			}
			if orderOK && initPresent && initFinite {
				belowMin := minPresent && minFinite && initVal < minVal
				aboveMax := maxPresent && maxFinite && initVal > maxVal
				if belowMin || aboveMax {
					*findings = append(*findings, Finding{
						Code: "FUARAN186", Path: chPath + ".initial",
						Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' initial (%g) lies outside declared bounds", nodeID, ch, initVal),
						Severity: SeverityError,
					})
				}
			}
		}

		// FUARAN187: non-finite or zero sensitivity, or non-finite or non-positive step.
		sensPresent, sensVal, sensFinite := optAxisFloat(fields, "sensitivity")
		if sensPresent {
			if !sensFinite {
				*findings = append(*findings, Finding{
					Code: "FUARAN187", Path: chPath + ".sensitivity",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' sensitivity must be a finite non-zero number", nodeID, ch),
					Severity: SeverityError,
				})
			} else if sensVal == 0 {
				*findings = append(*findings, Finding{
					Code: "FUARAN187", Path: chPath + ".sensitivity",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' sensitivity must be non-zero", nodeID, ch),
					Severity: SeverityError,
				})
			}
		}
		stepPresent, stepVal, stepFinite := optAxisFloat(fields, "step")
		if stepPresent {
			if !stepFinite {
				*findings = append(*findings, Finding{
					Code: "FUARAN187", Path: chPath + ".step",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' step must be a finite strictly positive number", nodeID, ch),
					Severity: SeverityError,
				})
			} else if stepVal <= 0 {
				*findings = append(*findings, Finding{
					Code: "FUARAN187", Path: chPath + ".step",
					Message:  fmt.Sprintf("drawing '%s' manipulation channel '%s' step (%g) must be strictly positive", nodeID, ch, stepVal),
					Severity: SeverityError,
				})
			}
		}
	}

	// FUARAN188: duplicate stateKey across manipulation channels.
	for _, key := range seenOrder {
		channels := seenKeys[key]
		if len(channels) > 1 {
			*findings = append(*findings, Finding{
				Code: "FUARAN188", Path: path + ".manipulation." + channels[1] + ".stateKey",
				Message: fmt.Sprintf(
					"drawing '%s' manipulation binds duplicate stateKey '%s' across channels %s",
					nodeID, key, strings.Join(channels, ", ")),
				Severity: SeverityError,
			})
		}
	}
}

// ── FUARAN190–FUARAN198 — DrawingSpec.Handles pre-emit invariants (Phase 3077) ──

const maxDrawingHandles = 64

func optPresentField(fields map[string]wire.Value, name string) (wire.Value, bool) {
	v, ok := fields[name]
	if !ok {
		return nil, false
	}
	if _, isNull := v.(wire.Null); isNull {
		return nil, false
	}
	return v, true
}

// checkDrawingHandles enforces the nine Phase 3077 pre-emit Error rules
// (FUARAN190–FUARAN198) on a constructed Drawing carrying a non-empty handles
// list.
func checkDrawingHandles(nodeID string, kind wire.Obj, path string, findings *[]Finding) {
	rawHandles, ok := optPresentField(kind.Fields, "handles")
	if !ok {
		return
	}
	handles, ok := rawHandles.(wire.Arr)
	if !ok || len(handles) == 0 {
		return
	}

	// FUARAN198: degenerate viewBox with non-empty handles.
	vb, vbOK := kind.Fields["viewBox"].(wire.Obj)
	_, minXOK := wireFiniteFloat(vb.Fields["minX"])
	_, minYOK := wireFiniteFloat(vb.Fields["minY"])
	w, wOK := wireFiniteFloat(vb.Fields["width"])
	h, hOK := wireFiniteFloat(vb.Fields["height"])
	if !vbOK || !minXOK || !minYOK || !wOK || !hOK || w <= 0 || h <= 0 {
		*findings = append(*findings, Finding{
			Code: "FUARAN198", Path: path + ".viewBox",
			Message: fmt.Sprintf(
				"drawing '%s' declares handles on a degenerate viewBox (width and height must be finite and strictly positive)",
				nodeID),
			Severity: SeverityError,
		})
	}

	// FUARAN190: handles list exceeds bounded ceiling (64).
	if len(handles) > maxDrawingHandles {
		*findings = append(*findings, Finding{
			Code: "FUARAN190", Path: path + ".handles",
			Message: fmt.Sprintf(
				"drawing '%s' declares %d handles, exceeding the ceiling of %d",
				nodeID, len(handles), maxDrawingHandles),
			Severity: SeverityError,
		})
	}

	// Collect valid manipulation stateKeys for cross-slot collision checks (FUARAN197).
	manipKeys := make(map[string][]string)
	if rawManip, hasManip := optPresentField(kind.Fields, "manipulation"); hasManip {
		if manip, ok := rawManip.(wire.Obj); ok {
			for _, ch := range [...]string{"x", "y", "panX", "panY", "zoom"} {
				axis, ok := manip.Fields[ch].(wire.Obj)
				if !ok {
					continue
				}
				if kv, ok := axis.Fields["stateKey"].(wire.Str); ok {
					k := string(kv)
					if strings.TrimSpace(k) != "" && !strings.HasPrefix(k, "host.") {
						manipKeys[k] = append(manipKeys[k], "manipulation."+ch)
					}
				}
			}
		}
	}

	seenIDs := make(map[string]bool, len(handles))
	handleSeenKeys := make(map[string][]string, len(handles)*2)
	var handleKeyOrder []string

	recordHandleKey := func(idx int, handleID, axisField, hPath string, raw wire.Value) {
		kv, ok := raw.(wire.Str)
		k := string(kv)
		switch {
		case !ok || strings.TrimSpace(k) == "":
			*findings = append(*findings, Finding{
				Code: "FUARAN194", Path: hPath + "." + axisField,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s must be non-empty",
					nodeID, idx, handleID, axisField),
				Severity: SeverityError,
			})
		case strings.HasPrefix(k, "host."):
			*findings = append(*findings, Finding{
				Code: "FUARAN194", Path: hPath + "." + axisField,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s '%s' must not start with 'host.'",
					nodeID, idx, handleID, axisField, k),
				Severity: SeverityError,
			})
		default:
			owner := fmt.Sprintf("handles[%d].%s", idx, axisField)
			if _, exists := handleSeenKeys[k]; !exists {
				handleKeyOrder = append(handleKeyOrder, k)
			}
			handleSeenKeys[k] = append(handleSeenKeys[k], owner)
		}
	}

	checkAxisBounds := func(idx int, handleID, hPath, axisName, boundsName string, fields map[string]wire.Value) {
		coordPresent, coordVal, coordFinite := optAxisFloat(fields, axisName)
		if coordPresent && !coordFinite {
			*findings = append(*findings, Finding{
				Code: "FUARAN195", Path: hPath + "." + axisName,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s must be a finite number",
					nodeID, idx, handleID, axisName),
				Severity: SeverityError,
			})
		}
		rawBounds, hasBounds := optPresentField(fields, boundsName)
		if !hasBounds {
			return
		}
		bObj, ok := rawBounds.(wire.Obj)
		if !ok {
			*findings = append(*findings, Finding{
				Code: "FUARAN195", Path: hPath + "." + boundsName,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s must be a valid RangePair object",
					nodeID, idx, handleID, boundsName),
				Severity: SeverityError,
			})
			return
		}
		minVal, minFinite := wireFiniteFloat(bObj.Fields["min"])
		maxVal, maxFinite := wireFiniteFloat(bObj.Fields["max"])
		if !minFinite || !maxFinite {
			*findings = append(*findings, Finding{
				Code: "FUARAN195", Path: hPath + "." + boundsName,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s min and max must be finite numbers",
					nodeID, idx, handleID, boundsName),
				Severity: SeverityError,
			})
		} else if minVal > maxVal {
			*findings = append(*findings, Finding{
				Code: "FUARAN195", Path: hPath + "." + boundsName,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s min (%g) is greater than max (%g)",
					nodeID, idx, handleID, boundsName, minVal, maxVal),
				Severity: SeverityError,
			})
		} else if coordPresent && coordFinite && (coordVal < minVal || coordVal > maxVal) {
			*findings = append(*findings, Finding{
				Code: "FUARAN195", Path: hPath + "." + axisName,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') %s (%g) lies outside %s [%g, %g]",
					nodeID, idx, handleID, axisName, coordVal, boundsName, minVal, maxVal),
				Severity: SeverityError,
			})
		}
	}

	for idx, item := range handles {
		handle, ok := item.(wire.Obj)
		if !ok {
			continue
		}
		fields := handle.Fields
		hPath := fmt.Sprintf("%s.handles[%d]", path, idx)

		// FUARAN191: empty/whitespace or duplicate handle id.
		idVal, idOK := fields["id"].(wire.Str)
		handleID := string(idVal)
		switch {
		case !idOK || strings.TrimSpace(handleID) == "":
			*findings = append(*findings, Finding{
				Code: "FUARAN191", Path: hPath + ".id",
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] id must be non-empty",
					nodeID, idx),
				Severity: SeverityError,
			})
		case seenIDs[handleID]:
			*findings = append(*findings, Finding{
				Code: "FUARAN191", Path: hPath + ".id",
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] duplicates handle id '%s'",
					nodeID, idx, handleID),
				Severity: SeverityError,
			})
		default:
			seenIDs[handleID] = true
		}

		// FUARAN192: empty/whitespace literal accessible label.
		rawLabel, hasLabel := optPresentField(fields, "label")
		if !hasLabel {
			*findings = append(*findings, Finding{
				Code: "FUARAN192", Path: hPath + ".label",
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') label must be non-empty",
					nodeID, idx, handleID),
				Severity: SeverityError,
			})
		} else if isBlankLabel(rawLabel) {
			*findings = append(*findings, Finding{
				Code: "FUARAN192", Path: hPath + ".label",
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') literal label must be non-empty",
					nodeID, idx, handleID),
				Severity: SeverityError,
			})
		}

		// FUARAN193 & FUARAN194: bound axes and stateKey validity.
		xKeyRaw, hasXKey := optPresentField(fields, "xStateKey")
		yKeyRaw, hasYKey := optPresentField(fields, "yStateKey")
		if !hasXKey && !hasYKey {
			*findings = append(*findings, Finding{
				Code: "FUARAN193", Path: hPath,
				Message: fmt.Sprintf(
					"drawing '%s' handle[%d] ('%s') declares neither xStateKey nor yStateKey",
					nodeID, idx, handleID),
				Severity: SeverityError,
			})
		}
		if hasXKey {
			recordHandleKey(idx, handleID, "xStateKey", hPath, xKeyRaw)
		}
		if hasYKey {
			recordHandleKey(idx, handleID, "yStateKey", hPath, yKeyRaw)
		}

		// FUARAN195: coordinates and bounds.
		checkAxisBounds(idx, handleID, hPath, "x", "xBounds", fields)
		checkAxisBounds(idx, handleID, hPath, "y", "yBounds", fields)

		// FUARAN216: a scale is one a place can be turned back into a value on.
		for _, axis := range [...]string{"x", "y"} {
			scale, ok := fields[axis+"Scale"].(wire.Obj)
			if !ok {
				continue
			}
			if problem := drawingScaleProblem(scale, fields[axis+"Bounds"], axis); problem != "" {
				*findings = append(*findings, Finding{
					Code: "FUARAN216", Path: hPath + "." + axis + "Scale",
					Message: fmt.Sprintf(
						"drawing '%s' handles[%d] ('%s') %sScale cannot be turned back into a value: %s (Phase 3129)",
						nodeID, idx, handleID, axis, problem),
					Severity: SeverityError,
				})
			}
		}

		// FUARAN196: step and hitRadius must be finite and strictly positive.
		for _, param := range [...]string{"step", "hitRadius"} {
			present, val, finite := optAxisFloat(fields, param)
			if !present {
				continue
			}
			if !finite {
				*findings = append(*findings, Finding{
					Code: "FUARAN196", Path: hPath + "." + param,
					Message: fmt.Sprintf(
						"drawing '%s' handle[%d] ('%s') %s must be a finite strictly positive number",
						nodeID, idx, handleID, param),
					Severity: SeverityError,
				})
			} else if val <= 0 {
				*findings = append(*findings, Finding{
					Code: "FUARAN196", Path: hPath + "." + param,
					Message: fmt.Sprintf(
						"drawing '%s' handle[%d] ('%s') %s (%g) must be strictly positive",
						nodeID, idx, handleID, param, val),
					Severity: SeverityError,
				})
			}
		}
	}

	// FUARAN197: duplicate stateKey within handles (including xStateKey ==
	// yStateKey) or colliding with Drawing.manipulation on the same Drawing.
	for _, key := range handleKeyOrder {
		hOwners := handleSeenKeys[key]
		mOwners := manipKeys[key]
		total := len(mOwners) + len(hOwners)
		if total > 1 {
			allOwners := make([]string, 0, total)
			allOwners = append(allOwners, mOwners...)
			allOwners = append(allOwners, hOwners...)
			reportOwner := hOwners[0]
			if len(mOwners) == 0 && len(hOwners) > 1 {
				reportOwner = hOwners[1]
			}
			*findings = append(*findings, Finding{
				Code: "FUARAN197", Path: path + "." + reportOwner,
				Message: fmt.Sprintf(
					"drawing '%s' binds duplicate stateKey '%s' across %s",
					nodeID, key, strings.Join(allOwners, ", ")),
				Severity: SeverityError,
			})
		}
	}
}

func isNodeStaticallyHidden(node wire.Node) bool {
	if vis, hasVis := node.Extras["visible"]; hasVis {
		if b, ok := vis.(wire.Bool); ok && !bool(b) {
			return true
		}
		if obj, ok := vis.(wire.Obj); ok && obj.Tag == "Static" {
			if b, ok := obj.Fields["value"].(wire.Bool); ok && !bool(b) {
				return true
			}
		}
	}
	if a11y, ok := node.Extras["accessibility"].(wire.Obj); ok {
		if hid, hasHid := a11y.Fields["hidden"]; hasHid {
			if b, ok := hid.(wire.Bool); ok && bool(b) {
				return true
			}
			if obj, ok := hid.(wire.Obj); ok && obj.Tag == "Static" {
				if b, ok := obj.Fields["value"].(wire.Bool); ok && bool(b) {
					return true
				}
			}
		}
	}
	return false
}

// checkChartHandles enforces FUARAN217 (Phase 3129): a chart's handle can be
// dragged, and its value can be held. Each is told the first thing wrong with it.
func checkChartHandles(nodeID string, kind wire.Obj, path string, findings *[]Finding) {
	handles, _ := kind.Fields["handles"].(wire.Arr)
	for i := range handles {
		if problem := chartHandleProblem(kind.Fields, handles, i); problem != "" {
			*findings = append(*findings, Finding{
				Code: "FUARAN217", Path: fmt.Sprintf("%s.handles[%d]", path, i),
				Message:  fmt.Sprintf("chart '%s' handles[%d] %s (Phase 3129)", nodeID, i, problem),
				Severity: SeverityError,
			})
		}
	}
}

// checkChartMarks enforces FUARAN218 (Phases 3130 and 3131): a box plot, a range bar, a
// treemap, a flow diagram or a map names the columns it reads, and its regions and its rows
// can be drawn.
func checkChartMarks(nodeID string, kind wire.Obj, path string, findings *[]Finding) {
	chart := aChart(kind.Fields)
	phase := 3130
	switch chart.kind() {
	case "Choropleth":
		phase = 3131
	case "Fan", "NestedFunnel", "Dumbbell", "Waterfall", "Slope", "CorrespondenceMap":
		phase = 2656
	}
	refuse := func(member, problem string) {
		*findings = append(*findings, Finding{
			Code: "FUARAN218", Path: path + "." + member,
			Message:  fmt.Sprintf("chart '%s' %s (Phase %d)", nodeID, problem, phase),
			Severity: SeverityError,
		})
	}
	if _, isOne := markColumns[chart.kind()]; !isOne {
		return
	}
	if _, formatted := optPresentField(chart, "valueFormat"); formatted && chart.endsOn() != "" {
		refuse("valueFormat", "declares valueFormat for ends that are dates, which the axis writes itself; drop valueFormat")
	}
	// A chart that states series is refused for those, and may name any number of columns.
	_, stated := optPresentField(chart, "series")
	member, problem := "yFields", chart.markFieldProblem()
	if problem == "" {
		member, problem = "regions", chart.regionProblem()
	}
	if problem == "" {
		member, problem = chart.promotedSpecProblem()
	}
	if problem != "" {
		if !stated {
			refuse(member, problem)
		}
		return
	}
	if problem := chart.markRowsProblem(chart.staticRows()); problem != "" {
		refuse("source", problem)
	}
}

// checkMainLandmarks enforces FUARAN199 (Error, Phase 3159 / D78): at most one
// statically non-hidden Box with role="Main" per document/Mount scope, and no nested Main.
func checkMainLandmarks(root wire.Node, path string, findings *[]Finding) {
	var walkScope func(n wire.Node, p string, firstMainID *string, hiddenDepth int, activeMainID string)
	walkScope = func(n wire.Node, p string, firstMainID *string, hiddenDepth int, activeMainID string) {
		selfHidden := isNodeStaticallyHidden(n)
		effectivelyHidden := hiddenDepth > 0 || selfHidden
		role, _ := n.Kind.Fields["role"].(wire.Str)
		isNonHiddenMain := !effectivelyHidden && n.Kind.Tag == "Box" && string(role) == "Main"
		if isNonHiddenMain {
			if activeMainID != "" {
				*findings = append(*findings, Finding{
					Code: "FUARAN199",
					Path: p + ".kind.role",
					Message: fmt.Sprintf(
						"node '%s' declares BoxRole.Main which is nested inside ancestor main landmark '%s' "+
							"— a document/mount scope may contain at most one statically non-hidden main landmark "+
							"and it must not nest inside another main landmark (Phase 3159)",
						n.ID, activeMainID),
					Severity: SeverityError,
				})
			} else if *firstMainID != "" {
				*findings = append(*findings, Finding{
					Code: "FUARAN199",
					Path: p + ".kind.role",
					Message: fmt.Sprintf(
						"node '%s' declares BoxRole.Main which duplicates main landmark '%s' "+
							"— a document/mount scope may contain at most one statically non-hidden main landmark "+
							"and it must not nest inside another main landmark (Phase 3159)",
						n.ID, *firstMainID),
					Severity: SeverityError,
				})
			} else {
				*firstMainID = n.ID
			}
		}

		nextHidden := hiddenDepth
		if selfHidden {
			nextHidden++
		}
		nextActive := activeMainID
		if isNonHiddenMain {
			nextActive = n.ID
		}
		for _, slot := range childSlots(n) {
			cp := p + slot.JSONPath()
			if n.Kind.Tag == "Mount" && len(slot.Path()) >= 2 && slot.Path()[0] == "kind" && slot.Path()[1] == "inputs" {
				nestedFirst := ""
				walkScope(slot.Node, cp, &nestedFirst, 0, "")
			} else {
				walkScope(slot.Node, cp, firstMainID, nextHidden, nextActive)
			}
		}
	}
	firstMain := ""
	walkScope(root, path, &firstMain, 0, "")
}

func isPresentNonNull(fields map[string]wire.Value, key string) bool {
	v, ok := fields[key]
	if !ok {
		return false
	}
	_, isNull := v.(wire.Null)
	return !isNull
}

// checkEmbed enforces FUARAN200 (src XOR srcDoc), FUARAN201 (no permissions on
// inline srcDoc), and FUARAN202 (safe inline HTML) (Phase 3179 / D80).
func checkEmbed(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	hasSrc := isPresentNonNull(kind.Fields, "src")
	hasDoc := isPresentNonNull(kind.Fields, "srcDoc")
	if hasSrc && hasDoc {
		*findings = append(*findings, Finding{
			Code: "FUARAN200",
			Path: kindPath + ".srcDoc",
			Message: fmt.Sprintf(
				"embed '%s' sets both src and srcDoc — specify exactly one of src (external URL binding) or srcDoc (sandboxed inline HTML) (Phase 3179)",
				nodeID),
			Severity: SeverityError,
		})
	} else if !hasSrc && !hasDoc {
		*findings = append(*findings, Finding{
			Code: "FUARAN200",
			Path: kindPath + ".src",
			Message: fmt.Sprintf(
				"embed '%s' omits both src and srcDoc — specify exactly one of src (external URL binding) or srcDoc (sandboxed inline HTML) (Phase 3179)",
				nodeID),
			Severity: SeverityError,
		})
	}

	if hasDoc {
		if perms, ok := kind.Fields["permissions"].(wire.Arr); ok && len(perms) > 0 {
			*findings = append(*findings, Finding{
				Code: "FUARAN201",
				Path: kindPath + ".permissions",
				Message: fmt.Sprintf(
					"embed '%s' declares non-empty permissions alongside inline srcDoc — inline document embeds are unconditionally locked down to sandbox=\"\" with no allow grants (Phase 3179)",
					nodeID),
				Severity: SeverityError,
			})
		}
		if docStr, ok := kind.Fields["srcDoc"].(wire.Str); ok {
			if reason, unsafe := wire.FindSrcDocUnsafeReason(string(docStr)); unsafe {
				*findings = append(*findings, Finding{
					Code: "FUARAN202",
					Path: kindPath + ".srcDoc",
					Message: fmt.Sprintf(
						"embed '%s' inline srcDoc contains unsafe active HTML (%s) (Phase 3179)",
						nodeID, reason),
					Severity: SeverityError,
				})
			}
		}
	}
}

// checkBoxThemeScope enforces FUARAN203: every Box.themeScope key must match
// ^--fuaran-[a-z0-9-]+$ and carry a non-empty safe CSS custom property value (D80).
func checkBoxThemeScope(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	scopeObj, ok := kind.Fields["themeScope"].(wire.Obj)
	if !ok || len(scopeObj.Fields) == 0 {
		return
	}
	keys := make([]string, 0, len(scopeObj.Fields))
	for k := range scopeObj.Fields {
		keys = append(keys, k)
	}
	canonical.SortKeys(keys)
	for _, key := range keys {
		entryPath := kindPath + ".themeScope." + key
		if !wire.IsFuaranCustomPropertyName(key) {
			*findings = append(*findings, Finding{
				Code: "FUARAN203",
				Path: entryPath,
				Message: fmt.Sprintf(
					"box '%s' themeScope token '%s' must match '^--fuaran-[a-z0-9-]+$' — container theme overrides are restricted to Fuaran custom properties (Phase 3179)",
					nodeID, key),
				Severity: SeverityError,
			})
			continue
		}
		val, ok := scopeObj.Fields[key].(wire.Str)
		if !ok || !wire.IsSafeThemeScopeValue(string(val)) {
			*findings = append(*findings, Finding{
				Code: "FUARAN203",
				Path: entryPath,
				Message: fmt.Sprintf(
					"box '%s' themeScope token '%s' has an empty or unsafe CSS value (Phase 3179)",
					nodeID, key),
				Severity: SeverityError,
			})
		}
	}
}

// checkBoxKeyBindings enforces FUARAN204: duplicate Box.keyBindings entries on the same BoxKey (D81).
func checkBoxKeyBindings(nodeID string, kind wire.Obj, kindPath string, findings *[]Finding) {
	kbs, ok := kind.Fields["keyBindings"].(wire.Arr)
	if !ok || len(kbs) == 0 {
		return
	}
	seen := make(map[string]int, len(kbs))
	for i, item := range kbs {
		kb, ok := item.(wire.Obj)
		if !ok {
			continue
		}
		keyVal, ok := kb.Fields["key"].(wire.Str)
		if !ok {
			continue
		}
		k := string(keyVal)
		if first, dup := seen[k]; dup {
			*findings = append(*findings, Finding{
				Code: "FUARAN204",
				Path: fmt.Sprintf("%s.keyBindings[%d].key", kindPath, i),
				Message: fmt.Sprintf(
					"box '%s' binds key '%s' at keyBindings[%d] which duplicates keyBindings[%d] (Phase 3180)",
					nodeID, k, i, first),
				Severity: SeverityError,
			})
			continue
		}
		seen[k] = i
	}
}

func finiteSliderNumber(v wire.Value) (float64, bool) {
	switch t := v.(type) {
	case wire.Int:
		f := float64(t)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case wire.Float:
		f := float64(t)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

// checkSliderControls enforces FUARAN205 (finite min < max and optional step > 0) and
// FUARAN206 (Static slider value outside [min, max]) across Form.fields and Filters.items (D81).
func checkSliderControls(nodeID string, kind wire.Obj, listKey, kindPath string, findings *[]Finding) {
	entries, ok := kind.Fields[listKey].(wire.Arr)
	if !ok {
		return
	}
	for i, rawEntry := range entries {
		entry, ok := rawEntry.(wire.Obj)
		if !ok {
			continue
		}
		controlKind, ok := entry.Fields["kind"].(wire.Obj)
		if !ok || controlKind.Tag != "Slider" {
			continue
		}
		cPath := fmt.Sprintf("%s.%s[%d].kind", kindPath, listKey, i)
		entryID := "?"
		if idKey := "id"; listKey == "items" {
			idKey = "name"
			if s, ok := entry.Fields[idKey].(wire.Str); ok {
				entryID = string(s)
			}
		} else if s, ok := entry.Fields["id"].(wire.Str); ok {
			entryID = string(s)
		}

		minF, minOK := finiteSliderNumber(controlKind.Fields["min"])
		if !minOK {
			*findings = append(*findings, Finding{
				Code:     "FUARAN205",
				Path:     cPath + ".min",
				Message:  fmt.Sprintf("slider '%s' on '%s' declares non-finite min bound (Phase 3180)", entryID, nodeID),
				Severity: SeverityError,
			})
		}
		maxF, maxOK := finiteSliderNumber(controlKind.Fields["max"])
		if !maxOK {
			*findings = append(*findings, Finding{
				Code:     "FUARAN205",
				Path:     cPath + ".max",
				Message:  fmt.Sprintf("slider '%s' on '%s' declares non-finite max bound (Phase 3180)", entryID, nodeID),
				Severity: SeverityError,
			})
		}
		if minOK && maxOK && !(minF < maxF) {
			*findings = append(*findings, Finding{
				Code:     "FUARAN205",
				Path:     cPath,
				Message:  fmt.Sprintf("slider '%s' on '%s' requires min (%g) < max (%g) (Phase 3180)", entryID, nodeID, minF, maxF),
				Severity: SeverityError,
			})
		}
		if stepRaw, hasStep := controlKind.Fields["step"]; hasStep {
			stepF, stepOK := finiteSliderNumber(stepRaw)
			if !stepOK || stepF <= 0 {
				*findings = append(*findings, Finding{
					Code:     "FUARAN205",
					Path:     cPath + ".step",
					Message:  fmt.Sprintf("slider '%s' on '%s' requires a finite positive step (> 0) (Phase 3180)", entryID, nodeID),
					Severity: SeverityError,
				})
			}
		}
		if minOK && maxOK && minF < maxF {
			if valObj, ok := controlKind.Fields["value"].(wire.Obj); ok && valObj.Tag == "Static" {
				if valF, valOK := finiteSliderNumber(valObj.Fields["value"]); valOK && (valF < minF || valF > maxF) {
					*findings = append(*findings, Finding{
						Code:     "FUARAN206",
						Path:     cPath + ".value",
						Message:  fmt.Sprintf("slider '%s' on '%s' static value %g is outside [%g, %g] (Phase 3180)", entryID, nodeID, valF, minF, maxF),
						Severity: SeverityWarning,
					})
				}
			}
		}
	}
}
