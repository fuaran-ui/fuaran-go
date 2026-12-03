package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The default-resolution leg (WIRE_FORMAT.md 24.9, Phase 2945): a State default
// its typed scalar slot cannot read declares nothing, so it seeds no state.
// Each vector's input is decoded, the seeding pass runs over the whole tree,
// and the seeded map must equal the vector's, key for key, each value by its
// canonical bytes.

type defaultResolutionVector struct {
	ID    string                     `json:"id"`
	Input string                     `json:"input"`
	Seeds map[string]json.RawMessage `json:"seeds"`
}

func canonicalOf(t *testing.T, id, raw string) string {
	t.Helper()
	v, err := wire.ParseCanonical(raw)
	if err != nil {
		t.Fatalf("%s: parsing an expected seed %s: %v", id, raw, err)
	}
	out, err := wire.EncodeValue(wire.ValueFromParsed(v))
	if err != nil {
		t.Fatalf("%s: encoding an expected seed %s: %v", id, raw, err)
	}
	return out
}

func TestDefaultResolutionCorpus(t *testing.T) {
	corpus := corpusroot.ForTest(t)
	raw, err := os.ReadFile(filepath.Join(corpus, "default-resolution", "default-resolution-vectors.json"))
	if err != nil {
		t.Fatalf("reading the default-resolution family: %v", err)
	}
	var file struct {
		Seeds []defaultResolutionVector `json:"seeds"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parsing the default-resolution family: %v", err)
	}
	if len(file.Seeds) == 0 {
		t.Fatal("the default-resolution family holds no vectors")
	}
	for _, v := range file.Seeds {
		t.Run(v.ID, func(t *testing.T) {
			node, err := wire.DecodeNode(v.Input)
			if err != nil {
				t.Fatalf("decoding the input: %v", err)
			}
			got := map[string]string{}
			for key, value := range renderer.CollectStateSeeds(node) {
				enc, err := wire.EncodeValue(value)
				if err != nil {
					t.Fatalf("encoding the seed of %s: %v", key, err)
				}
				got[key] = enc
			}
			want := map[string]string{}
			for key, value := range v.Seeds {
				want[key] = canonicalOf(t, v.ID, string(value))
			}
			keys := map[string]bool{}
			for k := range got {
				keys[k] = true
			}
			for k := range want {
				keys[k] = true
			}
			names := make([]string, 0, len(keys))
			for k := range keys {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				g, gok := got[k]
				w, wok := want[k]
				switch {
				case !wok:
					t.Errorf("seeded %s = %s, the vector seeds no such key", k, g)
				case !gok:
					t.Errorf("seeded no %s, the vector seeds %s", k, w)
				case g != w:
					t.Errorf("seeded %s = %s, the vector seeds %s", k, g, w)
				}
			}
		})
	}
}
