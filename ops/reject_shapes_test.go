package ops

import (
	"errors"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Phase 2967 findings F2, F5 and F6 — a wrongly shaped value at Custom.props /
// Custom.contentHash / Custom.exposedNodeIds / FragmentDecl.holes /
// FragmentDecl.effect / Mount.capabilities is refused
// through UpdateProp by the same decode rule that refuses it in a whole node:
// WRONG_TYPE at the member (at the element, for a non-string element of a
// list of strings), carried as a KindMismatch on apply.
func TestUpdatePropRefusesWronglyShapedStructuredMembers(t *testing.T) {
	custom := `{"id":"c","kind":{"$type":"Custom","componentId":"w","moduleId":"m","props":{}}}`
	fragment := `{"id":"f","kind":{"$type":"FragmentDecl","body":{"id":"b","kind":{"$type":"Skeleton","rows":1}},"name":"frag"}}`
	mount := `{"id":"m","kind":{"$type":"Mount","capabilities":[],"channel":{"direction":"OutOnly"},"scopeId":"g"}}`
	cases := []struct {
		name, base, path, member string
		value                    wire.Value
	}{
		{"Custom.Props not an object", custom, "Props", "props", wire.Bool(true)},
		{"Custom.Props a list", custom, "Props", "props", wire.Arr{}},
		{"Custom.ContentHash not an object", custom, "ContentHash", "contentHash", wire.Str("sha256:abc")},
		{"FragmentDecl.Holes not a list", fragment, "Holes", "holes", wire.Bool(true)},
		{"FragmentDecl.Effect not an object", fragment, "Effect", "effect", wire.Str("Pure")},
		{"Custom.ExposedNodeIds not a list", custom, "ExposedNodeIds", "exposedNodeIds", wire.Bool(true)},
		{"Custom.ExposedNodeIds an object", custom, "ExposedNodeIds", "exposedNodeIds", wire.Obj{Fields: map[string]wire.Value{}}},
		{"Mount.Capabilities not a list", mount, "Capabilities", "capabilities", wire.Str("net")},
		{"Mount.Capabilities an object", mount, "Capabilities", "capabilities", wire.Obj{Fields: map[string]wire.Value{}}},
		{"Custom.ExposedNodeIds a non-string element", custom, "ExposedNodeIds", "exposedNodeIds[0]", wire.Arr{wire.Bool(true)}},
		{"Mount.Capabilities a non-string element", mount, "Capabilities", "capabilities[1]", wire.Arr{wire.Str("net"), wire.Int(1)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target := c.base[len(`{"id":"`) : len(`{"id":"`)+1]
			op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
				"path": wire.Str(c.path), "target": wire.Str(target), "value": c.value,
			}}
			if got := applyErrCode(t, op, mustDecode(t, c.base)); got != CodeKindMismatch {
				t.Fatalf("code = %s, want %s", got, CodeKindMismatch)
			}
			_, err := Apply(op, mustDecode(t, c.base))
			var aerr *ApplyError
			if !errors.As(err, &aerr) {
				t.Fatalf("expected an *ApplyError, got %v", err)
			}
			if !strings.Contains(aerr.Message, string(wire.CodeWrongType)) || !strings.Contains(aerr.Message, "$.kind."+c.member) {
				t.Errorf("message = %q, want WRONG_TYPE at $.kind.%s", aerr.Message, c.member)
			}
		})
	}
}

// The well-shaped values still apply, so the refusal is about shape only.
func TestUpdatePropAcceptsWellShapedStructuredMembers(t *testing.T) {
	custom := `{"id":"c","kind":{"$type":"Custom","componentId":"w","moduleId":"m","props":{}}}`
	fragment := `{"id":"f","kind":{"$type":"FragmentDecl","body":{"id":"b","kind":{"$type":"Skeleton","rows":1}},"name":"frag"}}`
	mount := `{"id":"m","kind":{"$type":"Mount","capabilities":[],"channel":{"direction":"OutOnly"},"scopeId":"g"}}`
	cases := []struct {
		name, base, path string
		value            wire.Value
	}{
		{"Custom.Props", custom, "Props", wire.Obj{Fields: map[string]wire.Value{"k": wire.Int(1)}}},
		{"FragmentDecl.Holes", fragment, "Holes", wire.Arr{}},
		{"Custom.ExposedNodeIds", custom, "ExposedNodeIds", wire.Arr{wire.Str("n1")}},
		{"Mount.Capabilities", mount, "Capabilities", wire.Arr{wire.Str("net")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			target := c.base[len(`{"id":"`) : len(`{"id":"`)+1]
			op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{
				"path": wire.Str(c.path), "target": wire.Str(target), "value": c.value,
			}}
			if _, err := Apply(op, mustDecode(t, c.base)); err != nil {
				t.Fatalf("Apply: %v", err)
			}
		})
	}
}
