package renderer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Phase 3296 — an option label that is a `Bound` binding or an `I18n` text, in a
// `State` options default inside a `Static` envelope, seeds and resolves as it does
// in the same list written bare.

// boundOptionLabels holds each label form and the text the reference renderer draws
// for it with no sources supplied.
var boundOptionLabels = []struct{ name, label, text string }{
	{"Bound State", `{"$type":"Bound","binding":{"$type":"State","key":"l","defaultValue":"SEED"}}`, "SEED"},
	{"Bound State, no default", `{"$type":"Bound","binding":{"$type":"State","key":"l"}}`, ""},
	{"Bound Static", `{"$type":"Bound","binding":{"$type":"Static","value":"A"}}`, "A"},
	{"Bound Filter", `{"$type":"Bound","binding":{"$type":"Filter","name":"f"}}`, ""},
	{"Bound Transform", `{"$type":"Bound","binding":{"$type":"Transform","source":{"columns":{"x":{"validity":[true],"values":["T"]}},"schema":[{"name":"x","type":"string"}]},"pipeline":[]}}`, "T"},
	{"I18n", `{"$type":"I18n","key":"k"}`, "[i18n:k]"},
}

func optionField(kind string) string {
	return `{"id":"n","kind":{"$type":"Form","fields":[{"id":"f","kind":` + kind + `,"label":"F"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
}

func renderBoundOption(t *testing.T, doc, label string) string {
	t.Helper()
	source := `{"$type":"State","defaultValue":{"$type":"Static","value":[{"label":` + label + `,"value":"a"},{"label":"Bee","value":"b"}]},"key":"o"}`
	html, err := RenderHTML(mustDecode(t, strings.Replace(doc, `"@O@"`, source, 1)), BindingSources{})
	if err != nil {
		t.Fatal(err)
	}
	return html
}

var optionTag = regexp.MustCompile(`<option value="([^"]*)"[^>]*>([^<]*)`)

func assertDrawsBoundOptions(t *testing.T, doc string) {
	t.Helper()
	for _, l := range boundOptionLabels {
		var got []string
		for _, m := range optionTag.FindAllStringSubmatch(renderBoundOption(t, doc, l.label), -1) {
			got = append(got, m[1]+"="+m[2])
		}
		if want := "a=" + l.text + " b=Bee"; strings.Join(got, " ") != want {
			t.Errorf("%s: drew %q, want %q", l.name, strings.Join(got, " "), want)
		}
	}
}

// A Choice and a SegmentedChoice field draw a bare input here whatever their options
// are, so the bound label must leave that input exactly as a plain one does.
func assertDrawsBareInput(t *testing.T, doc string) {
	t.Helper()
	plain := renderBoundOption(t, doc, `"A"`)
	if !strings.Contains(plain, "<input") {
		t.Fatalf("a plain label drew no input: %s", plain)
	}
	for _, l := range boundOptionLabels {
		if got := renderBoundOption(t, doc, l.label); got != plain {
			t.Errorf("%s: drew %s, want %s", l.name, got, plain)
		}
	}
}

func TestSelectDrawsABoundOptionLabel(t *testing.T) {
	assertDrawsBoundOptions(t, `{"id":"n","kind":{"$type":"Select","label":"L","source":"@O@","value":{"$type":"State","key":"v"}}}`)
}

func TestGroupedSelectDrawsABoundOptionLabel(t *testing.T) {
	assertDrawsBoundOptions(t, `{"id":"n","kind":{"$type":"Select","groups":[{"label":"G","values":["a"]}],"label":"L","source":"@O@","value":{"$type":"State","key":"v"}}}`)
}

func TestComboboxDrawsABoundOptionLabel(t *testing.T) {
	assertDrawsBoundOptions(t, optionField(`{"$type":"Combobox","options":"@O@"}`))
}

func TestTokensDrawsABoundOptionLabel(t *testing.T) {
	assertDrawsBoundOptions(t, optionField(`{"$type":"Tokens","suggestions":"@O@"}`))
}

func TestChoiceDrawsItsInputUnderABoundOptionLabel(t *testing.T) {
	assertDrawsBareInput(t, optionField(`{"$type":"Choice","options":"@O@"}`))
}

func TestSegmentedChoiceDrawsItsInputUnderABoundOptionLabel(t *testing.T) {
	assertDrawsBareInput(t, optionField(`{"$type":"SegmentedChoice","options":"@O@"}`))
}

// A default list whose label nests bindings past the limit cannot be read, so it
// seeds nothing: neither the options nor the state its label declares.
func TestAnOptionLabelPastTheBindingLimitSeedsNothing(t *testing.T) {
	nested := func(levels int) string {
		return strings.Repeat(`{"$type":"Bound","binding":`, levels) +
			`{"$type":"State","defaultValue":"SEED","key":"l"}` + strings.Repeat(`}`, levels)
	}
	const doc = `{"id":"n","kind":{"$type":"Select","label":"L","source":"@O@","value":{"$type":"State","key":"v"}}}`
	if html := renderBoundOption(t, doc, nested(wire.MaxNodeDepth)); !strings.Contains(html, ">SEED</option>") {
		t.Errorf("at the limit: drew %s", html)
	}
	for _, levels := range []int{wire.MaxNodeDepth + 1, 4 * wire.MaxNodeDepth} {
		if html := renderBoundOption(t, doc, nested(levels)); strings.Contains(html, "<option") {
			t.Errorf("%d levels: drew %s, want no option", levels, html)
		}
	}
	past := `{"$type":"State","defaultValue":{"$type":"Static","value":[{"label":` + nested(wire.MaxNodeDepth+1) + `,"value":"a"}]},"key":"o"}`
	if seeds := CollectStateSeeds(mustDecode(t, strings.Replace(doc, `"@O@"`, past, 1))); len(seeds) != 0 {
		t.Errorf("past the limit seeded %v, want nothing", seeds)
	}
}
