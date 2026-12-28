package dataframe

import (
	core "github.com/fuaran-ui/fuaran-go/internal/core/dataframe"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// Byte-exact canonical codec for the Compute-layer wire surface. Encode has the
// Core twin lower the columnar/algebra trees into this host's structural wire
// model, as the node codec does, and hands the result to the shared canonical
// encoder (wire.EncodeValue), so the Ordinal
// key-sort + cross-host float layout + escape rules match the node codec by
// construction. Decode parses the text under the §21 limits here and hands the
// parsed JSON to the Core twin's decoder (internal/core/dataframe), which walks
// it against the schema, surfacing the six-code *ColumnError envelope on any
// wire-shape violation.

// ── Encode ──────────────────────────────────────────────────────────────────

// lower builds this host's wire model from the Compute-layer trees.
var lower = core.Lowering[wire.Value]{
	Null:  wire.Null{},
	Str:   func(s string) wire.Value { return wire.Str(s) },
	Int:   func(i int64) wire.Value { return wire.Int(i) },
	Float: func(f float64) wire.Value { return wire.Float(f) },
	Bool:  func(b bool) wire.Value { return wire.Bool(b) },
	Arr:   func(xs []wire.Value) wire.Value { return wire.Arr(xs) },
	Obj:   func(tag string, fields map[string]wire.Value) wire.Value { return typed(tag, fields) },
}

func typed(tag string, fields map[string]wire.Value) wire.Obj {
	return wire.Obj{Tag: tag, Fields: fields}
}

func optionalStr(fields map[string]wire.Value, key string, v *string) {
	if v != nil {
		fields[key] = wire.Str(*v)
	}
}

// EncodeSchemaEntry is a schema entry's canonical bytes.
func EncodeSchemaEntry(e SchemaEntry) (string, error) { return wire.EncodeValue(lower.SchemaEntry(e)) }

// EncodeSchema is a schema's canonical bytes: its entries in column order.
func EncodeSchema(s Schema) (string, error) { return wire.EncodeValue(lower.Schema(s)) }

// amendedWire is one amended entry: the column's `name`, the moved `member`,
// an extension member's `key`, and `from` / `to` where that side stated one.
func amendedWire(a Amendment) wire.Obj {
	c := a.Change
	fields := map[string]wire.Value{"name": wire.Str(a.Name), "member": wire.Str(c.Member)}
	if c.Member == core.MemberUnit {
		if c.FromUnit != nil {
			fields["from"] = wire.Str(c.FromUnit.String())
		}
		if c.ToUnit != nil {
			fields["to"] = wire.Str(c.ToUnit.String())
		}
		return wire.Obj{Fields: fields}
	}
	if c.Member == core.MemberExt {
		fields["key"] = wire.Str(c.Key)
	}
	optionalStr(fields, "from", c.From)
	optionalStr(fields, "to", c.To)
	return wire.Obj{Fields: fields}
}

// EncodeSchemaDelta is a schema delta's canonical bytes: `added` and `removed`
// as schema entries, `retyped`, `reordered`, `order`, and `amended` only where a
// metadata member moved.
func EncodeSchemaDelta(d SchemaDelta) (string, error) {
	retyped := make(wire.Arr, len(d.Retyped))
	for i, r := range d.Retyped {
		retyped[i] = wire.Obj{Fields: map[string]wire.Value{"name": wire.Str(r.Name), "from": wire.Str(r.From), "to": wire.Str(r.To)}}
	}
	order := make(wire.Arr, len(d.Order))
	for i, n := range d.Order {
		order[i] = wire.Str(n)
	}
	fields := map[string]wire.Value{
		"added":     lower.Schema(d.Added),
		"removed":   lower.Schema(d.Removed),
		"retyped":   retyped,
		"reordered": wire.Bool(d.Reordered),
		"order":     order,
	}
	if len(d.Amended) > 0 {
		amended := make(wire.Arr, len(d.Amended))
		for i, a := range d.Amended {
			amended[i] = amendedWire(a)
		}
		fields["amended"] = amended
	}
	return wire.EncodeValue(wire.Obj{Fields: fields})
}

// EncodeSourceValue lowers a DataSource to the structural wire model.
func EncodeSourceValue(src DataSource) wire.Value { return lower.Source(src) }

// EncodeSource is the canonical wire string for a DataSource — the guarded
// encode: a decimal cell whose text is not CANONICAL decimal text is refused
// (MALFORMED_SHAPE) rather than written, so every decimal on the wire has one
// spelling.
func EncodeSource(src DataSource) (string, error) {
	if e, ok := src.(Embedded); ok {
		for _, col := range e.Table.Columns {
			for _, c := range col.Cells {
				if c.Kind != TypeDecimal {
					continue
				}
				text, _ := c.Value.(string)
				if canonical, ok := core.DecimalCanonical(text); !ok || canonical != text {
					return "", &ColumnError{Code: MalformedShape,
						Detail: col.Name + ": decimal text '" + text + "' is not canonical decimal text"}
				}
			}
		}
	}
	return wire.EncodeValue(EncodeSourceValue(src))
}

// EncodeExprValue lowers a ColExpr to the structural wire model.
func EncodeExprValue(e ColExpr) wire.Value { return lower.Expr(e) }

// EncodeTransformValue lowers a Transform to the structural wire model.
func EncodeTransformValue(t Transform) wire.Value { return lower.Transform(t) }

// EncodePipeline is the canonical wire string for an ordered pipeline.
func EncodePipeline(pipeline []Transform) (string, error) {
	arr := make(wire.Arr, len(pipeline))
	for i, t := range pipeline {
		arr[i] = EncodeTransformValue(t)
	}
	return wire.EncodeValue(arr)
}

// ── Decode ──────────────────────────────────────────────────────────────────

// parseJSON parses one Compute-layer document under the §21 limits.
//
// This is the HOST-FED Query path — a column pipeline arrives as text from
// wherever the host got it — and it used to call encoding/json directly, so no
// §21 limit reached it at all. A 10 001-deep payload was reported as NOT_JSON,
// which is both wrong (the document is well-formed) and misleading (rule 2
// forbids that classification precisely because it sends an author to repair
// the wrong thing). Strings and arrays were unbounded outright.
func parseJSON(text string) (any, *ColumnError) {
	raw, err := wire.ParseBounded(text)
	if err != nil {
		if de, ok := err.(*wire.DecodeError); ok && de.Code == wire.CodeLimitExceeded {
			return nil, &ColumnError{Code: LimitExceeded, Detail: de.Message}
		}
		return nil, &ColumnError{Code: NotJSON, Detail: err.Error()}
	}
	return raw, nil
}

// DecodeSchema decodes a schema wire string: an array of schema entries, each
// with its metadata members (WIRE_FORMAT §3.6.26).
func DecodeSchema(text string) (Schema, *ColumnError) {
	raw, e := parseJSON(text)
	if e != nil {
		return nil, e
	}
	return core.DecodeSchemaParsed(raw)
}

// DecodeSource decodes a canonical DataSource wire string.
func DecodeSource(text string) (DataSource, *ColumnError) {
	raw, e := parseJSON(text)
	if e != nil {
		return nil, e
	}
	return core.DecodeSourceParsed(raw)
}

// DecodePipeline decodes a canonical pipeline wire string.
func DecodePipeline(text string) ([]Transform, *ColumnError) {
	raw, e := parseJSON(text)
	if e != nil {
		return nil, e
	}
	return core.DecodePipelineParsed(raw)
}
