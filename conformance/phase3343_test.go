package conformance

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestPhase3343SyncedCssMountIsolationAndReanchor(t *testing.T) {
	css := renderer.ReferenceCSS()
	if !strings.Contains(css, ".fuaran-mount-boundary {") || !strings.Contains(css, "isolation: isolate;") {
		t.Fatalf("expected .fuaran-mount-boundary isolation rule in ReferenceCSS")
	}
	if !strings.Contains(css, `.fuaran-mount-boundary:not([data-fuaran-theme-inherit="true"]),`) {
		t.Fatalf("expected mount-boundary re-anchor selector in ReferenceCSS")
	}
	if !strings.Contains(css, "--fuaran-surface-bg: var(--fuaran-root-surface-bg, #ffffff);") {
		t.Fatalf("expected --fuaran-root-surface-bg fallback in ReferenceCSS")
	}
}

func TestPhase3343MountBoundaryReanchorAndStandalone(t *testing.T) {
	standaloneJSON := `{"id":"m0","kind":{"$type":"Mount","scopeId":"guest-a","channel":{"direction":"OutOnly"},"capabilities":[]}}`
	standaloneNode, err := wire.DecodeNode(standaloneJSON)
	if err != nil {
		t.Fatalf("decode standalone Mount failed: %v", err)
	}
	standaloneHTML, err := renderer.RenderHTML(standaloneNode, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("render standalone Mount failed: %v", err)
	}
	if !strings.Contains(standaloneHTML, `fuaran-mount-placeholder`) || strings.Contains(standaloneHTML, `style=`) {
		t.Fatalf("expected standalone Mount placeholder with no inline style, got: %s", standaloneHTML)
	}

	scopedJSON := `{"id":"host-box","kind":{"$type":"Box","layout":{"$type":"Auto"},"themeScope":{"--fuaran-surface-bg":"#111827","--fuaran-color-primary":"#0f766e"},"children":[{"id":"m1","kind":{"$type":"Mount","scopeId":"guest-b","channel":{"direction":"OutOnly"},"capabilities":[]}}]}}`
	scopedNode, err := wire.DecodeNode(scopedJSON)
	if err != nil {
		t.Fatalf("decode scoped Mount failed: %v", err)
	}
	html, err := renderer.RenderHTML(scopedNode, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("render scoped Mount failed: %v", err)
	}
	idx := strings.Index(html, "fuaran-mount-placeholder")
	if idx < 0 {
		t.Fatalf("missing mount placeholder in HTML: %s", html)
	}
	tagEnd := strings.IndexByte(html[idx:], '>')
	mountTag := html[idx : idx+tagEnd+1]
	if !strings.Contains(mountTag, "--fuaran-color-primary:initial") {
		t.Fatalf("expected arbitrary token reset to initial, got: %s", mountTag)
	}
	if !strings.Contains(mountTag, "--fuaran-surface-bg:var(--fuaran-root-surface-bg, #ffffff)") {
		t.Fatalf("expected typed token re-anchor, got: %s", mountTag)
	}
}

func TestPhase3343ModalAndPopoverForwardMergedLexicalThemeScope(t *testing.T) {
	treeJSON := `{"id":"outer","kind":{"$type":"Box","layout":{"$type":"Auto"},"themeScope":{"--fuaran-surface-bg":"#111827","--fuaran-color-primary":"#0f766e"},"children":[{"id":"inner","kind":{"$type":"Box","layout":{"$type":"Auto"},"themeScope":{"--fuaran-color-primary":"#be123c"},"children":[{"id":"dlg-1","kind":{"$type":"Modal","open":{"$type":"Static","value":true},"modality":"Modal","dismissable":true,"children":[]}},{"id":"pop-1","kind":{"$type":"Modal","open":{"$type":"Static","value":true},"modality":"Popover","anchor":"btn-1","dismissable":true,"children":[]}}]}}]}}`
	node, err := wire.DecodeNode(treeJSON)
	if err != nil {
		t.Fatalf("decode tree failed: %v", err)
	}
	html, err := renderer.RenderHTML(node, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("render tree failed: %v", err)
	}
	expected := `style="--fuaran-color-primary:#be123c;--fuaran-surface-bg:#111827"`

	mIdx := strings.Index(html, "fuaran-modal-overlay")
	if mIdx < 0 {
		t.Fatalf("missing modal overlay in HTML: %s", html)
	}
	mTag := html[mIdx : mIdx+strings.IndexByte(html[mIdx:], '>')+1]
	if !strings.Contains(mTag, expected) {
		t.Fatalf("expected merged lexical themeScope on modal overlay, got: %s", mTag)
	}

	pIdx := strings.Index(html, `fuaran-popover"`)
	if pIdx < 0 {
		t.Fatalf("missing popover in HTML: %s", html)
	}
	pTag := html[pIdx : pIdx+strings.IndexByte(html[pIdx:], '>')+1]
	if !strings.Contains(pTag, expected) {
		t.Fatalf("expected merged lexical themeScope on popover, got: %s", pTag)
	}
}
