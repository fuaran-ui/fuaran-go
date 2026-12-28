package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/dataframe"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// boundTransform is a Transform over one int column x, with one param p whose source
// carries the value given, as a decoded document holds it.
func boundTransform(t *testing.T, x, step, value string) wire.Obj {
	t.Helper()
	node, err := wire.DecodeNode(`{"id":"g","kind":{"$type":"DataGrid","columns":[],"rowKey":"<closure>","source":{"$type":"Transform",` +
		`"params":[{"from":{"$type":"State","defaultValue":` + value + `,"key":"k"},"name":"p"}],"pipeline":[` + step +
		`],"source":{"columns":{"x":{"validity":[true],"values":[` + x + `]}},"schema":[{"name":"x","type":"int"}]}}}}`)
	if err != nil {
		t.Fatalf("%s: %v", value, err)
	}
	return node.Kind.Fields["source"].(wire.Obj)
}

// Phase 3289: a whole-number param is bound as an int inside int32 and as a float past
// it, alone and in a list, so the bound pipeline is written as one this host reads.
func TestAWholeNumberParamPastInt32IsBoundAsAFloat(t *testing.T) {
	const scalar = `{"$type":"derive","expr":{"$type":"param","name":"p"},"name":"y"}`
	const list = `{"$type":"filter","pred":{"$type":"in","expr":{"$type":"col","name":"x"},"param":"p"}}`
	for _, c := range []struct{ value, cell string }{
		{"100", `{"$type":"Int","value":100}`},
		{"2147483647", `{"$type":"Int","value":2147483647}`},
		{"-2147483648", `{"$type":"Int","value":-2147483648}`},
		{"2147483648", `{"$type":"Float","value":2147483648}`},
		{"-2147483649", `{"$type":"Float","value":-2147483649}`},
		{"9007199254740991", `{"$type":"Float","value":9007199254740991}`},
		{"2147483648.0", `{"$type":"Float","value":2147483648}`},
		{"1e10", `{"$type":"Float","value":10000000000}`},
		{"2.5", `{"$type":"Float","value":2.5}`},
	} {
		for step, value := range map[string]string{scalar: c.value, list: "[7," + c.value + "]"} {
			binding := boundTransform(t, "1", step, value)
			env, listEnv, unbound, err := resolveTransformParams(binding.Fields["params"], BindingSources{})
			if err != nil {
				t.Errorf("%s: %v", value, err)
				continue
			}
			pipeline, derr := dataframe.DecodePipeline("[" + step + "]")
			if derr != nil {
				t.Fatal(derr)
			}
			bound := dataframe.BindParams(dataframe.SubstituteListParams(pipeline, listEnv), env, unbound)
			text, eerr := dataframe.EncodePipeline(bound)
			if eerr != nil || !strings.Contains(text, `"cell":`+c.cell) {
				t.Errorf("%s is written as %s, %v; want the cell %s", value, text, eerr, c.cell)
			}
			if _, derr := dataframe.DecodePipeline(text); derr != nil {
				t.Errorf("%s is written as %s, which is refused: %v", value, text, derr)
			}
		}
	}
}

// Phase 3289: what a param answers follows the number it is bound as. A remainder by an
// int is an int, so an in-range param keeps it; a sum past int32 is a float's.
func TestAWholeNumberParamAnswersAsItIsBound(t *testing.T) {
	step := func(op string) string {
		return `{"$type":"derive","expr":{"$type":"binary","left":{"$type":"col","name":"x"},"op":"` + op +
			`","right":{"$type":"param","name":"p"}},"name":"y"}`
	}
	const membership = `{"$type":"filter","pred":{"$type":"in","expr":{"$type":"col","name":"x"},"param":"p"}}`
	for _, c := range []struct{ name, step, value, want string }{
		{"an in-range remainder", step("mod"), "7", `[{"x":100,"y":2}]`},
		{"an in-range sum", step("add"), "7", `[{"x":100,"y":107}]`},
		{"a sum past the high end", step("add"), "2147483648", `[{"x":100,"y":2147483748}]`},
		{"a difference past the low end", step("sub"), "-2147483649", `[{"x":100,"y":2147483749}]`},
		{"a list with one past the end", membership, "[100,2147483648]", `[{"x":100}]`},
	} {
		rows, err := resolveSource(boundTransform(t, "100", c.step, c.value), BindingSources{})
		if err != nil || rows == nil {
			t.Errorf("%s: answers %v, %v; want %s", c.name, rows, err, c.want)
			continue
		}
		if got, err := wire.EncodeValue(rows); err != nil || got != c.want {
			t.Errorf("%s: answers %s, %v; want %s", c.name, got, err, c.want)
		}
	}
}
