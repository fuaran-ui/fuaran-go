package validator

import (
	"fmt"
	"strings"
	"testing"
)

const bareChart = `"kind":"Line","viewportStateKey":"win","xField":"day","yFields":["orders"]`

func moving(label, moves, key, rest string) string {
	return fmt.Sprintf(`{"label":%q,"moves":%s,"stateKey":%q%s}`, label, moves, key, rest)
}

func lineAt(value, least, most string) string {
	return fmt.Sprintf(`{"$type":"ReferenceLine","max":%s,"min":%s,"value":%s}`, most, least, value)
}

func pointAt(series, x string) string {
	return fmt.Sprintf(`{"$type":"Point","max":60,"min":0,"series":%q,"x":%q}`, series, x)
}

func markerAt(at, least, most string) string {
	return fmt.Sprintf(`{"$type":"EventMarker","at":%q,"max":%q,"min":%q}`, at, most, least)
}

func messagesOf(t *testing.T, json, code string) []string {
	t.Helper()
	var out []string
	for _, f := range ValidateNode(mustDecode(t, json)) {
		if f.Code == code {
			if f.Severity != SeverityError {
				t.Errorf("%s is a %s", code, f.Severity)
			}
			out = append(out, f.Message)
		}
	}
	return out
}

func TestFUARAN217NamesWhatAHandleLacks(t *testing.T) {
	target := moving("Target", lineAt("25", "0", "60"), "target", "")
	monday := func(key string) string { return moving("Monday", pointAt("orders", "Mon"), key, "") }
	january := markerAt("2026-01-15", "2026-01-01", "2026-02-01")
	onX := moving("X", `{"$type":"ReferenceLineX","max":1,"min":0,"value":0.5}`, "x", "")
	of := func(kind string) string { return strings.Replace(bareChart, "Line", kind, 1) }
	histogram := `"binEndField":"to","kind":"Histogram","xField":"from","yFields":["people"]`
	stated := func(series string) string {
		return `"kind":"Bar","series":[` + series + `],"xField":"day","yFields":[]`
	}
	chart := func(members, handles string) string {
		return fmt.Sprintf(`{"id":"c","kind":{"$type":"Chart",%s,"handles":[%s],"source":{"$type":"Static","value":[]}}}`, members, handles)
	}
	for _, tc := range []struct{ words, members, handles string }{
		{"nothing to move on a pie", of("Pie"), target},
		{"nothing to move on a donut", of("Donut"), target},
		{"nothing to move on a heatmap", of("Heatmap"), target},
		{"in every panel", bareChart + `,"facetField":"region"`, target},
		{"no series", bareChart, moving("P", pointAt("away", "Mon"), "p", "")},
		{"no series", stated(`{"field":"other"}`), monday("m")},
		{"histogram", histogram, moving("P", pointAt("people", "0"), "p", "")},
		{"numeric x axis", bareChart, onX},
		{"dates or instants", bareChart, moving("M", january, "m", "")},
		{"dates or instants", of("Bar") + `,"orientation":"Horizontal","xScale":"Temporal"`, moving("M", january, "m", "")},
		{"part of a stack", of("Bar") + `,"stacked":true`, monday("m")},
		{"part of a stack", of("Area") + `,"stacked":true`, monday("m")},
		{"part of a stack", stated(`{"field":"orders","stackGroup":"g"}`), monday("m")},
		{"in order", bareChart, moving("T", lineAt("25", "60", "0"), "t", "")},
		{"in order", bareChart, moving("T", lineAt("5", "5", "5"), "t", "")},
		// The two ends are one day on this axis, whatever the hour.
		{"in order", bareChart + `,"xScale":"Temporal"`, moving("M", markerAt("2026-01-15", "2026-01-15", "2026-01-15T09:00"), "m", "")},
		{"rests outside", bareChart, moving("T", lineAt("90", "0", "60"), "t", "")},
		{"logarithmic", bareChart + `,"yScale":{"$type":"Log10"}`, target},
		{"logarithmic", stated(`{"field":"left"},{"axis":"Secondary","field":"orders"}`) + `,"y2Scale":{"$type":"Log10"}`, monday("m")},
		{"above zero", bareChart, moving("T", lineAt("25", "0", "60"), "t", `,"step":0`)},
		{"whole number of days", bareChart + `,"xScale":"Temporal"`, moving("M", january, "m", `,"step":0.5`)},
		{"empty stateKey", bareChart, monday(" ")},
		{"'host.t'", bareChart, monday("host.t")},
		{"stretch of its x axis", bareChart, monday("win")},
		{"handles[0] does", bareChart, target + "," + monday("target")},
		{"handles[0] moves", bareChart, monday("m") + "," + monday("again")},
		{"empty label", bareChart, moving(" ", lineAt("25", "0", "60"), "t", "")},
	} {
		got := messagesOf(t, chart(tc.members, tc.handles), "FUARAN217")
		if len(got) != 1 || !strings.Contains(got[0], tc.words) || !strings.HasPrefix(got[0], "chart 'c' handles[") {
			t.Errorf("%s: got %q", tc.words, got)
		}
	}
	for _, tc := range []struct{ members, handles string }{
		{bareChart, target + "," + monday("m")},
		{bareChart + `,"xScale":"Temporal"`, moving("M", january, "m", `,"step":7`)},
		{bareChart + `,"xScale":"Instant"`, moving("M", markerAt("2026-01-15T09:00Z", "2026-01-15", "2026-01-15T10:30:00.5+01:00"), "m", "")},
		{of("Scatter"), onX},
		{histogram, onX},
		// A line is never part of a stack, whatever the chart says.
		{bareChart + `,"stacked":true`, monday("m")},
		{stated(`{"field":"orders","kind":"Line"}`) + `,"stacked":true`, monday("m")},
	} {
		if got := messagesOf(t, chart(tc.members, tc.handles), "FUARAN217"); len(got) != 0 {
			t.Errorf("%s: got %q", tc.handles, got)
		}
	}
}

