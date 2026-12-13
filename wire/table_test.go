package wire

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire/idl"
)

// TestHandArmsReadOnlyDeclaredRows — every hand arm is an arm for a kind
// idl.json declares, and every field it reads by name is a row of that kind's
// table. spec.field reads an undeclared key as optional rather than failing a
// decode, so this is what keeps that path empty: a hand arm left reading a row
// the IDL renamed or removed is red here, not silently tolerant.
func TestHandArmsReadOnlyDeclaredRows(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "decode.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	arms := 0
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || !strings.HasPrefix(fn.Name.Name, "arm") {
			continue
		}
		if recv, ok := fn.Recv.List[0].Type.(*ast.Ident); !ok || recv.Name != "handArms" {
			continue
		}
		arms++
		tag := strings.TrimPrefix(fn.Name.Name, "arm")
		kind, ok := idl.KindByTag(tag)
		if !ok {
			t.Errorf("hand arm %s decodes a kind idl.json does not declare", fn.Name.Name)
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "s" {
				return true
			}
			switch sel.Sel.Name {
			case "field", "req", "opt", "optDrop", "sentinel", "take":
			default:
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			key, _ := strconv.Unquote(lit.Value)
			if _, ok := kind.Field(key); !ok {
				t.Errorf("%s reads %q, which is not a row of idl.json's %s", fn.Name.Name, key, tag)
			}
			return true
		})
	}
	if arms < 30 {
		t.Fatalf("found only %d hand arms — the guard is not looking at the arm set", arms)
	}
}

// TestEveryKindRefusesAMissingRequiredRow — every kind with a required row
// refuses an object carrying none of its fields with MISSING_FIELD, whether its
// arm is a hand arm or the table arm: a kind with no hand arm is held to its
// table exactly as one with a hand arm is.
func TestEveryKindRefusesAMissingRequiredRow(t *testing.T) {
	for _, k := range idl.Kinds {
		if len(k.RequiredFields()) == 0 {
			continue
		}
		err := func() (err error) {
			defer recoverDecode(&err)
			dispatchKindArm(handArms{}, newWalkState(), k.Tag, map[string]any{"$type": k.Tag}, "$.kind")
			return nil
		}()
		if derr, ok := err.(*DecodeError); !ok || derr.Code != CodeMissingField {
			t.Errorf("%s with no fields: got %v, want MISSING_FIELD", k.Tag, err)
		}
	}
}

