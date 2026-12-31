package validator

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
)

const (
	boxOf   = `"kind":"BoxPlot","xField":"team","yFields":["a","b","c","d","e"]`
	spanOf  = `"kind":"RangeBar","xField":"task","yFields":["start","end"]`
	datedOf = spanOf + `,"yScale":{"$type":"Temporal"}`
	tileOf  = `"kind":"Treemap","xField":"product","yFields":["sales"]`
	flowOf  = `"kind":"Sankey","xField":"from","yFields":["to","amount"]`
	mapOf   = `"kind":"Choropleth","xField":"ward","yFields":["rate"],"regions":[%s]`
	square  = `[0,0,4,0,4,4,0,4]`
)

func chartOver(members, rows string) string {
	return fmt.Sprintf(`{"id":"c","kind":{"$type":"Chart",%s,"source":{"$type":"Static","value":[%s]}}}`, members, rows)
}

func regionOf(key, rings string) string { return fmt.Sprintf(`{"key":%q,"outline":[%s]}`, key, rings) }

func mapOver(regions ...string) string { return fmt.Sprintf(mapOf, strings.Join(regions, ",")) }

func flowsOf(links ...[2]string) string {
	rows := make([]string, len(links))
	for i, link := range links {
		rows[i] = fmt.Sprintf(`{"from":%q,"to":%q,"amount":1}`, link[0], link[1])
	}
	return strings.Join(rows, ",")
}

func TestFUARAN218NamesWhatCannotBeDrawn(t *testing.T) {
	for _, c := range []struct{ words, members, rows string }{
		{"names 1 value column; a flow has", `"kind":"Sankey","xField":"from","yFields":["to"]`, ""},
		{"names 0 value columns; a tile has", `"kind":"Treemap","xField":"p","yFields":[]`, ""},
		{"not in order", boxOf, `{"team":"A","a":1,"b":3,"c":2,"d":4,"e":5}`},
		{"has 2 boxes for 'A'", boxOf, `{"team":"A","a":1,"b":2,"c":3,"d":4,"e":5},{"team":"A","a":1,"b":2,"c":3,"d":4,"e":5}`},
		{"ends at 2, before it starts at 5", spanOf, `{"task":"A","start":5,"end":2}`},
		{"'soon', which is not a date", datedOf, `{"task":"A","start":"soon","end":"2026-03-01"}`},
		{"drop valueFormat", datedOf + `,"valueFormat":{"$type":"Percent"}`, ""},
		{"negative value -1.5 for 'A'", tileOf, `{"product":"A","sales":-1.5}`},
		{"negative value -1 from 'A' to 'B'", flowOf, `{"from":"A","to":"B","amount":-1}`},
		{"in a circle, 'A' to 'A';", flowOf, flowsOf([2]string{"A", "A"})},
		{"has no regions;", mapOver(), ""},
		{"has a region with no key", mapOver(regionOf("", square)), ""},
		{"region 'A' with no outline", mapOver(regionOf("A", "")), ""},
		{"with an outline of 501 rings", mapOver(regionOf("A", square+strings.Repeat(","+square, 500))), ""},
		{"a ring of 3 numbers", mapOver(regionOf("A", "[0,0,1]")), ""},
		{"a ring of 2 points", mapOver(regionOf("A", "[0,0,1,1]")), ""},
		{"a coordinate that is no finite", mapOver(regionOf("A", "[0,0,1e200,0,1,1]")), ""},
		{"whose outline has no area", mapOver(regionOf("A", "[0,0,1,0,2,0]")), ""},
		{"has 2 regions with the key 'A'", mapOver(regionOf("A", square), regionOf("B", square), regionOf("A", square)), ""},
		{"has 2001 regions", mapOver(strings.Split(strings.Repeat(regionOf("A", square)+"|", 2_001), "|")[:2_001]...), ""},
		{"has outlines of 30001 points", mapOver(regionOf("A", "[0,0"+strings.Repeat(",1,2", 30_000)+"]")), ""},
		{"has 2 rows for the region 'A'", mapOver(regionOf("A", square)), `{"ward":"A","rate":1},{"ward":"A","rate":2}`},
	} {
		found := messagesOf(t, chartOver(c.members, c.rows), "FUARAN218")
		if len(found) != 1 || !strings.Contains(found[0], c.words) {
			t.Errorf("%s: %q", c.words, found)
		}
	}
	for _, clean := range []string{
		chartOver(boxOf, `{"team":"A","a":1,"b":1,"c":1,"d":1,"e":1},{"team":"B"}`),
		chartOver(datedOf, `{"task":"A","start":"2026-03-01","end":"2026-03-01"},{"task":"B","end":""}`),
		chartOver(tileOf, `{"product":"A","sales":0},{"product":"A","sales":2}`),
		// What a withheld row holds is not read.
		chartOver(tileOf+`,"withheldField":"gone"`, `{"product":"A","sales":-1,"gone":true}`),
		// Stated series are another rule's finding, and leave the columns to be any number.
		chartOver(`"kind":"Treemap","xField":"p","yFields":[],"series":[{"field":"sales"}]`, `{"p":"A","sales":2}`),
		chartOver(`"kind":"Bar","xField":"p","yFields":["sales"]`, `{"p":"A","sales":-2}`),
		// A row that names no region is counted by the drawing, however many do.
		chartOver(mapOver(regionOf("A", square)), `{"ward":"B","rate":1},{"ward":"B","rate":1},{"ward":"A","rate":-1}`),
	} {
		if found := messagesOf(t, clean, "FUARAN218"); len(found) != 0 {
			t.Errorf("%s: %q", clean, found)
		}
	}
}

