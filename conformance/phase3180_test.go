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

func TestPhase3180TextFormatPasswordCodecAndRender(t *testing.T) {
	formJSON := `{"id":"frm-pw","kind":{"$type":"Form","fields":[{"id":"secret","kind":{"$type":"Text","value":{"$type":"Static","value":"s3cr3t"}},"label":"Secret","required":true,"rule":{"format":"password"}},{"id":"plain","kind":{"$type":"Text"},"label":"Plain"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Save"}}`
	node, err := wire.DecodeNode(formJSON)
	if err != nil {
		t.Fatalf("decode password form: %v", err)
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("encode password form: %v", err)
	}
	if !strings.Contains(enc, `"format":"password"`) {
		t.Fatalf("expected encoded password format, got: %s", enc)
	}

	badFmt := `{"id":"f-bad","kind":{"$type":"Form","fields":[{"id":"p","kind":{"$type":"Text"},"label":"P","rule":{"format":"pin"}}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	_, err = wire.DecodeNode(badFmt)
	var de *wire.DecodeError
	if !errors.As(err, &de) || de.Code != wire.CodeUnknownDUCase || de.Path != "$.kind.fields[0].rule.format" {
		t.Fatalf("expected UNKNOWN_DU_CASE at $.kind.fields[0].rule.format, got err=%v", err)
	}

	html, err := renderer.RenderHTML(node, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML password form failed: %v", err)
	}
	for _, want := range []string{`type="password"`, `autocomplete="off"`, `spellcheck="false"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected password SSR attribute %s in:\n%s", want, html)
		}
	}
	if strings.Contains(html, "s3cr3t") {
		t.Fatalf("SSR leaked plaintext password value in:\n%s", html)
	}
}

func TestPhase3180BoxKeyBindingsCodecApplyValidateAndRender(t *testing.T) {
	boxJSON := `{"id":"kb-box","kind":{"$type":"Box","children":[{"id":"m1","kind":{"$type":"Markdown","text":"Body"}}],"heading":"Shortcuts","keyBindings":[{"action":{"$type":"Notify","channel":"go","payload":true},"key":"Enter"},{"action":{"$type":"Notify","channel":"cancel","payload":true},"key":"Escape"}],"layout":{"$type":"Auto"},"role":"Section"}}`
	node, err := wire.DecodeNode(boxJSON)
	if err != nil {
		t.Fatalf("decode keyBindings box: %v", err)
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("encode keyBindings box: %v", err)
	}
	if enc != boxJSON {
		t.Fatalf("round-trip mismatch:\ngot:  %s\nwant: %s", enc, boxJSON)
	}
	if f := validator.ValidateNode(node); len(f) != 0 {
		t.Fatalf("expected zero findings on valid keyBindings box, got: %+v", f)
	}

	emptyBox, err := wire.DecodeNode(`{"id":"b-empty","kind":{"$type":"Box","children":[],"keyBindings":[],"layout":{"$type":"Auto"}}}`)
	if err != nil {
		t.Fatalf("decode empty keyBindings box: %v", err)
	}
	emptyEnc, err := wire.EncodeNode(emptyBox)
	if err != nil {
		t.Fatalf("encode empty keyBindings box: %v", err)
	}
	if strings.Contains(emptyEnc, "keyBindings") {
		t.Fatalf("expected empty keyBindings omitted, got: %s", emptyEnc)
	}

	dupJSON := `{"id":"b-dup","kind":{"$type":"Box","children":[],"keyBindings":[{"action":{"$type":"Chain","ops":[]},"key":"Enter"},{"action":{"$type":"Notify","channel":"x","payload":1},"key":"Enter"}],"layout":{"$type":"Auto"}}}`
	_, err = wire.DecodeNode(dupJSON)
	var de *wire.DecodeError
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.keyBindings[1].key" {
		t.Fatalf("expected WRONG_TYPE at $.kind.keyBindings[1].key, got err=%v", err)
	}

	badKeyJSON := `{"id":"b-unk","kind":{"$type":"Box","children":[],"keyBindings":[{"action":{"$type":"Chain","ops":[]},"key":"Spacebar"}],"layout":{"$type":"Auto"}}}`
	_, err = wire.DecodeNode(badKeyJSON)
	if !errors.As(err, &de) || de.Code != wire.CodeUnknownDUCase || de.Path != "$.kind.keyBindings[0].key" {
		t.Fatalf("expected UNKNOWN_DU_CASE at $.kind.keyBindings[0].key, got err=%v", err)
	}

	opSet, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"b-empty","path":"KeyBindings","value":[{"action":{"$type":"Notify","channel":"ok","payload":true},"key":"ArrowDown"}]}`)
	if err != nil {
		t.Fatalf("decode UpdateProp KeyBindings: %v", err)
	}
	afterSet, err := ops.Apply(opSet, emptyBox)
	if err != nil {
		t.Fatalf("apply UpdateProp KeyBindings: %v", err)
	}
	afterSetWire, _ := wire.EncodeNode(afterSet)
	if !strings.Contains(afterSetWire, `"key":"ArrowDown"`) {
		t.Fatalf("expected ArrowDown keyBinding after Apply, got: %s", afterSetWire)
	}

	opClear, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"b-empty","path":"KeyBindings","value":[]}`)
	if err != nil {
		t.Fatalf("decode clear KeyBindings: %v", err)
	}
	afterClear, err := ops.Apply(opClear, afterSet)
	if err != nil {
		t.Fatalf("apply clear KeyBindings: %v", err)
	}
	afterClearWire, _ := wire.EncodeNode(afterClear)
	if strings.Contains(afterClearWire, "keyBindings") {
		t.Fatalf("expected cleared keyBindings omitted, got: %s", afterClearWire)
	}

	dupConstructed := wire.Node{
		ID: "kb-dup",
		Kind: wire.Obj{
			Tag: "Box",
			Fields: map[string]wire.Value{
				"children": wire.Arr{},
				"layout":   wire.Obj{Tag: "Auto", Fields: map[string]wire.Value{}},
				"keyBindings": wire.Arr{
					wire.Obj{Fields: map[string]wire.Value{"key": wire.Str("Enter"), "action": wire.Obj{Tag: "Chain", Fields: map[string]wire.Value{"ops": wire.Arr{}}}}},
					wire.Obj{Fields: map[string]wire.Value{"key": wire.Str("Enter"), "action": wire.Obj{Tag: "Chain", Fields: map[string]wire.Value{"ops": wire.Arr{}}}}},
				},
			},
		},
	}
	if f := validator.ValidateNode(dupConstructed); !hasFindingCode(f, "FUARAN204") {
		t.Fatalf("expected FUARAN204 on duplicate Box.keyBindings, got: %+v", f)
	}

	html, err := renderer.RenderHTML(node, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML keyBindings box failed: %v", err)
	}
	if !strings.Contains(html, `<section class="fuaran-box-section" tabindex="0" data-fuaran-key-bindings="Enter,Escape">`) {
		t.Fatalf("expected Box keyBindings SSR attributes on outer element, got:\n%s", html)
	}
	if strings.Contains(html, "cancel") || strings.Contains(html, "Notify") {
		t.Fatalf("SSR leaked Box.keyBindings action detail in:\n%s", html)
	}
}

