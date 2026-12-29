package renderer

// Phase 3300 — what a figure shows of the cell it reads and of that cell's field:
// a decimal at its nearest float, and, on a Metric, the field's unit and name
// (WIRE_FORMAT §3.6.27, read site 3). Its number text beyond the corpus's
// `formatting` family is pinned here too.

import (
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

var anyTag = regexp.MustCompile(`(<[^>]*>)+`)

// shownText is a node's visible text, one `|` for each run of markup.
func shownText(t *testing.T, kind string, sources BindingSources) string {
	t.Helper()
	node, err := wire.DecodeNode(`{"id":"n","kind":` + kind + `}`)
	if err != nil {
		t.Fatalf("decoding %s: %v", kind, err)
	}
	markup, err := RenderHTML(node, sources)
	if err != nil {
		t.Fatalf("rendering %s: %v", kind, err)
	}
	return html.UnescapeString(strings.Trim(anyTag.ReplaceAllString(markup, "|"), "|\n"))
}

// oneField is a Transform over one column `x` holding the given cells; meta is the
// rest of its schema entry.
func oneField(columnType, cells, meta, pipeline string) string {
	validity := strings.TrimSuffix(strings.Repeat("true,", strings.Count(cells, ",")+1), ",")
	if cells == "" {
		validity = ""
	}
	return `{"$type":"Transform","pipeline":[` + pipeline + `],"source":{"columns":{"x":{"validity":[` + validity + `],"values":[` + cells + `]}},"schema":[{"name":"x","type":"` + columnType + `"` + meta + `}]}}`
}

func metricKind(label, value, rest string) string {
	return `{"$type":"Metric","label":"` + label + `","value":` + value + rest + `}`
}

const (
	one      = `{"$type":"Static","value":1}`
	km       = `,"unit":"km"`
	labelled = `,"label":"Payload mass"`
	countAll = `{"$type":"groupBy","aggs":[{"fn":"count","name":"x","of":"x"}],"keys":[]}`
)

func TestFigureOfABoundField(t *testing.T) {
	decimal := oneField("decimal", `"12.50"`, km, "")
	format := func(f string) string { return `,"format":` + f }
	for _, c := range []struct{ name, kind, want string }{
		{"decimal metric", metricKind("L", oneField("decimal", `"12.50"`, "", ""), ""), "L|12.5"},
		{"decimal row, no unit", `{"$type":"LabelValueRow","label":"L","value":` + decimal + `}`, "L|12.5"},
		{"decimal trend, no unit", metricKind("L", one, `,"trend":`+decimal), "L|1|▲|12.5"},
		{"decimal comparison, no unit", metricKind("L", one, `,"comparisons":[{"label":"vs","polarity":"HigherIsBetter","value":`+decimal+`,"format":{"$type":"None"}}]`), "L|1|▲|12.5 vs"},
		{"decimal expression", metricKind("L", `{"$type":"Expr","expr":{"$type":"lit","cell":{"$type":"Decimal","value":"12.50"}}}`, ""), "L|12.5"},
		{"decimal at its nearest float", metricKind("L", oneField("decimal", `"0.1234567890123456789"`, "", ""), ""), "L|0.12345678901234568"},
		{"decimal past the float range", metricKind("L", oneField("decimal", `"1`+strings.Repeat("0", 400)+`"`, km, ""), ""), "L|—"},

		{"unit under no format", metricKind("L", oneField("float", "1.5", km, ""), ""), "L|1.5 km"},
		{"unit under None", metricKind("L", oneField("float", "1.5", km, ""), format(`{"$type":"None"}`)), "L|1.5 km"},
		{"unit under Number", metricKind("L", oneField("float", "1.5", km, ""), format(`{"$type":"Number","decimals":2}`)), "L|1.50 km"},
		{"unit under SignificantDigits", metricKind("L", oneField("float", "1.25", km, ""), format(`{"$type":"SignificantDigits","digits":2}`)), "L|1.3 km"},
		{"no unit under Percent", metricKind("L", oneField("float", "1.5", km, ""), format(`{"$type":"Percent"}`)), "L|150.0%"},
		{"no unit under Currency", metricKind("L", oneField("float", "1.5", km, ""), format(`{"$type":"Currency","code":"USD"}`)), "L|USD 1.50"},
		{"no unit under Duration", metricKind("L", oneField("float", "90", km, ""), format(`{"$type":"Duration","unit":"Seconds","style":"Compact"}`)), "L|1m 30s"},
		{"no unit under RelativeTime", metricKind("L", oneField("int", "2", km, ""), format(`{"$type":"RelativeTime","unit":"Day"}`)), "L|in 2 days"},
		{"the unit's canonical text", metricKind("L", oneField("float", "1.5", `,"unit":"kg.m/s2"`, ""), ""), "L|1.5 kg.m/s2"},
		{"the dimensionless unit", metricKind("L", oneField("float", "1.5", `,"unit":"1"`, ""), ""), "L|1.5"},
		{"no unit beside the em-dash", metricKind("L", oneField("float", "", km, ""), ""), "L|—"},
		{"no unit of an aggregate that has none", metricKind("L", oneField("int", "", km, countAll), ""), "L|0"},

		{"caption from the label", metricKind("", oneField("float", "1.5", labelled, ""), ""), "Payload mass|1.5"},
		{"caption from the name", metricKind("", oneField("float", "1.5", km, ""), ""), "x|1.5 km"},
		{"caption from the name past an empty label", metricKind("", oneField("float", "1.5", `,"label":"","unit":"km"`, ""), ""), "x|1.5 km"},
		{"caption beside the em-dash", metricKind("", oneField("float", "", labelled, ""), ""), "Payload mass|—"},
		{"no caption from a bare field", metricKind("", oneField("float", "1.5", "", ""), ""), "1.5"},
		{"no caption from the dimensionless unit", metricKind("", oneField("float", "1.5", `,"unit":"1"`, ""), ""), "1.5"},
		{"the author's caption", metricKind("L", oneField("float", "1.5", labelled, ""), ""), "L|1.5"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := shownText(t, c.kind, BindingSources{}); got != c.want {
				t.Errorf("shows %q, want %q", got, c.want)
			}
		})
	}
}

