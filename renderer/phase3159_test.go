package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestPhase3159BoxLandmarksAndDivider(t *testing.T) {
	cases := []struct {
		role    string
		wantTag string
		wantCls string
	}{
		{"Group", "<div ", "fuaran-box-group"},
		{"Section", "<section ", "fuaran-box-section"},
		{"Main", "<main ", "fuaran-box-main"},
		{"Navigation", "<nav ", "fuaran-box-navigation"},
		{"Aside", "<aside ", "fuaran-box-aside"},
		{"Header", "<header ", "fuaran-box-header"},
		{"Footer", "<footer ", "fuaran-box-footer"},
	}

	for _, tc := range cases {
		raw := `{"id":"bx","kind":{"$type":"Box","children":[{"id":"t1","kind":{"$type":"Text","text":"Hi"}}],"heading":"Title","layout":{"$type":"Grid","cols":2},"role":"` + tc.role + `"}}`
		node, err := wire.DecodeNode(raw)
		if err != nil {
			t.Fatalf("role %s decode failed: %v", tc.role, err)
		}
		html, err := RenderHTML(node, BindingSources{})
		if err != nil {
			t.Fatalf("role %s render failed: %v", tc.role, err)
		}
		if !strings.Contains(html, tc.wantTag) || !strings.Contains(html, tc.wantCls) ||
			!strings.Contains(html, "fuaran-card-heading") || !strings.Contains(html, "fuaran-layout-grid") {
			t.Fatalf("role %s unexpected html:\n%s", tc.role, html)
		}
	}

	plainDiv, err := wire.DecodeNode(`{"id":"d1","kind":{"$type":"Divider"}}`)
	if err != nil {
		t.Fatalf("plain divider decode failed: %v", err)
	}
	htmlPlain, _ := RenderHTML(plainDiv, BindingSources{})
	if !strings.Contains(htmlPlain, `<hr class="fuaran-divider fuaran-divider-horizontal" />`) {
		t.Fatalf("unexpected plain divider html: %s", htmlPlain)
	}

	vertLabelDiv, err := wire.DecodeNode(`{"id":"d2","kind":{"$type":"Divider","label":"Or","orientation":"Vertical"}}`)
	if err != nil {
		t.Fatalf("labelled vertical divider decode failed: %v", err)
	}
	htmlVert, _ := RenderHTML(vertLabelDiv, BindingSources{})
	for _, tok := range []string{"fuaran-divider-labelled", "fuaran-divider-vertical", `role="separator"`, `aria-orientation="vertical"`, "fuaran-divider-label"} {
		if !strings.Contains(htmlVert, tok) {
			t.Fatalf("expected %q in divider html:\n%s", tok, htmlVert)
		}
	}
}

func TestD79RendererReadsNodeStyle(t *testing.T) {
	cases := []struct {
		raw      string
		wantCls  string
		wantGone string
	}{
		{
			`{"id":"b1","kind":{"$type":"Badge","label":"Beta"},"style":{"tone":"Subdued"}}`,
			"fuaran-badge-neutral",
			"",
		},
		{
			`{"id":"b2","kind":{"$type":"Badge","label":"Ok","variant":"Success"}}`,
			"fuaran-badge-success",
			"",
		},
		{
			`{"id":"btn1","kind":{"$type":"Button","label":"Save","onClick":{"$type":"Dispatch"},"variant":"Primary"}}`,
			"fuaran-button-primary",
			"",
		},
		{
			`{"id":"btn2","kind":{"$type":"Button","label":"Del","onClick":{"$type":"Dispatch"},"variant":"Danger"}}`,
			"fuaran-button-destructive",
			"",
		},
		{
			`{"id":"btn3","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Dispatch"}},"style":{"appearance":"Plain","tone":"Brand"}}`,
			"fuaran-button-tertiary",
			"",
		},
		{
			`{"id":"h1","kind":{"$type":"Heading","level":2,"text":"Kicker","variant":"Eyebrow"}}`,
			"fuaran-heading-eyebrow",
			"",
		},
		{
			`{"id":"h2","kind":{"$type":"Heading","level":2,"text":"Intro"},"style":{"role":"Lede"}}`,
			"fuaran-heading-lead",
			"",
		},
		{
			`{"id":"m1","kind":{"$type":"Metric","label":"Rev","value":{"$type":"Static","value":1}},"style":{"tone":"Brand"}}`,
			"fuaran-metric-brand",
			"",
		},
		{
			`{"id":"f1","kind":{"$type":"Fact","label":"K","value":"V"},"style":{"emphasis":"Loud","tone":"Warning"}}`,
			"fuaran-fact-warning fuaran-fact-emphasis",
			"",
		},
		{
			`{"id":"l1","kind":{"$type":"LabelValueRow","label":"K","value":{"$type":"Static","value":1}},"style":{"emphasis":"Loud"}}`,
			"fuaran-label-value-row-emphasis",
			"",
		},
		{
			`{"id":"c1","kind":{"$type":"Callout","body":"B"},"style":{"tone":"Critical"}}`,
			"fuaran-callout-critical",
			"",
		},
		{
			`{"id":"t1","kind":{"$type":"Toast","message":"M","open":true},"style":{"tone":"Success"}}`,
			"fuaran-toast-success",
			"",
		},
		{
			`{"id":"p1","kind":{"$type":"Progress","fraction":{"$type":"Static","value":0.5}},"style":{"tone":"Info"}}`,
			"fuaran-progress-info",
			"",
		},
		{
			`{"id":"i1","kind":{"$type":"Icon","icon":"star"},"style":{"tone":"Brand"}}`,
			"fuaran-icon-brand",
			"",
		},
	}
	for _, tc := range cases {
		node, err := wire.DecodeNode(tc.raw)
		if err != nil {
			t.Fatalf("%s decode: %v", tc.raw, err)
		}
		html, err := RenderHTML(node, BindingSources{})
		if err != nil {
			t.Fatalf("%s render: %v", tc.raw, err)
		}
		if !strings.Contains(html, tc.wantCls) {
			t.Fatalf("%s expected %q in:\n%s", tc.raw, tc.wantCls, html)
		}
	}
}
