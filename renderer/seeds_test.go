package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Phase 2945 — a `State` default the slot cannot read seeds nothing and
// resolves to nothing for its own reader (WIRE_FORMAT §5, *An unreadable
// `defaultValue` is a VALUE*, rule 2; §24.9; ruled 2026-12-02 and 2026-12-03).
//
// seedPositions is one row per typed scalar `Binding` position the premise
// probe measured: a document whose one `State` default is the placeholder
// "@D@", the defaults the slot reads (each seeds `k` with itself), and the
// defaults it cannot read (each seeds nothing). The answers are the reference
// host's, measured on all five codec hosts. It is a TEST table, never a list
// the seeding walk consults: the walk is typed by the generated field rows.
var seedPositions = []struct {
	position string
	template string
	seeds    []string
	nothing  []string
}{
	{"Checkbox.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"Checkbox","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","name":"n"}]}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Checkbox", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Checkbox","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Color.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"Color","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","name":"n"}]}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Color", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Color","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`, `"red"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"DateTime.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"DateTime","value":{"$type":"State","defaultValue":"@D@","key":"k"},"variant":"Date"},"label":"L","name":"n"}]}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"DateTime", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"DateTime","value":{"$type":"State","defaultValue":"@D@","key":"k"},"variant":"Date"},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`, `"zzz"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Switch.on", `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"a","kind":{"$type":"Markdown","text":"A"}},"match":"a"}],"default":{"id":"b","kind":{"$type":"Markdown","text":"B"}},"on":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Text.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"Text","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","name":"n"}]}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Text", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Text","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"TextArea.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"TextArea","rows":3,"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","name":"n"}]}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"TextArea", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"TextArea","rows":3,"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Toggle.chip-state", `{"id":"t","kind":{"$type":"Filters","items":[{"kind":{"$type":"Toggle","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","name":"n"}]}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Toggle", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Toggle","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Button.disabled", `{"id":"s","kind":{"$type":"Button","disabled":{"$type":"State","defaultValue":"@D@","key":"k"},"label":"B","onClick":{"$type":"Chain","ops":[]}}}`, []string{`true`}, []string{`{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Disclosure.open", `{"id":"s","kind":{"$type":"Disclosure","children":[{"id":"m","kind":{"$type":"Markdown","text":"A"}}],"defaultOpen":false,"heading":"H","open":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`true`}, []string{`{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Image.src", `{"id":"s","kind":{"$type":"Image","alt":"A","src":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`"a"`}, []string{`{"b":1,"a":"x"}`, `5`, `true`}},
	{"Link.href", `{"id":"s","kind":{"$type":"Link","href":{"$type":"State","defaultValue":"@D@","key":"k"},"label":"L"}}`, []string{`"a"`}, []string{`{"b":1,"a":"x"}`, `5`, `true`}},
	{"Metric.value", `{"id":"s","kind":{"$type":"Metric","label":"L","value":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`2`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Modal.open", `{"id":"s","kind":{"$type":"Modal","children":[{"id":"m","kind":{"$type":"Markdown","text":"A"}}],"open":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`true`}, []string{`{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Progress.fraction", `{"id":"s","kind":{"$type":"Progress","fraction":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`2`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"RangedNumber", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"RangedNumber","max":12,"min":1,"step":1,"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`2`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Rating", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Rating","max":5,"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`2`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"SegmentedChoice", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"SegmentedChoice","options":{"$type":"Static","value":[{"label":"A","value":"a"}]},"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"a"`}, []string{`{"b":1,"a":"x"}`, `5`, `true`}},
	{"Select.value", `{"id":"s","kind":{"$type":"Select","label":"L","source":{"$type":"Static","value":[{"label":"A","value":"a"}]},"value":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`"a"`}, []string{`{"b":1,"a":"x"}`, `5`, `true`}},
	{"Stepper.activeStep", `{"id":"s","kind":{"$type":"Stepper","activeStep":{"$type":"State","defaultValue":"@D@","key":"k"},"children":[{"id":"m","kind":{"$type":"Markdown","text":"A"}}]}}`, []string{`1`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Tabs.activeIndex", `{"id":"s","kind":{"$type":"Tabs","activeIndex":{"$type":"State","defaultValue":"@D@","key":"k"},"children":[{"id":"m","kind":{"$type":"Markdown","text":"A"}}]}}`, []string{`1`, `2147483647`, `-1`}, []string{`{"b":1,"a":"x"}`, `true`, `"x"`, `2.5`, `2147483648`, `3000000000`, `1e+20`, `-3000000000`}},
	{"Tabs.activeTag", `{"id":"s","kind":{"$type":"Tabs","activeTag":{"$type":"State","defaultValue":"@D@","key":"k"},"children":[{"id":"m","kind":{"$type":"Markdown","text":"A"}}]}}`, []string{`"a"`}, []string{`{"b":1,"a":"x"}`, `5`, `true`}},
	{"Toast.open", `{"id":"s","kind":{"$type":"Toast","message":"M","open":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`true`}, []string{`{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Metric.Format", `{"id":"s","kind":{"$type":"Metric","label":"L","value":{"$type":"Format","format":{"$type":"Number","decimals":0},"locale":{"$type":"Ambient"},"source":{"$type":"State","defaultValue":"@D@","key":"k"}}}}`, []string{`5`, `2`}, []string{`[1]`, `"a"`, `[1,2]`, `{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Number", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Number","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`-2.5`, `2`}, []string{`"2"`, `true`, `"x"`}},
	{"Select.disabled", `{"id":"s","kind":{"$type":"Select","disabled":{"$type":"State","defaultValue":"@D@","key":"k"},"label":"L","source":{"$type":"Static","value":[{"label":"A","value":"a"}]},"value":{"$type":"Static","value":"a"}}}`, []string{`true`}, []string{`{"a":1}`, `"yes"`}},
	{"SwitchCase.when", `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"m","kind":{"$type":"Markdown","text":"A"}},"when":{"$type":"State","defaultValue":"@D@","key":"k"}}],"default":{"id":"m","kind":{"$type":"Markdown","text":"A"}},"stateKey":"s"}}`, []string{`true`}, []string{`{"a":1}`, `"yes"`}},
	{"Text.BoundWrap", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Text","value":{"$type":"Bound","binding":{"$type":"State","defaultValue":"@D@","key":"k"}}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"a"`}, []string{`[1]`, `5`}},
	{"Text.Local", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Text","value":{"$type":"Local","flushOn":{"$type":"OnBlur"},"format":"<closure>","initialFrom":{"$type":"State","defaultValue":"@D@","key":"k"},"parse":"<closure>"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"a"`}, []string{`[1]`, `5`}},
	{"Text.alias-initialValue", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Text","value":{"$type":"State","initialValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"a"`}, []string{`[1]`, `5`}},
	{"TextSource.Bound", `{"id":"s","kind":{"$type":"Button","label":{"$type":"Bound","binding":{"$type":"State","defaultValue":"@D@","key":"k"}},"onClick":{"$type":"Chain","ops":[]}}}`, []string{`"a"`}, []string{`[1]`, `5`}},
	{"a11y.hidden", `{"accessibility":{"hidden":{"$type":"State","defaultValue":"@D@","key":"k"}},"id":"s","kind":{"$type":"Markdown","text":"A"}}`, []string{`true`}, []string{`{"a":1}`, `"yes"`}},
	{"a11y.label", `{"accessibility":{"label":{"$type":"State","defaultValue":"@D@","key":"k"}},"id":"s","kind":{"$type":"Markdown","text":"A"}}`, []string{`"a"`}, []string{`[1]`, `5`}},
	{"DataGrid.rowTotal", `{"id":"s","kind":{"$type":"DataGrid","columns":[],"rowTotal":{"$type":"State","defaultValue":"@D@","key":"k"},"source":{"$type":"Static","value":[]}}}`, []string{`1`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `2.5`, `"x"`}},
	{"DrawStyle.fill", `{"id":"s","kind":{"$type":"Drawing","shapes":[{"$type":"Rectangle","height":4,"style":{"fill":{"$type":"State","defaultValue":"@D@","key":"k"}},"width":8,"x":1,"y":1}],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"DrawStyle.opacity", `{"id":"s","kind":{"$type":"Drawing","shapes":[],"style":{"opacity":{"$type":"State","defaultValue":"@D@","key":"k"}},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`, []string{`2`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Embed.src", `{"id":"s","kind":{"$type":"Embed","src":{"$type":"State","defaultValue":"@D@","key":"k"},"title":"T"}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"FileUpload.disabled", `{"id":"s","kind":{"$type":"FileUpload","accept":[".csv"],"disabled":{"$type":"State","defaultValue":"@D@","key":"k"},"label":"U"}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"Form.disabled", `{"id":"t","kind":{"$type":"Form","disabled":{"$type":"State","defaultValue":"@D@","key":"k"},"fields":[{"id":"f","kind":{"$type":"Text"},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"LabelValueRow.value", `{"id":"s","kind":{"$type":"LabelValueRow","label":"L","value":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`2`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Media.src", `{"id":"s","kind":{"$type":"Media","kind":{"$type":"Video"},"label":"L","src":{"$type":"State","defaultValue":"@D@","key":"k"}}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Metric.trend", `{"id":"s","kind":{"$type":"Metric","label":"L","trend":{"$type":"State","defaultValue":"@D@","key":"k"},"value":{"$type":"Static","value":1}}}`, []string{`2`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"MetricComparison.value", `{"id":"s","kind":{"$type":"Metric","comparisons":[{"label":"vs","value":{"$type":"State","defaultValue":"@D@","key":"k"}}],"label":"L","value":{"$type":"Static","value":1}}}`, []string{`2`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `true`, `"x"`}},
	{"Node.visible", `{"id":"s","kind":{"$type":"Markdown","text":"A"},"visible":{"$type":"State","defaultValue":"@D@","key":"k"}}`, []string{`true`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `1`, `"yes"`}},
	{"SrcSetEntry.src", `{"id":"s","kind":{"$type":"Image","alt":"A","src":{"$type":"Static","value":"/a.jpg"},"srcSet":[{"src":{"$type":"State","defaultValue":"@D@","key":"k"},"width":800}]}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"TrackEntry.src", `{"id":"s","kind":{"$type":"Media","kind":{"$type":"Video"},"label":"L","src":{"$type":"Static","value":"/v.mp4"},"tracks":[{"kind":"Captions","label":"E","src":{"$type":"State","defaultValue":"@D@","key":"k"},"srcLang":"en"}]}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Video.poster", `{"id":"s","kind":{"$type":"Media","kind":{"$type":"Video","poster":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"L","src":{"$type":"Static","value":"/v.mp4"}}}`, []string{`"a"`}, []string{`[1,2]`, `{"b":1,"a":"x"}`, `5`, `true`}},
	{"Choice", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Choice","options":["a","b"],"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`}, []string{`5`, `true`}},
	{"Combobox", `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Combobox","options":["a","b"],"value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`, []string{`"#a0b0c0"`}, []string{`5`, `true`}},
}

func seedDoc(t *testing.T, template, def string) wire.Node {
	t.Helper()
	n, err := wire.DecodeNode(strings.Replace(template, `"@D@"`, def, 1))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return n
}

func TestUnreadableDefaultSeedsNothing(t *testing.T) {
	for _, p := range seedPositions {
		for _, def := range p.nothing {
			if seeds := CollectStateSeeds(seedDoc(t, p.template, def)); len(seeds) != 0 {
				t.Errorf("%s: default %s seeded %v, want nothing", p.position, def, seeds)
			}
		}
	}
}

func TestReadableDefaultSeedsItself(t *testing.T) {
	for _, p := range seedPositions {
		for _, def := range p.seeds {
			seeds := CollectStateSeeds(seedDoc(t, p.template, def))
			got, ok := seeds["k"]
			if !ok || len(seeds) != 1 {
				t.Errorf("%s: default %s seeded %v, want k only", p.position, def, seeds)
				continue
			}
			if s, err := wire.EncodeValue(got); err != nil || s != def {
				t.Errorf("%s: default %s seeded %s (%v)", p.position, def, s, err)
			}
		}
	}
}

// An unreadable default is no declaration, so a readable one after it on the
// same key is the first declaration (§24.4 rule 4).
func TestUnreadableDeclarationDoesNotWinTheKey(t *testing.T) {
	doc := `{"id":"t","kind":{"$type":"Form","fields":[` +
		`{"id":"a","kind":{"$type":"Checkbox","value":{"$type":"State","defaultValue":"yes","key":"k"}},"label":"A"},` +
		`{"id":"b","kind":{"$type":"Text","value":{"$type":"State","defaultValue":"hello","key":"k"}},"label":"B"}],` +
		`"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	n, err := wire.DecodeNode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := CollectStateSeeds(n)["k"].(wire.Str); !ok || got != "hello" {
		t.Fatalf("k seeded %v, want \"hello\"", CollectStateSeeds(n)["k"])
	}
}

// The control's own reader: a default its slot cannot read resolves to
// nothing for the binding that declares it (ruled 2026-12-03, point 4).
func TestUnreadableDefaultResolvesToNothingForItsReader(t *testing.T) {
	state := func(def wire.Value) wire.Value {
		return wire.Obj{Tag: "State", Fields: map[string]wire.Value{"key": wire.Str("k"), "defaultValue": def}}
	}
	empty := BindingSources{}
	if s, ok, _ := resolveScalarText(state(wire.Int(5)), empty); ok {
		t.Errorf("a text slot read the number default 5 as %q", s)
	}
	if s, ok, _ := resolveScalarText(state(wire.Obj{Fields: map[string]wire.Value{"a": wire.Int(1)}}), empty); ok {
		t.Errorf("a text slot read an object default as %q", s)
	}
	if s, ok, _ := resolveScalarText(state(wire.Str("a")), empty); !ok || s != "a" {
		t.Errorf("a text slot read the string default as %q, %v", s, ok)
	}
	if v, _ := resolveScalarNumber(state(wire.Str("2")), empty); v != nil {
		t.Errorf("a number slot read the string default \"2\" as %v", v)
	}
	if v, _ := resolveScalarNumber(state(wire.Float(2.5)), empty); v != wire.Float(2.5) {
		t.Errorf("a number slot read the default 2.5 as %v", v)
	}
	if _, ok, _ := resolveScalarBool(state(wire.Str("yes")), empty); ok {
		t.Error("a boolean slot read the string default \"yes\"")
	}
	// A written value still wins over whatever the binding declares.
	written := BindingSources{Values: map[string]wire.Value{"k": wire.Int(7)}}
	if s, ok, _ := resolveScalarText(state(wire.Int(5)), written); !ok || s != "7" {
		t.Errorf("the written value read as %q, %v", s, ok)
	}
}

// Rendered: a Switch whose `on` State carries the number 5 does not select the
// case matching "5", and a Progress whose fraction default is the string "0.5"
// draws no fraction.
func TestUnreadableDefaultRendersAsNothing(t *testing.T) {
	sw := `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"a","kind":{"$type":"Markdown","text":"FIVE"}},"match":"5"}],` +
		`"default":{"id":"b","kind":{"$type":"Markdown","text":"OTHER"}},"on":{"$type":"State","defaultValue":5,"key":"k"}}}`
	n, err := wire.DecodeNode(sw)
	if err != nil {
		t.Fatal(err)
	}
	html, _ := RenderHTML(n, BindingSources{})
	if strings.Contains(html, "FIVE") || !strings.Contains(html, "OTHER") {
		t.Errorf("Switch.on read its unreadable default: %s", html)
	}
	pr := `{"id":"p","kind":{"$type":"Progress","fraction":{"$type":"State","defaultValue":"0.5","key":"k"}}}`
	if n, err = wire.DecodeNode(pr); err != nil {
		t.Fatal(err)
	}
	html, _ = RenderHTML(n, BindingSources{})
	if strings.Contains(html, "50") {
		t.Errorf("Progress.fraction read its string default: %s", html)
	}
}

// Phase 2960 — a `State` default written as a `Static` envelope seeds the value
// it wraps where the slot can read that value, and nothing otherwise, at every
// position, the options slot and `Switch.on` included; the envelope object is
// never a seed (WIRE_FORMAT §24.9, ruled 2026-12-03). At the options slot the
// wrapped list is read as the same list written bare is, so a bare-string row is
// the option object.
func TestStaticEnvelopeDefaultSeedsTheValueItWraps(t *testing.T) {
	text := `{"id":"t","kind":{"$type":"Form","fields":[{"id":"f","kind":{"$type":"Text","value":{"$type":"State","defaultValue":"@D@","key":"k"}},"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	options := `{"id":"s","kind":{"$type":"Select","label":"L","source":{"$type":"State","defaultValue":"@D@","key":"k"},"value":{"$type":"State","key":"v"}}}`
	switchOn := `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"a","kind":{"$type":"Markdown","text":"A"}},"match":"a"}],"default":{"id":"b","kind":{"$type":"Markdown","text":"B"}},"on":{"$type":"State","defaultValue":"@D@","key":"k"}}}`
	env := func(v string) string { return `{"$type":"Static","value":` + v + `}` }
	cases := []struct {
		position, template, wrapped, seed string
	}{
		{"Text", text, `"x"`, `"x"`},
		{"Text", text, `5`, ``},
		{"Text", text, `{"a":"x"}`, ``},
		{"Text", text, `[1,2]`, ``},
		{"options", options, `[{"label":"A","value":"a"}]`, `[{"label":"A","value":"a"}]`},
		{"options", options, `["a","b"]`, `[{"label":"a","value":"a"},{"label":"b","value":"b"}]`},
		{"options", options, `"x"`, ``},
		{"options", options, `5`, ``},
		{"options", options, `true`, ``},
		{"options", options, `{"a":"x"}`, ``},
		{"Switch.on", switchOn, `"a"`, `"a"`},
		{"Switch.on", switchOn, `{"a":"x"}`, ``},
		{"Switch.on", switchOn, `["a"]`, ``},
	}
	for _, c := range cases {
		seeds := CollectStateSeeds(seedDoc(t, c.template, env(c.wrapped)))
		if c.seed == "" {
			if len(seeds) != 0 {
				t.Errorf("%s: %s seeded %v, want nothing", c.position, env(c.wrapped), seeds)
			}
			continue
		}
		got, ok := seeds["k"]
		if !ok || len(seeds) != 1 {
			t.Errorf("%s: %s seeded %v, want k only", c.position, env(c.wrapped), seeds)
			continue
		}
		if s, err := wire.EncodeValue(got); err != nil || s != c.seed {
			t.Errorf("%s: %s seeded %s (%v), want %s", c.position, env(c.wrapped), s, err, c.seed)
		}
	}
}

// Phase 3290 — only a binding declares a slot. An object spelled as a State
// where the schema types the value as plain JSON, or in a member the schema
// does not declare, is data (WIRE_FORMAT §24.4). "@S@" marks where the
// declaration stands.
const stateDeclaration = `{"$type":"State","key":"s","defaultValue":"SEEDED"}`

var literalPositions = []struct{ position, template string }{
	{"Custom.props value", `{"id":"c","kind":{"$type":"Custom","componentId":"c","moduleId":"m","props":{"x":"@S@"}}}`},
	{"Custom.props nested", `{"id":"c","kind":{"$type":"Custom","componentId":"c","moduleId":"m","props":{"x":{"y":["@S@"]}}}}`},
	{"Action.Call payload, undeclared", `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Call","endpoint":"e","payload":"@S@"}}}`},
	{"Action.Notify payload", `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Notify","channel":"e","payload":"@S@"}}}`},
	{"Action.SetState value", `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"SetState","key":"t","value":"@S@"}}}`},
	{"Action.SetState Chain nested value", `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Chain","ops":[{"$type":"SetState","key":"t","value":{"a":"@S@"}}]}}}`},
	{"Action.AiTool args", `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"AiTool","toolName":"t","args":{"q":"@S@"}}}}`},
	{"Binding.I18n arg Static holding", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"Bound","binding":{"$type":"I18n","key":"k","args":{"a":{"$type":"Static","value":{"x":"@S@"}}}}},"style":{"tone":"Info"}}}`},
	{"Binding.I18n arg State default holding", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"Bound","binding":{"$type":"I18n","key":"k","args":{"a":{"$type":"State","key":"q","defaultValue":{"x":"@S@"}}}}},"style":{"tone":"Info"}}}`},
	{"TextSource.I18n arg literal object", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"I18n","key":"k","args":{"a":{"x":"@S@"}}},"style":{"tone":"Info"}}}`},
	{"Node undeclared member", `{"id":"d","kind":{"$type":"Badge","label":"D","style":{"tone":"Info"}},"zz":"@S@"}`},
	{"Transform undeclared member", `{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"team","kind":{"$type":"Text"},"label":"Team"}],"rowKeyField":"team","source":{"$type":"Transform","source":{"columns":{"n":{"validity":[true],"values":[1]}},"schema":[{"name":"n","type":"int"}]},"pipeline":[],"zz":"@S@"}}}`},
	{"Options Static extra member", `{"id":"f","kind":{"$type":"Form","fields":[{"id":"x","label":"X","required":false,"kind":{"$type":"Choice","options":{"$type":"Static","value":[{"value":"a","label":"A","z":"@S@"}]}}}],"onSubmit":{"$type":"Print"},"submitLabel":"S"}}`},
}

var bindingPositions = []struct{ position, template string }{
	{"Options Static label", `{"id":"f","kind":{"$type":"Form","fields":[{"id":"x","label":"X","required":false,"kind":{"$type":"Choice","options":{"$type":"Static","value":[{"value":"a","label":{"$type":"Bound","binding":"@S@"}}]}}}],"onSubmit":{"$type":"Print"},"submitLabel":"S"}}`},
	{"Map Static label", `{"id":"m","kind":{"$type":"Map","centreLatitude":1.0,"centreLongitude":1.0,"zoom":3,"source":{"$type":"Static","value":[{"label":{"$type":"Bound","binding":"@S@"},"latitude":1.0,"longitude":2.0}]}}}`},
	{"Binding.I18n arg State", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"Bound","binding":{"$type":"I18n","key":"k","args":{"a":"@S@"}}},"style":{"tone":"Info"}}}`},
	{"TextSource.I18n arg State", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"I18n","key":"k","args":{"a":"@S@"}},"style":{"tone":"Info"}}}`},
	{"Binding.I18n arg Local.initialFrom", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"Bound","binding":{"$type":"I18n","key":"k","args":{"a":{"$type":"Local","flushOn":{"$type":"OnBlur"},"initialFrom":"@S@","format":"<closure>","parse":"<closure>"}}}},"style":{"tone":"Info"}}}`},
	{"Transform.param from", `{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"team","kind":{"$type":"Text"},"label":"Team"}],"rowKeyField":"team","source":{"$type":"Transform","source":{"columns":{"n":{"validity":[true],"values":[1]}},"schema":[{"name":"n","type":"int"}]},"pipeline":[{"$type":"derive","name":"team","expr":{"$type":"param","name":"p"}}],"params":[{"name":"p","from":"@S@"}]}}}`},
	{"Expr.param from", `{"id":"d","kind":{"$type":"Badge","label":{"$type":"Bound","binding":{"$type":"Expr","expr":{"$type":"param","name":"p"},"params":[{"name":"p","from":"@S@"}]}},"style":{"tone":"Info"}}}`},
	{"Accessibility.label", `{"id":"d","kind":{"$type":"Badge","label":"D","style":{"tone":"Info"}},"accessibility":{"label":{"$type":"Bound","binding":"@S@"}}}`},
	{"StaticRows cell", `{"id":"g","kind":{"$type":"DataGrid","columns":[],"source":{"$type":"Static","value":[]},"staticRows":{"headers":["H"],"rows":[[{"$type":"Bound","binding":"@S@"}]]}}}`},
	{"FormField Text value", `{"id":"f","kind":{"$type":"Form","fields":[{"id":"x","label":"X","required":false,"kind":{"$type":"Text","value":"@S@"}}],"onSubmit":{"$type":"Print"},"submitLabel":"S"}}`},
}

func declaredAt(t *testing.T, template string) wire.Node {
	t.Helper()
	return mustDecode(t, strings.Replace(template, `"@S@"`, stateDeclaration, 1))
}

func TestAStateInsideALiteralValueSeedsNothing(t *testing.T) {
	for _, p := range literalPositions {
		if got, ok := CollectStateSeeds(declaredAt(t, p.template))["s"]; ok {
			t.Errorf("%s: seeded %v, want nothing", p.position, got)
		}
	}
}

func TestAStateAtABindingPositionSeedsItsDefault(t *testing.T) {
	for _, p := range bindingPositions {
		if got, ok := CollectStateSeeds(declaredAt(t, p.template))["s"].(wire.Str); !ok || got != "SEEDED" {
			t.Errorf("%s: seeded %v, want \"SEEDED\"", p.position, CollectStateSeeds(declaredAt(t, p.template)))
		}
	}
}

// The first declaration wins its key (§24.4 rule 4), and a literal is not one.
func TestALiteralDoesNotWinAKeyFromTheDeclarationAfterIt(t *testing.T) {
	doc := `{"id":"root","kind":{"$type":"Box","children":[` +
		strings.Replace(literalPositions[0].template, `"@S@"`, stateDeclaration, 1) +
		`,{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"State","defaultValue":7,"key":"s"}}}` +
		`],"layout":{"$type":"Auto"},"role":"Dashboard"}}`
	if got := CollectStateSeeds(mustDecode(t, doc))["s"]; got != wire.Int(7) {
		t.Errorf("s seeded %v, want 7", got)
	}
}

func TestPreIndexedSeedWalkVisitsObjectMembersInCanonicalKeyOrder(t *testing.T) {
	// Metric has both "trend" and "value"; "trend" < "value" in canonical wire
	// member order, so trend's default must win deterministically across repeated
	// map builds regardless of Go's randomised map iteration seed.
	doc := `{"id":"m","kind":{"$type":"Metric","label":"L",` +
		`"value":{"$type":"State","defaultValue":99,"key":"k"},` +
		`"trend":{"$type":"State","defaultValue":12,"key":"k"}}}`
	for i := 0; i < 32; i++ {
		n := mustDecode(t, doc)
		if got := CollectStateSeeds(n)["k"]; got != wire.Int(12) {
			t.Fatalf("run %d: k seeded %v, want 12 (canonical member order)", i, got)
		}
	}
}

func TestUnseededTreeCollectStateSeedsAllocatesZero(t *testing.T) {
	doc := mustDecode(t, `{"id":"root","kind":{"$type":"Box","children":[`+
		`{"id":"h","kind":{"$type":"Heading","level":2,"text":"Overview","variant":"Standard"}},`+
		`{"id":"m","kind":{"$type":"Metric","label":"Revenue","value":{"$type":"Static","value":4200},"style":{"tone":"Positive"}}}`+
		`],"layout":{"$type":"Auto"},"role":"Dashboard"}}`)
	allocs := testing.AllocsPerRun(20, func() {
		if seeds := CollectStateSeeds(doc); len(seeds) != 0 {
			t.Fatalf("unexpected seeds: %v", seeds)
		}
	})
	if allocs != 0 {
		t.Errorf("CollectStateSeeds on unseeded tree allocated %.1f objects/run, want 0", allocs)
	}
}
