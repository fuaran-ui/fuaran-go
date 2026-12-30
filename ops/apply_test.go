package ops

import (
	"errors"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func mustDecode(t *testing.T, canonicalJSON string) wire.Node {
	t.Helper()
	node, err := wire.DecodeNode(canonicalJSON)
	if err != nil {
		t.Fatalf("DecodeNode: %v", err)
	}
	return node
}

func mustEncode(t *testing.T, n wire.Node) string {
	t.Helper()
	s, err := wire.EncodeNode(n)
	if err != nil {
		t.Fatalf("EncodeNode: %v", err)
	}
	return s
}

func stackOf(id string, children ...string) string {
	body := ""
	for i, c := range children {
		if i > 0 {
			body += ","
		}
		body += c
	}
	return `{"id":"` + id + `","kind":{"$type":"Box","children":[` + body +
		`],"layout":{"$type":"Flex","direction":"Vertical","wrap":false},"role":"Group"}}`
}

func markdownOf(id, text string) string {
	return `{"id":"` + id + `","kind":{"$type":"Markdown","text":"` + text + `"}}`
}

func applyErrCode(t *testing.T, op wire.Obj, tree wire.Node) ApplyErrorCode {
	t.Helper()
	after, err := Apply(op, tree)
	var aerr *ApplyError
	if !errors.As(err, &aerr) {
		t.Fatalf("expected an *ApplyError, got %v", err)
	}
	// On any failure the input tree is returned untouched.
	if got, want := mustEncode(t, after), mustEncode(t, tree); got != want {
		t.Errorf("failed apply mutated the tree:\n got %s\nwant %s", got, want)
	}
	if CanApply(op, tree) {
		t.Errorf("CanApply = true for a failing op (law: canApply ≡ apply success)")
	}
	return aerr.Code
}

func TestErrorPaths(t *testing.T) {
	markdown := mustDecode(t, markdownOf("a", "x"))
	rootMD := mustDecode(t, markdownOf("root", "x"))
	stackA := mustDecode(t, stackOf("s", markdownOf("a", "x")))
	stackDup := mustDecode(t, stackOf("s", markdownOf("dup", "x")))
	stackAB := mustDecode(t, stackOf("s", markdownOf("a", "x"), markdownOf("b", "y")))
	heading := mustDecode(t, `{"id":"h","kind":{"$type":"Heading","level":2,"text":"Title","variant":"Standard"}}`)
	nested := mustDecode(t, stackOf("outer", stackOf("inner", markdownOf("leaf", "x"))))
	child := mustDecode(t, markdownOf("new", "y"))
	dupChild := mustDecode(t, markdownOf("dup", "y"))

	obj := func(tag string, fields map[string]wire.Value) wire.Obj {
		return wire.Obj{Tag: tag, Fields: fields}
	}

	cases := []struct {
		name string
		op   wire.Obj
		tree wire.Node
		want ApplyErrorCode
	}{
		{"node not found", obj("RemoveNode", map[string]wire.Value{"target": wire.Str("ghost")}), markdown, CodeNodeNotFound},
		{"remove root", obj("RemoveNode", map[string]wire.Value{"target": wire.Str("root")}), rootMD, CodeKindMismatch},
		{"insert into childless kind", obj("InsertChild", map[string]wire.Value{
			"child": child, "parentId": wire.Str("a"),
		}), stackA, CodeChildlessKind},
		// 0.4.0 removed the ordinal, so there is no out-of-range insert to
		// reject. What replaces it: order is stated by naming ids, and a list
		// that is not an exact permutation of the parent's children fails loudly.
		{"reorder that is not an exact permutation", obj("ReorderChildren", map[string]wire.Value{
			"parentId": wire.Str("s"), "newOrder": wire.Arr{wire.Str("a")},
		}), stackAB, CodeOrderingMismatch},
		{"insert duplicate id", obj("InsertChild", map[string]wire.Value{
			"child": dupChild, "parentId": wire.Str("s"),
		}), stackDup, CodeDuplicateNodeID},
		{"unknown field", obj("UpdateProp", map[string]wire.Value{
			"path": wire.Str("Nope"), "target": wire.Str("a"), "value": wire.Str("v"),
		}), markdown, CodeFieldNotFound},
		{"nested path without a nested surface", obj("UpdateProp", map[string]wire.Value{
			"path": wire.Str("Spec.Text"), "target": wire.Str("a"), "value": wire.Str("v"),
		}), markdown, CodePathNotSupportedYet},
		{"update-prop type mismatch", obj("UpdateProp", map[string]wire.Value{
			"path": wire.Str("Level"), "target": wire.Str("h"), "value": wire.Str("not-an-int"),
		}), heading, CodeKindMismatch},
		{"slot not found", obj("ReplaceBinding", map[string]wire.Value{
			"binding": wire.Obj{Tag: "Static", Fields: map[string]wire.Value{"value": wire.Int(1)}},
			"slot":    wire.Str("Source"), "target": wire.Str("a"),
		}), markdown, CodeSlotNotFound},
		{"reorder mismatch", obj("ReorderChildren", map[string]wire.Value{
			"newOrder": wire.Arr{wire.Str("a"), wire.Str("z")}, "parentId": wire.Str("s"),
		}), stackAB, CodeOrderingMismatch},
		{"move into own descendant", obj("MoveNode", map[string]wire.Value{
			"newParentId": wire.Str("inner"), "target": wire.Str("outer"),
		}), nested, CodeKindMismatch},
		{"list segment without index", obj("UpdateProp", map[string]wire.Value{
			"path": wire.Str("Columns.Label"), "target": wire.Str("g"), "value": wire.Str("X"),
		}), mustDecode(t, `{"id":"g","kind":{"$type":"DataGrid","columns":[],"editable":false,"source":{"$type":"Static","value":"<opaque>"}}}`), CodePathInvalid},
		{"closure leaf not addressable", obj("UpdateProp", map[string]wire.Value{
			"path": wire.Str("Columns[0].Kind"), "target": wire.Str("g"), "value": wire.Str("Text"),
		}), mustDecode(t, `{"id":"g","kind":{"$type":"DataGrid","columns":[{"format":{"$type":"None"},"kind":{"$type":"Text"},"label":"A","value":"<closure>","width":{"$type":"Auto"}}],"editable":false,"source":{"$type":"Static","value":"<opaque>"}}}`), CodePathNotSupportedYet},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := applyErrCode(t, c.op, c.tree); got != c.want {
				t.Errorf("code = %s, want %s", got, c.want)
			}
		})
	}
}

