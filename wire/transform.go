package wire

import (
	"fmt"
	"slices"
	"sort"

	coredf "github.com/fuaran-ui/fuaran-go/internal/core/dataframe"
)

// Binding.Transform's columnar source and pipeline, and Binding.Expr's expression
// (the Compute-layer wire surface, WIRE_FORMAT.md §3.3). Core reads them: the reader
// is internal/core/dataframe, the one the dataframe package decodes a source and a
// pipeline with, and so is the encoder that writes what it read. This file holds what
// belongs to the node wire alone: the unwrapping of a wrapped or row-major source, the
// size limit on an embedded expression, and the walk that finds an expression's `col`
// and `param` references. A shape Core refuses is WRONG_TYPE at the enclosing `source`
// / `pipeline` / `expr` path, mirroring the reference host's core-error mapping.

// ── Transform-source normalisation (Phase 815) ──────────────────────────────

// normaliseTransformSource applies the organic-demand leniencies for the
// Transform `source` slot, both observed cross-family (the Tier-D pilot,
// 2026-08-13): models bind a derived value to a Transform whose source is
// `{"$type":"State","defaultValue":[{row},…]}`. Two universal priors,
// accommodated as raw data at this host bridge, before the frame codec sees
// the value (the Bound-unwrap precedent — no frame-codec change, no wire-spec
// change, no new key). Mirrors the reference host's normaliser:
//
//  1. a `State`/`Static`/`Bound` binding WRAPPER around the data unwraps to
//     its `defaultValue`/`value` (initial-snapshot semantics — a LIVE
//     state-sourced Transform is deliberately not this); a wrapper carrying
//     neither payload field stays UNCHANGED and fails downstream;
//  2. ROW-MAJOR data (an array of row objects) transposes to the canonical
//     columnar `{"columns": …}` shape — FIRST-row key set (sorted ordinal,
//     the reference host's map ordering), absent cells (and non-object rows'
//     cells) filled with JSON null. Canonical columnar and `ref` sources pass
//     through untouched, so existing fixtures stay byte-identical.
//
// Ragged / mixed-type rows are deliberately NOT special-cased — they may fail
// downstream (the mixed-type didactic).
func normaliseTransformSource(raw any) any {
	unwrapped := raw
	if m, ok := raw.(map[string]any); ok {
		if t, ok := m["$type"].(string); ok && (t == "State" || t == "Static" || t == "Bound") {
			if inner, ok := m["defaultValue"]; ok {
				unwrapped = inner
			} else if inner, ok := m["value"]; ok {
				unwrapped = inner
			}
		}
	}
	rows, ok := unwrapped.([]any)
	if !ok || len(rows) == 0 {
		return unwrapped
	}
	first, ok := rows[0].(map[string]any)
	if !ok {
		return unwrapped
	}
	keys := make([]string, 0, len(first))
	for k := range first {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	cols := make(map[string]any, len(keys))
	for _, k := range keys {
		cells := make([]any, len(rows))
		for i, row := range rows {
			if rm, ok := row.(map[string]any); ok {
				cells[i] = rm[k] // absent → nil (JSON null)
			}
		}
		cols[k] = cells
	}
	return map[string]any{"columns": cols}
}

// ── The Core reader ─────────────────────────────────────────────────────────

// lower builds this package's tree from the Compute-layer values Core reads.
var lower = coredf.Lowering[Value]{
	Null:  Null{},
	Str:   func(s string) Value { return Str(s) },
	Int:   func(i int64) Value { return Int(i) },
	Float: func(f float64) Value { return Float(f) },
	Bool:  func(b bool) Value { return Bool(b) },
	Arr:   func(xs []Value) Value { return Arr(xs) },
	Obj:   func(tag string, fields map[string]Value) Value { return Obj{Tag: tag, Fields: fields} },
}

// lowered is one Core reading as this package's tree, a refusal of it WRONG_TYPE
// at path, the enclosing `source` / `pipeline` / `expr` slot.
func lowered[T any](value T, refused *coredf.ColumnError, lower func(T) Value, path string) Value {
	if refused != nil {
		fail(CodeWrongType, path, refused.Error())
	}
	return lower(value)
}

func decodeTransformSource(raw any, path string) Value {
	source, refused := coredf.DecodeSourceParsed(raw)
	keepLastColumn(source)
	return lowered(source, refused, lower.Source, path)
}

// keepLastColumn is for a schema that names one column twice: the encoder writes the
// first column of a name, and a node document has always been written with the last.
func keepLastColumn(source coredf.DataSource) {
	if e, ok := source.(coredf.Embedded); ok {
		slices.Reverse(e.Table.Columns)
	}
}

func decodeTransformExpr(raw any, path string) Value {
	expr, refused := coredf.DecodeExpr(raw)
	return lowered(expr, refused, lower.Expr, path)
}

func decodeTransformPipeline(raw any, path string) Value {
	checkStepNames(raw, path)
	steps, refused := coredf.DecodePipelineParsed(raw)
	return lowered(steps, refused, func(steps []coredf.Transform) Value {
		out := make(Arr, len(steps))
		for i, step := range steps {
			switch s := step.(type) {
			case coredf.Join:
				keepLastColumn(s.Source)
			case coredf.Union:
				keepLastColumn(s.Source)
			}
			out[i] = lower.Transform(step)
		}
		return out
	}, path)
}

// checkStepNames refuses a window's `of` / `as` and a pivot's `on` / `values` that is
// no string. Core's reader takes one as the empty name; a node document has always
// been refused for it.
func checkStepNames(raw any, path string) {
	steps, _ := raw.([]any)
	for _, step := range steps {
		m, _ := step.(map[string]any)
		var slots []string
		switch m["$type"] {
		case "window":
			slots = []string{"of", "as"}
		case "pivot":
			slots = []string{"on", "values"}
		}
		for _, slot := range slots {
			if v, given := m[slot]; given {
				if _, ok := v.(string); !ok {
					fail(CodeWrongType, path, fmt.Sprintf("%v.%s: expected string", m["$type"], slot))
				}
			}
		}
	}
}

// checkPipelineExprBound applies §21.8's expression-node bound to the
// expressions a Binding.Transform PIPELINE embeds (Phase 1662).
//
// MaxExprNodes bounded Binding.Expr alone until now, which made it bypassable
// by wrapping the expression in a Transform: a `derive`'s expression and a
// `filter`'s predicate reach the same evaluator and carried no ceiling on any
// host.
//
// `filter` and `derive` are the whole surface — the only pipeline steps carrying
// an expression; a `join` / `union` / `intersect` / `except` operand is a data
// source (embedded table or named ref), never another pipeline — so there is no
// recursive axis to descend.
//
// Same budget, counted per EMBEDDED EXPRESSION, refused with LIMIT_EXCEEDED at
// the path of the offending `pred` / `expr` member so an author is told which
// STEP to come back under. The first breach wins. exprWalk is reused rather than
// re-derived: its `col` verdict is ignored here (a `col` is perfectly ordinary
// in a pipeline expression) and its count is exactly what this bound wants.
func checkPipelineExprBound(pipeline Value, path string) {
	arr, ok := pipeline.(Arr)
	if !ok {
		return
	}
	for i, step := range arr {
		o, ok := step.(Obj)
		if !ok {
			continue
		}
		var slot string
		switch o.Tag {
		case "filter":
			slot = "pred"
		case "derive":
			slot = "expr"
		default:
			continue
		}
		expr, ok := o.Fields[slot]
		if !ok {
			continue
		}
		var names []string
		count := 0
		exprWalk(expr, &names, &count)
		if count > MaxExprNodes {
			failExpecting(CodeLimitExceeded, fmt.Sprintf("%s.pipeline[%d].%s", path, i, slot),
				fmt.Sprintf("expression exceeds the maximum of %d expression nodes (WIRE_FORMAT 21.8)", MaxExprNodes),
				fmt.Sprintf("at most %d ColExpr nodes in one pipeline expression", MaxExprNodes))
		}
	}
}

// exprWalk walks one decoded ColExpr, collecting its `param` names into names
// and counting its nodes into count; it returns true when a `col` reference is
// present (Phase 1534).
//
// Written here rather than derived from the algebra because neither question is
// the ALGEBRA's: `col` is perfectly ordinary in a pipeline expression, and the
// node ceiling is this WIRE's limit. One traversal answers both, and it stops as
// soon as either verdict is settled — a hostile expression is exactly the input
// that must not be walked to the end.
func exprWalk(expr Value, names *[]string, count *int) bool {
	*count++
	if *count > MaxExprNodes {
		return false
	}
	o, ok := expr.(Obj)
	if !ok {
		return false
	}
	push := func(n string) {
		for _, seen := range *names {
			if seen == n {
				return
			}
		}
		*names = append(*names, n)
	}
	switch o.Tag {
	case "col":
		return true
	case "param":
		if n, ok := o.Fields["name"].(Str); ok {
			push(string(n))
		}
		return false
	}
	sawCol := false
	for _, key := range []string{"expr", "left", "right", "else", "dividend", "divisor"} {
		if child, ok := o.Fields[key]; ok {
			if exprWalk(child, names, count) {
				sawCol = true
			}
		}
	}
	for _, key := range []string{"exprs", "args", "items"} {
		if children, ok := o.Fields[key].(Arr); ok {
			for _, child := range children {
				if exprWalk(child, names, count) {
					sawCol = true
				}
			}
		}
	}
	if branches, ok := o.Fields["cases"].(Arr); ok {
		for _, branch := range branches {
			if bo, ok := branch.(Obj); ok {
				for _, key := range []string{"when", "then"} {
					if child, ok := bo.Fields[key]; ok {
						if exprWalk(child, names, count) {
							sawCol = true
						}
					}
				}
			}
		}
	}
	if rounding, ok := o.Fields["rounding"].(Obj); ok {
		// A rounding's scale is a slot, a literal or {"$param":"<name>"}, counted as the
		// one leaf it is.
		*count++
		if scale, ok := rounding.Fields["scale"].(Obj); ok {
			if p, ok := scale.Fields["$param"].(Str); ok {
				push(string(p))
			}
		}
	}
	if o.Tag == "in" {
		// The `in`/`param` spelling names a LIST param in a `param` MEMBER
		// rather than in a nested `param` node, so the walk above cannot see it.
		if p, ok := o.Fields["param"].(Str); ok {
			push(string(p))
		}
	}
	return sawCol
}
