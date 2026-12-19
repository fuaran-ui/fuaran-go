package dataframe

import (
	"math"
	"sort"
	"strings"
)

func toLower(s string) string { return strings.ToLower(s) }
func toUpper(s string) string { return strings.ToUpper(s) }

// evalFilter checks the predicate's units over the schema before any row, then
// evaluates the resolved predicate.
func evalFilter(f Frame, written ColExpr) (Frame, *EvalError) {
	_, pred, ue := resolveUnits("filter", f.Cols, written)
	if ue != nil {
		return Frame{}, ue
	}
	var kept []row
	for _, r := range f.Rows {
		c, e := evalExpr(f.Cols, r, pred)
		if e != nil {
			return Frame{}, e
		}
		if c.Kind == TypeBool && c.Value.(bool) {
			kept = append(kept, r)
		}
	}
	return Frame{Cols: f.Cols, Rows: kept}, nil
}

// repeatedOutput takes each output column's name beside what produced it, in
// output order, and refuses the first name an earlier output already took — a
// table cannot hold two columns of one name (the reference's D35, Phase 468:
// project, groupBy, unpivot and pivot all ask this one check, after every name
// the verb resolves and before any row is read). nil is distinct names.
func repeatedOutput(verb string, outs [][2]string) *EvalError {
	seen := make(map[string]string, len(outs))
	for _, o := range outs {
		if first, ok := seen[o[0]]; ok {
			return evalErr(TypeError, verb+" output '"+o[0]+"' is named twice, by "+first+" and by "+o[1]+
				"; give each output a name of its own")
		}
		seen[o[0]] = o[1]
	}
	return nil
}

func evalProject(f Frame, pairs []Pair) (Frame, *EvalError) {
	type resolved struct {
		out string
		idx int
	}
	res := make([]resolved, 0, len(pairs))
	for _, p := range pairs {
		i := colIndex(f.Cols, p.A)
		if i < 0 {
			return Frame{}, unknownColumn(p.A, f.Cols)
		}
		res = append(res, resolved{out: p.B, idx: i})
	}
	outs := make([][2]string, len(pairs))
	for i, p := range pairs {
		outs[i] = [2]string{p.B, "the projection of '" + p.A + "'"}
	}
	if e := repeatedOutput("project", outs); e != nil {
		return Frame{}, e
	}
	cols := make(Schema, len(res))
	for i, r := range res {
		// A projection renames a column and states nothing new about it.
		cols[i] = renamed(f.Cols[r.idx], r.out)
	}
	rows := make([]row, len(f.Rows))
	for ri, r := range f.Rows {
		nr := make(row, len(res))
		for ci, rc := range res {
			nr[ci] = r[rc.idx]
		}
		rows[ri] = nr
	}
	return Frame{Cols: cols, Rows: rows}, nil
}

// evalDerive checks its expression's units and types its column by THE
// derived-column rule (typing.go): both read off the schema before any row, so a
// derive refused statically is refused on every frame, an empty one included,
// and a decided one carries its type, and its unit, whatever rows the frame
// holds. The column's entry is its own: its name, its type and the derived unit.
func evalDerive(f Frame, name string, written ColExpr) (Frame, *EvalError) {
	unit, expr, ue := resolveUnits("derive '"+name+"'", f.Cols, written)
	if ue != nil {
		return Frame{}, ue
	}
	dt := deriveTyping(f.Cols, expr)
	if dt.kind == derivedRefused {
		return Frame{}, floatBesideDecimal(name)
	}
	newCells := make([]Cell, len(f.Rows))
	for ri, r := range f.Rows {
		c, e := evalExpr(f.Cols, r, expr)
		if e != nil {
			return Frame{}, e
		}
		newCells[ri] = c
	}
	ty, te := columnTypeBy(dt, name, newCells)
	if te != nil {
		return Frame{}, te
	}
	i := colIndex(f.Cols, name)
	if i >= 0 {
		cols := append(Schema(nil), f.Cols...)
		cols[i] = stated(unit, SchemaEntry{Name: cols[i].Name, Type: ty})
		rows := make([]row, len(f.Rows))
		for ri, r := range f.Rows {
			nr := append(row(nil), r...)
			nr[i] = newCells[ri]
			rows[ri] = nr
		}
		return Frame{Cols: cols, Rows: rows}, nil
	}
	cols := append(append(Schema(nil), f.Cols...), stated(unit, SchemaEntry{Name: name, Type: ty}))
	rows := make([]row, len(f.Rows))
	for ri, r := range f.Rows {
		rows[ri] = append(append(row(nil), r...), newCells[ri])
	}
	return Frame{Cols: cols, Rows: rows}, nil
}

