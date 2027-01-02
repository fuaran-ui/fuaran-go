package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/validator"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestSplitPanelInteractiveAndStaticParity(t *testing.T) {
	staticRaw := `{"id":"sp-s","kind":{"$type":"SplitPanel","children":[{"id":"l","kind":{"$type":"Text","text":"Left"}},{"id":"r","kind":{"$type":"Text","text":"Right"}}],"weight":0.6}}`
	staticNode, err := wire.DecodeNode(staticRaw)
	if err != nil {
		t.Fatalf("decode static failed: %v", err)
	}
	staticHTML, err := RenderHTML(staticNode, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML static failed: %v", err)
	}
	if strings.Contains(staticHTML, `role="separator"`) || strings.Contains(staticHTML, `fuaran-split-interactive`) {
		t.Fatalf("static SplitPanel must omit interactive markup: %s", staticHTML)
	}

	intRaw := `{"id":"sp-i","kind":{"$type":"SplitPanel","children":[{"id":"l","kind":{"$type":"Text","text":"Left"}},{"id":"r","kind":{"$type":"Text","text":"Right"}}],"collapsedStateKey":"wb.collapsed","maxWeight":0.8,"minWeight":0.2,"weight":0.35,"weightStateKey":"wb.weight"}}`
	intNode, err := wire.DecodeNode(intRaw)
	if err != nil {
		t.Fatalf("decode interactive failed: %v", err)
	}
	re, err := wire.EncodeNode(intNode)
	if err != nil {
		t.Fatalf("encode interactive failed: %v", err)
	}
	if re != intRaw {
		t.Fatalf("round-trip mismatch:\ngot:  %s\nwant: %s", re, intRaw)
	}
	if findings := validator.ValidateNode(intNode); len(findings) != 0 {
		t.Fatalf("unexpected findings on valid interactive SplitPanel: %+v", findings)
	}

	defaultHTML, err := RenderHTML(intNode, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML interactive failed: %v", err)
	}
	for _, want := range []string{
		`fuaran-layout-split-panel fuaran-split-interactive`,
		`role="separator"`,
		`aria-orientation="vertical"`,
		`aria-valuemin="20"`,
		`aria-valuemax="80"`,
		`aria-valuenow="35"`,
		`tabindex="0"`,
		`fuaran-split-collapse-toggle`,
		`aria-expanded="true"`,
	} {
		if !strings.Contains(defaultHTML, want) {
			t.Fatalf("default interactive HTML missing %q:\n%s", want, defaultHTML)
		}
	}

	clampedHTML, err := RenderHTML(intNode, BindingSources{
		Values: map[string]wire.Value{"wb.weight": wire.Float(0.95)},
	})
	if err != nil {
		t.Fatalf("RenderHTML clamped failed: %v", err)
	}
	if !strings.Contains(clampedHTML, `aria-valuenow="80"`) {
		t.Fatalf("expected clamped aria-valuenow=80:\n%s", clampedHTML)
	}

	collapsedHTML, err := RenderHTML(intNode, BindingSources{
		Values: map[string]wire.Value{"wb.weight": wire.Float(0.4), "wb.collapsed": wire.Bool(true)},
	})
	if err != nil {
		t.Fatalf("RenderHTML collapsed failed: %v", err)
	}
	for _, want := range []string{
		`fuaran-split-collapsed`,
		`data-collapsed="true"`,
		`aria-valuenow="0"`,
		`aria-expanded="false"`,
		`aria-hidden="true"`,
		`flex:0.000000 1 0`,
		`flex:1.000000 1 0`,
	} {
		if !strings.Contains(collapsedHTML, want) {
			t.Fatalf("collapsed interactive HTML missing %q:\n%s", want, collapsedHTML)
		}
	}

	badOp, err := wire.DecodeOp(`{"$type":"UpdateProp","path":"MinWeight","target":"sp-i","value":0.9}`)
	if err != nil {
		t.Fatalf("decodeOp failed: %v", err)
	}
	if _, err := ops.Apply(badOp, intNode); err == nil {
		t.Fatalf("expected UpdateProp MinWeight > MaxWeight to fail")
	}
}

func TestSplitPanelDecodeRefusalsAndFUARAN228(t *testing.T) {
	cases := []struct {
		raw  string
		path string
	}{
		{`{"id":"r0","kind":{"$type":"SplitPanel","children":[],"weight":0.5,"weightStateKey":"   "}}`, "$.kind.weightStateKey"},
		{`{"id":"r1","kind":{"$type":"SplitPanel","children":[],"weight":0.5,"weightStateKey":"host.split"}}`, "$.kind.weightStateKey"},
		{`{"id":"r2","kind":{"$type":"SplitPanel","children":[],"collapsedStateKey":"host.nav","weight":0.5}}`, "$.kind.collapsedStateKey"},
		{`{"id":"r3","kind":{"$type":"SplitPanel","children":[],"maxWeight":0.3,"minWeight":0.7,"weight":0.5,"weightStateKey":"pane.w"}}`, "$.kind.maxWeight"},
		{`{"id":"r4","kind":{"$type":"SplitPanel","children":[],"minWeight":0.01,"weight":0.5,"weightStateKey":"pane.w"}}`, "$.kind.minWeight"},
	}
	for _, tc := range cases {
		_, err := wire.DecodeNode(tc.raw)
		if err == nil {
			t.Fatalf("expected error for %s", tc.raw)
		}
		de, ok := err.(*wire.DecodeError)
		if !ok || de.Code != wire.CodeWrongType || de.Path != tc.path {
			t.Fatalf("got %v, want WRONG_TYPE at %s", err, tc.path)
		}
	}

	badNode := wire.Node{
		ID: "sp-bad",
		Kind: wire.Obj{
			Tag: "SplitPanel",
			Fields: map[string]wire.Value{
				"children":       wire.Arr{},
				"weight":         wire.Float(0.5),
				"weightStateKey": wire.Str("host.split"),
				"minWeight":      wire.Float(0.7),
				"maxWeight":      wire.Float(0.3),
			},
		},
	}
	findings := validator.ValidateNode(badNode)
	found := false
	for _, f := range findings {
		if f.Code == "FUARAN228" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected FUARAN228 finding, got %+v", findings)
	}
}
