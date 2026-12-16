package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Phase 3206 - the reference stylesheet's narrow-screen rules cannot read a
// grid's template, so a grid states beside fuaran-layout-grid whether its
// template was declared or comes from a count of one, and a masonry of one says
// so: the same classes every host emits, on headed and unheaded boxes alike.
func TestPhase3206NarrowScreenFact(t *testing.T) {
	facts := []string{"fuaran-layout-grid-declared", "fuaran-layout-grid-single", "fuaran-layout-masonry-single"}
	cases := []struct {
		name    string
		layout  string
		heading string
		want    string
	}{
		{"a declared template", `{"$type":"Grid","cols":3,"templateColumns":"200px 1fr 200px"}`, "", `class="fuaran-box-group fuaran-layout-grid fuaran-layout-grid-declared"`},
		{"a declared template, headed", `{"$type":"Grid","cols":3,"templateColumns":"repeat(auto-fit, minmax(150px, 1fr))"}`, "H", `class="fuaran-card-body fuaran-layout-grid fuaran-layout-grid-declared"`},
		{"a refused template is still declared", `{"$type":"Grid","cols":2,"templateColumns":"1fr;background:url(https://collector.example/x)"}`, "", `class="fuaran-box-group fuaran-layout-grid fuaran-layout-grid-declared"`},
		{"a count of one", `{"$type":"Grid","cols":1}`, "", `class="fuaran-box-group fuaran-layout-grid fuaran-layout-grid-single"`},
		{"a masonry of one", `{"$type":"Masonry","cols":1}`, "", `class="fuaran-box-group fuaran-layout-masonry fuaran-layout-masonry-single"`},
		{"a count of two", `{"$type":"Grid","cols":2}`, "", ""},
		{"a count of three", `{"$type":"Grid","cols":3}`, "", ""},
		{"a masonry of three", `{"$type":"Masonry","cols":3}`, "", ""},
	}
	for _, tc := range cases {
		heading := ""
		if tc.heading != "" {
			heading = `,"heading":"` + tc.heading + `"`
		}
		raw := `{"id":"b","kind":{"$type":"Box","children":[{"id":"c","kind":{"$type":"Markdown","text":"cell"}}],"layout":` + tc.layout + heading + `,"role":"Group"}}`
		node, err := wire.DecodeNode(raw)
		if err != nil {
			t.Fatalf("%s: decode failed: %v", tc.name, err)
		}
		html, err := RenderHTML(node, BindingSources{})
		if err != nil {
			t.Fatalf("%s: render failed: %v", tc.name, err)
		}
		found := 0
		for _, f := range facts {
			if strings.Contains(html, f) {
				found++
			}
		}
		if tc.want == "" {
			if found != 0 {
				t.Fatalf("%s: a count above one states no fact:\n%s", tc.name, html)
			}
			continue
		}
		if !strings.Contains(html, tc.want) || found != 1 {
			t.Fatalf("%s: want %s and one fact:\n%s", tc.name, tc.want, html)
		}
	}
}