// Past the corpus: a value that is not finite, and a precision outside the range
// toFixed and toPrecision take, which draws at the nearest one they do.
func TestFigureNumberTextAtTheEdges(t *testing.T) {
	number := func(d string) string { return `{"$type":"Number","decimals":` + d + `}` }
	for _, c := range []struct{ name, value, format, want string }{
		{"infinity", `"Infinity"`, `{"$type":"None"}`, "Infinity"},
		{"negative infinity to two places", `"-Infinity"`, number("2"), "-Infinity"},
		{"not a number", `"NaN"`, number("2"), "NaN"},
		{"a percentage past the range", "1e307", `{"$type":"Percent"}`, "Infinity%"},
		{"places below none", "2.5", number("-1"), "3"},
		{"places past a hundred", "2.5", number("2147483647"), "2.5" + strings.Repeat("0", 99)},
		{"digits below one", "2.5", `{"$type":"SignificantDigits","digits":0}`, "3"},
		{"an integer past 2^53, no format", "6.982072185340828e18", `{"$type":"None"}`, "6982072185340828000"},
		{"an integer past 2^53, no declared places", "6.982072185340828e18", `{"$type":"Number"}`, "6982072185340827648"},
		{"the carry of a rounding", "999.96", number("1"), "1000.0"},
		{"under a half to no places", "0.04", number("0"), "0"},
		{"the smallest double", "5e-324", `{"$type":"SignificantDigits","digits":3}`, "5e-324"},
	} {
		t.Run(c.name, func(t *testing.T) {
			kind := metricKind("L", `{"$type":"Static","value":`+c.value+`}`, `,"format":`+c.format)
			if got := shownText(t, kind, BindingSources{}); got != "L|"+c.want {
				if len(got) > 200 {
					got = got[:200] + "…"
				}
				t.Errorf("shows %q, want %q", got, "L|"+c.want)
			}
		})
	}
}

// A grid's declared total is a number slot: a whole decimal is a total, and one
// with a fraction is none, as with a float.
func TestADecimalRowTotal(t *testing.T) {
	rows := wire.Arr{wire.Obj{Fields: map[string]wire.Value{"x": wire.Int(1)}}}
	sources := Sources(map[string]wire.Value{"orders": rows})
	for total, want := range map[string]string{`"12.0"`: "Page 1 of 3", `"12.5"`: "Page 1"} {
		kind := `{"$type":"DataGrid","columns":[{"field":"x","kind":{"$type":"Text"},"label":"X"}],"pageSize":5,"pageStateKey":"p","rowTotal":` +
			oneField("decimal", total, "", "") + `,"source":{"$type":"Query","dependsOn":["p"],"name":"orders"}}`
		if got := shownText(t, kind, sources); !strings.Contains(got, "|"+want+"|") {
			t.Errorf("a total of %s shows %q, want %q", total, got, want)
		}
	}
}

// A plain text slot keeps its own number text, and a decimal there its digits.
func TestATextSlotKeepsItsNumberText(t *testing.T) {
	bound := func(binding string) string {
		return `{"$type":"Markdown","text":{"$type":"Bound","binding":` + binding + `}}`
	}
	format := func(source string) string {
		return `{"$type":"Format","format":{"$type":"Duration","style":"Compact","unit":"Seconds"},"locale":{"$type":"Ambient"},"source":` + source + `}`
	}
	for _, c := range []struct{ name, binding, want string }{
		{"float", oneField("float", "1234567.5", km, ""), "1.2345675e+06"},
		{"decimal", oneField("decimal", `"1234567.50"`, km, ""), "1234567.5"},
		{"formatted float", format(oneField("float", "90", "", "")), "1m 30s"},
		{"formatted decimal", format(oneField("decimal", `"90"`, "", "")), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := shownText(t, bound(c.binding), BindingSources{}); got != c.want {
				t.Errorf("shows %q, want %q", got, c.want)
			}
		})
	}
}
