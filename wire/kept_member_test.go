package wire

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	if got, _ := EncodeNode(own); got != `{"id":"card","kind":{"$type":"Box","children":[{"id":"h","kind":{"$type":"Heading","level":1,"text":"T","yyy":1}}],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Section"},"style":{"appearance":"Outline","surface":"Region"}}` {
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

// Phase 2893 — every position of the corpus's node fixtures keeps an undeclared
// member (WIRE_FORMAT §15.8, ruled 2026-11-28 and 2026-11-29). For every object
// of every nodes/ fixture, one undeclared member is placed on it (A: the fixture
// as it stands) and, where the object is not the root, on the object reduced to
// its minimal form (B: {} or its $type alone, the form the encoder omits at a
// default). Each decode either refuses (an enumerated refusal: the Print arm, an
// open map whose entry is ill-typed) or re-encodes with the member exactly once.
// The one exception is the one §15.8 states for this host: the hosted slot, a
// Transform binding and an Expr binding, pipeline stages and expressions
// included, decoded by the column codec that owns them (§3.6.26).

const positionProbe = `"zzProbe":1`

type probeStep struct {
	key   string
	index int
}

func (s probeStep) String() string {
	if s.key != "" {
		return s.key
	}
	return strconv.Itoa(s.index)
}

// probeObjects lists every object of a parsed document by its path, the root first.
func probeObjects(v any, path []probeStep, acc *[][]probeStep) {
	switch t := v.(type) {
	case map[string]any:
		*acc = append(*acc, append([]probeStep(nil), path...))
		for k, child := range t {
			probeObjects(child, append(path, probeStep{key: k}), acc)
		}
	case []any:
		for i, child := range t {
			probeObjects(child, append(path, probeStep{index: i}), acc)
		}
	}
}

func probeParse(t *testing.T, text string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return v
}

func probeAt(v any, path []probeStep) any {
	for _, s := range path {
		if s.key != "" {
			v = v.(map[string]any)[s.key]
		} else {
			v = v.([]any)[s.index]
		}
	}
	return v
}

// probeInHostedSlot reports whether the object at path is, or lies inside, a
// Transform or Expr binding case.
func probeInHostedSlot(doc any, path []probeStep) bool {
	for n := 0; n <= len(path); n++ {
		if o, ok := probeAt(doc, path[:n]).(map[string]any); ok {
			if tag, _ := o["$type"].(string); tag == "Transform" || tag == "Expr" {
				return true
			}
		}
	}
	return false
}

// probeReplacing returns the document text with the object at path replaced by f of it.
func probeReplacing(t *testing.T, text string, path []probeStep, f func(map[string]any) map[string]any) string {
	t.Helper()
	doc := probeParse(t, text)
	if len(path) == 0 {
		doc = f(doc.(map[string]any))
	} else {
		parent := probeAt(doc, path[:len(path)-1])
		last := path[len(path)-1]
		if last.key != "" {
			m := parent.(map[string]any)
			m[last.key] = f(m[last.key].(map[string]any))
		} else {
			a := parent.([]any)
			a[last.index] = f(a[last.index].(map[string]any))
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(out)
}

func probeWith(o map[string]any) map[string]any {
	o["zzProbe"] = json.Number("1")
	return o
}

func probeMinimal(o map[string]any) map[string]any {
	m := map[string]any{}
	if tag, ok := o["$type"]; ok {
		m["$type"] = tag
	}
	return m
}

// probeCount decodes and re-encodes text: -1 when the decode refuses, else the
// number of probe members the re-encoding holds.
func probeCount(text string) int {
	n, err := DecodeNode(text)
	if err != nil {
		return -1
	}
	out, err := EncodeNode(n)
	if err != nil {
		return -1
	}
	return strings.Count(out, positionProbe)
}

// probeDroppedPositions lists every position of every node fixture that does not
// keep its probe member outside the hosted slot, as "fixture variant path".
func probeDroppedPositions(t *testing.T, corpus string) (dropped []string, checked int) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(corpus, "nodes", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no nodes/ fixtures under %s: %v", corpus, err)
	}
	sort.Strings(files)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("reading %s: %v", file, err)
		}
		text := strings.TrimSuffix(string(raw), "\n")
		doc := probeParse(t, text)
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		var objects [][]probeStep
		probeObjects(doc, nil, &objects)
		for _, path := range objects {
			if probeInHostedSlot(doc, path) {
				continue
			}
			parts := make([]string, len(path))
			for i, s := range path {
				parts[i] = s.String()
			}
			where := strings.Join(parts, ".")
			checked++
			if c := probeCount(probeReplacing(t, text, path, probeWith)); c >= 0 && c != 1 {
				dropped = append(dropped, name+" A "+where)
			}
			if len(path) == 0 {
				continue
			}
			if _, err := DecodeNode(probeReplacing(t, text, path, probeMinimal)); err != nil {
				continue
			}
			reduced := func(o map[string]any) map[string]any { return probeWith(probeMinimal(o)) }
			if c := probeCount(probeReplacing(t, text, path, reduced)); c >= 0 && c != 1 {
				dropped = append(dropped, name+" B "+where)
			}
		}
	}
	return dropped, checked
}

func TestEveryPositionOfTheNodeFixturesKeepsAnUndeclaredMember(t *testing.T) {
	dropped, checked := probeDroppedPositions(t, corpusroot.ForTest(t))
	if checked < 1000 {
		t.Fatalf("only %d positions were checked", checked)
	}
	for _, d := range dropped {
		t.Errorf("an undeclared member is dropped outside the 15.8 exceptions: %s", d)
	}
}

