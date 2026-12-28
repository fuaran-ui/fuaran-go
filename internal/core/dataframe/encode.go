package dataframe

import "strconv"

// The encode half of the canonical codec for the Compute-layer wire surface: the
// one place a source, an expression or a pipeline step becomes a wire tree. The
// tree is the HOST's value type, which this side of the boundary does not know, so
// it is a type parameter and the host passes the constructors.

// Lowering is how a host builds a value V of its own wire tree. Obj's tag is the
// "$type" discriminator, "" for a plain record.
type Lowering[V any] struct {
	Null  V
	Str   func(string) V
	Int   func(int64) V
	Float func(float64) V
	Bool  func(bool) V
	Arr   func([]V) V
	Obj   func(tag string, fields map[string]V) V
}

// cellValue is the present-value JSON payload for a cell in a column of
// type ty (a null cell becomes the type-default; an int in a float or decimal
// column widens to that type).
func (l Lowering[V]) cellValue(ty string, c Cell) V {
	present := c
	if isNull(c) {
		present = defaultFor(ty)
	}
	if present.Kind == TypeInt {
		switch ty {
		case TypeFloat:
			return l.Float(float64(present.Value.(int64)))
		case TypeDecimal:
			return l.Str(strconv.FormatInt(present.Value.(int64), 10))
		}
	}
	return l.scalar(present)
}

func (l Lowering[V]) scalar(c Cell) V {
	switch c.Kind {
	case TypeInt:
		return l.Int(c.Value.(int64))
	case TypeFloat:
		return l.Float(c.Value.(float64))
	case TypeBool:
		return l.Bool(c.Value.(bool))
	default: // string / date / timestamp / decimal (its text: a number token would have been through a float)
		return l.Str(c.Value.(string))
	}
}

func (l Lowering[V]) column(col Column) V {
	values := make([]V, len(col.Cells))
	validity := make([]V, len(col.Cells))
	for i, c := range col.Cells {
		values[i] = l.cellValue(col.Type, c)
		validity[i] = l.Bool(!isNull(c))
	}
	return l.Obj("", map[string]V{"values": l.Arr(values), "validity": l.Arr(validity)})
}

// SchemaEntry lowers one schema entry (WIRE_FORMAT §3.6.26): `name` and `type`
// always, then the metadata members the entry states and no other — `unit` as
// its canonical text, `label`, `description`, and `ext` only when it carries a
// member — so an entry without metadata keeps its {name, type} bytes.
func (l Lowering[V]) SchemaEntry(e SchemaEntry) V {
	fields := map[string]V{"name": l.Str(e.Name), "type": l.Str(e.Type)}
	if e.Unit != nil {
		fields["unit"] = l.Str(e.Unit.String())
	}
	l.optional(fields, "label", e.Label)
	l.optional(fields, "description", e.Description)
	if len(e.Ext) > 0 {
		ext := make(map[string]V, len(e.Ext))
		for k, v := range e.Ext {
			ext[k] = l.Str(v)
		}
		fields["ext"] = l.Obj("", ext)
	}
	return l.Obj("", fields)
}

func (l Lowering[V]) optional(fields map[string]V, key string, v *string) {
	if v != nil {
		fields[key] = l.Str(*v)
	}
}

// Schema lowers a schema: its entries in column order.
func (l Lowering[V]) Schema(schema Schema) V {
	arr := make([]V, len(schema))
	for i, e := range schema {
		arr[i] = l.SchemaEntry(e)
	}
	return l.Arr(arr)
}