func TestBatchAbortsAllOrNothing(t *testing.T) {
	base := mustDecode(t, stackOf("s", markdownOf("a", "x")))
	good := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
		"path": wire.Str("Text"), "target": wire.Str("a"), "value": wire.Str("changed"),
	}}
	bad := wire.Obj{Tag: "RemoveNode", Fields: map[string]wire.Value{"target": wire.Str("ghost")}}
	batch := wire.Obj{Tag: "Batch", Fields: map[string]wire.Value{"ops": wire.Arr{good, bad}}}

	after, err := Apply(batch, base)
	var aerr *ApplyError
	if !errors.As(err, &aerr) {
		t.Fatalf("expected an *ApplyError, got %v", err)
	}
	if aerr.Code != CodeBatchAborted || aerr.BatchIndex != 1 {
		t.Errorf("got %s at inner op %d, want BatchAborted at 1", aerr.Code, aerr.BatchIndex)
	}
	if got, want := mustEncode(t, after), mustEncode(t, base); got != want {
		t.Errorf("aborted batch left partial state:\n got %s\nwant %s", got, want)
	}
}

// Phase 867 — `UpdateProp Metric.TrendPolarity`, both arms.
//
// The reference engine exposes the slot on its UpdateProp surface with a closed
// coercion (`tryTrendPolarity`), so this host owes both halves of that: the legal
// case is written, and an illegal one is REFUSED rather than written. Refusal is
// the half worth a test — a coercer that accepted any string would pass every
// round-trip in the suite while letting an op put a word the renderer cannot read
// into the one slot whose whole job is to be readable.
func TestMetricTrendPolarityProp(t *testing.T) {
	metric := func(polarity string) string {
		slot := ""
		if polarity != "" {
			slot = `"trendPolarity":"` + polarity + `",`
		}
		return `{"id":"m","kind":{"$type":"Metric","label":"Avg wait","trend":{"$type":"Static","value":-0.0734},` +
			slot + `"value":{"$type":"Static","value":80}}}`
	}
	set := func(v wire.Value) wire.Obj {
		return wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
			"path": wire.Str("TrendPolarity"), "target": wire.Str("m"), "value": v,
		}}
	}

	after, err := Apply(set(wire.Str("LowerIsBetter")), mustDecode(t, metric("")))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got, want := mustEncode(t, after), metric("LowerIsBetter"); got != want {
		t.Errorf("polarity not set:\n got %s\nwant %s", got, want)
	}

	// `Neutral` is the reserved case; the other two are a wrong-cased spelling
	// and a plausible synonym. All three are outside the closed set, so all three
	// are a kind mismatch — the same class the reference's coercion returns.
	for _, bad := range []wire.Value{wire.Str("Neutral"), wire.Str("lowerIsBetter"), wire.Int(-1)} {
		if got := applyErrCode(t, set(bad), mustDecode(t, metric(""))); got != CodeKindMismatch {
			t.Errorf("TrendPolarity = %v: code = %s, want KindMismatch", bad, got)
		}
	}
}