// A default carried as the document wrote it holds no null on re-encode
// (WIRE_FORMAT §5 and §15.8 rule 3, ruled 2026-11-30, Phase 2911): a member that
// is or holds a null is not written, in an unreadable default and in a row of a
// readable one, and a default still holding a null element is not written at all.
func TestACarriedDefaultHoldsNoNull(t *testing.T) {
	form := func(field string) string {
		return `{"id":"t","kind":{"$type":"Form","fields":[` + field + `],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	}
	text := func(value string) string {
		return form(`{"id":"f","kind":{"$type":"Text","value":` + value + `},"label":"F"}`)
	}
	choice := func(rows string) string {
		return form(`{"id":"c","kind":{"$type":"Choice","options":{"$type":"State","defaultValue":` + rows + `,"key":"opts"}},"label":"C"}`)
	}
	for _, c := range []struct{ in, want string }{
		{text(`{"$type":"State","defaultValue":{"a":null,"b":1,"c":{"q":[null]}},"key":"other"}`),
			text(`{"$type":"State","defaultValue":{"b":1},"key":"other"}`)},
		{text(`{"$type":"State","defaultValue":[1,null],"key":"other"}`),
			text(`{"$type":"State","key":"other"}`)},
		{choice(`[{"label":"A","value":"a","zzProbe":{"a":null}}]`), choice(`[{"label":"A","value":"a"}]`)},
		{choice(`[{"label":"A","value":"a","zzProbe":[null]}]`), choice(`[{"label":"A","value":"a"}]`)},
	} {
		n, err := DecodeNode(c.in)
		if err != nil {
			t.Fatalf("decode %s: %v", c.in, err)
		}
		got, err := EncodeNode(n)
		if err != nil {
			t.Fatalf("encode %s: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.in, got, c.want)
		}
	}
}

// A readable options default takes the typed encoding, as Static.value does
// (WIRE_FORMAT §5 and §3.6, Phase 2925): a bare-string row is the option object
// and a Literal label the bare string, under State, Filter and Selection and
// through a Bound wrapper. One the row parser cannot read is still carried as
// written (Phase 2911), with no member holding a null.
func TestAReadableRowsDefaultTakesTheTypedEncoding(t *testing.T) {
	choice := func(binding string) string {
		return `{"id":"t","kind":{"$type":"Form","fields":[{"id":"c","kind":{"$type":"Choice","options":` + binding + `},"label":"C"}],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	}
	state := func(dv string) string { return choice(`{"$type":"State","defaultValue":` + dv + `,"key":"opts"}`) }
	for _, c := range []struct{ in, want string }{
		{state(`[{"label":"A","value":"a"},"x"]`), state(`[{"label":"A","value":"a"},{"label":"x","value":"x"}]`)},
		{state(`[{"label":{"$type":"Literal","text":"A"},"value":"a"}]`), state(`[{"label":"A","value":"a"}]`)},
		{choice(`{"$type":"Filter","defaultValue":["x"],"name":"opts"}`), choice(`{"$type":"Filter","defaultValue":[{"label":"x","value":"x"}],"name":"opts"}`)},
		{choice(`{"$type":"Selection","defaultValue":["x"],"field":"f","nodeId":"g"}`), choice(`{"$type":"Selection","defaultValue":[{"label":"x","value":"x"}],"field":"f","nodeId":"g"}`)},
		{choice(`{"$type":"Bound","binding":{"$type":"State","defaultValue":["x"],"key":"opts"}}`), state(`[{"label":"x","value":"x"}]`)},
		// Unreadable: carried as written, a null-holding member pruned.
		{state(`5`), state(`5`)},
		{state(`"x"`), state(`"x"`)},
		{state(`[{"label":1,"value":"a","zz":{"q":null}},"x"]`), state(`[{"label":1,"value":"a"},"x"]`)},
		// Still holding a null element once parsed or carried: no default.
		{state(`[{"label":"A","value":"a"},"x",null]`), choice(`{"$type":"State","key":"opts"}`)},
		{choice(`{"$type":"Filter","defaultValue":null,"name":"opts"}`), choice(`{"$type":"Filter","name":"opts"}`)},
	} {
		n, err := DecodeNode(c.in)
		if err != nil {
			t.Fatalf("decode %s: %v", c.in, err)
		}
		got, err := EncodeNode(n)
		if err != nil {
			t.Fatalf("encode %s: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.in, got, c.want)
		}
	}
	// A read default's row keeps its own undeclared member, at the row's path; an
	// unreadable default is a declared member, so a failed read keeps nothing.
	for _, c := range []struct {
		in   string
		want []KeptMember
	}{
		{state(`[{"label":"A","value":"a","zz":1},"x"]`), []KeptMember{{NodeID: "t", NodePath: "$", Path: "$.kind.fields[0].kind.options.defaultValue[0].zz"}}},
		{state(`[{"label":"A","value":"a","zz":1},5]`), nil},
	} {
		n, err := DecodeNode(c.in)
		if err != nil {
			t.Fatalf("decode %s: %v", c.in, err)
		}
		kept, err := KeptMembers(n)
		if err != nil {
			t.Fatal(err)
		}
		if len(kept) != len(c.want) || (len(kept) == 1 && kept[0] != c.want[0]) {
			t.Errorf("%s: kept = %v, want %v", c.in, kept, c.want)
		}
	}
}
