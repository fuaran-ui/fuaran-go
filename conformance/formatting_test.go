package conformance

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The formatting leg (WIRE_FORMAT 27.8.2, Phase 1941): the text a figure shows
// for a number under a CellFormat. Each vector is drawn in every place a figure
// draws, as a document through this host's decoder, and its text read back.

type formattingVector struct {
	ID           string          `json:"id"`
	Value        json.RawMessage `json:"value"`
	Format       json.RawMessage `json:"format"`
	ExpectedText string          `json:"expectedText"`
}

// formattingPlaces is each place a figure draws: a document over a vector's value
// and format, and where its text stands in the markup.
var formattingPlaces = []struct {
	name     string
	document func(value, format string) string
	text     *regexp.Regexp
}{
	{"Metric value", func(v, f string) string {
		return `{"id":"n","kind":{"$type":"Metric","label":"L","value":{"$type":"Static","value":` + v + `},"format":` + f + `}}`
	}, regexp.MustCompile(`<div class="fuaran-metric-value">([^<]*)</div>`)},
	{"Metric trend", func(v, f string) string {
		return `{"id":"n","kind":{"$type":"Metric","label":"L","value":{"$type":"Static","value":1},"trend":{"$type":"Static","value":` + v + `},"trendFormat":` + f + `}}`
	}, regexp.MustCompile(`<div class="fuaran-metric-trend[^"]*"><span[^>]*>[^<]*</span>([^<]*)</div>`)},
	{"Metric comparison", func(v, f string) string {
		return `{"id":"n","kind":{"$type":"Metric","label":"L","value":{"$type":"Static","value":1},"comparisons":[{"label":"vs","polarity":"HigherIsBetter","value":{"$type":"Static","value":` + v + `},"format":` + f + `}]}}`
	}, regexp.MustCompile(`<div class="fuaran-metric-trend[^"]*"><span[^>]*>[^<]*</span>([^<]*) vs</div>`)},
	{"LabelValueRow value", func(v, f string) string {
		return `{"id":"n","kind":{"$type":"LabelValueRow","label":"L","value":{"$type":"Static","value":` + v + `},"format":` + f + `}}`
	}, regexp.MustCompile(`<span class="fuaran-label-value-row-value">([^<]*)</span>`)},
	{"grid cell", func(v, f string) string {
		return `{"id":"n","kind":{"$type":"DataGrid","columns":[{"field":"x","format":` + f + `,"kind":{"$type":"Text"},"label":"X"}],"source":{"$type":"Transform","pipeline":[],"source":{"columns":{"x":{"validity":[true],"values":[` + v + `]}},"schema":[{"name":"x","type":"float"}]}}}}`
	}, regexp.MustCompile(`<td class="fuaran-grid-cell"><span>([^<]*)</span></td>`)},
}

func TestFormattingCorpus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(corpusroot.ForTest(t), "formatting", "manifest.json"))
	if err != nil {
		t.Fatalf("reading the formatting family: %v", err)
	}
	var family struct {
		Vectors []formattingVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &family); err != nil {
		t.Fatalf("parsing the formatting family: %v", err)
	}
	if len(family.Vectors) == 0 {
		t.Fatal("the formatting family holds no vectors")
	}
	for _, v := range family.Vectors {
		t.Run(v.ID, func(t *testing.T) {
			for _, place := range formattingPlaces {
				node, err := wire.DecodeNode(place.document(string(v.Value), string(v.Format)))
				if err != nil {
					t.Fatalf("%s: decoding: %v", place.name, err)
				}
				markup, err := renderer.RenderHTML(node, renderer.BindingSources{})
				if err != nil {
					t.Fatalf("%s: rendering: %v", place.name, err)
				}
				found := place.text.FindStringSubmatch(markup)
				if found == nil {
					t.Fatalf("%s: no figure in %s", place.name, markup)
				}
				if got := html.UnescapeString(found[1]); got != v.ExpectedText {
					t.Errorf("%s of %s under %s = %q, want %q", place.name, v.Value, v.Format, got, v.ExpectedText)
				}
			}
		})
	}
}