func TestNestedTabHeaderLabel(t *testing.T) {
	tabs := func(second string) string {
		return `{"id":"analysis-tabs","kind":{"$type":"Tabs","children":[` +
			markdownOf("tab-a", "A") + `,` + markdownOf("tab-b", "B") +
			`],"tabHeaders":[{"label":"Overview"},{"label":"` + second + `"}]}}`
	}
	op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
		"path":   wire.Str("TabHeaders[1].Label"),
		"target": wire.Str("analysis-tabs"),
		"value":  wire.Obj{Tag: "Literal", Fields: map[string]wire.Value{"text": wire.Str("Breakdown")}},
	}}
	after, err := Apply(op, mustDecode(t, tabs("Detail")))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got, want := mustEncode(t, after), tabs("Breakdown"); got != want {
		t.Errorf("tab header not renamed:\n got %s\nwant %s", got, want)
	}
	if !CanApply(op, mustDecode(t, tabs("Detail"))) {
		t.Error("CanApply = false for a succeeding op")
	}
}

func TestNestedTabHeadersAbsentIsOutOfRange(t *testing.T) {
	base := mustDecode(t, `{"id":"bare-tabs","kind":{"$type":"Tabs","children":[`+markdownOf("only", "x")+`]}}`)
	op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
		"path":   wire.Str("TabHeaders[0].Label"),
		"target": wire.Str("bare-tabs"),
		"value":  wire.Obj{Tag: "Literal", Fields: map[string]wire.Value{"text": wire.Str("X")}},
	}}
	if got := applyErrCode(t, op, base); got != CodePositionOutOfRange {
		t.Errorf("code = %s, want PositionOutOfRange", got)
	}
}

// State-surface traversal: a node inside state.onLoading is addressable.
func TestApplyReachesStateSurfaces(t *testing.T) {
	base := mustDecode(t, `{"id":"m","kind":{"$type":"Markdown","text":"body"},"state":{"onLoading":{"id":"skel","kind":{"$type":"Skeleton","rows":3}}}}`)
	op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
		"path": wire.Str("Rows"), "target": wire.Str("skel"), "value": wire.Int(5),
	}}
	after, err := Apply(op, base)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := `{"id":"m","kind":{"$type":"Markdown","text":"body"},"state":{"onLoading":{"id":"skel","kind":{"$type":"Skeleton","rows":5}}}}`
	if got := mustEncode(t, after); got != want {
		t.Errorf("state-surface apply diverged:\n got %s\nwant %s", got, want)
	}
}

