package wire

import (
	"sort"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/canonical"
)

// Node is the decoded UI-node envelope (WIRE_FORMAT.md §3.1): the required
// non-empty ID and "$type"-discriminated Kind, plus the validated optional
// sections ("state" / "style" / "accessibility" / …) in Extras. The wire-omitted
// fields of §9 (motion, extra attributes) have no representation here — a
// conformant host never reads or writes them on the wire. A member the envelope
// does not declare is kept in Extras too (§15.8), as one a kind, record or case
// does not declare is kept in that object's Fields: this host keeps undeclared
// members in its structural map, so no type carries a separate slot for them.
type Node struct {
	ID     string
	Kind   Obj
	Extras map[string]Value
}

func (Node) isValue() {}

// DecodeNode decodes a canonical-wire Node document. Malformed input returns a
// *DecodeError carrying one of the six canonical codes and a "$"-rooted path —
// a structured, recoverable result, never a panic (WIRE_FORMAT.md §6).
func DecodeNode(canonicalJSON string) (node Node, err error) {
	defer recoverDecode(&err)
	checkDocumentBytes(canonicalJSON) // §21.7, before the parse allocates
	raw := parseJSON(canonicalJSON)
	checkShape(raw)
	return decodeNodeValue(newWalkState(), raw, "$"), nil
}

// EncodeNode re-encodes a decoded Node to canonical wire JSON, byte-identical
// to the shared corpus (encode(decode(x)) == x for every canonical document x).
func EncodeNode(n Node) (string, error) {
	return encodeValue(n)
}

// KeptMember is one member a document carries that its object's shape does not
// declare (WIRE_FORMAT §15.8): kept on re-encode, never read. NodeID names the
// node it belongs to and NodePath that node's "$"-rooted path in the document;
// Path is the member's "$"-rooted path inside the node, stopping at child nodes
// ("$.kind.zzz", "$.accessibility.zzz", "$.zzz").
type KeptMember struct {
	NodeID   string
	NodePath string
	Path     string
}

type keptOwner struct{ id, path string }

// KeptMembers lists every undeclared member a tree carries, in document order.
// The decoder is the one authority on what each object declares, so the tree is
// re-encoded and read back through it; a tree that does not encode, or does not
// decode (one no conformant host would accept), answers with that error.
func KeptMembers(n Node) (kept []KeptMember, err error) {
	text, err := EncodeNode(n)
	if err != nil {
		return nil, err
	}
	defer recoverDecode(&err)
	w := newWalkState()
	w.kept = &kept
	decodeNodeValue(w, parseJSON(text), "$")
	sort.SliceStable(kept, func(i, j int) bool {
		return documentLess(kept[i].NodePath+kept[i].Path[1:], kept[j].NodePath+kept[j].Path[1:])
	})
	return kept, nil
}

// WithoutKept is n without the given undeclared members (KeptMembers' answer,
// or the part of it a caller wants gone). Every object on the way to a removed
// member is copied, so n is not changed. The validator measures a tree without
// its kept members, which no rule reads; the tree diff drops a node's own to tell
// a change confined to them from a declared one.
func WithoutKept(n Node, members []KeptMember) Node {
	for _, m := range members {
		n = withoutMember(n, pathSegments(m.NodePath+m.Path[1:])).(Node)
	}
	return n
}

// OwnKept is the part of kept (KeptMembers of a node) that belongs to that node
// itself: its envelope's and its kind's, not any child node's.
func OwnKept(kept []KeptMember) []KeptMember {
	var own []KeptMember
	for _, m := range kept {
		if m.NodePath == "$" {
			own = append(own, m)
		}
	}
	return own
}

// withoutMember copies v with the member at the path segments removed.
func withoutMember(v Value, segs []string) Value {
	if len(segs) == 0 {
		return v
	}
	seg := segs[0]
	switch t := v.(type) {
	case Node:
		extras := make(map[string]Value, len(t.Extras))
		for k, x := range t.Extras {
			extras[k] = x
		}
		name := strings.TrimPrefix(seg, ".")
		switch {
		case name == "kind" && len(segs) > 1:
			t.Kind = withoutMember(t.Kind, segs[1:]).(Obj)
		case len(segs) == 1:
			delete(extras, name)
		default:
			updated := withoutMember(extras[name], segs[1:])
			if obj, ok := updated.(Obj); ok && obj.Tag == "" && len(obj.Fields) == 0 && (name == "style" || name == "state" || name == "accessibility") {
				delete(extras, name)
			} else {
				extras[name] = updated
			}
		}
		t.Extras = extras
		return t
	case Obj:
		fields := make(map[string]Value, len(t.Fields))
		for k, x := range t.Fields {
			fields[k] = x
		}
		name := strings.TrimPrefix(seg, ".")
		if len(segs) == 1 {
			delete(fields, name)
		} else {
			fields[name] = withoutMember(fields[name], segs[1:])
		}
		return Obj{Tag: t.Tag, Fields: fields}
	case Arr:
		i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(seg, "["), "]"))
		if err != nil || i < 0 || i >= len(t) {
			return v
		}
		arr := append(Arr(nil), t...)
		arr[i] = withoutMember(arr[i], segs[1:])
		return arr
	}
	return v
}

// documentLess orders two "$"-rooted paths as their members occur in the
// canonical encoding: segment by segment, a member name by rule 2's UTF-16
// order, an index by number, a shorter path first. (A decoder reads a node's
// members in its own order, so the order is restored here.)
func documentLess(a, b string) bool {
	sa, sb := pathSegments(a), pathSegments(b)
	for i := 0; i < len(sa) && i < len(sb); i++ {
		if sa[i] == sb[i] {
			continue
		}
		ia, aIndex := strings.CutPrefix(sa[i], "[")
		ib, bIndex := strings.CutPrefix(sb[i], "[")
		if aIndex && bIndex {
			na, _ := strconv.Atoi(strings.TrimSuffix(ia, "]"))
			nb, _ := strconv.Atoi(strings.TrimSuffix(ib, "]"))
			return na < nb
		}
		return canonical.LessUTF16(sa[i], sb[i])
	}
	return len(sa) < len(sb)
}

// pathSegments splits "$.kind.items[2].zzz" into [".kind", ".items", "[2]", ".zzz"].
func pathSegments(path string) []string {
	var segs []string
	start := 1
	for i := 1; i <= len(path); i++ {
		if i == len(path) || (i > start && (path[i] == '.' || path[i] == '[')) {
			if i > start {
				segs = append(segs, path[start:i])
			}
			start = i
		}
	}
	return segs
}
