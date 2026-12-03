package wire

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/canonical"
	"github.com/fuaran-ui/fuaran-go/wire/idl"
)

// The canonical encoder (WIRE_FORMAT.md §2). This is the load-bearing half of
// the codec: two structurally-equal inputs must produce byte-for-byte identical
// output across hosts, so it follows the canonical rules directly and never
// delegates to encoding/json (whose number and key formatting would not match):
//
//   - object keys sorted by Ordinal comparison ("$type" therefore always lands
//     before any lower-case data key — '$' precedes every letter and digit);
//   - integers as plain decimals; finite floats in the shortest-round-trip
//     canonical layout (canonical.FormatFiniteDouble); the specials NaN / ±Inf
//     as quoted sentinels; -0 collapsed to 0 (rule 5);
//   - strings escaped per rule 6 only (canonical.EscapeString);
//   - no insignificant whitespace;
//   - no null member: a member holding Null (the decoded None of an optional
//     slot) is omitted, never written as `null` (rule 4).
//
// Key comparison note: rule 2's "Ordinal" means UTF-16 code-unit order, which is
// NOT what Go's sort.Strings gives — that is byte-wise over UTF-8, equal to
// code-point order, and the two diverge for keys mixing supplementary-plane and
// high-BMP characters. The wire vocabulary's own keys are ASCII, where the
// orders coincide, but a rule-12 structured payload carries author-supplied
// keys and is where a non-BMP key actually arrives. canonical.SortKeys does the
// conversion; see its doc comment for why the difference is observable.

func encodeValue(v Value) (string, error) {
	var sb strings.Builder
	if err := appendValue(&sb, v); err != nil {
		return "", err
	}
	return sb.String(), nil
}

func appendValue(sb *strings.Builder, v Value) error {
	switch t := v.(type) {
	case Str:
		sb.WriteString(canonical.EscapeString(string(t)))
	case Int:
		appendInt(sb, int64(t))
	case Float:
		appendFloat(sb, float64(t))
	case Bool:
		if t {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case Null:
		sb.WriteString("null")
	case Arr:
		sb.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				sb.WriteByte(',')
			}
			if err := appendValue(sb, item); err != nil {
				return err
			}
		}
		sb.WriteByte(']')
	case Obj:
		return appendObj(sb, t)
	case Node:
		return appendNode(sb, t)
	case nil:
		return errors.New("wire: cannot encode a nil Value")
	default:
		return errors.New("wire: cannot encode an unknown Value implementation")
	}
	return nil
}

// appendInt renders an integer per rule 5. Inside ±(2⁵³−1) that is the integer
// layout: plain decimal, no leading zeroes, no point, no exponent. Outside it a
// conformant encoder MUST NOT emit an integer token at all, so the value is
// rendered as the double a conformant decoder will read it back as — which is
// what every host that routes numbers through a double would have produced from
// the same document, and what keeps encode(decode(x)) stable here.
//
// Go is one of the two hosts where this can arise: its Int carries an int64, so
// a 19-digit identifier reaches the encoder intact and would otherwise ride onto
// the wire as a token three other hosts cannot reproduce. Carry such a value as
// a string; this rendering is the floor beneath that instruction, not a
// substitute for it.
func appendInt(sb *strings.Builder, i int64) {
	if i >= -PayloadIntMax && i <= PayloadIntMax {
		sb.WriteString(strconv.FormatInt(i, 10))
		return
	}
	sb.WriteString(canonical.FormatFiniteDouble(float64(i)))
}

// appendFloat renders a float per rule 5: the canonical finite layout, or the
// quoted sentinels for the three specials (RFC 8259 forbids them as bare
// numbers).
func appendFloat(sb *strings.Builder, f float64) {
	switch {
	case math.IsNaN(f):
		sb.WriteString(`"NaN"`)
	case math.IsInf(f, 1):
		sb.WriteString(`"Infinity"`)
	case math.IsInf(f, -1):
		sb.WriteString(`"-Infinity"`)
	default:
		sb.WriteString(canonical.FormatFiniteDouble(f))
	}
}

