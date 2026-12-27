package wire

import (
	"errors"
	"strings"
	"testing"
)

// Phase 3280: every number of a document reads to its value whatever its length, and
// one past the finite range is refused where the document is parsed.
func TestLongNumberReadsToItsValue(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	one, ten, seven := "1"+zeros(5000)+"e-5000", "1"+zeros(900)+"e-899", "7"+zeros(900)+".0e-900"
	past := "1" + zeros(900) + "e-500"
	source := func(columns, schema string) string {
		return `{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"Transform","pipeline":[],"source":{"columns":` + columns + schema + `}}}}`
	}
	x := `{"x":{"validity":[true],"values":[#]}}`
	typed := func(ty string) string { return `,"schema":[{"name":"x","type":"` + ty + `"}]` }
	for name, c := range map[string]struct{ document, want string }{
		"float slot":       {`{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"Static","value":#}}}`, `"value":{"$type":"Static","value":#}`},
		"integer slot":     {`{"id":"m","kind":{"$type":"Box","children":[],"layout":{"$type":"Grid","cols":#}}}`, `"cols":#`},
		"float column":     {source(x, typed("float")), `"values":[#]`},
		"int column":       {source(x, typed("int")), `"values":[#]`},
		"timestamp column": {source(x, typed("timestamp")), `"values":["1970-01-01T00:00:0#Z"]`},
		"inferred column":  {source(x, ""), `"type":"int"`},
	} {
		t.Run(name, func(t *testing.T) {
			for _, n := range [][2]string{{one, "1"}, {ten, "10"}, {seven, "7"}} {
				node, err := DecodeNode(strings.Replace(c.document, "#", n[0], 1))
				if err != nil {
					t.Errorf("%s refused: %v", n[1], err)
					continue
				}
				want := strings.Replace(strings.Replace(c.want, "#", n[1], 1), ":010Z", ":10Z", 1)
				if got, err := EncodeNode(node); err != nil || !strings.Contains(got, want) {
					t.Errorf("%s encodes as %s, %v; want %s", n[1], got, err, want)
				}
			}
			_, err := DecodeNode(strings.Replace(c.document, "#", past, 1))
			var refused *DecodeError
			if !errors.As(err, &refused) || refused.Code != CodeInvalidJSON {
				t.Errorf("1e400, spelt long, answers %v; want %s", err, CodeInvalidJSON)
			}
		})
	}

	// Columns inferred with no schema stand in the order of their names' UTF-16 units.
	cell := `:{"validity":[true],"values":[1]}`
	node, err := DecodeNode(source(`{"\uff21"`+cell+`,"\ud83d\ude00"`+cell+`,"b"`+cell+`}`, ""))
	if err != nil {
		t.Fatal(err)
	}
	want := `"schema":[{"name":"b","type":"int"},{"name":"` + "\U0001f600" + `","type":"int"},{"name":"` + "\uff21" + `","type":"int"}]`
	if got, err := EncodeNode(node); err != nil || !strings.Contains(got, want) {
		t.Errorf("encodes as %s, %v; want %s", got, err, want)
	}
}