// Source lowers a DataSource.
func (l Lowering[V]) Source(src DataSource) V {
	switch s := src.(type) {
	case Embedded:
		t := s.Table
		first := make(map[string]Column, len(t.Columns))
		for _, c := range t.Columns {
			if _, seen := first[c.Name]; !seen {
				first[c.Name] = c
			}
		}
		columns := make(map[string]V, len(t.Schema))
		for _, e := range t.Schema {
			col, ok := first[e.Name]
			if !ok {
				col.Type = TypeString
			}
			columns[e.Name] = l.column(col)
		}
		return l.Obj("", map[string]V{"schema": l.Schema(t.Schema), "columns": l.Obj("", columns)})
	case Ref:
		return l.Obj("", map[string]V{"schema": l.Arr([]V{}), "ref": l.Str(s.Name)})
	}
	return l.Null
}

var litTag = map[string]string{
	TypeInt: "Int", TypeFloat: "Float", TypeBool: "Bool",
	TypeString: "Str", TypeDate: "Date", TypeTimestamp: "Timestamp", TypeDecimal: "Decimal",
}

// rounding lowers the rounding policy: the mode's spelling and the scale slot
// (an int, or {"$param":"<name>"}).
func (l Lowering[V]) rounding(r Rounding) V {
	var scale V = l.Int(int64(r.Scale))
	if r.ScaleParam != "" {
		scale = l.Obj("", map[string]V{"$param": l.Str(r.ScaleParam)})
	}
	return l.Obj("", map[string]V{"mode": l.Str(r.Mode), "scale": scale})
}

func (l Lowering[V]) literal(c Cell) V {
	if c.Kind == "null" {
		return l.Obj("Null", map[string]V{})
	}
	return l.Obj(litTag[c.Kind], map[string]V{"value": l.scalar(c)})
}

// Expr lowers a ColExpr.
func (l Lowering[V]) Expr(e ColExpr) V {
	switch x := e.(type) {
	case Col:
		return l.Obj("col", map[string]V{"name": l.Str(x.Name)})
	case Lit:
		return l.Obj("lit", map[string]V{"cell": l.literal(x.Cell)})
	case Binary:
		return l.Obj("binary", map[string]V{"op": l.Str(x.Op), "left": l.Expr(x.Left), "right": l.Expr(x.Right)})
	case Not:
		return l.Obj("not", map[string]V{"expr": l.Expr(x.Expr)})
	case Coalesce:
		exprs := make([]V, len(x.Exprs))
		for i, e := range x.Exprs {
			exprs[i] = l.Expr(e)
		}
		return l.Obj("coalesce", map[string]V{"exprs": l.Arr(exprs)})
	case Case:
		cases := make([]V, len(x.Cases))
		for i, wt := range x.Cases {
			cases[i] = l.Obj("", map[string]V{"when": l.Expr(wt.When), "then": l.Expr(wt.Then)})
		}
		return l.Obj("case", map[string]V{"cases": l.Arr(cases), "else": l.Expr(x.ElseExpr)})
	case Cast:
		return l.Obj("cast", map[string]V{"type": l.Str(x.Type), "expr": l.Expr(x.Expr)})
	case ApplyFn:
		args := make([]V, len(x.Args))
		for i, a := range x.Args {
			args[i] = l.Expr(a)
		}
		return l.Obj("apply", map[string]V{"fn": l.Str(x.Fn), "args": l.Arr(args)})
	case Param:
		return l.Obj("param", map[string]V{"name": l.Str(x.Name)})
	case InList:
		items := make([]V, len(x.Items))
		for i, it := range x.Items {
			items[i] = l.Expr(it)
		}
		return l.Obj("in", map[string]V{"expr": l.Expr(x.Subject), "items": l.Arr(items)})
	case InParam:
		return l.Obj("in", map[string]V{"expr": l.Expr(x.Subject), "param": l.Str(x.Name)})
	case IsNull:
		return l.Obj("isNull", map[string]V{"expr": l.Expr(x.Expr)})
	case Quotient:
		return l.Obj("quotient", map[string]V{
			"dividend": l.Expr(x.Dividend), "divisor": l.Expr(x.Divisor), "rounding": l.rounding(x.Rounding),
		})
	case Rounded:
		return l.Obj("rounded", map[string]V{"expr": l.Expr(x.Expr), "rounding": l.rounding(x.Rounding)})
	case Convert:
		return l.Obj("convert", map[string]V{"expr": l.Expr(x.Expr), "unit": l.Str(x.Unit.String())})
	}
	return l.Null
}