// staticAsCarried writes a ReplaceBinding's Static value as carried (Phase 2944;
// WIRE_FORMAT.md §5, Inside an op, ruled 2026-12-02). The op does not type the
// value, so an object or an array is written canonically, rule 4 inside it: a
// member that is or holds a null is not written, and a value still holding a
// null (an array element, at any depth) is not written at all.
func staticAsCarried(o Obj) Obj {
	b, ok := o.Fields["binding"].(Obj)
	if !ok || b.Tag != "Static" {
		return o
	}
	switch b.Fields["value"].(type) {
	case Arr, Obj:
	default:
		return o
	}
	value := pruneNullValue(b.Fields["value"])
	binding := Obj{Tag: b.Tag, Fields: make(map[string]Value, len(b.Fields))}
	for k, v := range b.Fields {
		binding.Fields[k] = v
	}
	if valueHoldsNull(value) {
		delete(binding.Fields, "value")
	} else {
		binding.Fields["value"] = value
	}
	out := Obj{Tag: o.Tag, Fields: make(map[string]Value, len(o.Fields))}
	for k, v := range o.Fields {
		out.Fields[k] = v
	}
	out.Fields["binding"] = binding
	return out
}

// valueHoldsNull reports a value that is or holds a null (§5 rule 4).
func valueHoldsNull(v Value) bool {
	switch t := v.(type) {
	case Null:
		return true
	case Arr:
		for _, item := range t {
			if valueHoldsNull(item) {
				return true
			}
		}
	case Obj:
		for _, f := range t.Fields {
			if valueHoldsNull(f) {
				return true
			}
		}
	}
	return false
}

// pruneNullValue drops every object member that is or holds a null.
func pruneNullValue(v Value) Value {
	switch t := v.(type) {
	case Arr:
		out := make(Arr, len(t))
		for i, item := range t {
			out[i] = pruneNullValue(item)
		}
		return out
	case Obj:
		out := Obj{Tag: t.Tag, Fields: make(map[string]Value, len(t.Fields))}
		for k, f := range t.Fields {
			if !valueHoldsNull(f) {
				out.Fields[k] = f
			}
		}
		return out
	}
	return v
}

func appendObj(sb *strings.Builder, o Obj) error {
	if o.Tag == "ReplaceBinding" {
		o = staticAsCarried(o)
	}
	if isRowFeedKind(o) {
		if err := checkRowFeed(o.Fields["source"]); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(o.Fields)+1)
	for k, v := range o.Fields {
		if _, null := v.(Null); !null {
			keys = append(keys, k)
		}
	}
	if o.Tag != "" {
		keys = append(keys, "$type")
	}
	canonical.SortKeys(keys)
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(canonical.EscapeString(k))
		sb.WriteByte(':')
		if o.Tag != "" && k == "$type" {
			sb.WriteString(canonical.EscapeString(o.Tag))
			continue
		}
		if err := appendValue(sb, o.Fields[k]); err != nil {
			return err
		}
	}
	sb.WriteByte('}')
	return nil
}

func appendNode(sb *strings.Builder, n Node) error {
	keys := make([]string, 0, len(n.Extras)+2)
	keys = append(keys, "id", "kind")
	for k, v := range n.Extras {
		if _, null := v.(Null); !null {
			keys = append(keys, k)
		}
	}
	canonical.SortKeys(keys)
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(canonical.EscapeString(k))
		sb.WriteByte(':')
		var err error
		switch k {
		case "id":
			err = appendValue(sb, Str(n.ID))
		case "kind":
			err = appendObj(sb, omitDefaults(n.Kind))
		default:
			err = appendValue(sb, n.Extras[k])
		}
		if err != nil {
			return err
		}
	}
	sb.WriteByte('}')
	return nil
}

// omitDefaults applies the canonical form's omit-at-default rule to a kind
// object on the ENCODE boundary: a field whose table row is omit-at-default
// and whose value is that default is not written. A decoded tree has already
// dropped such fields (spec.field drops them on the way in), so this changes
// nothing for it; it is what makes a CONSTRUCTED tree — built in code, or
// edited by an op that set a field back to its default — encode to the one
// canonical form rather than to a second spelling of the same document.
func omitDefaults(kind Obj) Obj {
	k, ok := idl.KindByTag(kind.Tag)
	if !ok {
		return kind
	}
	var drop []string
	for _, f := range k.Fields {
		if f.Optionality != idl.OmitDefault {
			continue
		}
		if v, present := kind.Fields[f.Name]; present && matchesDefault(v, f.Default) {
			drop = append(drop, f.Name)
		}
	}
	if len(drop) == 0 {
		return kind
	}
	fields := make(map[string]Value, len(kind.Fields))
	for name, v := range kind.Fields {
		fields[name] = v
	}
	for _, name := range drop {
		delete(fields, name)
	}
	return Obj{Tag: kind.Tag, Fields: fields}
}
