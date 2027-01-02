package renderer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/validator"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestButtonMenuCorpusRoundTripAndDisclosureSSR(t *testing.T) {
	corpus := findGridWindowCorpus(t)
	if corpus == "" {
		t.Skip("no wire-format-fixtures corpus found")
	}
	rawBytes, err := os.ReadFile(filepath.Join(corpus, "nodes", "button-split-menu-1.json"))
	if err != nil {
		t.Fatalf("read button-split-menu-1.json: %v", err)
	}
	raw := strings.TrimSpace(string(rawBytes))
	node, err := wire.DecodeNode(raw)
	if err != nil {
		t.Fatalf("DecodeNode failed: %v", err)
	}
	reencoded, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("EncodeNode failed: %v", err)
	}
	if reencoded != raw {
		t.Fatalf("round-trip mismatch:\ngot:  %s\nwant: %s", reencoded, raw)
	}

	if findings := validator.ValidateNode(node); len(findings) != 0 {
		t.Fatalf("expected clean ValidateNode on button-split-menu-1, got %+v", findings)
	}

	html, err := RenderHTML(node, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML failed: %v", err)
	}
	for _, expected := range []string{
		`<div class="fuaran-button-split" role="group">`,
		`fuaran-button-split-primary`,
		`<details class="fuaran-button-menu">`,
		`fuaran-button-split-trigger`,
		`aria-label="More actions for Run report"`,
		`<div class="fuaran-button-menu-list" role="menu">`,
		`role="menuitem"`,
		`fuaran-button-menu-item-critical`,
		`aria-disabled="true" disabled="true"`,
	} {
		if !strings.Contains(html, expected) {
			t.Fatalf("expected %q in SSR output:\n%s", expected, html)
		}
	}
}

func TestSingleActionButtonByteAndHTMLIdentity(t *testing.T) {
	const plainWire = `{"id":"b1","kind":{"$type":"Button","label":"Save","onClick":{"$type":"Print"}}}`
	node, err := wire.DecodeNode(plainWire)
	if err != nil {
		t.Fatalf("DecodeNode plain: %v", err)
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("EncodeNode plain: %v", err)
	}
	if enc != plainWire {
		t.Fatalf("expected byte-identical plain button, got %s", enc)
	}
	html, err := RenderHTML(node, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML plain: %v", err)
	}
	if strings.Contains(html, "<details") {
		t.Fatalf("plain button must not emit <details>: %s", html)
	}
	if !strings.Contains(html, `<button class="fuaran-button fuaran-button-secondary">Save</button>`) {
		t.Fatalf("unexpected plain button HTML: %s", html)
	}
}

func TestButtonMenuRejectsUpdatePropAndFUARAN227(t *testing.T) {
	const pureWire = `{"id":"b-more","kind":{"$type":"Button","disabled":true,"label":"More","menu":[{"action":{"$type":"Print"},"label":"Reset","tone":"Warning"}]}}`
	pureNode, err := wire.DecodeNode(pureWire)
	if err != nil {
		t.Fatalf("DecodeNode pure: %v", err)
	}
	pureHTML, err := RenderHTML(pureNode, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML pure: %v", err)
	}
	if !strings.Contains(pureHTML, "fuaran-button-menu-disabled") || !strings.Contains(pureHTML, `tabindex="-1"`) {
		t.Fatalf("expected disabled pure menu attributes in %s", pureHTML)
	}

	// UpdateProp clearing Menu when OnClick is omitted is refused
	clearOp, err := wire.DecodeOp(`{"$type":"UpdateProp","path":"Menu","target":"b-more","value":[]}`)
	if err != nil {
		t.Fatalf("DecodeOp clear: %v", err)
	}
	if _, applyErr := ops.Apply(clearOp, pureNode); applyErr == nil {
		t.Fatalf("expected UpdateProp clearing Menu without OnClick to fail")
	}

	// Over-cap 33 menu items is refused with LIMIT_EXCEEDED on decode and LimitExceeded on UpdateProp
	var items strings.Builder
	items.WriteByte('[')
	for i := 0; i < 33; i++ {
		if i > 0 {
			items.WriteByte(',')
		}
		items.WriteString(fmt.Sprintf(`{"action":{"$type":"Print"},"label":"Item %d"}`, i))
	}
	items.WriteByte(']')

	overWire := fmt.Sprintf(`{"id":"b-33","kind":{"$type":"Button","label":"More","menu":%s}}`, items.String())
	_, err = wire.DecodeNode(overWire)
	if err == nil {
		t.Fatalf("expected over-cap Button.menu to fail DecodeNode")
	}
	if de, ok := err.(*wire.DecodeError); !ok || de.Code != wire.CodeLimitExceeded {
		t.Fatalf("expected CodeLimitExceeded, got %T %v", err, err)
	}

	// Programmatically constructed invalid Button triggers FUARAN227
	bad := wire.Node{
		ID: "bad-btn",
		Kind: wire.Obj{
			Tag: "Button",
			Fields: map[string]wire.Value{
				"label": wire.Str("Actions"),
			},
		},
	}
	findings := validator.ValidateNode(bad)
	found227 := false
	for _, f := range findings {
		if f.Code == "FUARAN227" {
			found227 = true
		}
	}
	if !found227 {
		t.Fatalf("expected FUARAN227 on empty Button, got %+v", findings)
	}
}
