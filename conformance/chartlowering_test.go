package conformance

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// notDrawingTrees names the chart-lowering subfamilies whose expected goldens
// are records about a chart (its diagnostics, what a reader's gesture does)
// and not a node, so there is nothing here for a codec to round-trip. The test
// below fails when one of them does hold a node.
var notDrawingTrees = map[string]bool{
	"diagnostics": true,
	"exploration": true,
	"handles":     true,
}

// chartLoweringAtLeast is the fewest goldens a subfamily may hold, so that one
// emptied or moved is a failure and not a quiet pass.
var chartLoweringAtLeast = map[string]int{
	".":              1,
	"derived-series": 6,
	"heatmap":        9,
	"withheld":       13,
}

// TestChartLoweringDrawingsRoundTrip: the chart-lowering goldens are Drawing
// trees this host does not produce (require-pre-lowered posture) but MUST
// round-trip byte-identically — they carry the Phase 642 DrawStyle.markId.
// Every subfamily is read, so a new one is covered when the corpus gains it.
func TestChartLoweringDrawingsRoundTrip(t *testing.T) {
	corpus, _ := loadCorpus(t)
	dir := filepath.Join(corpus, "chart-lowering")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("chart-lowering goldens not found: %v", err)
	}
	ran := map[string]int{}
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".expected.json") {
			return nil
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		family := filepath.ToSlash(filepath.Dir(name))
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// A golden may end with a newline, which is the file's
		// and not the document's.
		golden := strings.TrimRight(string(raw), "\r\n")
		ran[family]++
		t.Run(name, func(t *testing.T) {
			node, err := wire.DecodeNode(golden)
			if notDrawingTrees[family] {
				if err == nil {
					t.Fatalf("%s holds a node: take it out of notDrawingTrees", family)
				}
				return
			}
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			out, err := wire.EncodeNode(node)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if out != golden {
				t.Errorf("not byte-identical: %s", firstDiff(out, golden))
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for family, least := range chartLoweringAtLeast {
		if ran[family] < least {
			t.Errorf("%s: %d expected goldens, want at least %d", family, ran[family], least)
		}
	}
	for family := range notDrawingTrees {
		if ran[family] == 0 {
			t.Errorf("%s: no golden left to leave out: take it out of notDrawingTrees", family)
		}
	}
}