func TestPhase3180ScrollAreaFollowEndCodecApplyAndRender(t *testing.T) {
	saJSON := `{"id":"sa-pin","kind":{"$type":"ScrollArea","children":[{"id":"m1","kind":{"$type":"Markdown","text":"Line"}}],"followEnd":true,"orientation":"Vertical"}}`
	node, err := wire.DecodeNode(saJSON)
	if err != nil {
		t.Fatalf("decode followEnd ScrollArea: %v", err)
	}
	enc, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("encode followEnd ScrollArea: %v", err)
	}
	if enc != saJSON {
		t.Fatalf("round-trip mismatch:\ngot:  %s\nwant: %s", enc, saJSON)
	}

	defNode, err := wire.DecodeNode(`{"id":"sa-def","kind":{"$type":"ScrollArea","children":[],"followEnd":false,"orientation":"Vertical"}}`)
	if err != nil {
		t.Fatalf("decode default followEnd ScrollArea: %v", err)
	}
	defEnc, _ := wire.EncodeNode(defNode)
	if strings.Contains(defEnc, "followEnd") {
		t.Fatalf("expected followEnd:false omitted on encode, got: %s", defEnc)
	}

	_, err = wire.DecodeNode(`{"id":"sa-bad","kind":{"$type":"ScrollArea","children":[],"followEnd":"yes","orientation":"Vertical"}}`)
	var de *wire.DecodeError
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.followEnd" {
		t.Fatalf("expected WRONG_TYPE at $.kind.followEnd, got err=%v", err)
	}

	opSet, err := wire.DecodeOp(`{"$type":"UpdateProp","target":"sa-def","path":"FollowEnd","value":true}`)
	if err != nil {
		t.Fatalf("decode UpdateProp FollowEnd: %v", err)
	}
	afterSet, err := ops.Apply(opSet, defNode)
	if err != nil {
		t.Fatalf("apply UpdateProp FollowEnd: %v", err)
	}
	afterSetEnc, _ := wire.EncodeNode(afterSet)
	if !strings.Contains(afterSetEnc, `"followEnd":true`) {
		t.Fatalf("expected followEnd:true after Apply, got: %s", afterSetEnc)
	}

	opUnset, _ := wire.DecodeOp(`{"$type":"UpdateProp","target":"sa-def","path":"FollowEnd","value":false}`)
	afterUnset, err := ops.Apply(opUnset, afterSet)
	if err != nil {
		t.Fatalf("apply unset FollowEnd: %v", err)
	}
	afterUnsetEnc, _ := wire.EncodeNode(afterUnset)
	if strings.Contains(afterUnsetEnc, "followEnd") {
		t.Fatalf("expected followEnd omitted after false Apply, got: %s", afterUnsetEnc)
	}

	htmlPinned, err := renderer.RenderHTML(node, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML pinned ScrollArea failed: %v", err)
	}
	if !strings.Contains(htmlPinned, `data-fuaran-follow-end="true"`) {
		t.Fatalf("expected data-fuaran-follow-end=\"true\" in:\n%s", htmlPinned)
	}
	htmlDefault, err := renderer.RenderHTML(defNode, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML default ScrollArea failed: %v", err)
	}
	if strings.Contains(htmlDefault, "data-fuaran-follow-end") {
		t.Fatalf("did not expect data-fuaran-follow-end on default ScrollArea:\n%s", htmlDefault)
	}
}

