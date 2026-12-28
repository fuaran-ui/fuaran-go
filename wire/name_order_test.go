package wire

import (
	"errors"
	"strings"
	"testing"
)

// Phase 3288: the names of a params map, and the option values a Select refusal lists,
// stand in the order of their UTF-16 units. A character above U+FFFF is two units, the
// first below U+E000, so it stands before U+E000 and U+FF21.
var nameOrders = map[string][]string{
	"alone":                 {"a", "😀", "\ue000", "Ａ"},
	"after a shared prefix": {"col", "col😀", "col\ue000", "colＡ"},
	"inside the BMP":        {"B", "a", "a!", "é", "\ue000", "Ａ"},
}

func refusedSelect(t *testing.T, options []string) *DecodeError {
	t.Helper()
	var written []string
	for _, v := range options {
		written = append(written, `{"label":"l","value":"`+v+`"}`)
	}
	_, err := DecodeNode(`{"id":"s","kind":{"$type":"Select","groups":[{"label":"g","values":["none"]}],"label":"c","source":{"$type":"Static","value":[` +
		strings.Join(written, ",") + `]},"value":{"$type":"Static","value":"a"}}}`)
	var refused *DecodeError
	if !errors.As(err, &refused) {
		t.Fatalf("answered %v; want a refusal", err)
	}
	return refused
}

func reversed(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[len(names)-1-i] = n
	}
	return out
}

func TestAParamsMapIsReadInUnitOrder(t *testing.T) {
	for title, want := range nameOrders {
		t.Run(title, func(t *testing.T) {
			var written, listed []string
			for _, n := range reversed(want) {
				written = append(written, `"`+n+`":{"$type":"State","key":"k"}`)
			}
			for _, n := range want {
				listed = append(listed, `{"from":{"$type":"State","key":"k"},"name":"`+n+`"}`)
			}
			node, err := DecodeNode(strings.Replace(transformOver(""), `"pipeline"`,
				`"params":{`+strings.Join(written, ",")+`},"pipeline"`, 1))
			if err != nil {
				t.Fatal(err)
			}
			got, err := EncodeNode(node)
			if err != nil || !strings.Contains(got, `"params":[`+strings.Join(listed, ",")+`]`) {
				t.Errorf("encodes as %s, %v; want the params in the order %q", got, err, want)
			}
		})
	}
}

func TestTheFirstRefusedParamIsTheFirstInUnitOrder(t *testing.T) {
	_, err := DecodeNode(strings.Replace(transformOver(""), `"pipeline"`, `"params":{"Ａ":{"$type":"Nope"},"😀":{"$type":"Nope"}},"pipeline"`, 1))
	var refused *DecodeError
	if !errors.As(err, &refused) || !strings.Contains(refused.Path, "😀") {
		t.Errorf("refused as %v; want the param 😀 named", err)
	}
}

func TestASelectRefusalListsItsOptionsInUnitOrder(t *testing.T) {
	for title, want := range nameOrders {
		t.Run(title, func(t *testing.T) {
			got := refusedSelect(t, append(reversed(want), want[0])).ExpectedShape // one value is given twice
			if expected := "the value of one of this Select's options: '" + strings.Join(want, "', '") + "'"; got != expected {
				t.Errorf("expects %s; want %s", got, expected)
			}
		})
	}
	if got := refusedSelect(t, nil).ExpectedShape; got != "the value of one of this Select's options: " {
		t.Errorf("a Select with no option expects %q", got)
	}
}