func TestFUARAN216AScaleWithNoWayBack(t *testing.T) {
	const said = "drawing 'd' handles[0] ('h') yScale cannot be turned back into a value: "
	const noWayBack = said + "it needs two different values, each of which it can place, at two different places (Phase 3129)"
	drawing := func(kind, places, values, bounds string) string {
		return fmt.Sprintf(`{"id":"d","kind":{"$type":"Drawing","handles":[{"id":"h","label":"H"%s,"yScale":{"kind":%s,%s,%s},"yStateKey":"h"}],"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`,
			bounds, kind, places, values)
	}
	places, values := `"placeFrom":90,"placeTo":10`, `"valueFrom":0,"valueTo":5`
	for _, tc := range []struct{ kind, places, values string }{
		{`{"$type":"Linear"}`, `"placeFrom":10,"placeTo":10`, values},
		{`{"$type":"Linear"}`, places, `"valueFrom":5,"valueTo":5`},
		{`{"$type":"Log10"}`, places, values},
		{`{"$type":"SymLog","linearThreshold":0}`, places, values},
	} {
		if got := messagesOf(t, drawing(tc.kind, tc.places, tc.values, ""), "FUARAN216"); len(got) != 1 || got[0] != noWayBack {
			t.Errorf("%s: got %q", tc.kind, got)
		}
	}
	decades := func(least string) []string {
		return messagesOf(t, drawing(`{"$type":"Log10"}`, places, `"valueFrom":1,"valueTo":1000`, `,"yBounds":{"max":10,"min":`+least+`}`), "FUARAN216")
	}
	if got := decades("1"); len(got) != 0 {
		t.Errorf("a scale of decades: got %q", got)
	}
	if got := decades("0"); len(got) != 1 || got[0] != said+"it has no place for the lower of its yBounds (Phase 3129)" {
		t.Errorf("a bound with no place: got %q", got)
	}
}