// Phase 2291 — PatchStyle applies over the node's CURRENT style, setting only
// the fields its delta names, and an all-default result is the absent slot.
func TestPatchStyle(t *testing.T) {
	styled := `{"id":"m","kind":{"$type":"Markdown","text":"x"},"style":{"tone":"Info","weight":"Spacious"}}`
	patch := func(t *testing.T, delta string) wire.Obj {
		t.Helper()
		op, err := wire.DecodeOp(`{"$type":"PatchStyle","style":` + delta + `,"target":"m"}`)
		if err != nil {
			t.Fatalf("DecodeOp: %v", err)
		}
		return op
	}
	apply := func(t *testing.T, op wire.Obj, tree wire.Node) wire.Node {
		t.Helper()
		after, err := Apply(op, tree)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		return after
	}

	t.Run("sets one field and carries the rest", func(t *testing.T) {
		got := mustEncode(t, apply(t, patch(t, `{"tone":"Brand"}`), mustDecode(t, styled)))
		want := `{"id":"m","kind":{"$type":"Markdown","text":"x"},"style":{"tone":"Brand","weight":"Spacious"}}`
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	})

	t.Run("an all-default result is the absent slot", func(t *testing.T) {
		got := mustEncode(t, apply(t, patch(t, `{"tone":"Default","weight":"Standard"}`), mustDecode(t, styled)))
		if want := markdownOf("m", "x"); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	})

	t.Run("patches an unstyled node over the default record", func(t *testing.T) {
		got := mustEncode(t, apply(t, patch(t, `{"emphasis":"Loud"}`), mustDecode(t, markdownOf("m", "x"))))
		want := `{"id":"m","kind":{"$type":"Markdown","text":"x"},"style":{"emphasis":"Loud"}}`
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	})

	t.Run("patches appearance and surface orthogonally and normalises Auto back to absent", func(t *testing.T) {
		after := apply(t, patch(t, `{"appearance":"Outline","surface":"Region"}`), mustDecode(t, styled))
		got := mustEncode(t, after)
		want := `{"id":"m","kind":{"$type":"Markdown","text":"x"},"style":{"appearance":"Outline","surface":"Region","tone":"Info","weight":"Spacious"}}`
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
		cleared := apply(t, patch(t, `{"appearance":"Auto","surface":"Auto","tone":"Default","weight":"Standard"}`), after)
		if got2 := mustEncode(t, cleared); got2 != markdownOf("m", "x") {
			t.Errorf("cleared = %s, want %s", got2, markdownOf("m", "x"))
		}
	})

	t.Run("patches of different fields commute", func(t *testing.T) {
		a, b := patch(t, `{"tone":"Brand"}`), patch(t, `{"voice":"Display"}`)
		base := mustDecode(t, styled)
		ab := mustEncode(t, apply(t, b, apply(t, a, base)))
		ba := mustEncode(t, apply(t, a, apply(t, b, base)))
		if ab != ba {
			t.Errorf("a;b = %s\nb;a = %s", ab, ba)
		}
	})

	t.Run("an unknown target is NodeNotFound", func(t *testing.T) {
		op, err := wire.DecodeOp(`{"$type":"PatchStyle","style":{"tone":"Brand"},"target":"ghost"}`)
		if err != nil {
			t.Fatalf("DecodeOp: %v", err)
		}
		if got := applyErrCode(t, op, mustDecode(t, styled)); got != CodeNodeNotFound {
			t.Errorf("code = %s, want %s", got, CodeNodeNotFound)
		}
	})
}

// Phase 2527 — the two trait ops replace their slot, and each has a spelling that
// removes it.
func TestTraitOps(t *testing.T) {
	apply := func(t *testing.T, op, tree string) string {
		t.Helper()
		decodedOp, err := wire.DecodeOp(op)
		if err != nil {
			t.Fatalf("DecodeOp: %v", err)
		}
		node, err := wire.DecodeNode(tree)
		if err != nil {
			t.Fatalf("DecodeNode: %v", err)
		}
		after, applyErr := Apply(decodedOp, node)
		if applyErr != nil {
			t.Fatalf("Apply: %v", applyErr)
		}
		got, err := wire.EncodeNode(after)
		if err != nil {
			t.Fatalf("EncodeNode: %v", err)
		}
		return got
	}
	const plain = `{"id":"m","kind":{"$type":"Markdown","text":"x"}}`
	const trait = `{"accessibility":{"describedBy":"h"},"id":"m","kind":{"$type":"Markdown","text":"x"}}`
	const hinted = `{"id":"m","kind":{"$type":"Markdown","text":"x"},"tooltip":"t"}`

	cases := []struct{ name, op, tree, want string }{
		{"set accessibility", `{"$type":"UpdateAccessibility","accessibility":{"describedBy":"h"},"target":"m"}`, plain, trait},
		{"replace, not merge", `{"$type":"UpdateAccessibility","accessibility":{"labelledBy":"l"},"target":"m"}`, trait,
			`{"accessibility":{"labelledBy":"l"},"id":"m","kind":{"$type":"Markdown","text":"x"}}`},
		{"an empty record removes the trait", `{"$type":"UpdateAccessibility","accessibility":{},"target":"m"}`, trait, plain},
		{"set tooltip", `{"$type":"UpdateTooltip","target":"m","tooltip":"t"}`, plain, hinted},
		{"an absent member clears it", `{"$type":"UpdateTooltip","target":"m"}`, hinted, plain},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := apply(t, c.op, c.tree); got != c.want {
				t.Errorf("got %s\nwant %s", got, c.want)
			}
		})
	}

	node, err := wire.DecodeNode(plain)
	if err != nil {
		t.Fatalf("DecodeNode: %v", err)
	}
	for _, raw := range []string{
		`{"$type":"UpdateAccessibility","accessibility":{},"target":"ghost"}`,
		`{"$type":"UpdateTooltip","target":"ghost"}`,
	} {
		op, err := wire.DecodeOp(raw)
		if err != nil {
			t.Fatalf("DecodeOp: %v", err)
		}
		var refused *ApplyError
		if _, applyErr := Apply(op, node); !errors.As(applyErr, &refused) || refused.Code != CodeNodeNotFound {
			t.Errorf("%s: want NodeNotFound, got %v", raw, applyErr)
		}
	}
}