func evalGroupBy(f Frame, keys []string, aggs []Agg) (Frame, *EvalError) {
	idxs := make([]int, len(keys))
	for j, k := range keys {
		i := colIndex(f.Cols, k)
		if i < 0 {
			return Frame{}, unknownColumn(k, f.Cols)
		}
		idxs[j] = i
	}
	var order []string
	keyCells := map[string][]Cell{}
	groups := map[string][]row{}
	for _, r := range f.Rows {
		kc := make([]Cell, len(idxs))
		for j, i := range idxs {
			kc[j] = r[i]
		}
		k := rowKey(kc)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
			keyCells[k] = kc
		}
		groups[k] = append(groups[k], r)
	}
	type resolved struct {
		a   Agg
		ty  string
		idx int
	}
	res := make([]resolved, 0, len(aggs))
	for _, a := range aggs {
		ty := colType(f.Cols, a.Of)
		if ty == "" {
			return Frame{}, unknownColumn(a.Of, f.Cols)
		}
		res = append(res, resolved{a: a, ty: ty, idx: colIndex(f.Cols, a.Of)})
	}
	outs := make([][2]string, 0, len(keys)+len(aggs))
	for _, k := range keys {
		outs = append(outs, [2]string{k, "the key '" + k + "'"})
	}
	for _, a := range aggs {
		outs = append(outs, [2]string{a.Name, "the aggregate over '" + a.Of + "'"})
	}
	if e := repeatedOutput("groupBy", outs); e != nil {
		return Frame{}, e
	}
	cols := make(Schema, 0, len(keys)+len(res))
	// A key keeps its entry; an aggregate's column keeps its source's unit, a
	// count none.
	for _, i := range idxs {
		cols = append(cols, f.Cols[i])
	}
	for _, rc := range res {
		cols = append(cols, stated(aggregateUnit(rc.a.Fn, colUnit(f.Cols, rc.a.Of)), SchemaEntry{Name: rc.a.Name, Type: aggType(rc.a.Fn, rc.ty)}))
	}
	rows := make([]row, 0, len(order))
	for _, k := range order {
		grp := groups[k]
		r := append(row(nil), keyCells[k]...)
		for _, rc := range res {
			cellsOf := make([]Cell, len(grp))
			for gi, gr := range grp {
				cellsOf[gi] = gr[rc.idx]
			}
			c, e := aggCells(rc.a.Fn, rc.ty, cellsOf)
			if e != nil {
				return Frame{}, e
			}
			r = append(r, c)
		}
		rows = append(rows, r)
	}
	return Frame{Cols: cols, Rows: rows}, nil
}

func evalSort(f Frame, by []OrderKey) Frame {
	rows := append([]row(nil), f.Rows...)
	sort.SliceStable(rows, func(i, j int) bool {
		return rowKeyCompare(f.Cols, by, rows[i], rows[j]) < 0
	})
	return Frame{Cols: f.Cols, Rows: rows}
}

