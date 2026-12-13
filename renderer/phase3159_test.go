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
