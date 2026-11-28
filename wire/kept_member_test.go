package wire

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
)

// The §15.8 keep sites read every declared member: over every node, op and
// lenient fixture in the corpus, the decoder keeps NOTHING. A declared slot a
// decoder forgets to read (a host-only "<closure>" row, an alias) would
// otherwise look undeclared and be written back beside its canonical form,
// which the round-trip legs do not see when the fixture carries no such slot
// at the expected bytes. And no output carries a null (rule 4).

type keptFixture struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Decoder   string `json:"decoder"`
	InputFile string `json:"inputFile"`
}

func decodeRecording(t *testing.T, text string, op bool) (Value, []KeptMember) {
	t.Helper()
	var kept []KeptMember
	var out Value
	var err error
	func() {
		defer recoverDecode(&err)
		checkDocumentBytes(text)
		raw := parseJSON(text)
		checkShape(raw)
		w := newWalkState()
		w.kept = &kept
		if op {
			out = decodeOpValue(w, raw, "$")
		} else {
			out = decodeNodeValue(w, raw, "$")
		}
	}()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out, kept
}

func holdsNullValue(v Value) bool {
	switch t := v.(type) {
	case Null:
		return true
	case Arr:
		for _, x := range t {
			if holdsNullValue(x) {
				return true
			}
		}
	case Obj:
		for _, x := range t.Fields {
			if holdsNullValue(x) {
				return true
			}
		}
	case Node:
		if holdsNullValue(t.Kind) {
			return true
		}
		for _, x := range t.Extras {
			if holdsNullValue(x) {
				return true
			}
		}
	}
	return false
}

func TestTheCorpusFixturesCarryNoKeptMemberAndNoNull(t *testing.T) {
	corpus := corpusroot.ForTest(t)
	raw, err := os.ReadFile(filepath.Join(corpus, "manifest.json"))
	if err != nil {
		t.Fatalf("reading manifest: %v", err)
	}
	var m struct {
		Fixtures []keptFixture `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parsing manifest: %v", err)
	}
	checked := 0
	for _, f := range m.Fixtures {
		if f.Kind != "node-round-trip" && f.Kind != "op-round-trip" && f.Kind != "lenient-accept" {
			continue
		}
		text, err := os.ReadFile(filepath.Join(corpus, filepath.FromSlash(f.InputFile)))
		if err != nil {
			t.Fatalf("reading %s: %v", f.InputFile, err)
		}
		op := f.Kind == "op-round-trip" || f.Decoder == "op"
		v, kept := decodeRecording(t, strings.TrimSuffix(string(text), "\n"), op)
		checked++
		if len(kept) > 0 {
			t.Errorf("%s (%s): a declared member was taken for an undeclared one: %v", f.ID, f.InputFile, kept)
		}
		out, err := encodeValue(v)
		if err != nil {
			t.Fatalf("%s: encode: %v", f.ID, err)
		}
		reparsed, err := ParseCanonical(out)
		if err != nil {
			t.Fatalf("%s: the output does not parse: %v", f.ID, err)
		}
		if holdsNullValue(ValueFromParsed(reparsed)) {
			t.Errorf("%s: the output carries a null: %s", f.ID, out)
		}
	}
	if checked == 0 {
		t.Fatal("no node, op or lenient fixture was checked")
	}
}

func TestKeptMembersNamesEachMemberByItsNodeInDocumentOrder(t *testing.T) {
	n, err := DecodeNode(`{"id":"card","kind":{"$type":"Box","children":[{"id":"h","kind":{"$type":"Heading","level":1,"text":"T","yyy":1}}],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Card","zzz":{"q":[1,{"r":2}]}},"aaa":true}`)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := KeptMembers(n)
	if err != nil {
		t.Fatal(err)
	}
	want := []KeptMember{
		{NodeID: "card", NodePath: "$", Path: "$.aaa"},
		{NodeID: "h", NodePath: "$.kind.children[0]", Path: "$.kind.yyy"},
		{NodeID: "card", NodePath: "$", Path: "$.kind.zzz"},
	}
	if len(kept) != len(want) {
		t.Fatalf("kept = %v, want %v", kept, want)
	}
	for i := range want {
		if kept[i] != want[i] {
			t.Errorf("kept[%d] = %v, want %v", i, kept[i], want[i])
		}
	}
	own := WithoutKept(n, OwnKept(kept))
	if got, _ := EncodeNode(own); got != `{"id":"card","kind":{"$type":"Box","children":[{"id":"h","kind":{"$type":"Heading","level":1,"text":"T","yyy":1}}],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Card"}}` {
		t.Errorf("WithoutKept(OwnKept) kept a member of the node, or dropped one of its child's: %s", got)
	}
	if got, _ := EncodeNode(n); !strings.Contains(got, `"zzz"`) || !strings.Contains(got, `"aaa"`) {
		t.Errorf("WithoutKept changed its argument: %s", got)
	}
}

func TestTheEncoderNeverWritesANullMember(t *testing.T) {
	got, err := encodeValue(Obj{Tag: "Heading", Fields: map[string]Value{"level": Int(2), "text": Str("Hi"), "zzz": Null{}}})
	if err != nil {
		t.Fatal(err)
	}
	if got != `{"$type":"Heading","level":2,"text":"Hi"}` {
		t.Errorf("a Null member was written: %s", got)
	}
	got, err = EncodeNode(Node{ID: "a", Kind: Obj{Tag: "Heading", Fields: map[string]Value{"level": Int(2), "text": Str("Hi")}}, Extras: map[string]Value{"zzz": Null{}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "null") {
		t.Errorf("a Null envelope member was written: %s", got)
	}
}
