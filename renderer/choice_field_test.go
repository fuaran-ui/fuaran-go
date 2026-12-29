package renderer

import (
	"strings"
	"testing"
)

// Phase 3301 — a Choice and a SegmentedChoice field draw their options, in the
// reference renderer's shape. Each case states the whole control.

const (
	twoOptions   = `{"$type":"Static","value":[{"label":"Ay","value":"a"},{"label":"Bee <b>","value":"b"}]}`
	stateOptions = `{"$type":"State","key":"o","defaultValue":` + twoOptions + `}`
)

func labelledOptions(label string) string {
	return `{"$type":"Static","value":[{"label":` + label + `,"value":"a"},{"label":"Bee <b>","value":"b"}]}`
}

// drawnOption is one option a case expects, and whether it is the chosen one.
type drawnOption struct {
	value, label string
	chosen       bool
}

var choiceCases = []struct {
	name, options, value string
	want                 []drawnOption
}{
	{"no value slot", twoOptions, "", []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", false}}},
	{"a chosen value", twoOptions, `{"$type":"Static","value":"a"}`, []drawnOption{{"a", "Ay", true}, {"b", "Bee &lt;b&gt;", false}}},
	{"a null value", twoOptions, `{"$type":"Static","value":null}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", false}}},
	{"an empty value", twoOptions, `{"$type":"Static","value":""}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", false}}},
	{"state with no default", twoOptions, `{"$type":"State","key":"v"}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", false}}},
	{"state with a default", twoOptions, `{"$type":"State","key":"v","defaultValue":"b"}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", true}}},
	{"state with a Static default", twoOptions, `{"$type":"State","key":"v","defaultValue":{"$type":"Static","value":"b"}}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", true}}},
	{"options in state", stateOptions, `{"$type":"Static","value":"b"}`, []drawnOption{{"a", "Ay", false}, {"b", "Bee &lt;b&gt;", true}}},
	{"options in state, written bare", strings.Replace(stateOptions, twoOptions, `[{"label":"Ay","value":"a"}]`, 1), "", []drawnOption{{"a", "Ay", false}}},
	{"options as texts", `{"$type":"Static","value":["a","b"]}`, `{"$type":"Static","value":"b"}`, []drawnOption{{"a", "a", false}, {"b", "b", true}}},
	{"a translated label", labelledOptions(`{"$type":"I18n","key":"k"}`), `{"$type":"Static","value":"a"}`, []drawnOption{{"a", "[i18n:k]", true}, {"b", "Bee &lt;b&gt;", false}}},
	{"a label in state", labelledOptions(`{"$type":"Bound","binding":{"$type":"State","key":"l","defaultValue":"SEED"}}`), `{"$type":"Static","value":"b"}`, []drawnOption{{"a", "SEED", false}, {"b", "Bee &lt;b&gt;", true}}},
	{"a label that resolves to nothing", labelledOptions(`{"$type":"Bound","binding":{"$type":"State","key":"l"}}`), "", []drawnOption{{"a", "", false}, {"b", "Bee &lt;b&gt;", false}}},
	{"no options", `{"$type":"Static","value":[]}`, `{"$type":"Static","value":"a"}`, nil},
	{"options that do not resolve", `{"$type":"State","key":"o"}`, "", nil},
	{"options that could not cross the wire", `{"$type":"Static","value":"<opaque>"}`, "", nil},
}

func choiceKind(tag, options, value, more string) string {
	if value != "" {
		more += `,"value":` + value
	}
	return `{"$type":"` + tag + `","options":` + options + more + `}`
}

func assertControl(t *testing.T, kind, member, want string) {
	t.Helper()
	html := formWith(t, `{"id":"f","kind":`+kind+`,"label":"F"`+member+`}`)
	if !strings.Contains(html, `</label>`+want+`</div><button class="fuaran-form-submit"`) {
		t.Errorf("drew\n%s\nwant the control\n%s", html, want)
	}
}

func selectMarkup(attrs, lead string, options []drawnOption) string {
	want := `<select class="fuaran-form-select" id="f" data-fuaran-field="f"` + attrs + `><option value=""` + lead + `>—</option>`
	for _, o := range options {
		selected := ""
		if o.chosen {
			selected = ` selected=""`
		}
		want += `<option value="` + o.value + `"` + selected + `>` + o.label + `</option>`
	}
	return want + `</select>`
}

func TestAChoiceFieldDrawsItsOptions(t *testing.T) {
	for _, c := range choiceCases {
		t.Run(c.name, func(t *testing.T) {
			lead := ` selected=""`
			if strings.Contains(c.value, `"a"`) || strings.Contains(c.value, `"b"`) {
				lead = ""
			}
			assertControl(t, choiceKind("Choice", c.options, c.value, ""), "", selectMarkup("", lead, c.want))
		})
	}
}

func TestARequiredChoiceFieldSaysSoOnItsControl(t *testing.T) {
	assertControl(t, choiceKind("Choice", twoOptions, "", ""), `,"required":true`,
		selectMarkup(` required=""`, ` selected=""`, choiceCases[0].want))
}

// Selecting `—` would show "nothing chosen" over a field that holds something.
func TestAChoiceNoOptionOffersSelectsNothing(t *testing.T) {
	held := `{"$type":"Static","value":"zz"}`
	assertControl(t, choiceKind("Choice", twoOptions, held, ""), "", selectMarkup("", "", choiceCases[0].want))
	assertControl(t, choiceKind("SegmentedChoice", twoOptions, held, ""), "", segmentsMarkup(choiceCases[0].want))
}

func segmentsMarkup(options []drawnOption) string {
	stop := 0
	for i, o := range options {
		if o.chosen {
			stop = i
		}
	}
	want := `<div class="fuaran-segmented-horizontal" id="f" role="radiogroup" aria-orientation="horizontal" data-fuaran-field="f">`
	for i, o := range options {
		checked, tab := "false", "-1"
		if o.chosen {
			checked = "true"
		}
		if i == stop {
			tab = "0"
		}
		want += `<button class="fuaran-segmented-option" type="button" id="f-opt-` + string(rune('0'+i)) + `" aria-checked="` + checked +
			`" role="radio" tabIndex="` + tab + `">` + o.label + `</button>`
	}
	return want + `</div>`
}

func TestASegmentedChoiceFieldDrawsItsOptions(t *testing.T) {
	for _, c := range choiceCases {
		t.Run(c.name, func(t *testing.T) {
			assertControl(t, choiceKind("SegmentedChoice", c.options, c.value, ""), "", segmentsMarkup(c.want))
		})
	}
}

func TestARequiredSegmentedChoiceSaysSoInItsLabelOnly(t *testing.T) {
	kind := choiceKind("SegmentedChoice", twoOptions, "", `,"orientation":"Horizontal"`)
	assertControl(t, kind, `,"required":true`, segmentsMarkup(choiceCases[0].want))
	mustContain(t, formWith(t, `{"id":"f","kind":`+kind+`,"label":"F","required":true}`), `>F *</label>`)
}

func TestAVerticalSegmentedChoiceDrawsRadios(t *testing.T) {
	assertControl(t, choiceKind("SegmentedChoice", twoOptions, `{"$type":"Static","value":"b"}`, `,"orientation":"Vertical"`), "",
		`<fieldset class="fuaran-segmented-vertical" aria-orientation="vertical" data-fuaran-field="f"><legend class="fuaran-segmented-legend">f</legend>`+
			`<div class="fuaran-segmented-row"><input type="radio" id="f-opt-0" name="f" value="a" /><label for="f-opt-0">Ay</label></div>`+
			`<div class="fuaran-segmented-row"><input type="radio" id="f-opt-1" name="f" value="b" checked="" /><label for="f-opt-1">Bee &lt;b&gt;</label></div></fieldset>`)
}

// An option whose value is the empty text is not chosen by a field that holds nothing.
func TestAnEmptyOptionValueIsNotAChoice(t *testing.T) {
	options := `{"$type":"Static","value":[{"label":"None","value":""}]}`
	none := []drawnOption{{"", "None", false}}
	assertControl(t, choiceKind("Choice", options, "", ""), "", selectMarkup("", ` selected=""`, none))
	assertControl(t, choiceKind("SegmentedChoice", options, "", ""), "", segmentsMarkup(none))
}

// The four other option lists read the same way: the §5 placeholder is no option.
func TestOptionsThatCouldNotCrossTheWireDrawNone(t *testing.T) {
	const opaque = `{"$type":"Static","value":"<opaque>"}`
	for name, kind := range map[string]string{
		"Select":         `{"$type":"Select","label":"L","source":` + opaque + `,"value":{"$type":"State","key":"v"}}`,
		"grouped Select": `{"$type":"Select","groups":[{"label":"G","values":["a"]}],"label":"L","source":` + opaque + `,"value":{"$type":"State","key":"v"}}`,
	} {
		if html := renderHTML(t, mustDecode(t, `{"id":"n","kind":`+kind+`}`), BindingSources{}); strings.Contains(html, "opaque") {
			t.Errorf("%s drew %s", name, html)
		}
	}
	mustNotContain(t, formWith(t, `{"id":"f","kind":{"$type":"Combobox","options":`+opaque+`},"label":"F"}`), "opaque")
	mustNotContain(t, formWith(t, `{"id":"f","kind":{"$type":"Tokens","suggestions":`+opaque+`},"label":"F"}`), "opaque")
}
