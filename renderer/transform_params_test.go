package renderer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The transform-params leg (WIRE_FORMAT.md 3.3, Phase 3255): what one param of a
// Transform or an Expr takes from its source under a `field`. Each vector's input
// is decoded, the binding at its grid's `source` or its metric's `value` is
// evaluated over the vector's store with nothing seeded, and the rows left, the
// number or the error's words are compared. It stands here rather than among the
// conformance tests because a render turns the error into an empty grid.

type transformParamsVector struct {
	ID       string                     `json:"id"`
	Input    string                     `json:"input"`
	State    map[string]json.RawMessage `json:"state"`
	Filters  map[string]json.RawMessage `json:"filters"`
	Expected struct {
		Days  []string `json:"days"`
		Value *float64 `json:"value"`
		Error string   `json:"error"`
	} `json:"expected"`
}

func TestTransformParamsCorpus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(corpusroot.ForTest(t), "transform-params", "transform-params-vectors.json"))
	if err != nil {
		t.Fatalf("reading the transform-params family: %v", err)
	}
	var file struct {
		Vectors []transformParamsVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parsing the transform-params family: %v", err)
	}
	if len(file.Vectors) == 0 {
		t.Fatal("the transform-params family holds no vectors")
	}
	for _, v := range file.Vectors {
		t.Run(v.ID, func(t *testing.T) { checkTransformParams(t, v) })
	}
}

func checkTransformParams(t *testing.T, v transformParamsVector) {
	node, err := wire.DecodeNode(v.Input)
	if err != nil {
		t.Fatalf("decoding the input: %v", err)
	}
	if out, err := wire.EncodeNode(node); err != nil || out != v.Input {
		t.Fatalf("encoded back as %s (%v)", out, err)
	}
	values := map[string]wire.Value{}
	for _, store := range []map[string]json.RawMessage{v.State, v.Filters} {
		for key, held := range store {
			parsed, err := wire.ParseCanonical(string(held))
			if err != nil {
				t.Fatalf("parsing %s: %v", key, err)
			}
			values[key] = wire.ValueFromParsed(parsed)
		}
	}
	binding, ok := node.Kind.Fields["source"].(wire.Obj)
	if !ok {
		binding, _ = exprBinding(node.Kind.Fields["value"])
	}
	table, err := evalTransformFrame(binding, Sources(values))
	switch {
	case v.Expected.Error != "":
		if err == nil || !strings.Contains(err.Error(), v.Expected.Error) {
			t.Fatalf("answered %v, the vector's error holds %q", err, v.Expected.Error)
		}
	case err != nil:
		t.Fatalf("errored: %v", err)
	case v.Expected.Value != nil:
		cell, err := wire.EncodeValue(tableToRows(table).(wire.Arr)[0].(wire.Obj).Fields["__value"])
		if want := strconv.FormatFloat(*v.Expected.Value, 'g', -1, 64); err != nil || cell != want {
			t.Fatalf("is %s (%v), the vector says %s", cell, err, want)
		}
	default:
		days := []string{}
		for _, row := range tableToRows(table).(wire.Arr) {
			day, _ := row.(wire.Obj).Fields["day"].(wire.Str)
			days = append(days, string(day))
		}
		if strings.Join(days, " ") != strings.Join(v.Expected.Days, " ") {
			t.Fatalf("left %v, the vector leaves %v", days, v.Expected.Days)
		}
	}
}