// Phase 2297 absorbs 1926: the five kinds that had no typed decoder decode
// through their tables, so what is beneath them is typed, counted and refused.
func TestStructuralKindsDecodeTyped(t *testing.T) {
	n, err := DecodeNode(`{"id":"s","kind":{"$type":"SplitPanel","children":[{"id":"m","kind":{"$type":"Markdown","text":"x"}}],"weight":0.6}}`)
	if err != nil {
		t.Fatal(err)
	}
	children, ok := n.Kind.Fields["children"].(Arr)
	if !ok || len(children) != 1 {
		t.Fatalf("children = %#v", n.Kind.Fields["children"])
	}
	if _, ok := children[0].(Node); !ok {
		t.Errorf("a SplitPanel child decoded as %T, want Node", children[0])
	}
	eb, err := DecodeNode(`{"id":"e","kind":{"$type":"ErrorBoundary","child":{"id":"c","kind":{"$type":"Markdown","text":"x"}},"fallback":{"id":"f","kind":{"$type":"Markdown","text":"y"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, arm := range []string{"child", "fallback"} {
		if _, ok := eb.Kind.Fields[arm].(Node); !ok {
			t.Errorf("ErrorBoundary.%s decoded as %T, want Node", arm, eb.Kind.Fields[arm])
		}
	}
	ref, err := DecodeNode(`{"id":"r","kind":{"$type":"FragmentRef","args":{"content":{"$type":"SlotArg","tree":{"id":"t","kind":{"$type":"Markdown","text":"x"}}}},"name":"card"}}`)
	if err != nil {
		t.Fatal(err)
	}
	slot := ref.Kind.Fields["args"].(Obj).Fields["content"].(Obj)
	if _, ok := slot.Fields["tree"].(Node); !ok {
		t.Errorf("a FragmentRef slot argument decoded as %T, want Node", slot.Fields["tree"])
	}

	for _, c := range []struct {
		name, doc string
		code      DecodeErrorCode
		path      string
	}{
		{"bad child kind", `{"id":"s","kind":{"$type":"SplitPanel","children":[{"id":"m","kind":{"$type":"Nope"}}],"weight":0.6}}`, CodeWrongNodeKind, "$.kind.children[0].kind.$type"},
		{"missing weight", `{"id":"s","kind":{"$type":"SplitPanel","children":[]}}`, CodeMissingField, "$.kind.weight"},
		{"missing fallback", `{"id":"e","kind":{"$type":"ErrorBoundary","child":{"id":"c","kind":{"$type":"Markdown","text":"x"}}}}`, CodeMissingField, "$.kind.fallback"},
		{"missing name", `{"id":"r","kind":{"$type":"FragmentRef"}}`, CodeMissingField, "$.kind.name"},
		{"disclosure open", `{"id":"d","kind":{"$type":"Disclosure","children":[],"defaultOpen":true,"heading":"h","open":"yes"}}`, CodeWrongType, "$.kind.open"},
		{"unknown arg case", `{"id":"r","kind":{"$type":"FragmentRef","args":{"a":{"$type":"Date","value":1}},"name":"n"}}`, CodeUnknownDUCase, "$.kind.args.a.$type"},
	} {
		_, err := DecodeNode(c.doc)
		derr, ok := err.(*DecodeError)
		if !ok || derr.Code != c.code || !strings.HasPrefix(derr.Path, c.path) {
			t.Errorf("%s: got %v, want %s at %s", c.name, err, c.code, c.path)
		}
	}
}

// Nodes under a formerly structural kind count toward the section 21 total.
func TestStructuralKindChildrenCountTowardMaxNodes(t *testing.T) {
	leaf := `{"id":"m","kind":{"$type":"Markdown","text":""}}`
	half := MaxNodes/2 + 1
	panel := `{"id":"p","kind":{"$type":"SplitPanel","children":[` + strings.TrimSuffix(strings.Repeat(leaf+",", half), ",") + `],"weight":0.5}}`
	doc := `{"id":"b","kind":{"$type":"Box","children":[` + panel + `,` + panel + `],"layout":{"$type":"Auto"},"role":"Group"}}`
	_, err := DecodeNode(doc)
	derr, ok := err.(*DecodeError)
	if !ok || derr.Code != CodeLimitExceeded {
		t.Fatalf("%d nodes under two SplitPanels: got %v, want LIMIT_EXCEEDED", 2*half+3, err)
	}
}

// WIRE_FORMAT.md section 29.3 — several bad values in one open map are reported
// in Ordinal KEY order, whatever order the document wrote them in.
func TestOpenMapDefectsReportInOrdinalKeyOrder(t *testing.T) {
	doc := `{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"s","kind":{"$type":"TonedPill","field":"s","map":{"On time":"Fine","Delayed":"Late","Cancelled":"Gone"}},"label":"S"}],"source":{"$type":"Static","value":[]}}}`
	for i := 0; i < 20; i++ {
		_, err := DecodeNode(doc)
		derr, ok := err.(*DecodeError)
		if !ok || derr.Path != "$.kind.columns[0].kind.map.Cancelled" {
			t.Fatalf("run %d: got %v, want the Ordinal-first key Cancelled", i, err)
		}
	}
}

// matchesDefault compares canonical encodings, so it is exact on the payload:
// a Static carrying 0 is Tabs.activeIndex's identity and a Static carrying 1 is
// not.
func TestOmitAtDefaultComparesTheWholeValue(t *testing.T) {
	row, _ := idl.KindTabs.Field("activeIndex")
	zero := Obj{Tag: "Static", Fields: map[string]Value{"value": Int(0)}}
	one := Obj{Tag: "Static", Fields: map[string]Value{"value": Int(1)}}
	state := Obj{Tag: "State", Fields: map[string]Value{"key": Str("tab")}}
	if !matchesDefault(zero, row.Default) {
		t.Errorf("Static 0 is not recognised as %s", row.Default)
	}
	if matchesDefault(one, row.Default) || matchesDefault(state, row.Default) {
		t.Error("a non-identity binding matched the default")
	}
}

// A CONSTRUCTED tree carrying a field at its declared default encodes to the
// canonical form, exactly as the decoded spelling of the same document does.
func TestConstructedDefaultsEncodeOmitted(t *testing.T) {
	metric := Node{
		ID: "m",
		Kind: Obj{Tag: "Metric", Fields: map[string]Value{
			"label":         Str("Revenue"),
			"value":         Obj{Tag: "Static", Fields: map[string]Value{"value": Int(1)}},
			"subtext":       Str("kept"),
			"trendPolarity": Str("HigherIsBetter"),
		}},
		Extras: map[string]Value{
			"style": Obj{Fields: map[string]Value{"weight": Str("Spacious")}},
		},
	}
	got, err := EncodeNode(metric)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"m","kind":{"$type":"Metric","label":"Revenue","subtext":"kept","value":{"$type":"Static","value":1}},"style":{"weight":"Spacious"}}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	decoded, err := DecodeNode(got)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := EncodeNode(decoded); again != want {
		t.Errorf("re-encode of the decoded form differs: %s", again)
	}
}

func TestD79RetiredVisualFieldsLowerOntoNodeStyle(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			`{"id":"b1","kind":{"$type":"Badge","label":"Beta","variant":"Neutral"}}`,
			`{"id":"b1","kind":{"$type":"Badge","label":"Beta"},"style":{"tone":"Subdued"}}`,
		},
		{
			`{"id":"b2","kind":{"$type":"Badge","label":"Beta","variant":"Default"}}`,
			`{"id":"b2","kind":{"$type":"Badge","label":"Beta"},"style":{"tone":"Subdued"}}`,
		},
		{
			`{"id":"b3","kind":{"$type":"Badge","label":"Beta","variant":"Danger"}}`,
			`{"id":"b3","kind":{"$type":"Badge","label":"Beta"},"style":{"tone":"Critical"}}`,
		},
		{
			`{"id":"btn1","kind":{"$type":"Button","label":"Save","onClick":{"$type":"Dispatch"},"variant":"Primary"}}`,
			`{"id":"btn1","kind":{"$type":"Button","label":"Save","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Solid","tone":"Brand"}}`,
		},
		{
			`{"id":"btn2","kind":{"$type":"Button","label":"Del","onClick":{"$type":"Dispatch"},"variant":"Danger"}}`,
			`{"id":"btn2","kind":{"$type":"Button","label":"Del","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Solid","tone":"Critical"}}`,
		},
		{
			`{"id":"btn3","kind":{"$type":"Button","label":"Link","onClick":{"$type":"Dispatch"},"variant":"Tertiary"}}`,
			`{"id":"btn3","kind":{"$type":"Button","label":"Link","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Plain","tone":"Brand"}}`,
		},
		{
			`{"id":"btn4","kind":{"$type":"Button","label":"Cancel","onClick":{"$type":"Dispatch"},"variant":"Secondary"}}`,
			`{"id":"btn4","kind":{"$type":"Button","label":"Cancel","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Outline"}}`,
		},
		{
			`{"id":"h1","kind":{"$type":"Heading","level":2,"text":"Kicker","variant":"Eyebrow"}}`,
			`{"id":"h1","kind":{"$type":"Heading","level":2,"text":"Kicker"},"style":{"role":"Eyebrow"}}`,
		},
		{
			`{"id":"h2","kind":{"$type":"Heading","level":2,"text":"Sub","variant":"Caption"}}`,
			`{"id":"h2","kind":{"$type":"Heading","level":2,"text":"Sub"},"style":{"role":"Caption"}}`,
		},
		{
			`{"id":"h3","kind":{"$type":"Heading","level":2,"text":"Intro","variant":"Lead"}}`,
			`{"id":"h3","kind":{"$type":"Heading","level":2,"text":"Intro"},"style":{"role":"Lede"}}`,
		},
		{
			`{"id":"h4","kind":{"$type":"Heading","level":2,"text":"Std","variant":"Default"}}`,
			`{"id":"h4","kind":{"$type":"Heading","level":2,"text":"Std"}}`,
		},
		{
			`{"id":"m1","kind":{"$type":"Metric","emphasis":"Loud","label":"Rev","tone":"Brand","value":{"$type":"Static","value":1},"weight":"Spacious"}}`,
			`{"id":"m1","kind":{"$type":"Metric","label":"Rev","value":{"$type":"Static","value":1}},"style":{"emphasis":"Loud","tone":"Brand","weight":"Spacious"}}`,
		},
		{
			`{"id":"f1","kind":{"$type":"Fact","emphasis":true,"label":"K","tone":"Warning","value":"V"}}`,
			`{"id":"f1","kind":{"$type":"Fact","label":"K","value":"V"},"style":{"emphasis":"Loud","tone":"Warning"}}`,
		},
		{
			`{"id":"l1","kind":{"$type":"LabelValueRow","emphasis":true,"label":"K","value":{"$type":"Static","value":1}}}`,
			`{"id":"l1","kind":{"$type":"LabelValueRow","label":"K","value":{"$type":"Static","value":1}},"style":{"emphasis":"Loud"}}`,
		},
		{
			`{"id":"c1","kind":{"$type":"Callout","body":"B","tone":"Critical"}}`,
			`{"id":"c1","kind":{"$type":"Callout","body":"B"},"style":{"tone":"Critical"}}`,
		},
		{
			`{"id":"t1","kind":{"$type":"Toast","message":"M","open":true,"tone":"Success"}}`,
			`{"id":"t1","kind":{"$type":"Toast","message":"M","open":{"$type":"Static","value":true}},"style":{"tone":"Success"}}`,
		},
		{
			`{"id":"p1","kind":{"$type":"Progress","fraction":{"$type":"Static","value":0.5},"tone":"Info"}}`,
			`{"id":"p1","kind":{"$type":"Progress","fraction":{"$type":"Static","value":0.5}},"style":{"tone":"Info"}}`,
		},
		{
			`{"id":"i1","kind":{"$type":"Icon","icon":"star","tone":"Brand"}}`,
			`{"id":"i1","kind":{"$type":"Icon","icon":"star"},"style":{"tone":"Brand"}}`,
		},
		// Explicit Node.Style wins over retired fields per axis:
		{
			`{"id":"mix","kind":{"$type":"Badge","label":"X","variant":"Danger"},"style":{"tone":"Success"}}`,
			`{"id":"mix","kind":{"$type":"Badge","label":"X"},"style":{"tone":"Success"}}`,
		},
		{
			`{"id":"mix-btn","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Dispatch"},"variant":"Primary"},"style":{"tone":"Warning"}}`,
			`{"id":"mix-btn","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Solid","tone":"Warning"}}`,
		},
	}
	for _, tc := range cases {
		n, err := DecodeNode(tc.raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		kept, err := KeptMembers(n)
		if err != nil || len(kept) != 0 {
			t.Fatalf("%s kept=%v err=%v", tc.raw, kept, err)
		}
		got, err := EncodeNode(n)
		if err != nil || got != tc.want {
			t.Fatalf("%s:\n got %s\nwant %s", tc.raw, got, tc.want)
		}
	}
	// Invalid retired legacy tokens must still refuse at $.kind.<field>.
	if _, err := DecodeNode(`{"id":"bad","kind":{"$type":"Button","label":"X","onClick":{"$type":"Dispatch"},"variant":"Bogus"}}`); err == nil || err.(*DecodeError).Path != "$.kind.variant" {
		t.Fatalf("bad Button.variant err=%v", err)
	}
	if _, err := DecodeNode(`{"id":"bad","kind":{"$type":"Fact","emphasis":42,"label":"K","value":"V"}}`); err == nil || err.(*DecodeError).Path != "$.kind.emphasis" {
		t.Fatalf("bad Fact.emphasis err=%v", err)
	}
}
