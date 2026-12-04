package ops

import (
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// fuaran#2949 — an UpdateProp value is read as the decoder reads the member
// (WIRE_FORMAT §3.4), and the decoder unwraps a Static envelope around a plain
// scalar (§3.6). So `{"$type":"Static","value":true}` at Progress.Indeterminate
// applies as the bare `true`, as it does on fuaran-ts.
func TestUpdatePropUnwrapsStaticEnvelope(t *testing.T) {
	static := func(v wire.Value) wire.Value {
		return wire.Obj{Tag: "Static", Fields: map[string]wire.Value{"value": v}}
	}
	cases := []struct {
		name, base, path string
		value            wire.Value
		want             string
	}{
		{
			"bool: Progress.Indeterminate",
			`{"id":"p","kind":{"$type":"Progress","fraction":{"$type":"Static","value":0.5},"indeterminate":false}}`,
			"Indeterminate", static(wire.Bool(true)),
			`{"id":"p","kind":{"$type":"Progress","fraction":{"$type":"Static","value":0.5},"indeterminate":true}}`,
		},
		{
			"string: Icon.Icon",
			`{"id":"i","kind":{"$type":"Icon","icon":"star"}}`,
			"Icon", static(wire.Str("heart")),
			`{"id":"i","kind":{"$type":"Icon","icon":"heart"}}`,
		},
		{
			"float: SplitPanel.Weight",
			`{"id":"s","kind":{"$type":"SplitPanel","children":[],"weight":0.5}}`,
			"Weight", static(wire.Float(0.25)),
			`{"id":"s","kind":{"$type":"SplitPanel","children":[],"weight":0.25}}`,
		},
		{
			"int: Heading.Level",
			`{"id":"h","kind":{"$type":"Heading","level":2,"text":"Hi"}}`,
			"Level", static(wire.Int(3)),
			`{"id":"h","kind":{"$type":"Heading","level":3,"text":"Hi"}}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target := c.base[len(`{"id":"`) : len(`{"id":"`)+1]
			op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
				"path": wire.Str(c.path), "target": wire.Str(target), "value": c.value,
			}}
			after, err := Apply(op, mustDecode(t, c.base))
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if got := mustEncode(t, after); got != c.want {
				t.Errorf("Static envelope not unwrapped:\n got %s\nwant %s", got, c.want)
			}
		})
	}
}