func (l Lowering[V]) pair(p Pair) V {
	return l.Obj("", map[string]V{"a": l.Str(p.A), "b": l.Str(p.B)})
}

// order lowers one sort key. 0.28.0 — the member is `column`, not `col`: a member whose only honest name is "the
// column" is spelled out in full. `col` remains a decode alias and is never emitted.
func (l Lowering[V]) order(o OrderKey) V {
	return l.Obj("", map[string]V{"column": l.Str(o.Col), "dir": l.Str(o.Dir)})
}

func (l Lowering[V]) texts(xs []string) V {
	arr := make([]V, len(xs))
	for i, s := range xs {
		arr[i] = l.Str(s)
	}
	return l.Arr(arr)
}

// Transform lowers one pipeline step.
func (l Lowering[V]) Transform(t Transform) V {
	switch v := t.(type) {
	case Filter:
		return l.Obj("filter", map[string]V{"pred": l.Expr(v.Pred)})
	case Project:
		cols := make([]V, len(v.Cols))
		for i, p := range v.Cols {
			cols[i] = l.pair(p)
		}
		// 0.28.0 — `columns`, not `cols`, for the reason `order` above states.
		return l.Obj("project", map[string]V{"columns": l.Arr(cols)})
	case Derive:
		return l.Obj("derive", map[string]V{"name": l.Str(v.Name), "expr": l.Expr(v.Expr)})
	case GroupBy:
		aggs := make([]V, len(v.Aggs))
		for i, a := range v.Aggs {
			aggs[i] = l.Obj("", map[string]V{"name": l.Str(a.Name), "fn": l.Str(a.Fn), "of": l.Str(a.Of)})
		}
		return l.Obj("groupBy", map[string]V{"keys": l.texts(v.Keys), "aggs": l.Arr(aggs)})
	case Join:
		on := make([]V, len(v.On))
		for i, p := range v.On {
			on[i] = l.pair(p)
		}
		return l.Obj("join", map[string]V{"source": l.Source(v.Source), "on": l.Arr(on), "how": l.Str(v.How)})
	case Window:
		s := v.Spec
		ob := make([]V, len(s.OrderBy))
		for i, o := range s.OrderBy {
			ob[i] = l.order(o)
		}
		return l.Obj("window", map[string]V{
			"partitionBy": l.texts(s.PartitionBy), "orderBy": l.Arr(ob), "fn": l.Str(s.Fn), "of": l.Str(s.Of), "as": l.Str(s.As),
		})
	case Pivot:
		s := v.Spec
		return l.Obj("pivot", map[string]V{"index": l.texts(s.Index), "on": l.Str(s.On), "values": l.Str(s.Values), "agg": l.Str(s.Agg)})
	case Unpivot:
		return l.Obj("unpivot", map[string]V{"idVars": l.texts(v.IDVars), "valueVars": l.texts(v.ValueVars)})
	case Sort:
		by := make([]V, len(v.By))
		for i, o := range v.By {
			by[i] = l.order(o)
		}
		return l.Obj("sort", map[string]V{"by": l.Arr(by)})
	case Distinct:
		return l.Obj("distinct", map[string]V{})
	case Limit:
		return l.Obj("limit", map[string]V{"n": l.Int(int64(v.N)), "offset": l.Int(int64(v.Offset))})
	case Union:
		return l.Obj("union", map[string]V{"source": l.Source(v.Source)})
	case Intersect:
		return l.Obj("intersect", map[string]V{"source": l.Source(v.Source)})
	case Except:
		return l.Obj("except", map[string]V{"source": l.Source(v.Source)})
	}
	return l.Null
}
