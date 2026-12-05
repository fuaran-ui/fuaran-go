package ops

import (
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// fuaran#2956 finding F3 — a ReplaceBinding at Switch.On whose binding is a
// State carrying no default (absent or null) is written in the compact
// `stateKey` spelling, as the node path writes it (WIRE_FORMAT §3.4, §5). A
// State that carries a default keeps `on`, its default as carried.
func TestReplaceBindingSwitchOnStateWithoutDefaultIsCompact(t *testing.T) {
	const base = `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"m","kind":{"$type":"Markdown","text":"A"}},"match":"a"}],"default":{"id":"d","kind":{"$type":"Markdown","text":"D"}},"stateKey":"old"}}`
	const head = `{"id":"w","kind":{"$type":"Switch","cases":[{"child":{"id":"m","kind":{"$type":"Markdown","text":"A"}},"match":"a"}],"default":{"id":"d","kind":{"$type":"Markdown","text":"D"}},`
	cases := []struct{ name, binding, want string }{
		{"absent default", `{"$type":"State","key":"k"}`, head + `"stateKey":"k"}}`},
		{"null default", `{"$type":"State","defaultValue":null,"key":"k"}`, head + `"stateKey":"k"}}`},
		{"string default", `{"$type":"State","defaultValue":"a","key":"k"}`,
			head + `"on":{"$type":"State","defaultValue":"a","key":"k"}}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			op, err := wire.DecodeOp(`{"$type":"ReplaceBinding","binding":` + c.binding + `,"slot":"On","target":"w"}`)
			if err != nil {
				t.Fatalf("DecodeOp: %v", err)
			}
			after, err := Apply(op, mustDecode(t, base))
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			got := mustEncode(t, after)
			if got != c.want {
				t.Errorf("re-encoded switch:\n got %s\nwant %s", got, c.want)
			}
			// The node path is the oracle: decoding what was written reads the same.
			if again := mustEncode(t, mustDecode(t, got)); again != got {
				t.Errorf("node path disagrees:\n op   %s\n node %s", got, again)
			}
		})
	}
}
