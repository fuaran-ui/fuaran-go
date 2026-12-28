package wire

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func transformOver(step string) string {
	return `{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"Transform","pipeline":[` + step + `],"source":{"columns":{"x":[1]}}}}}`
}

// Phase 3286: a whole number outside int32 is refused as an Int literal and as a row limit
// or offset, at the path of the pipeline or expression that holds it. The bounds are kept.
func TestAWholeNumberOutsideInt32IsRefused(t *testing.T) {
	const pipelinePath, exprPath = "$.kind.value.pipeline", "$.kind.value.expr"
	lit := `{"$type":"lit","cell":{"$type":"Int","value":#}}`
	for name, c := range map[string]struct{ document, kept, path, message string }{
		"pipeline literal": {transformOver(`{"$type":"derive","name":"y","expr":` + lit + `}`),
			`{"$type":"Int","value":#}`, pipelinePath, "TYPE_MISMATCH: lit: bad value for Int"},
		"in-list item": {transformOver(`{"$type":"filter","pred":{"$type":"in","expr":{"$type":"col","name":"x"},"items":[` + lit + `]}}`),
			`{"$type":"Int","value":#}`, pipelinePath, "TYPE_MISMATCH: lit: bad value for Int"},
		"expression literal": {`{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"Expr","expr":` + lit + `}}}`,
			`{"$type":"Int","value":#}`, exprPath, "TYPE_MISMATCH: lit: bad value for Int"},
		"limit n":      {transformOver(`{"$type":"limit","n":#}`), `"n":#`, pipelinePath, "MALFORMED_SHAPE: limit: expected ints"},
		"limit count":  {transformOver(`{"$type":"limit","count":#}`), `"n":#`, pipelinePath, "MALFORMED_SHAPE: limit: expected ints"},
		"limit offset": {transformOver(`{"$type":"limit","n":1,"offset":#}`), `"offset":#`, pipelinePath, "MALFORMED_SHAPE: limit: expected ints"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, n := range []string{"0", "2147483647", "-2147483648"} {
				node, err := DecodeNode(strings.Replace(c.document, "#", n, 1))
				if err != nil {
					t.Errorf("%s refused: %v", n, err)
					continue
				}
				want := strings.Replace(c.kept, "#", n, 1)
				if got, err := EncodeNode(node); err != nil || !strings.Contains(got, want) {
					t.Errorf("%s encodes as %s, %v; want %s", n, got, err, want)
				}
			}
			for _, n := range []string{"2147483648", "-2147483649", "4294967301", "9007199254740992", "-9007199254740992", "10000000000000000"} {
				_, err := DecodeNode(strings.Replace(c.document, "#", n, 1))
				var refused *DecodeError
				if !errors.As(err, &refused) || refused.Code != CodeWrongType || refused.Path != c.path || refused.Message != c.message {
					t.Errorf("%s answers %v; want %s at %s: %s", n, err, CodeWrongType, c.path, c.message)
				}
			}
		})
	}
}

// Phase 3286: a flat filter's value outside int32 is a Float literal, and reads back as one.
func TestAFlatFilterValueOutsideInt32IsAFloat(t *testing.T) {
	for n, kind := range map[string]string{
		"2147483647": "Int", "-2147483648": "Int",
		"2147483648": "Float", "-2147483649": "Float", "9007199254740992": "Float", "10000000000000000": "Float",
	} {
		node, err := DecodeNode(transformOver(`{"$type":"filter","column":"x","op":"lt","value":` + n + `}`))
		if err != nil {
			t.Errorf("%s refused: %v", n, err)
			continue
		}
		text, err := EncodeNode(node)
		if want := `"cell":{"$type":"` + kind + `","value":` + n + `}`; err != nil || !strings.Contains(text, want) {
			t.Errorf("%s encodes as %s, %v; want %s", n, text, err, want)
		}
		again, err := DecodeNode(text)
		if err != nil || !reflect.DeepEqual(again, node) {
			t.Errorf("%s reads back as %v, %v; want %v", n, again, err, node)
		}
	}
}
