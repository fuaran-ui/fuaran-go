package conformance

import (
	"errors"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/validator"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestPhase3179EmbedSrcDocCodecAndXORRefusals(t *testing.T) {
	inlineJSON := `{"id":"e1","kind":{"$type":"Embed","srcDoc":"<p>Hello</p>","title":"Inline"}}`
	node, err := wire.DecodeNode(inlineJSON)
	if err != nil {
		t.Fatalf("expected inline Embed decode success, got: %v", err)
	}
	if _, hasSrc := node.Kind.Fields["src"]; hasSrc {
		t.Fatalf("expected src absent when srcDoc set")
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("EncodeNode failed: %v", err)
	}
	if !strings.Contains(enc, `"srcDoc":"<p>Hello</p>"`) || strings.Contains(enc, `"src"`) {
		t.Fatalf("unexpected canonical encoding: %s", enc)
	}

	// Both src and srcDoc -> WRONG_TYPE at $.kind.srcDoc
	bothJSON := `{"id":"e2","kind":{"$type":"Embed","src":{"$type":"Static","value":"https://example.com"},"srcDoc":"<p>x</p>","title":"Both"}}`
	_, err = wire.DecodeNode(bothJSON)
	var de *wire.DecodeError
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.srcDoc" {
		t.Fatalf("expected WRONG_TYPE at $.kind.srcDoc, got err=%v", err)
	}

	// Neither src nor srcDoc -> MISSING_FIELD at $.kind.src
	neitherJSON := `{"id":"e3","kind":{"$type":"Embed","title":"Neither"}}`
	_, err = wire.DecodeNode(neitherJSON)
	if !errors.As(err, &de) || de.Code != wire.CodeMissingField || de.Path != "$.kind.src" {
		t.Fatalf("expected MISSING_FIELD at $.kind.src, got err=%v", err)
	}

	// Non-string / wrapped Static srcDoc -> WRONG_TYPE at $.kind.srcDoc
	wrappedJSON := `{"id":"e4","kind":{"$type":"Embed","srcDoc":{"$type":"Static","value":"<p>x</p>"},"title":"Wrapped"}}`
	_, err = wire.DecodeNode(wrappedJSON)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.srcDoc" {
		t.Fatalf("expected WRONG_TYPE at $.kind.srcDoc for wrapped object, got err=%v", err)
	}

	// Over MaxStringLength -> LIMIT_EXCEEDED
	hugeJSON := `{"id":"e5","kind":{"$type":"Embed","srcDoc":"` + strings.Repeat("a", wire.MaxStringLength+1) + `","title":"Huge"}}`
	_, err = wire.DecodeNode(hugeJSON)
	if !errors.As(err, &de) || de.Code != wire.CodeLimitExceeded {
		t.Fatalf("expected LIMIT_EXCEEDED for over-limit srcDoc, got err=%v", err)
	}
}

func TestPhase3179BoxThemeScopeCodec(t *testing.T) {
	boxJSON := `{"id":"b1","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"},"themeScope":{"--fuaran-accent":"#1d4ed8","--fuaran-bg":"#ffffff"}}}`
	node, err := wire.DecodeNode(boxJSON)
	if err != nil {
		t.Fatalf("expected themed Box decode success, got: %v", err)
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("EncodeNode failed: %v", err)
	}
	if !strings.Contains(enc, `"themeScope":{"--fuaran-accent":"#1d4ed8","--fuaran-bg":"#ffffff"}`) {
		t.Fatalf("unexpected encoded themeScope: %s", enc)
	}

	badKey := `{"id":"b2","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"},"themeScope":{"--evil":"red"}}}`
	_, err = wire.DecodeNode(badKey)
	var de *wire.DecodeError
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.themeScope.--evil" {
		t.Fatalf("expected WRONG_TYPE at $.kind.themeScope.--evil, got err=%v", err)
	}

	badVal := `{"id":"b3","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"},"themeScope":{"--fuaran-accent":"red;background:url(https://evil.example)"}}}`
	_, err = wire.DecodeNode(badVal)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.themeScope.--fuaran-accent" {
		t.Fatalf("expected WRONG_TYPE at $.kind.themeScope.--fuaran-accent, got err=%v", err)
	}

	emptyVal := `{"id":"b4","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"},"themeScope":{"--fuaran-accent":"   "}}}`
	_, err = wire.DecodeNode(emptyVal)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.themeScope.--fuaran-accent" {
		t.Fatalf("expected WRONG_TYPE for whitespace themeScope value, got err=%v", err)
	}
}