func TestPhase3180SliderCodecValidateAndRender(t *testing.T) {
	corpus, _ := loadCorpus(t)
	for _, rel := range []string{
		"nodes/form-slider.json",
		"nodes/filters-slider.json",
		"nodes/form-rule-tokens.json",
		"nodes/box-key-bindings-1.json",
		"nodes/scroll-follow-end-1.json",
	} {
		raw := strings.TrimSpace(readFixture(t, corpus, rel))
		node, err := wire.DecodeNode(raw)
		if err != nil {
			t.Fatalf("decode %s: %v", rel, err)
		}
		enc, err := wire.EncodeNode(node)
		if err != nil {
			t.Fatalf("encode %s: %v", rel, err)
		}
		if enc != raw {
			t.Fatalf("byte mismatch on %s:\ngot:  %s\nwant: %s", rel, enc, raw)
		}
		for _, f := range validator.ValidateNode(node) {
			if f.Severity == validator.SeverityError || f.Code == "FUARAN204" || f.Code == "FUARAN205" || f.Code == "FUARAN206" {
				t.Fatalf("unexpected validator finding on %s: %+v", rel, f)
			}
		}
	}

	// Out-of-bounds static value warns FUARAN206 and clamps SSR value to [min, max].
	oobNode, err := wire.DecodeNode(`{"id":"frm-sl","kind":{"$type":"Form","fields":[{"id":"gain","kind":{"$type":"Slider","max":100,"min":0,"onChange":"<closure>","step":5,"unit":"dB","value":{"$type":"Static","value":150}},"label":"Gain"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Apply"}}`)
	if err != nil {
		t.Fatalf("decode out-of-bounds slider: %v", err)
	}
	findings := validator.ValidateNode(oobNode)
	if len(findings) != 1 || findings[0].Code != "FUARAN206" {
		t.Fatalf("expected single FUARAN206 finding, got: %+v", findings)
	}

	html, err := renderer.RenderHTML(oobNode, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML slider failed: %v", err)
	}
	for _, want := range []string{
		`class="fuaran-field-slider"`,
		`type="range"`,
		`min="0"`,
		`max="100"`,
		`step="5"`,
		`value="100"`,
		`aria-valuemin="0"`,
		`aria-valuemax="100"`,
		`aria-valuenow="100"`,
		`aria-valuetext="100 dB"`,
		`data-fuaran-slider-unit="dB"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected %s in slider HTML:\n%s", want, html)
		}
	}

	// Decode rejects: min >= max, step <= 0, non-finite max
	var de *wire.DecodeError
	_, err = wire.DecodeNode(`{"id":"f1","kind":{"$type":"Form","fields":[{"id":"s","kind":{"$type":"Slider","max":10,"min":10},"label":"S"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.fields[0].kind" {
		t.Fatalf("expected WRONG_TYPE at $.kind.fields[0].kind, got err=%v", err)
	}

	_, err = wire.DecodeNode(`{"id":"f2","kind":{"$type":"Form","fields":[{"id":"s","kind":{"$type":"Slider","max":10,"min":0,"step":0},"label":"S"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.fields[0].kind.step" {
		t.Fatalf("expected WRONG_TYPE at $.kind.fields[0].kind.step, got err=%v", err)
	}

	_, err = wire.DecodeNode(`{"id":"f3","kind":{"$type":"Form","fields":[{"id":"s","kind":{"$type":"Slider","max":"NaN","min":0},"label":"S"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`)
	if !errors.As(err, &de) || de.Code != wire.CodeWrongType || de.Path != "$.kind.fields[0].kind.max" {
		t.Fatalf("expected WRONG_TYPE at $.kind.fields[0].kind.max, got err=%v", err)
	}

	// Pre-emit FUARAN205 on invalid constructed slider bounds and step
	badConstructed := wire.Node{
		ID: "fl-bad",
		Kind: wire.Obj{
			Tag: "Filters",
			Fields: map[string]wire.Value{
				"items": wire.Arr{
					wire.Obj{
						Fields: map[string]wire.Value{
							"name":  wire.Str("cutoff"),
							"label": wire.Str("Cutoff"),
							"kind": wire.Obj{
								Tag: "Slider",
								Fields: map[string]wire.Value{
									"min":  wire.Float(100),
									"max":  wire.Float(10),
									"step": wire.Float(-1),
								},
							},
						},
					},
				},
			},
		},
	}
	if f := validator.ValidateNode(badConstructed); !hasFindingCode(f, "FUARAN205") {
		t.Fatalf("expected FUARAN205 for inverted bounds/non-positive step, got: %+v", f)
	}
}