func evalDistinct(f Frame) Frame {
	seen := map[string]bool{}
	var out []row
	for _, r := range f.Rows {
		k := rowKey(r)
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	return Frame{Cols: f.Cols, Rows: out}
}

func evalLimit(f Frame, n, offset int) Frame {
	start := clampInt(offset, 0, len(f.Rows))
	take := n
	if take < 0 {
		take = 0
	}
	end := clampInt(start+take, start, len(f.Rows))
	return Frame{Cols: f.Cols, Rows: f.Rows[start:end]}
}

func evalJoin(f, right Frame, on []Pair, how string) (Frame, *EvalError) {
	li := make([]int, 0, len(on))
	ri := make([]int, 0, len(on))
	for _, p := range on {
		il := colIndex(f.Cols, p.A)
		if il < 0 {
			return Frame{}, unknownColumn(p.A, f.Cols)
		}
		ir := colIndex(right.Cols, p.B)
		if ir < 0 {
			return Frame{}, unknownColumn(p.B, right.Cols)
		}
		li = append(li, il)
		ri = append(ri, ir)
	}
	// A key pair is an equality, so the comparison's rule holds it: two stated
	// units must be one unit.
	for _, p := range on {
		lu, ru := colUnit(f.Cols, p.A), colUnit(right.Cols, p.B)
		if lu != nil && ru != nil && !lu.Equal(*ru) {
			return Frame{}, unitMismatch("join key '"+p.A+"' = '"+p.B+"'",
				Binary{Op: "eq", Left: Col{Name: p.A}, Right: Col{Name: p.B}}, lu.String(), ru.String())
		}
	}
	keyMatch := func(lr, rr row) bool {
		for k := range li {
			if !cellEq(lr[li[k]], rr[ri[k]]) {
				return false
			}
		}
		return true
	}
	leftNames := map[string]bool{}
	for _, e := range f.Cols {
		leftNames[e.Name] = true
	}
	rightCols := make(Schema, len(right.Cols))
	for i, e := range right.Cols {
		name := e.Name
		if leftNames[name] {
			name += "_right"
		}
		rightCols[i] = renamed(e, name)
	}
	outCols := append(append(Schema(nil), f.Cols...), rightCols...)
	leftNulls := make(row, len(f.Cols))
	rightNulls := make(row, len(right.Cols))
	for i := range leftNulls {
		leftNulls[i] = Null
	}
	for i := range rightNulls {
		rightNulls[i] = Null
	}
	var out []row
	for _, lr := range f.Rows {
		var matches []row
		for _, rr := range right.Rows {
			if keyMatch(lr, rr) {
				matches = append(matches, rr)
			}
		}
		if len(matches) == 0 {
			if how == "left" || how == "outer" {
				out = append(out, append(append(row(nil), lr...), rightNulls...))
			}
		} else {
			for _, rr := range matches {
				out = append(out, append(append(row(nil), lr...), rr...))
			}
		}
	}
	if how == "right" || how == "outer" {
		for _, rr := range right.Rows {
			matched := false
			for _, lr := range f.Rows {
				if keyMatch(lr, rr) {
					matched = true
					break
				}
			}
			if !matched {
				out = append(out, append(append(row(nil), leftNulls...), rr...))
			}
		}
	}
	return Frame{Cols: outCols, Rows: out}, nil
}

func evalUnion(f, other Frame) (Frame, *EvalError) {
	if !strSliceEq(available(f.Cols), available(other.Cols)) {
		return Frame{}, evalErr(JoinError, "union requires matching column names")
	}
	// The unit is the left's, the right's where only the right states one; two
	// stated units are refused.
	cols := make(Schema, len(f.Cols))
	for i := range f.Cols {
		c, ue := unitsAgree("union column", f.Cols[i], other.Cols[i])
		if ue != nil {
			return Frame{}, ue
		}
		cols[i] = c
	}
	return Frame{Cols: cols, Rows: append(append([]row(nil), f.Rows...), other.Rows...)}, nil
}

// evalSetOp keeps the left rows whose full row does (intersect) or does not
// (except) appear in other, in the left's order and multiplicity. Row identity
// is the grouping key, so a null matches a null and 1.50 matches 1.5.
func evalSetOp(verb string, keepPresent bool, f, other Frame) (Frame, *EvalError) {
	if !strSliceEq(available(f.Cols), available(other.Cols)) {
		return Frame{}, evalErr(JoinError, verb+" requires matching column names")
	}
	// Row identity across two units is the comparison's error; the left schema
	// is what the answer keeps.
	for i := range f.Cols {
		if _, ue := unitsAgree(verb+" column", f.Cols[i], other.Cols[i]); ue != nil {
			return Frame{}, ue
		}
	}
	present := make(map[string]bool, len(other.Rows))
	for _, r := range other.Rows {
		present[rowKey(r)] = true
	}
	var kept []row
	for _, r := range f.Rows {
		if present[rowKey(r)] == keepPresent {
			kept = append(kept, r)
		}
	}
	return Frame{Cols: f.Cols, Rows: kept}, nil
}

func strSliceEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func evalWindow(f Frame, spec WindowSpec) (Frame, *EvalError) {
	ofIdx := colIndex(f.Cols, spec.Of)
	if ofIdx < 0 && spec.Fn != "rowNumber" && spec.Fn != "rank" {
		return Frame{}, unknownColumn(spec.Of, f.Cols)
	}
	sourceIsDecimal := colType(f.Cols, spec.Of) == TypeDecimal
	var partIdx []int
	for _, p := range spec.PartitionBy {
		if i := colIndex(f.Cols, p); i >= 0 {
			partIdx = append(partIdx, i)
		}
	}
	partKey := func(r row) string {
		kc := make([]Cell, len(partIdx))
		for j, i := range partIdx {
			kc[j] = r[i]
		}
		return rowKey(kc)
	}
	type indexed struct {
		orig int
		r    row
	}
	var order []string
	partitions := map[string][]indexed{}
	for i, r := range f.Rows {
		k := partKey(r)
		if _, ok := partitions[k]; !ok {
			order = append(order, k)
		}
		partitions[k] = append(partitions[k], indexed{orig: i, r: r})
	}
	valueAt := func(r row) Cell {
		if ofIdx >= 0 {
			return r[ofIdx]
		}
		return Null
	}
	computed := make([]Cell, len(f.Rows))
	for _, k := range order {
		members := append([]indexed(nil), partitions[k]...)
		sort.SliceStable(members, func(i, j int) bool {
			return rowKeyCompare(f.Cols, spec.OrderBy, members[i].r, members[j].r) < 0
		})
		vals := make([]Cell, len(members))
		for i, m := range members {
			vals[i] = valueAt(m.r)
		}
		n := len(members)
		outs := make([]Cell, n)
		switch spec.Fn {
		case "rowNumber":
			for i := range outs {
				outs[i] = CellInt(int64(i + 1))
			}
		case "rank":
			acc := int64(0)
			for i := range members {
				if i == 0 {
					acc++
				} else if rowKeyCompare(f.Cols, spec.OrderBy, members[i-1].r, members[i].r) != 0 {
					acc++
				}
				outs[i] = CellInt(acc)
			}
		case "lag":
			outs[0] = Null
			for i := 1; i < n; i++ {
				outs[i] = vals[i-1]
			}
		case "lead":
			for i := 0; i < n-1; i++ {
				outs[i] = vals[i+1]
			}
			if n > 0 {
				outs[n-1] = Null
			}
		case "cumulSum":
			if sourceIsDecimal {
				// Over a decimal column the running total is EXACT and a decimal,
				// as sum over one is — never a float in silence.
				total := "0"
				for i, v := range vals {
					if x, ok := decimalText(v); ok {
						if t, ok := DecimalAdd(total, x); ok {
							total = t
						}
					}
					outs[i] = Cell{Kind: TypeDecimal, Value: total}
				}
				break
			}
			total := 0.0
			for i, v := range vals {
				if x, ok := asNum(v); ok {
					total += x
				}
				outs[i] = CellFloat(total)
			}
		default: // rollingMean
			for i := 0; i < n; i++ {
				lo := i - 2
				if lo < 0 {
					lo = 0
				}
				var nums []float64
				for _, v := range vals[lo : i+1] {
					if x, ok := asNum(v); ok {
						nums = append(nums, x)
					} else if v.Kind == TypeDecimal {
						// A window's MEAN over a decimal is a float, as mean over one
						// is: each value at its nearest float.
						if x, ok := DecimalToFloat(v.Value.(string)); ok {
							nums = append(nums, x)
						}
					}
				}
				if len(nums) == 0 {
					outs[i] = Null
				} else {
					var s float64
					finite := true
					for _, x := range nums {
						s += x
						finite = finite && !math.IsInf(x, 0) && !math.IsNaN(x)
					}
					if math.IsInf(s, 0) && finite {
						// fuaran-core#623: a window total that left the range while
						// every value is finite is summed again at a quarter (exact
						// for a normal value), divided, and scaled back by four.
						var q float64
						for _, x := range nums {
							q += x * 0.25
						}
						outs[i] = CellFloat(q / float64(len(nums)) * 4)
					} else {
						outs[i] = CellFloat(s / float64(len(nums)))
					}
				}
			}
		}
		for i, m := range members {
			computed[m.orig] = outs[i]
		}
	}
	var ty string
	switch {
	case spec.Fn == "rowNumber" || spec.Fn == "rank":
		ty = TypeInt
	case spec.Fn == "cumulSum" && sourceIsDecimal:
		ty = TypeDecimal
	case spec.Fn == "cumulSum" || spec.Fn == "rollingMean":
		ty = TypeFloat
	default:
		ty = colType(f.Cols, spec.Of)
		if ty == "" {
			ty = TypeString
		}
	}
	cols := append(append(Schema(nil), f.Cols...), stated(windowUnit(spec.Fn, colUnit(f.Cols, spec.Of)), SchemaEntry{Name: spec.As, Type: ty}))
	rows := make([]row, len(f.Rows))
	for ri, r := range f.Rows {
		rows[ri] = append(append(row(nil), r...), computed[ri])
	}
	return Frame{Cols: cols, Rows: rows}, nil
}

func evalPivot(f Frame, spec PivotSpec) (Frame, *EvalError) {
	idxIdx := make([]int, 0, len(spec.Index))
	for _, n := range spec.Index {
		i := colIndex(f.Cols, n)
		if i < 0 {
			return Frame{}, unknownColumn(n, f.Cols)
		}
		idxIdx = append(idxIdx, i)
	}
	onIdx := colIndex(f.Cols, spec.On)
	if onIdx < 0 {
		return Frame{}, unknownColumn(spec.On, f.Cols)
	}
	valIdx := colIndex(f.Cols, spec.Values)
	if valIdx < 0 {
		return Frame{}, unknownColumn(spec.Values, f.Cols)
	}
	valType := f.Cols[valIdx].Type
	indexKeyCells := func(r row) []Cell {
		kc := make([]Cell, len(idxIdx))
		for j, i := range idxIdx {
			kc[j] = r[i]
		}
		return kc
	}
	// on-values: first-seen (structural dedup), then sorted by canonical string.
	var onValues []Cell
	seenOn := map[string]bool{}
	for _, r := range f.Rows {
		c := r[onIdx]
		if !isNull(c) {
			k := cellKey(c)
			if !seenOn[k] {
				seenOn[k] = true
				onValues = append(onValues, c)
			}
		}
	}
	sort.SliceStable(onValues, func(i, j int) bool { return cellString(onValues[i]) < cellString(onValues[j]) })
	outs := make([][2]string, 0, len(spec.Index)+len(onValues))
	for _, n := range spec.Index {
		outs = append(outs, [2]string{n, "the index column '" + n + "'"})
	}
	for _, ov := range onValues {
		t := cellString(ov)
		outs = append(outs, [2]string{t, "the column for the on value '" + t + "'"})
	}
	if e := repeatedOutput("pivot", outs); e != nil {
		return Frame{}, e
	}
	// index keys: first-appearance.
	var order [][]Cell
	seenKeys := map[string]bool{}
	for _, r := range f.Rows {
		kc := indexKeyCells(r)
		k := rowKey(kc)
		if !seenKeys[k] {
			seenKeys[k] = true
			order = append(order, kc)
		}
	}
	cols := make(Schema, 0, len(spec.Index)+len(onValues))
	// An index column keeps its entry; every value column is one aggregate of
	// Values, so each carries that aggregate's unit.
	for _, i := range idxIdx {
		cols = append(cols, f.Cols[i])
	}
	valueUnit := aggregateUnit(spec.Agg, colUnit(f.Cols, spec.Values))
	for _, ov := range onValues {
		cols = append(cols, stated(valueUnit, SchemaEntry{Name: cellString(ov), Type: aggType(spec.Agg, valType)}))
	}
	rows := make([]row, 0, len(order))
	for _, kc := range order {
		kk := rowKey(kc)
		r := append(row(nil), kc...)
		for _, ov := range onValues {
			var matching []Cell
			for _, fr := range f.Rows {
				if rowKey(indexKeyCells(fr)) == kk && cellEq(fr[onIdx], ov) {
					matching = append(matching, fr[valIdx])
				}
			}
			c, e := aggCells(spec.Agg, valType, matching)
			if e != nil {
				return Frame{}, e
			}
			r = append(r, c)
		}
		rows = append(rows, r)
	}
	return Frame{Cols: cols, Rows: rows}, nil
}

func evalUnpivot(f Frame, idVars, valueVars []string) (Frame, *EvalError) {
	idIdx := make([]int, 0, len(idVars))
	for _, n := range idVars {
		i := colIndex(f.Cols, n)
		if i < 0 {
			return Frame{}, unknownColumn(n, f.Cols)
		}
		idIdx = append(idIdx, i)
	}
	valIdx := make([]int, 0, len(valueVars))
	for _, n := range valueVars {
		i := colIndex(f.Cols, n)
		if i < 0 {
			return Frame{}, unknownColumn(n, f.Cols)
		}
		valIdx = append(valIdx, i)
	}
	outs := make([][2]string, 0, len(idVars)+2)
	for _, n := range idVars {
		outs = append(outs, [2]string{n, "the id column '" + n + "'"})
	}
	outs = append(outs, [2]string{"variable", "the unpivot's variable column"}, [2]string{"value", "the unpivot's value column"})
	if e := repeatedOutput("unpivot", outs); e != nil {
		return Frame{}, e
	}
	cols := make(Schema, 0, len(idVars)+2)
	for _, i := range idIdx {
		cols = append(cols, f.Cols[i])
	}
	// The value column is typed by the one derived-column rule, the value
	// columns being its arms: their declared types' join where the schema
	// decides it — over an empty frame too — and the melted cells only where it
	// does not.
	valTypes := make([]string, len(valIdx))
	for k, vi := range valIdx {
		valTypes[k] = f.Cols[vi].Type
	}
	dt := unpivotTyping(valTypes)
	if dt.kind == derivedRefused {
		return Frame{}, floatBesideDecimal("value")
	}
	var rows []row
	for _, r := range f.Rows {
		idCells := make([]Cell, len(idIdx))
		for j, i := range idIdx {
			idCells[j] = r[i]
		}
		for k, vi := range valIdx {
			nr := append(append(row(nil), idCells...), CellStr(valueVars[k]), r[vi])
			rows = append(rows, nr)
		}
	}
	valueAt := len(idIdx) + 1
	melted := make([]Cell, len(rows))
	for i, r := range rows {
		melted[i] = r[valueAt]
	}
	valType, te := columnTypeBy(dt, "value", melted)
	if te != nil {
		return Frame{}, te
	}
	cols = append(cols, SchemaEntry{Name: "variable", Type: TypeString},
		stated(sharedUnit(f.Cols, valueVars), SchemaEntry{Name: "value", Type: valType}))
	return Frame{Cols: cols, Rows: rows}, nil
}

// ── pipeline driver ──────────────────────────────────────────────────────────

// Resolver provides a Table for a named Ref source.
type Resolver func(name string) (Table, *EvalError)

// NoResolve refuses every Ref (embedded-only evaluation).
func NoResolve(name string) (Table, *EvalError) {
	return Table{}, evalErr(UnresolvedSource, "unresolved source ref: "+name)
}

func evalSource(resolve Resolver, src DataSource) (Table, *EvalError) {
	switch s := src.(type) {
	case Embedded:
		return s.Table, nil
	case Ref:
		return resolve(s.Name)
	}
	return Table{}, evalErr(UnresolvedSource, "unknown source")
}

func evalStep(resolve Resolver, f Frame, t Transform) (Frame, *EvalError) {
	switch v := t.(type) {
	case Filter:
		return evalFilter(f, v.Pred)
	case Project:
		return evalProject(f, v.Cols)
	case Derive:
		return evalDerive(f, v.Name, v.Expr)
	case GroupBy:
		return evalGroupBy(f, v.Keys, v.Aggs)
	case Sort:
		return evalSort(f, v.By), nil
	case Distinct:
		return evalDistinct(f), nil
	case Limit:
		return evalLimit(f, v.N, v.Offset), nil
	case Window:
		return evalWindow(f, v.Spec)
	case Pivot:
		return evalPivot(f, v.Spec)
	case Unpivot:
		return evalUnpivot(f, v.IDVars, v.ValueVars)
	case Join:
		t, e := evalSource(resolve, v.Source)
		if e != nil {
			return Frame{}, e
		}
		return evalJoin(f, toFrame(t), v.On, v.How)
	case Union:
		t, e := evalSource(resolve, v.Source)
		if e != nil {
			return Frame{}, e
		}
		return evalUnion(f, toFrame(t))
	case Intersect:
		t, e := evalSource(resolve, v.Source)
		if e != nil {
			return Frame{}, e
		}
		return evalSetOp("intersect", true, f, toFrame(t))
	case Except:
		t, e := evalSource(resolve, v.Source)
		if e != nil {
			return Frame{}, e
		}
		return evalSetOp("except", false, f, toFrame(t))
	}
	return Frame{}, evalErr(TypeError, "unknown Transform")
}

// EvalPipelineWith folds the pipeline over the input table; resolve provides
// any Ref source.
func EvalPipelineWith(resolve Resolver, pipeline []Transform, input Table) (Table, *EvalError) {
	f := toFrame(input)
	for _, step := range pipeline {
		next, e := evalStep(resolve, f, step)
		if e != nil {
			return Table{}, e
		}
		f = next
	}
	return ofFrame(f), nil
}

// EvalPipeline is the reference evaluator over embedded sources only (a Ref is
// UNRESOLVED_SOURCE).
func EvalPipeline(pipeline []Transform, input Table) (Table, *EvalError) {
	return EvalPipelineWith(NoResolve, pipeline, input)
}