func TestPhase3179ApplyTogglesAndThemeScope(t *testing.T) {
	base, err := wire.DecodeNode(`{"id":"e","kind":{"$type":"Embed","src":{"$type":"Static","value":"https://example.com"},"title":"Frame"}}`)
	if err != nil {
		t.Fatalf("decode base failed: %v", err)
	}
	opDoc, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"e","path":"SrcDoc","value":"<p>Inline</p>"}`)
	if err != nil {
		t.Fatalf("decode opDoc failed: %v", err)
	}
	afterDoc, err := ops.Apply(opDoc, base)
	if err != nil {
		t.Fatalf("Apply UpdateProp SrcDoc failed: %v", err)
	}
	docWire, _ := wire.EncodeNode(afterDoc)
	if !strings.Contains(docWire, `"srcDoc":"<p>Inline</p>"`) || strings.Contains(docWire, `"src"`) {
		t.Fatalf("expected src cleared when SrcDoc applied, got: %s", docWire)
	}

	opSrc, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"e","path":"Src","value":"https://example.org"}`)
	if err != nil {
		t.Fatalf("decode opSrc failed: %v", err)
	}
	afterSrc, err := ops.Apply(opSrc, afterDoc)
	if err != nil {
		t.Fatalf("Apply UpdateProp Src failed: %v", err)
	}
	srcWire, _ := wire.EncodeNode(afterSrc)
	if !strings.Contains(srcWire, `"value":"https://example.org"`) || strings.Contains(srcWire, `"srcDoc"`) {
		t.Fatalf("expected srcDoc cleared when Src applied, got: %s", srcWire)
	}

	opRebind, err := wire.DecodeOp(`{"$type":"ReplaceBinding","target":"e","slot":"Src","binding":{"$type":"Static","value":"https://example.net"}}`)
	if err != nil {
		t.Fatalf("decode ReplaceBinding failed: %v", err)
	}
	afterRebind, err := ops.Apply(opRebind, afterDoc)
	if err != nil {
		t.Fatalf("Apply ReplaceBinding Src failed: %v", err)
	}
	rebindWire, _ := wire.EncodeNode(afterRebind)
	if !strings.Contains(rebindWire, `"value":"https://example.net"`) || strings.Contains(rebindWire, `"srcDoc"`) {
		t.Fatalf("expected srcDoc cleared when ReplaceBinding Src applied, got: %s", rebindWire)
	}

	boxBase, err := wire.DecodeNode(`{"id":"b","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"}}}`)
	if err != nil {
		t.Fatalf("decode boxBase failed: %v", err)
	}
	opTheme, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"b","path":"ThemeScope","value":{"--fuaran-accent":"#0f766e"}}`)
	if err != nil {
		t.Fatalf("decode opTheme failed: %v", err)
	}
	afterTheme, err := ops.Apply(opTheme, boxBase)
	if err != nil {
		t.Fatalf("Apply UpdateProp ThemeScope failed: %v", err)
	}
	themeWire, _ := wire.EncodeNode(afterTheme)
	if !strings.Contains(themeWire, `"--fuaran-accent":"#0f766e"`) {
		t.Fatalf("expected themeScope on applied Box, got: %s", themeWire)
	}
}

func hasFindingCode(findings []validator.Finding, code string) bool {
	for _, f := range findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func TestPhase3179ValidatorRulesFUARAN200To203(t *testing.T) {
	validEmbed := wire.Node{
		ID:   "e-ok",
		Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{"srcDoc": wire.Str("<p>Hello</p>"), "title": wire.Str("Inline")}},
	}
	if f := validator.ValidateNode(validEmbed); len(f) != 0 {
		t.Fatalf("expected zero findings on valid inline Embed, got: %+v", f)
	}

	bothEmbed := wire.Node{
		ID: "e-both",
		Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{
			"src":    wire.Obj{Tag: "Static", Fields: map[string]wire.Value{"value": wire.Str("https://example.com")}},
			"srcDoc": wire.Str("<p>x</p>"),
			"title":  wire.Str("Both"),
		}},
	}
	if f := validator.ValidateNode(bothEmbed); !hasFindingCode(f, "FUARAN200") {
		t.Fatalf("expected FUARAN200 when both src and srcDoc set, got: %+v", f)
	}

	neitherEmbed := wire.Node{
		ID:   "e-none",
		Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{"title": wire.Str("Neither")}},
	}
	if f := validator.ValidateNode(neitherEmbed); !hasFindingCode(f, "FUARAN200") {
		t.Fatalf("expected FUARAN200 when both src and srcDoc absent, got: %+v", f)
	}

	permEmbed := wire.Node{
		ID: "e-perm",
		Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{
			"srcDoc":      wire.Str("<p>Hi</p>"),
			"title":       wire.Str("Perms"),
			"permissions": wire.Arr{wire.Str("AllowScripts")},
		}},
	}
	if f := validator.ValidateNode(permEmbed); !hasFindingCode(f, "FUARAN201") {
		t.Fatalf("expected FUARAN201 when permissions non-empty with srcDoc, got: %+v", f)
	}

	for _, payload := range []string{
		`<script>alert(1)</script>`,
		`<div onclick="alert(1)">x</div>`,
		`<a href="javascript:alert(1)">x</a>`,
		`<a href="vbscript:msgbox(1)">x</a>`,
	} {
		unsafeEmbed := wire.Node{
			ID:   "e-bad",
			Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{"srcDoc": wire.Str(payload), "title": wire.Str("Unsafe")}},
		}
		if f := validator.ValidateNode(unsafeEmbed); !hasFindingCode(f, "FUARAN202") {
			t.Fatalf("expected FUARAN202 for payload %q, got: %+v", payload, f)
		}
	}

	badKeyBox := wire.Node{
		ID: "b-key",
		Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
			"children":   wire.Arr{},
			"layout":     wire.Obj{Tag: "Auto"},
			"themeScope": wire.Obj{Fields: map[string]wire.Value{"--evil": wire.Str("red")}},
		}},
	}
	if f := validator.ValidateNode(badKeyBox); !hasFindingCode(f, "FUARAN203") {
		t.Fatalf("expected FUARAN203 for bad themeScope key, got: %+v", f)
	}

	badValBox := wire.Node{
		ID: "b-val",
		Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
			"children":   wire.Arr{},
			"layout":     wire.Obj{Tag: "Auto"},
			"themeScope": wire.Obj{Fields: map[string]wire.Value{"--fuaran-a": wire.Str("1px;color:red")}},
		}},
	}
	if f := validator.ValidateNode(badValBox); !hasFindingCode(f, "FUARAN203") {
		t.Fatalf("expected FUARAN203 for unsafe themeScope value, got: %+v", f)
	}
}

func TestPhase3179RenderInlineEmbedAndBoxThemeScope(t *testing.T) {
	// Pre-render permissions must stay locked down to sandbox="" without allow or src.
	tamperedEmbed := wire.Node{
		ID: "e1",
		Kind: wire.Obj{Tag: "Embed", Fields: map[string]wire.Value{
			"srcDoc":      wire.Str(`<p onclick="evil()">Hi</p><scr<script></script>ipt>bad()</script>`),
			"title":       wire.Str("Preview"),
			"permissions": wire.Arr{wire.Str("AllowScripts"), wire.Str("AllowSameOrigin"), wire.Str("AllowFullscreen")},
		}},
	}
	embedHTML, err := renderer.RenderHTML(tamperedEmbed, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML embed failed: %v", err)
	}
	for _, want := range []string{
		`sandbox=""`,
		`loading="lazy"`,
		`referrerpolicy="strict-origin-when-cross-origin"`,
		`srcdoc="`,
		`Hi`,
	} {
		if !strings.Contains(embedHTML, want) {
			t.Fatalf("embed HTML missing %q:\n%s", want, embedHTML)
		}
	}
	for _, forbid := range []string{`src=`, `allow=`, `onclick`, `&lt;script`, `bad()`} {
		if strings.Contains(embedHTML, forbid) {
			t.Fatalf("embed HTML should not contain %q:\n%s", forbid, embedHTML)
		}
	}

	// Unheaded box merges themeScope (sorted keys) with layout inline style.
	unheaded := wire.Node{
		ID: "u1",
		Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
			"children":   wire.Arr{},
			"layout":     wire.Obj{Tag: "Flex", Fields: map[string]wire.Value{"gap": wire.Int(8)}},
			"themeScope": wire.Obj{Fields: map[string]wire.Value{"--fuaran-z": wire.Str("2px"), "--fuaran-a": wire.Str("#114488")}},
		}},
	}
	unheadedHTML, err := renderer.RenderHTML(unheaded, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML unheaded box failed: %v", err)
	}
	if !strings.Contains(unheadedHTML, `style="--fuaran-a:#114488;--fuaran-z:2px;gap:8px"`) {
		t.Fatalf("expected merged sorted themeScope+layout style, got:\n%s", unheadedHTML)
	}

	// Headed box places themeScope on the outer landmark wrapper so header + body inherit without leaking to siblings.
	tree := wire.Node{
		ID: "root",
		Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
			"layout": wire.Obj{Tag: "Auto"},
			"children": wire.Arr{
				wire.Node{
					ID: "c1",
					Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
						"role":       wire.Str("Section"),
						"heading":    wire.Str("Head"),
						"layout":     wire.Obj{Tag: "Auto"},
						"themeScope": wire.Obj{Fields: map[string]wire.Value{"--fuaran-accent": wire.Str("#1d4ed8")}},
						"children": wire.Arr{
							wire.Node{ID: "m2", Kind: wire.Obj{Tag: "Markdown", Fields: map[string]wire.Value{"text": wire.Str("Body")}}},
						},
					}},
				},
				wire.Node{ID: "sibling", Kind: wire.Obj{Tag: "Markdown", Fields: map[string]wire.Value{"text": wire.Str("Outside")}}},
			},
		}},
	}
	treeHTML, err := renderer.RenderHTML(tree, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML headed tree failed: %v", err)
	}
	if !strings.Contains(treeHTML, `<section class="fuaran-box-section" style="--fuaran-accent:#1d4ed8">`) {
		t.Fatalf("expected headed outer landmark themeScope style, got:\n%s", treeHTML)
	}
	sibIdx := strings.Index(treeHTML, `data-fuaran-node-id="sibling"`)
	if sibIdx < 0 || strings.Contains(treeHTML[sibIdx:], `--fuaran-accent`) {
		t.Fatalf("expected themeScope not to leak to sibling:\n%s", treeHTML)
	}

	// Defence-in-depth tampered Box.themeScope strips bad entries and emits data-fuaran-css-refused="themeScope".
	tamperedBox := wire.Node{
		ID: "b-bad",
		Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
			"children":   wire.Arr{},
			"layout":     wire.Obj{Tag: "Auto"},
			"themeScope": wire.Obj{Fields: map[string]wire.Value{"--evil": wire.Str("red"), "--fuaran-ok": wire.Str("#0f766e")}},
		}},
	}
	badHTML, err := renderer.RenderHTML(tamperedBox, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML tamperedBox failed: %v", err)
	}
	if !strings.Contains(badHTML, `data-fuaran-css-refused="themeScope"`) ||
		strings.Contains(badHTML, `--evil`) ||
		!strings.Contains(badHTML, `--fuaran-ok:#0f766e`) {
		t.Fatalf("expected css refusal marker and filtered safe custom property, got:\n%s", badHTML)
	}
}