func TestFUARAN218NamesTheSameCircleInAnyOrder(t *testing.T) {
	links := [][2]string{{"X", "B"}, {"B", "C"}, {"C", "D"}, {"D", "B"}, {"D", "Y"}, {"C", "B"}, {"Y", "Z"}}
	for turn := range 40 {
		links = append(links[1:], links[0])
		i, j := turn%7, turn*3%7
		links[i], links[j] = links[j], links[i]
		found := messagesOf(t, chartOver(flowOf, flowsOf(links...)), "FUARAN218")
		if len(found) != 1 || !strings.Contains(found[0], "in a circle, 'B' to 'C' to 'B';") {
			t.Fatalf("%v: %q", links, found)
		}
	}
	// The second name is above the first by code point and below it by UTF-16 code unit,
	// which is how the other hosts compare.
	low, high := "\U0001f600", "\ufb01"
	found := messagesOf(t, chartOver(flowOf, flowsOf([2]string{high, low}, [2]string{low, high})), "FUARAN218")
	if len(found) != 1 || !strings.Contains(found[0], "in a circle, '"+low+"' to '"+high+"'") {
		t.Errorf("%q", found)
	}
}

func TestFUARAN217SaysNoneOfTheFiveHasAnythingToMove(t *testing.T) {
	handle := `,"handles":[` + moving("T", lineAt("5", "0", "10"), "t", "") + "]"
	for kind, members := range map[string]string{
		"box plot": boxOf, "range bar": spanOf, "treemap": tileOf, "flow diagram": flowOf,
		"map":                mapOver(regionOf("A", square)),
		"fan":                `"kind":"Fan","xField":"seg","yFields":["a"],"series2":"b"`,
		"funnel":             `"kind":"NestedFunnel","xField":"s","yFields":["v"],"stages":["A","B"]`,
		"dumbbell":           `"kind":"Dumbbell","xField":"item","yFields":["a"],"series2":"b"`,
		"waterfall":          `"kind":"Waterfall","xField":"step","yFields":["v"]`,
		"slope chart":        `"kind":"Slope","xField":"item","yFields":["p1"],"series2":"p2"`,
		"correspondence map": `"kind":"CorrespondenceMap","xField":"d1","yFields":["d2"],"rowField":"r","columnField":"c"`,
	} {
		found := messagesOf(t, chartOver(members+handle, ""), "FUARAN217")
		if len(found) != 1 || !strings.Contains(found[0], "nothing to move on a "+kind) {
			t.Errorf("%s: %q", kind, found)
		}
	}
}

// Every chart the corpus holds a drawing of: what this validator refuses is what the
// drawing says it was refused for, and it refuses no chart that is drawn.
func TestFUARAN218AgreesWithEveryDrawing(t *testing.T) {
	marksInputs, _ := filepath.Glob(filepath.Join(corpusroot.ForTest(t), "chart-lowering", "marks", "*.input.json"))
	promotedInputs, _ := filepath.Glob(filepath.Join(corpusroot.ForTest(t), "chart-lowering", "promoted", "*.input.json"))
	inputs := append(marksInputs, promotedInputs...)
	if len(inputs) < 110 {
		t.Fatalf("%d cases", len(inputs))
	}
	refused := 0
	for _, path := range inputs {
		read := func(part string) string {
			text, err := os.ReadFile(strings.Replace(path, ".input.", part, 1))
			if err != nil {
				t.Fatal(err)
			}
			return string(text)
		}
		var input struct {
			Data json.RawMessage
			Node struct {
				ID   string
				Kind map[string]json.RawMessage
			}
		}
		if err := json.Unmarshal([]byte(read(".input.")), &input); err != nil {
			t.Fatal(err)
		}
		input.Node.Kind["source"] = json.RawMessage(`{"$type":"Static","value":` + string(input.Data) + `}`)
		kind, err := json.Marshal(input.Node.Kind)
		if err != nil {
			t.Fatal(err)
		}
		found := messagesOf(t, fmt.Sprintf(`{"id":"c","kind":%s}`, kind), "FUARAN218")
		if !strings.Contains(read(".diagnostics."), `"mark-shape"`) {
			if len(found) != 0 {
				t.Errorf("%s: %q", filepath.Base(path), found)
			}
			continue
		}
		refused++
		if len(found) != 1 {
			t.Errorf("%s: %q", filepath.Base(path), found)
			continue
		}
		words, _, _ := strings.Cut(strings.TrimPrefix(found[0], "chart 'c' "), " (Phase ")
		if !strings.Contains(read(".expected."), words) {
			t.Errorf("%s: %q is not what its drawing says", filepath.Base(path), words)
		}
	}
	if refused < 12 {
		t.Errorf("%d refused", refused)
	}
}
