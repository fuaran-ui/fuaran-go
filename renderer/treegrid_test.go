package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/validator"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestTreeGridCorpusRoundTripAndStaticExpandedSSR(t *testing.T) {
	corpus := findGridWindowCorpus(t)
	if corpus == "" {
		t.Skip("no wire-format-fixtures corpus found")
	}
	rawBytes, err := os.ReadFile(filepath.Join(corpus, "nodes", "datagrid-treegrid-1.json"))
	if err != nil {
		t.Fatalf("read datagrid-treegrid-1.json: %v", err)
	}
	raw := strings.TrimSpace(string(rawBytes))
	node, err := wire.DecodeNode(raw)
	if err != nil {
		t.Fatalf("DecodeNode failed: %v", err)
	}
	reencoded, err := wire.EncodeNode(node)
	if err != nil {
		t.Fatalf("EncodeNode failed: %v", err)
	}
	if reencoded != raw {
		t.Fatalf("round-trip mismatch:\ngot:  %s\nwant: %s", reencoded, raw)
	}

	htmlUnseeded, err := RenderHTML(node, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML unseeded: %v", err)
	}
	if !strings.Contains(htmlUnseeded, `role="treegrid"`) {
		t.Fatalf("expected role=treegrid in %s", htmlUnseeded)
	}
	if got := strings.Count(htmlUnseeded, `role="row"`); got != 6 {
		t.Fatalf("expected 6 visible rows in static-expanded floor, got %d", got)
	}
	if !strings.Contains(htmlUnseeded, `aria-level="1" aria-expanded="true" tabindex="0"`) {
		t.Fatalf("expected level-1 expanded parent row in %s", htmlUnseeded)
	}
	if !strings.Contains(htmlUnseeded, `aria-level="3"><td class="fuaran-grid-cell fuaran-grid-cell-tree-lead"><span class="fuaran-grid-tree-spacer"`) {
		t.Fatalf("expected level-3 leaf row with spacer in %s", htmlUnseeded)
	}
	if got := strings.Count(htmlUnseeded, "aria-label=\"Collapse row\">\u25BE</button>"); got != 2 {
		t.Fatalf("expected 2 expanded chevrons, got %d", got)
	}

	// Collapse Engineering (`eng` omitted from open set) -> Platform Infrastructure hidden
	htmlCollapsed, err := RenderHTML(node, BindingSources{
		Values: map[string]wire.Value{
			"accounts-expanded": wire.Arr{wire.Str("opex")},
		},
	})
	if err != nil {
		t.Fatalf("RenderHTML collapsed: %v", err)
	}
	if got := strings.Count(htmlCollapsed, `role="row"`); got != 5 {
		t.Fatalf("expected 5 visible rows when eng collapsed, got %d", got)
	}
	if strings.Contains(htmlCollapsed, "Platform Infrastructure") {
		t.Fatalf("expected Platform Infrastructure hidden when parent eng collapsed")
	}
	if !strings.Contains(htmlCollapsed, `aria-level="2" aria-expanded="false" tabindex="0"`) {
		t.Fatalf("expected collapsed parent eng aria-expanded=false in %s", htmlCollapsed)
	}
	if got := strings.Count(htmlCollapsed, "aria-label=\"Expand row\">\u25B8</button>"); got != 1 {
		t.Fatalf("expected 1 collapsed chevron, got %d", got)
	}
}

func TestTreeGridCycleSafetyAndFUARAN226(t *testing.T) {
	const cyclicWire = `{"id":"tg-c","kind":{"$type":"DataGrid","columns":[{"field":"name","kind":{"$type":"Text"},"label":"Account"}],"parentKeyField":"parentId","rowKeyField":"id","source":{"$type":"State","defaultValue":[{"id":"s","name":"Self","parentId":"s"},{"id":"a","name":"A","parentId":"b"},{"id":"b","name":"B","parentId":"a"},{"id":"c","name":"ChildOfB","parentId":"b"}],"key":"rows"}}}`
	node, err := wire.DecodeNode(cyclicWire)
	if err != nil {
		t.Fatalf("DecodeNode cyclic: %v", err)
	}
	html, err := RenderHTML(node, BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML cyclic: %v", err)
	}
	if got := strings.Count(html, `role="row"`); got != 4 {
		t.Fatalf("expected 4 rows after cycle-safe flattening, got %d", got)
	}
	if !strings.Contains(html, "ChildOfB") {
		t.Fatalf("expected ChildOfB preserved")
	}
	if strings.Contains(html, "fuaran-grid-tree-toggle") {
		t.Fatalf("expected no toggle button when expandedStateKey omitted")
	}

	// Programmatically constructed invalid DataGrid triggers FUARAN226
	bad := wire.Node{
		ID: "bad-tg",
		Kind: wire.Obj{
			Tag: "DataGrid",
			Fields: map[string]wire.Value{
				"columns":          wire.Arr{},
				"source":           wire.Obj{Tag: "Static", Fields: map[string]wire.Value{"value": wire.Arr{}}},
				"rowKeyField":      wire.Str("id"),
				"parentKeyField":   wire.Str("id"),
				"expandedStateKey": wire.Str("host.secret"),
			},
		},
	}
	findings := validator.ValidateNode(bad)
	if len(findings) != 2 || findings[0].Code != "FUARAN226" || findings[1].Code != "FUARAN226" {
		t.Fatalf("expected two FUARAN226 findings, got %+v", findings)
	}
}