func TestAppendText(t *testing.T) {
	cases := []struct{ name, op, tree, want string }{
		{"append to Text", `{"$type":"AppendText","delta":" world","target":"t"}`,
			`{"id":"t","kind":{"$type":"Text","text":"Hello"}}`,
			`{"id":"t","kind":{"$type":"Text","text":"Hello world"}}`},
		{"empty delta on Text", `{"$type":"AppendText","delta":"","target":"t"}`,
			`{"id":"t","kind":{"$type":"Text","text":"Hello"}}`,
			`{"id":"t","kind":{"$type":"Text","text":"Hello"}}`},
		{"append to Markdown", `{"$type":"AppendText","delta":" **bold**","target":"m"}`,
			`{"id":"m","kind":{"$type":"Markdown","text":"Answer"}}`,
			`{"id":"m","kind":{"$type":"Markdown","text":"Answer **bold**"}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			op, err := wire.DecodeOp(c.op)
			if err != nil {
				t.Fatalf("DecodeOp: %v", err)
			}
			node, err := wire.DecodeNode(c.tree)
			if err != nil {
				t.Fatalf("DecodeNode: %v", err)
			}
			next, err := Apply(op, node)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			got, err := wire.EncodeNode(next)
			if err != nil {
				t.Fatalf("EncodeNode: %v", err)
			}
			if got != c.want {
				t.Errorf("got %s\nwant %s", got, c.want)
			}
		})
	}

	op, err := wire.DecodeOp(`{"$type":"AppendText","delta":"x","target":"n"}`)
	if err != nil {
		t.Fatalf("DecodeOp: %v", err)
	}
	for _, raw := range []string{
		`{"id":"n","kind":{"$type":"Heading","level":2,"text":"Title"}}`,
		`{"id":"n","kind":{"$type":"Text","text":{"$type":"I18n","args":{},"key":"k"}}}`,
		`{"id":"n","kind":{"$type":"Markdown","text":{"$type":"Bound","binding":{"$type":"State","key":"s"}}}}`,
	} {
		node, err := wire.DecodeNode(raw)
		if err != nil {
			t.Fatalf("DecodeNode: %v", err)
		}
		var refused *ApplyError
		if _, applyErr := Apply(op, node); !errors.As(applyErr, &refused) || refused.Code != CodeKindMismatch {
			t.Errorf("%s: want KindMismatch, got %v", raw, applyErr)
		}
	}
	missing, err := wire.DecodeNode(`{"id":"other","kind":{"$type":"Text","text":"Hi"}}`)
	if err != nil {
		t.Fatalf("DecodeNode: %v", err)
	}
	var refused *ApplyError
	if _, applyErr := Apply(op, missing); !errors.As(applyErr, &refused) || refused.Code != CodeNodeNotFound {
		t.Errorf("missing target: want NodeNotFound, got %v", applyErr)
	}
}

// The row Phase 2535 left out: UpdateProp reaches a Fact's reference and icon.
func TestFactProps(t *testing.T) {
	fact := func(slot string) string {
		return `{"id":"f","kind":{"$type":"Fact",` + slot + `"label":"Revenue",` + `"value":"1"}}`
	}
	set := func(path, value string) wire.Obj {
		return wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
			"path": wire.Str(path), "target": wire.Str("f"), "value": wire.Str(value),
		}}
	}
	after, err := Apply(set("Icon", "star"), mustDecode(t, fact("")))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got, want := mustEncode(t, after), fact(`"icon":"star",`); got != want {
		t.Errorf("icon not set:\n got %s\nwant %s", got, want)
	}
	after, err = Apply(set("Reference", "fact:a"), mustDecode(t, fact("")))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	want := `{"id":"f","kind":{"$type":"Fact","label":"Revenue","reference":"fact:a","value":"1"}}`
	if got := mustEncode(t, after); got != want {
		t.Errorf("reference not set:\n got %s\nwant %s", got, want)
	}
}
