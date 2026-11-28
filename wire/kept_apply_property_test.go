package wire_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The D45 apply rules as a property (WIRE_FORMAT §15.8, Phase 2882): every
// corpus op fixture applied to every corpus node fixture, with an undeclared
// member seeded into every object of the tree.
//
//   - Keeping never changes what an op does: the op applies to the seeded tree
//     exactly when it applies to the unseeded one, and the declared content of
//     the result is the unseeded result (strip∘apply == apply∘strip).
//   - No op writes or invents a kept member: every kept member of the result was
//     one of the tree's (an op that writes a declared member drops the ones under
//     it; nothing adds one).

// seedEveryObject adds "zzz":7 to every JSON object of a parsed document but a
// Print action. In a
// rule-12 payload position the key is the payload's own content, not a kept
// member; the decoder decides which, and the property is stated over its answer.
func seedEveryObject(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t)+1)
		for k, x := range t {
			out[k] = seedEveryObject(x)
		}
		// The Print arm refuses any member beside $type: an enumerated refusal
		// (§15.8), so it is the one object left unseeded.
		if _, taken := out["zzz"]; !taken && t["$type"] != "Print" {
			out["zzz"] = json.Number("7")
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = seedEveryObject(x)
		}
		return out
	}
	return v
}

type keptKey struct{ node, path string }

func keptSet(t *testing.T, n wire.Node) map[keptKey]bool {
	t.Helper()
	kept, err := wire.KeptMembers(n)
	if err != nil {
		t.Fatalf("KeptMembers: %v", err)
	}
	set := make(map[keptKey]bool, len(kept))
	for _, m := range kept {
		set[keptKey{m.NodeID, m.Path}] = true
	}
	return set
}

func withoutAllKept(t *testing.T, n wire.Node) wire.Node {
	t.Helper()
	kept, err := wire.KeptMembers(n)
	if err != nil {
		t.Fatalf("KeptMembers: %v", err)
	}
	return wire.WithoutKept(n, kept)
}

func encodeOrFail(t *testing.T, n wire.Node) string {
	t.Helper()
	s, err := wire.EncodeNode(n)
	if err != nil {
		t.Fatalf("EncodeNode: %v", err)
	}
	return s
}

func TestApplyKeepsAndDropsKeptMembersByTheObjectLocalRule(t *testing.T) {
	corpus := corpusroot.ForTest(t)
	raw, err := os.ReadFile(filepath.Join(corpus, "manifest.json"))
	if err != nil {
		t.Fatalf("reading manifest: %v", err)
	}
	var m struct {
		Fixtures []struct {
			Kind      string `json:"kind"`
			InputFile string `json:"inputFile"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parsing manifest: %v", err)
	}
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(corpus, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading %s: %v", rel, err)
		}
		return strings.TrimSuffix(string(b), "\n")
	}
	var trees []string
	var opsList []wire.Obj
	for _, f := range m.Fixtures {
		switch f.Kind {
		case "node-round-trip":
			trees = append(trees, f.InputFile)
		case "op-round-trip":
			op, err := wire.DecodeOp(read(f.InputFile))
			if err != nil {
				t.Fatalf("decoding %s: %v", f.InputFile, err)
			}
			opsList = append(opsList, op)
		}
	}
	applied, seededObjects := 0, 0
	var skipped []string
	for _, file := range trees {
		text := read(file)
		parsed, err := wire.ParseCanonical(text)
		if err != nil {
			t.Fatalf("parsing %s: %v", file, err)
		}
		seededText, err := json.Marshal(seedEveryObject(parsed))
		if err != nil {
			t.Fatalf("seeding %s: %v", file, err)
		}
		seeded, err := wire.DecodeNode(string(seededText))
		if err != nil {
			// A seed inside an open-keyed map (FragmentRef args, a tone map) is an
			// entry of that map, not a member, and the map's value type may refuse
			// it; such a tree is skipped, named, and bounded below.
			if !strings.HasSuffix(err.(*wire.DecodeError).Path, ".zzz") {
				t.Fatalf("%s: a seeded member changed what decodes: %v", file, err)
			}
			skipped = append(skipped, file)
			continue
		}
		plain := withoutAllKept(t, seeded)
		before := keptSet(t, seeded)
		seededObjects += len(before)
		for _, op := range opsList {
			gotSeeded, errSeeded := ops.Apply(op, seeded)
			gotPlain, errPlain := ops.Apply(op, plain)
			if (errSeeded == nil) != (errPlain == nil) {
				t.Errorf("%s + %s: applies %v seeded but %v unseeded", file, op.Tag, errSeeded, errPlain)
				continue
			}
			if errSeeded != nil {
				continue
			}
			applied++
			stripped := withoutAllKept(t, gotSeeded)
			if a, b := encodeOrFail(t, stripped), encodeOrFail(t, gotPlain); a != b {
				t.Errorf("%s + %s: keeping changed the declared outcome\n seeded %s\n plain  %s", file, op.Tag, a, b)
			}
			for k := range keptSet(t, gotSeeded) {
				if !before[k] {
					t.Errorf("%s + %s: the result carries a kept member the tree did not: %v", file, op.Tag, k)
				}
			}
		}
	}
	if applied == 0 || seededObjects == 0 {
		t.Fatalf("the property ran over nothing: %d applications, %d kept members seeded", applied, seededObjects)
	}
	if len(skipped)*10 > len(trees) {
		t.Fatalf("%d of %d trees refused their seeds: %v", len(skipped), len(trees), skipped)
	}
	t.Logf("%d successful applications over trees carrying %d kept members; %d trees skipped (a seed in a map): %v",
		applied, seededObjects, len(skipped), skipped)
}
