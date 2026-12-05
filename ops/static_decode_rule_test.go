package ops

import (
	"errors"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// fuaran#2955 finding F2 — a ReplaceBinding's Static value is READ by the
// slot's own decode rule, and the typed value it reads is what the tree holds
// (WIRE_FORMAT §3.4; the same rule as a State default). The oracle is the node
// decoder: the node holding the value at that member, decoded and re-encoded.
// A value the slot cannot read is refused KindMismatch, and a Static default
// the slot omits stays omitted on re-encode.
func TestReplaceBindingStaticReadBySlotDecodeRule(t *testing.T) {
	const twoSteps = `[{"id":"a","kind":{"$type":"Markdown","text":"One"}},{"id":"b","kind":{"$type":"Markdown","text":"Two"}}]`
	cases := []struct {
		name, base, slot, value string
		want                    string // re-encoded tree; "" when refused
	}{
		{
			"DataGrid.Source nested cells read as opaque",
			`{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"task","kind":{"$type":"Text"},"label":"Task"}],"rowKeyField":"task","source":{"$type":"Static","value":[{"task":"Design"}]}}}`,
			"Source", `[{"nest":[1,2],"o":{"a":1},"task":"Design"}]`,
			`{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"task","kind":{"$type":"Text"},"label":"Task"}],"rowKeyField":"task","source":{"$type":"Static","value":[{"nest":"<opaque>","o":"<opaque>","task":"Design"}]}}}`,
		},
		{
			"Select.Source bare string option normalised",
			`{"id":"s","kind":{"$type":"Select","label":"Region","source":{"$type":"Static","value":[{"label":"UK","value":"uk"}]},"value":{"$type":"Static","value":"uk"}}}`,
			"Source", `["a"]`,
			`{"id":"s","kind":{"$type":"Select","label":"Region","source":{"$type":"Static","value":[{"label":"a","value":"a"}]},"value":{"$type":"Static","value":"uk"}}}`,
		},
		{
			"Stepper.ActiveStep Static 0 omitted",
			`{"id":"t","kind":{"$type":"Stepper","activeStep":{"$type":"Static","value":1},"children":` + twoSteps + `}}`,
			"ActiveStep", `0`,
			`{"id":"t","kind":{"$type":"Stepper","children":` + twoSteps + `}}`,
		},
		{
			"Tabs.ActiveIndex Static 0 omitted",
			`{"id":"t","kind":{"$type":"Tabs","activeIndex":{"$type":"Static","value":1},"children":` + twoSteps + `}}`,
			"ActiveIndex", `0`,
			`{"id":"t","kind":{"$type":"Tabs","children":` + twoSteps + `}}`,
		},
		{
			"Stepper.ActiveStep unreadable string refused",
			`{"id":"t","kind":{"$type":"Stepper","activeStep":{"$type":"Static","value":1},"children":` + twoSteps + `}}`,
			"ActiveStep", `"x"`,
			"",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := mustDecode(t, c.base)
			op, err := wire.DecodeOp(`{"$type":"ReplaceBinding","binding":{"$type":"Static","value":` + c.value +
				`},"slot":"` + c.slot + `","target":"` + base.ID + `"}`)
			if err != nil {
				t.Fatalf("DecodeOp: %v", err)
			}
			after, err := Apply(op, base)
			if c.want == "" {
				var ae *ApplyError
				if !errors.As(err, &ae) || ae.Code != CodeKindMismatch {
					t.Fatalf("want a KindMismatch refusal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if got := mustEncode(t, after); got != c.want {
				t.Errorf("Static not read by the slot's decode rule:\n got %s\nwant %s", got, c.want)
			}
		})
	}
}
