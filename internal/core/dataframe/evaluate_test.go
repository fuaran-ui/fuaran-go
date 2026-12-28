package dataframe

import (
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	canonical "github.com/Fuaran-Core/fuaran-core-go/json"
)

// A tiny two-column table: k=["a","b"], x=[1,2].
func sampleTable() Table {
	return Table{
		Schema:  Schema{{Name: "k", Type: TypeString}, {Name: "x", Type: TypeInt}},
		Columns: []Column{{Name: "k", Type: TypeString, Cells: []Cell{CellStr("a"), CellStr("b")}}, {Name: "x", Type: TypeInt, Cells: []Cell{CellInt(1), CellInt(2)}}},
	}
}

// EvalPipeline refuses a Ref source with UNRESOLVED_SOURCE (embedded-only).
func TestEvalPipelineRefUnresolved(t *testing.T) {
	pipeline := []Transform{Union{Source: Ref{Name: "other"}}}
	_, err := EvalPipeline(pipeline, sampleTable())
	if err == nil || err.Code != UnresolvedSource {
		t.Fatalf("expected UNRESOLVED_SOURCE, got %v", err)
	}
}

// EvalPipelineWith threads a resolver so a Ref join succeeds.
func TestEvalPipelineWithResolver(t *testing.T) {
	right := Table{
		Schema:  Schema{{Name: "k", Type: TypeString}, {Name: "y", Type: TypeInt}},
		Columns: []Column{{Name: "k", Type: TypeString, Cells: []Cell{CellStr("a")}}, {Name: "y", Type: TypeInt, Cells: []Cell{CellInt(9)}}},
	}
	resolve := func(name string) (Table, *EvalError) { return right, nil }
	pipeline := []Transform{Join{Source: Ref{Name: "r"}, On: []Pair{{A: "k", B: "k"}}, How: "inner"}}
	out, err := EvalPipelineWith(resolve, pipeline, sampleTable())
	if err != nil {
		t.Fatalf("join with resolver: %v", err)
	}
	if len(out.Columns) == 0 || len(out.Columns[0].Cells) != 1 {
		t.Fatalf("expected one inner-join row, got %d cols", len(out.Columns))
	}
}

// Totality: an unknown column surfaces a typed error, never a panic.
func TestEvalUnknownColumnTotality(t *testing.T) {
	pipeline := []Transform{Filter{Pred: Binary{Op: "gt", Left: Col{Name: "nope"}, Right: Lit{Cell: CellInt(0)}}}}
	_, err := EvalPipeline(pipeline, sampleTable())
	if err == nil || err.Code != UnknownColumn {
		t.Fatalf("expected UNKNOWN_COLUMN, got %v", err)
	}
}

// Null propagates through arithmetic (Kleene): null + 1 == null.
func TestArithNullPropagates(t *testing.T) {
	got, err := arith("add", Null, CellInt(1))
	if err != nil || !isNull(got) {
		t.Fatalf("null + 1 should be null, got %v (err %v)", got, err)
	}
}

// int + int stays int; any float widens.
func TestArithIntStaysInt(t *testing.T) {
	sum, _ := arith("add", CellInt(2), CellInt(3))
	if sum.Kind != TypeInt || sum.Value.(int64) != 5 {
		t.Fatalf("2+3 should be int 5, got %v", sum)
	}
	wide, _ := arith("add", CellInt(2), CellFloat(0.5))
	if wide.Kind != TypeFloat || wide.Value.(float64) != 2.5 {
		t.Fatalf("2+0.5 should widen to float 2.5, got %v", wide)
	}
}

// Division by zero is null, not an error.
func TestDivByZeroIsNull(t *testing.T) {
	got, err := arith("div", CellInt(1), CellInt(0))
	if err != nil || !isNull(got) {
		t.Fatalf("1/0 should be null, got %v (err %v)", got, err)
	}
}

// Phase 2206: timestamp cells order by the instant, not by their canonical text. A whole second
// is written without a fraction, so "…:00Z" and "…:00.5Z" would order backwards byte-for-byte.
func TestCompareCellsTimestampOrdersByInstant(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2025-07-08T18:40:00Z", "2025-07-08T18:40:00.5Z", -1},
		{"2025-07-08T18:40:00.5Z", "2025-07-08T18:40:00Z", 1},
		{"2025-07-08T18:40:00.12Z", "2025-07-08T18:40:00.123456789Z", -1},
		{"2025-07-08T18:40:00.9Z", "2025-07-08T18:40:01Z", -1},
		{"2025-07-08T18:40:00.5Z", "2025-07-08T18:40:00.5Z", 0},
	}
	for _, c := range cases {
		got, ok := compareCells(CellTimestamp(c.a), CellTimestamp(c.b))
		if !ok || got != c.want {
			t.Fatalf("compareCells(%s, %s) = %d, %v; want %d", c.a, c.b, got, ok, c.want)
		}
	}
}

// Phase 2400: the rows of the power functions' special-value table the wire
// cannot carry (a NaN or an infinity), the pinned product tree past the cube,
// and the int32 band an int power stays inside.
func TestPowerFunctionsOffTheWire(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	isNaN := func(c Cell) bool { f, ok := c.Value.(float64); return ok && math.IsNaN(f) }
	for _, c := range []struct {
		name string
		got  Cell
		want func(Cell) bool
	}{
		{"pow(1, NaN) is NaN", powFloat(1, nan), isNaN},
		{"pow(NaN, 0) is NaN", powFloat(nan, 0), isNaN},
		{"pow(-1, Inf) is 1", powFloat(-1, inf), func(c Cell) bool { return c == CellFloat(1) }},
		{"pow(-1, -Inf) is 1", powFloat(-1, -inf), func(c Cell) bool { return c == CellFloat(1) }},
		{"exp(NaN) is NaN", CellFloat(expHost(nan)), isNaN},
		{"exp above the edge is Inf", CellFloat(expHost(709.8)), func(c Cell) bool { return c == CellFloat(inf) }},
		{"ln(Inf) is Inf", logHost(math.Log, inf), func(c Cell) bool { return c == CellFloat(inf) }},
		{"log10(NaN) is NaN", logHost(math.Log10, nan), isNaN},
		{"a NaN base under an int exponent is NaN", mustApply(t, "pow", CellFloat(nan), CellInt(0)), isNaN},
		{"1e-300 to the -2 is null", mustApply(t, "pow", CellFloat(1e-300), CellInt(-2)), func(c Cell) bool { return isNull(c) }},
	} {
		if !c.want(c.got) {
			t.Errorf("%s: got %v", c.name, c.got)
		}
	}
	x := 1.1
	if powGo(x, 4) != (x*x)*(x*x) || powGo(x, 5) != x*((x*x)*(x*x)) {
		t.Errorf("the product tree past the cube is not the squaring tree")
	}
	if _, err := applyScalar("pow", []Cell{CellInt(46341), CellInt(2)}); err == nil {
		t.Errorf("46341^2 leaves the int32 band and must be refused")
	}
	if c, err := applyScalar("pow", []Cell{CellInt(-2), CellInt(31)}); err != nil || c != CellInt(-2147483648) {
		t.Errorf("(-2)^31 is the band's floor, got %v %v", c, err)
	}
}

func mustApply(t *testing.T, fn string, args ...Cell) Cell {
	t.Helper()
	c, err := applyScalar(fn, args)
	if err != nil {
		t.Fatalf("%s: %v", fn, err)
	}
	return c
}

// ── Phase 2208: units propagate and are checked ─────────────────────────────

func mustUnit(t *testing.T, text string) *Unit {
	t.Helper()
	u, r := ParseUnit(text)
	if r != nil {
		t.Fatalf("ParseUnit(%q): %v", text, r)
	}
	return &u
}

func strp(s string) *string { return &s }

// unitTable: d metres (labelled), t seconds, dk kilometres, n unitless and
// labelled, described, with an extension key.
func unitTable(t *testing.T, withUnits bool) Table {
	u := func(text string) *Unit {
		if !withUnits {
			return nil
		}
		return mustUnit(t, text)
	}
	return Table{
		Schema: Schema{
			{Name: "g", Type: TypeString},
			{Name: "d", Type: TypeInt, Unit: u("m"), Label: strp("Distance")},
			{Name: "t", Type: TypeFloat, Unit: u("s")},
			{Name: "dk", Type: TypeFloat, Unit: u("km")},
			{Name: "n", Type: TypeInt, Label: strp("Count"), Description: strp("How many"), Ext: map[string]string{"acme.k": "v"}},
		},
		Columns: []Column{
			{Name: "g", Type: TypeString, Cells: []Cell{CellStr("a"), CellStr("b")}},
			{Name: "d", Type: TypeInt, Cells: []Cell{CellInt(100), CellInt(200)}},
			{Name: "t", Type: TypeFloat, Cells: []Cell{CellFloat(4), CellFloat(8)}},
			{Name: "dk", Type: TypeFloat, Cells: []Cell{CellFloat(0.5), CellFloat(1)}},
			{Name: "n", Type: TypeInt, Cells: []Cell{CellInt(1), CellInt(2)}},
		},
	}
}

func outEntry(t *testing.T, pipeline []Transform, name string) SchemaEntry {
	t.Helper()
	out, err := EvalPipeline(pipeline, unitTable(t, true))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	for _, e := range out.Schema {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no output column %q", name)
	return SchemaEntry{}
}

func entryUnit(e SchemaEntry) string {
	if e.Unit == nil {
		return ""
	}
	return e.Unit.String()
}

func TestUnitAlgebraConversionFactor(t *testing.T) {
	num, den, ok := ConversionFactor(*mustUnit(t, "km/h"), *mustUnit(t, "m/s"))
	if !ok || num.String() != "5" || den.String() != "18" {
		t.Fatalf("km/h -> m/s = %v/%v (%v), want 5/18", num, den, ok)
	}
	if _, _, ok := ConversionFactor(*mustUnit(t, "m"), *mustUnit(t, "s")); ok {
		t.Fatal("m -> s converted")
	}
	if !CompatibleUnits(*mustUnit(t, "N"), *mustUnit(t, "kg.m/s2")) || CompatibleUnits(*mustUnit(t, "[GBP]"), *mustUnit(t, "[USD]")) {
		t.Fatal("dimension comparison is wrong")
	}
	if p, ok := PowUnit(*mustUnit(t, "m/s"), 2); !ok || p.String() != "m2/s2" {
		t.Fatalf("(m/s)^2 = %s", p.String())
	}
}

// KEPT: a projection and a join keep the whole entry.
func TestUnitEntryKept(t *testing.T) {
	e := outEntry(t, []Transform{Project{Cols: []Pair{{A: "n", B: "count"}}}}, "count")
	if e.Label == nil || *e.Label != "Count" || e.Description == nil || e.Ext["acme.k"] != "v" {
		t.Fatalf("projection dropped metadata: %+v", e)
	}
	j := outEntry(t, []Transform{Join{Source: Embedded{Table: unitTable(t, true)}, On: []Pair{{A: "g", B: "g"}}, How: "inner"}}, "d_right")
	if entryUnit(j) != "m" || j.Label == nil || *j.Label != "Distance" {
		t.Fatalf("join's right side dropped metadata: %+v", j)
	}
}

// DROPPED and UNIT-ONLY: a derive, an aggregate and a window build their own
// entry — the derived unit, no label.
func TestUnitEntryRebuilt(t *testing.T) {
	d := outEntry(t, []Transform{Derive{Name: "v", Expr: Col{Name: "d"}}}, "v")
	if entryUnit(d) != "m" || d.Label != nil {
		t.Fatalf("derive: %+v", d)
	}
	n := outEntry(t, []Transform{Derive{Name: "n2", Expr: Col{Name: "n"}}}, "n2")
	if n.HasMetadata() {
		t.Fatalf("derive over a labelled unitless column states metadata: %+v", n)
	}
	c := outEntry(t, []Transform{GroupBy{Keys: []string{"g"}, Aggs: []Agg{{Name: "c", Fn: "count", Of: "d"}, {Name: "s", Fn: "sum", Of: "d"}}}}, "c")
	if c.HasMetadata() {
		t.Fatalf("count states metadata: %+v", c)
	}
	s := outEntry(t, []Transform{GroupBy{Keys: []string{"g"}, Aggs: []Agg{{Name: "s", Fn: "sum", Of: "d"}}}}, "s")
	if entryUnit(s) != "m" || s.Label != nil {
		t.Fatalf("sum: %+v", s)
	}
	w := outEntry(t, []Transform{Window{Spec: WindowSpec{OrderBy: []OrderKey{{Col: "n", Dir: "asc"}}, Fn: "lag", Of: "d", As: "p"}}}, "p")
	if entryUnit(w) != "m" || w.Label != nil {
		t.Fatalf("window: %+v", w)
	}
}

// Go-red: each refusal is the UNIT check's — a UNIT_MISMATCH — and the same
// pipeline over the same data answers once the units are withdrawn.
func TestUnitMismatchIsTheUnitCheck(t *testing.T) {
	cases := map[string]Transform{
		"m + s":  Derive{Name: "x", Expr: Binary{Op: "add", Left: Col{Name: "d"}, Right: Col{Name: "t"}}},
		"km + m": Derive{Name: "x", Expr: Binary{Op: "add", Left: Col{Name: "dk"}, Right: Col{Name: "d"}}},
		"m > s":  Filter{Pred: Binary{Op: "gt", Left: Col{Name: "d"}, Right: Col{Name: "t"}}},
		"m to s": Derive{Name: "x", Expr: Convert{Expr: Col{Name: "d"}, Unit: *mustUnit(t, "s")}},
	}
	for what, step := range cases {
		if _, err := EvalPipeline([]Transform{step}, unitTable(t, true)); err == nil || err.Code != UnitMismatch {
			t.Errorf("%s: want UNIT_MISMATCH, got %v", what, err)
		}
		if _, err := EvalPipeline([]Transform{step}, unitTable(t, false)); err != nil {
			t.Errorf("%s without units: refused %v", what, err)
		}
	}
}

// A standard deviation over very small values, and over values whose squares
// overflow, answers the reference's figure (fuaran-core#623) on every path that
// computes one: a group, a pivot and a decimal column. No window function of this
// evaluator is a standard deviation; its rolling mean over the same small values
// is held beside them.
func TestStdDevOfSmallValues(t *testing.T) {
	keys := []Cell{CellStr("a"), CellStr("a"), CellStr("b"), CellStr("b"), CellStr("c"), CellStr("c")}
	table := func(ty string, cells []Cell) Table {
		return Table{
			Schema:  Schema{{Name: "k", Type: TypeString}, {Name: "y", Type: ty}},
			Columns: []Column{{Name: "k", Type: TypeString, Cells: keys[:len(cells)]}, {Name: "y", Type: ty, Cells: cells}},
		}
	}
	floats := table(TypeFloat, []Cell{CellFloat(1e-200), CellFloat(3e-200), CellFloat(2e-310), CellFloat(6e-310), CellFloat(1e200), CellFloat(-1e200)})
	zeros := "0." + strings.Repeat("0", 199)
	decimals := table(TypeDecimal, []Cell{{Kind: TypeDecimal, Value: zeros + "1"}, {Kind: TypeDecimal, Value: zeros + "3"}})
	group := GroupBy{Keys: []string{"k"}, Aggs: []Agg{{Name: "sd", Fn: "stddev", Of: "y"}}}
	pivot := Pivot{Spec: PivotSpec{On: "k", Values: "y", Agg: "stddev"}}
	window := Window{Spec: WindowSpec{PartitionBy: []string{"k"}, Fn: "rollingMean", Of: "y", As: "m"}}

	eval := func(step Transform, in Table) []Column {
		t.Helper()
		out, err := EvalPipeline([]Transform{step}, in)
		if err != nil {
			t.Fatalf("%T: %v", step, err)
		}
		return out.Columns
	}
	want := func(name string, got []Cell, expected ...float64) {
		t.Helper()
		if len(got) != len(expected) {
			t.Fatalf("%s: %d cells, want %d", name, len(got), len(expected))
		}
		for i, e := range expected {
			if got[i] != CellFloat(e) {
				t.Errorf("%s: row %d is %v, want %v", name, i, got[i], e)
			}
		}
	}
	want("group", eval(group, floats)[1].Cells, 1e-200, 2e-310, 1e200)
	pivoted := eval(pivot, floats)
	want("pivot a", pivoted[0].Cells, 1e-200)
	want("pivot b", pivoted[1].Cells, 2e-310)
	want("pivot c", pivoted[2].Cells, 1e200)
	want("decimal group", eval(group, decimals)[1].Cells, 1e-200)
	means := eval(window, floats)[2].Cells
	want("rolling mean", []Cell{means[1], means[3]}, 2e-200, 4e-310)
}

// Phase 2444: an integer result outside the int32 band is an OverflowError naming
// the operation and the exact result; its in-band neighbours answer as ints, and
// a null operand and a float beside an int are as they were.
func TestIntArithmeticStaysInsideInt32(t *testing.T) {
	expr := func(op string, l, r ColExpr) ColExpr {
		if op == "pow" || op == "abs" {
			args := []ColExpr{l, r}
			if op == "abs" {
				args = args[:1]
			}
			return ApplyFn{Fn: op, Args: args}
		}
		return Binary{Op: op, Left: l, Right: r}
	}
	// a is a column of the value and a null, b a literal, as a pipeline has them.
	derive := func(op string, a, b Cell) ([]Cell, *EvalError) {
		in := Table{
			Schema:  Schema{{Name: "a", Type: a.Kind}},
			Columns: []Column{{Name: "a", Type: a.Kind, Cells: []Cell{a, Null}}},
		}
		out, err := EvalPipeline([]Transform{Derive{Name: "o", Expr: expr(op, Col{Name: "a"}, Lit{Cell: b})}}, in)
		if err != nil {
			return nil, err
		}
		if out.Schema[1].Type != out.Columns[1].Cells[0].Kind {
			t.Errorf("%s: a %s column holds a %s cell", op, out.Schema[1].Type, out.Columns[1].Cells[0].Kind)
		}
		return out.Columns[1].Cells, nil
	}

	for _, c := range []struct {
		op    string
		a, b  int64
		exact string
	}{
		{"add", 2147483647, 1, "2147483648"},
		{"add", -2147483648, -1, "-2147483649"},
		{"sub", 2147483647, -1, "2147483648"},
		{"sub", -2147483648, 1, "-2147483649"},
		{"mul", -2147483648, -1, "2147483648"},
		{"mul", -65536, 32769, "-2147549184"},
		{"mul", 2147483647, 2147483647, "4611686014132420609"}, // past 2^53, and odd
		{"mul", 1 << 32, 1 << 32, "18446744073709551616"},      // 0 in a wrapped int64
		{"pow", 2, 31, "2147483648"},
		{"pow", -1291, 3, "-2151685171"},
		{"pow", 94906267, 2, "9007199515875289"},
		{"abs", -2147483648, 0, "2147483648"},
	} {
		want := EvalError{Code: OverflowError, Detail: c.op + " overflowed int32: " + c.exact}
		if got, err := derive(c.op, CellInt(c.a), CellInt(c.b)); err == nil || *err != want {
			t.Errorf("%s(%d, %d) = %v, %v; want %v", c.op, c.a, c.b, got, err, &want)
		}
		filter := Filter{Pred: Binary{Op: "gt", Left: expr(c.op, Lit{Cell: CellInt(c.a)}, Lit{Cell: CellInt(c.b)}), Right: Lit{Cell: CellInt(0)}}}
		if _, err := EvalPipeline([]Transform{filter}, sampleTable()); err == nil || *err != want {
			t.Errorf("a filter over %s(%d, %d): %v; want %v", c.op, c.a, c.b, err, &want)
		}
	}

	for _, c := range []struct {
		op         string
		a, b, want Cell
	}{
		{"add", CellInt(2147483646), CellInt(1), CellInt(2147483647)},
		{"add", CellInt(-2147483647), CellInt(-1), CellInt(-2147483648)},
		{"sub", CellInt(2147483646), CellInt(-1), CellInt(2147483647)},
		{"sub", CellInt(-2147483647), CellInt(1), CellInt(-2147483648)},
		{"mul", CellInt(65536), CellInt(32767), CellInt(2147418112)},
		{"mul", CellInt(65536), CellInt(-32768), CellInt(-2147483648)},
		{"mul", CellInt(2147483647), CellInt(-1), CellInt(-2147483647)},
		{"pow", CellInt(-2), CellInt(31), CellInt(-2147483648)},
		{"pow", CellInt(1290), CellInt(3), CellInt(2146689000)},
		{"pow", CellInt(-1290), CellInt(3), CellInt(-2146689000)},
		{"abs", CellInt(-2147483647), Null, CellInt(2147483647)},
		{"add", CellInt(2147483647), CellFloat(1), CellFloat(2147483648)},
		{"sub", CellInt(-2147483648), CellFloat(1), CellFloat(-2147483649)},
		{"mul", CellFloat(65536), CellInt(65536), CellFloat(4294967296)},
	} {
		if got, err := derive(c.op, c.a, c.b); err != nil || got[0] != c.want || !isNull(got[1]) {
			t.Errorf("%s(%v, %v) = %v, %v; want %v and a null", c.op, c.a, c.b, got, err, c.want)
		}
	}
}

// Phase 3265: an aggregate over finite values answers a finite figure or is
// refused by name. A sum past the float range or the int32 band is an
// OverflowError; a mean and a median past the range of their plain formula are
// taken another way. Each figure is the reference's, by a group and by a pivot.
func TestAggregatesPastTheirRange(t *testing.T) {
	aggregate := func(fn, ty string, cells []Cell) (Cell, *EvalError) {
		t.Helper()
		keys := make([]Cell, len(cells))
		for i := range keys {
			keys[i] = CellStr("a")
		}
		in := Table{
			Schema:  Schema{{Name: "k", Type: TypeString}, {Name: "y", Type: ty}},
			Columns: []Column{{Name: "k", Type: TypeString, Cells: keys}, {Name: "y", Type: ty, Cells: cells}},
		}
		group, groupErr := EvalPipeline([]Transform{GroupBy{Aggs: []Agg{{Name: "a", Fn: fn, Of: "y"}}}}, in)
		pivot, pivotErr := EvalPipeline([]Transform{Pivot{Spec: PivotSpec{On: "k", Values: "y", Agg: fn}}}, in)
		if groupErr != nil || pivotErr != nil {
			if groupErr == nil || pivotErr == nil || *groupErr != *pivotErr {
				t.Errorf("%s over %v: a group gives %v, a pivot %v", fn, cells, groupErr, pivotErr)
			}
			return Cell{}, groupErr
		}
		g, p := group.Columns[0].Cells[0], pivot.Columns[0].Cells[0]
		if !sameBits(g, p) {
			t.Errorf("%s over %v: a group answers %v, a pivot %v", fn, cells, g, p)
		}
		return g, nil
	}
	floats := func(xs ...float64) []Cell {
		out := make([]Cell, len(xs))
		for i, x := range xs {
			out[i] = CellFloat(x)
		}
		return out
	}
	ints := func(xs ...int64) []Cell {
		out := make([]Cell, len(xs))
		for i, x := range xs {
			out[i] = CellInt(x)
		}
		return out
	}
	const greatest = math.MaxFloat64
	inf, nan := math.Inf(1), math.NaN()
	// Twenty values of the greatest magnitude, whose deviation rounds past the range.
	var deviates []float64
	for _, sign := range "++++-++---+---+---++" {
		if sign == '+' {
			deviates = append(deviates, greatest)
		} else {
			deviates = append(deviates, -greatest)
		}
	}
	large := Cell{Kind: TypeDecimal, Value: "17" + strings.Repeat("0", 307)}

	// A decimal no float holds.
	past := "1" + strings.Repeat("0", 400)
	pastCells := []Cell{large, {Kind: TypeDecimal, Value: past}}

	for _, c := range []struct {
		fn, ty string
		cells  []Cell
		detail string
	}{
		{"mean", TypeDecimal, pastCells, "the decimal " + past + " is past the float range, and mean is a float"},
		{"median", TypeDecimal, pastCells, "the decimal " + past + " is past the float range, and median is a float"},
		{"stddev", TypeDecimal, pastCells, "the decimal " + past + " is past the float range, and stddev is a float"},
		{"sum", TypeFloat, floats(1.7e308, 1.7e308), "sum overflowed the float range"},
		{"sum", TypeFloat, floats(-1.7e308, -1.7e308), "sum overflowed the float range"},
		// A float total has no second form: one that left the range on the way is refused.
		{"sum", TypeFloat, floats(1.7e308, 1.7e308, -1.7e308), "sum overflowed the float range"},
		{"stddev", TypeFloat, floats(deviates...), "stddev overflowed the float range"},
		{"sum", TypeInt, ints(2147483647, 1), "sum overflowed int32: 2147483648"},
		{"sum", TypeInt, append(ints(-2147483648, -1), Null), "sum overflowed int32: -2147483649"},
	} {
		want := EvalError{Code: OverflowError, Detail: c.detail}
		if got, err := aggregate(c.fn, c.ty, c.cells); err == nil || *err != want {
			t.Errorf("%s over %v = %v, %v; want %v", c.fn, c.cells, got, err, &want)
		}
	}

	for _, c := range []struct {
		fn, ty string
		cells  []Cell
		want   Cell
	}{
		{"mean", TypeFloat, floats(1.7e308, 1.7e308), CellFloat(1.7e308)},
		{"mean", TypeFloat, append(floats(greatest, greatest, greatest), Null), CellFloat(greatest)},
		{"median", TypeFloat, floats(1.7e308, 1.7e308), CellFloat(1.7e308)},
		{"median", TypeFloat, floats(-1.7e308, -1, -1.7e308, -1.7e308), CellFloat(-1.7e308)},
		{"mean", TypeDecimal, []Cell{large, large}, CellFloat(1.7e308)},
		{"median", TypeDecimal, []Cell{large, large}, CellFloat(1.7e308)},
		{"sum", TypeInt, ints(2147483646, 1), CellInt(2147483647)},
		{"sum", TypeInt, ints(-2147483647, -1), CellInt(-2147483648)},
		{"sum", TypeInt, ints(2147483647, 1, -2), CellInt(2147483646)},
		// Below here nothing overflows over finite values, and every answer is as it was.
		{"sum", TypeFloat, floats(inf, 1.7e308, 1.7e308), CellFloat(inf)},
		{"sum", TypeFloat, floats(1.7e308, 1.7e308, -inf), CellFloat(nan)},
		{"sum", TypeFloat, floats(nan, 1), CellFloat(nan)},
		{"mean", TypeFloat, floats(-inf, 1), CellFloat(-inf)},
		{"mean", TypeFloat, floats(inf, -inf), CellFloat(nan)},
		{"median", TypeFloat, floats(1.7e308, inf), CellFloat(inf)},
		{"median", TypeFloat, floats(1, nan), CellFloat(nan)},
		{"stddev", TypeFloat, floats(1, inf), CellFloat(nan)},
		{"sum", TypeFloat, floats(0.1, 0.2, 0.3), CellFloat(0.6000000000000001)},
		{"mean", TypeFloat, floats(0.1, 0.2, 0.3), CellFloat(0.20000000000000004)},
		{"median", TypeFloat, floats(0.1, 0.2), CellFloat(0.15000000000000002)},
		{"mean", TypeInt, ints(2147483647, 2147483647), CellFloat(2147483647)},
		{"sum", TypeInt, []Cell{Null}, Null},
		{"sum", TypeFloat, []Cell{Null}, Null},
	} {
		if got, err := aggregate(c.fn, c.ty, c.cells); err != nil || !sameBits(got, c.want) {
			t.Errorf("%s over %v = %v, %v; want %v", c.fn, c.cells, got, err, c.want)
		}
	}
}

// sameBits is cell equality with every NaN one value.
func sameBits(a, b Cell) bool {
	x, okx := a.Value.(float64)
	y, oky := b.Value.(float64)
	if okx && oky {
		return math.Float64bits(x) == math.Float64bits(y) || (math.IsNaN(x) && math.IsNaN(y))
	}
	return a == b
}

// exprChecks is a test's two checks of an expression over a one-row table: that it
// is refused, by class and text, and that it answers.
func exprChecks(t *testing.T) (refused func(name string, e ColExpr, code, detail string), answers func(name string, e ColExpr, want Cell)) {
	in := Table{
		Schema:  Schema{{Name: "k", Type: TypeInt}},
		Columns: []Column{{Name: "k", Type: TypeInt, Cells: []Cell{CellInt(1)}}},
	}
	refused = func(name string, e ColExpr, code, detail string) {
		t.Helper()
		// Met where the cell would enter a column, and inside a filter.
		for _, step := range []Transform{Derive{Name: "o", Expr: e}, Filter{Pred: IsNull{Expr: e}}} {
			want := EvalError{Code: code, Detail: detail}
			if got, err := EvalPipeline([]Transform{step}, in); err == nil || *err != want {
				t.Errorf("%s = %v, %v; want %v", name, got, err, &want)
			}
		}
	}
	answers = func(name string, e ColExpr, want Cell) {
		t.Helper()
		got, err := EvalPipeline([]Transform{Derive{Name: "o", Expr: e}}, in)
		if err != nil || !sameBits(got.Columns[1].Cells[0], want) {
			t.Errorf("%s = %v, %v; want %v", name, got, err, want)
		}
	}
	return refused, answers
}

// Phase 3266: a cast to int, float, date and timestamp answers, or is refused, as
// the reference's is. A shared error vector says only that a pipeline is refused,
// so the class and the text are pinned here, with the values the wire has no
// number for.
func TestCastsAnswerAsTheReference(t *testing.T) {
	refused, answers := exprChecks(t)
	cast := func(ty string, c Cell) (string, ColExpr) {
		return fmt.Sprintf("cast %.40q to %s", fmt.Sprint(c.Value), ty), Cast{Type: ty, Expr: Lit{Cell: c}}
	}
	zeros, nines := strings.Repeat("0", 5000), strings.Repeat("9", 5000)

	for _, c := range []struct {
		ty           string
		cell         Cell
		code, detail string
	}{
		{TypeInt, CellFloat(math.NaN()), TypeError, "cannot cast a non-finite float to int"},
		{TypeInt, CellFloat(math.Inf(1)), TypeError, "cannot cast a non-finite float to int"},
		{TypeInt, CellFloat(math.Inf(-1)), TypeError, "cannot cast a non-finite float to int"},
		{TypeInt, CellFloat(2147483648.0), OverflowError, "float→int cast out of int32 range: 2147483648"},
		// The bound is on the float, before it is truncated.
		{TypeInt, CellFloat(2147483647.5), OverflowError, "float→int cast out of int32 range: 2147483647.5"},
		{TypeInt, CellFloat(-2147483648.5), OverflowError, "float→int cast out of int32 range: -2147483648.5"},
		{TypeInt, Cell{Kind: TypeDecimal, Value: "2147483648"}, OverflowError, "decimal→int cast out of int32 range: 2147483648"},
		{TypeInt, Cell{Kind: TypeDecimal, Value: "-2147483649"}, OverflowError, "decimal→int cast out of int32 range: -2147483649"},
		{TypeDate, CellTimestamp("2026-12-25"), TypeError, "cannot cast '2026-12-25' to date: not a canonical instant"},
		// Below here is a cast the phase does not name, which is refused as it was.
		{TypeInt, CellDate("2026-12-25"), TypeError, "cannot cast to int"},
		{TypeFloat, CellBool(true), TypeError, "cannot cast to float"},
		{TypeFloat, Cell{Kind: TypeDecimal, Value: "1" + zeros[:400]}, TypeError, "cannot cast decimal '1" + zeros[:400] + "' to float: outside the float range"},
		{TypeBool, CellStr("true"), TypeError, "cannot cast to bool"},
		{TypeDate, CellInt(1), TypeError, "cannot cast to date"},
		{TypeTimestamp, CellDate("2026-12-25"), TypeError, "cannot cast to timestamp"},
		{TypeTimestampMs, CellInt(1), TypeError, "cannot cast to timestamp"},
		{TypeDecimal, CellStr("1e3x"), TypeError, "cannot cast '1e3x' to decimal"},
		{TypeDecimal, CellFloat(math.Inf(1)), TypeError, "cannot cast a non-finite float to decimal"},
	} {
		name, e := cast(c.ty, c.cell)
		refused(name, e, c.code, c.detail)
	}

	text := func(ty, suffix string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			name, e := cast(ty, CellStr(s))
			refused(name, e, TypeError, "cannot cast '"+s+"' to "+suffix)
		}
	}
	text(TypeInt, "int",
		"", "+", "5.0", "1e3", "1_000", "0x10", "5 5", "--5", "5\x00", "2147483648",
		"-2147483649", "\u00a05", "\u20035", "\u00855", "\ufeff5", "\u0665", nines, zeros+"x",
	)
	text(TypeFloat, "float",
		"", ".", "1e", "+-5", "1_000", "0x10", "0x1p4", "inf", "-Inf", "5\x00", "NaN\x00",
		"- NaN", "\u00a05", "\u20035", "\u00855", "\ufeff5", "\u0665", "\u0130nfinity",
		"\u0131nfinity", "\u2003NaN", nines+"x",
	)
	text(TypeDate, "date: not a canonical YYYY-MM-DD",
		"", "2026-1-1", "2023-02-29", "2026-13-01", "2026-12-25T00:00:00Z", " 2026-12-25",
		"10000-01-01", "2026-12-2\u0665", "25/12/2026",
	)
	const ofUnit = "timestamp: not a canonical instant of its unit"
	text(TypeTimestamp, ofUnit,
		"2026-12-25", "2026-12-25T24:00:00Z", "2026-12-25T10:20:60Z",
		"2026-12-25T10:20:30+00:00", "2023-02-29T00:00:00Z", "2026-12-25T10:20:30.5Z",
	)
	text(TypeTimestampMs, ofUnit,
		"2026-12-25T10:20:30.50Z", "2026-12-25T10:20:30.Z", "2026-12-25T10:20:30.1234Z",
	)
	text(TypeTimestampUs, ofUnit,
		"2026-12-25T10:20:30.1234567Z",
	)
	text(TypeTimestampNs, ofUnit,
		"2026-12-25T10:20:30.1234567891Z",
	)

	for _, c := range []struct {
		ty         string
		cell, want Cell
	}{
		{TypeInt, CellFloat(2147483647.0), CellInt(2147483647)},
		{TypeInt, CellFloat(-2147483648.0), CellInt(-2147483648)},
		{TypeInt, CellFloat(-2.9), CellInt(-2)},
		{TypeInt, CellFloat(-0.5), CellInt(0)},
		// A decimal is truncated first, so its bound is on the integer.
		{TypeInt, Cell{Kind: TypeDecimal, Value: "2147483647.5"}, CellInt(2147483647)},
		{TypeInt, Cell{Kind: TypeDecimal, Value: "-2147483648.9"}, CellInt(-2147483648)},
		{TypeInt, CellStr(" \t\n\x0b\x0c\r+5 \t\n\x0b\x0c\r"), CellInt(5)},
		{TypeInt, CellStr("-2147483648"), CellInt(-2147483648)},
		{TypeInt, CellStr("-0"), CellInt(0)},
		{TypeInt, CellStr(zeros + "7"), CellInt(7)},
		{TypeFloat, CellStr(" \t\n\x0b\x0c\r-.5e1 \t\n\x0b\x0c\r"), CellFloat(-5.0)},
		{TypeFloat, CellStr("5."), CellFloat(5.0)},
		{TypeFloat, CellStr("1e999"), CellFloat(math.Inf(1))},
		{TypeFloat, CellStr("-1e999"), CellFloat(math.Inf(-1))},
		{TypeFloat, CellStr(nines), CellFloat(math.Inf(1))},
		{TypeFloat, CellStr("1e-999"), CellFloat(0.0)},
		{TypeFloat, CellStr("-1e-999"), CellFloat(math.Copysign(0, -1))},
		{TypeFloat, CellStr(zeros + "7"), CellFloat(7.0)},
		{TypeFloat, CellStr("nAn"), CellFloat(math.NaN())},
		{TypeFloat, CellStr("-NaN"), CellFloat(math.NaN())},
		{TypeFloat, CellStr(" Infinity "), CellFloat(math.Inf(1))},
		{TypeFloat, CellStr("+INFINITY"), CellFloat(math.Inf(1))},
		{TypeFloat, CellStr("-infinity"), CellFloat(math.Inf(-1))},
		{TypeDate, CellStr("0000-02-29"), CellDate("0000-02-29")},
		{TypeDate, CellStr("9999-12-31"), CellDate("9999-12-31")},
		{TypeDate, CellTimestamp("2026-12-25T23:59:59.999999999Z"), CellDate("2026-12-25")},
		{TypeDate, CellTimestamp("1969-12-31T23:59:59.5Z"), CellDate("1969-12-31")},
		{TypeTimestamp, CellStr("2026-12-25T10:20:30Z"), CellTimestamp("2026-12-25T10:20:30Z")},
		{TypeTimestampMs, CellStr("2026-12-25T10:20:30Z"), CellTimestamp("2026-12-25T10:20:30Z")},
		{TypeTimestampMs, CellStr("2026-12-25T10:20:30.123Z"), CellTimestamp("2026-12-25T10:20:30.123Z")},
		{TypeTimestampUs, CellStr("2026-12-25T10:20:30.123456Z"), CellTimestamp("2026-12-25T10:20:30.123456Z")},
		{TypeTimestampNs, CellStr("2026-12-25T10:20:30.123456789Z"), CellTimestamp("2026-12-25T10:20:30.123456789Z")},
		// Below here is a cast the phase does not name, which answers as it did.
		{TypeInt, CellInt(-3), CellInt(-3)},
		{TypeInt, CellBool(true), CellInt(1)},
		{TypeFloat, CellInt(3), CellFloat(3.0)},
		{TypeFloat, CellFloat(math.NaN()), CellFloat(math.NaN())},
		{TypeFloat, Cell{Kind: TypeDecimal, Value: "0.1"}, CellFloat(0.1)},
		{TypeBool, CellInt(2), CellBool(true)},
		{TypeDate, CellDate("2026-12-25"), CellDate("2026-12-25")},
		{TypeTimestamp, CellTimestamp("2026-12-25T10:20:30Z"), CellTimestamp("2026-12-25T10:20:30Z")},
		{TypeString, CellFloat(0.5), CellStr("0.5")},
		{TypeString, CellTimestamp("2026-12-25T10:20:30Z"), CellStr("2026-12-25T10:20:30Z")},
		{TypeDecimal, CellStr("12.50"), Cell{Kind: TypeDecimal, Value: "12.5"}},
		{TypeDecimal, CellFloat(0.1), Cell{Kind: TypeDecimal, Value: "0.1"}},
		{TypeInt, Null, Null},
	} {
		name, e := cast(c.ty, c.cell)
		answers(name, e, c.want)
	}

	// datePart reads digits alone, so no text a cast to int reads around them.
	part := func(part, s string) (string, ColExpr) {
		return fmt.Sprintf("%s of %q", part, s),
			ApplyFn{Fn: "datePart", Args: []ColExpr{Lit{Cell: CellStr(part)}, Lit{Cell: CellStr(s)}}}
	}
	name, e := part("year", "2026-12-25")
	answers(name, e, CellInt(2026))
	for _, s := range []string{" 202-12-25", "1_00-12-25", "\u00a0202-12-25", "202\x00-12-25"} {
		name, e := part("year", s)
		refused(name, e, TypeError, "datePart: unparseable component in '"+s+"'")
	}
}

// Phase 3294: a cast of an instant to a timestamp unit answers the instant where the
// unit holds its fraction, and is refused where it does not. The value decides, not
// the type of its column.
func TestAnInstantIsCastOnlyToAUnitThatHoldsIt(t *testing.T) {
	refused, answers := exprChecks(t)
	units := []string{TypeTimestamp, TypeTimestampMs, TypeTimestampUs, TypeTimestampNs}
	finer := func(s, ty, need string) string {
		return "cannot cast '" + s + "' to " + ty + ": a " + ty + " value's fraction is finer than the target unit holds: " + need + " or finer is needed"
	}
	for _, c := range []struct {
		fraction string
		coarsest int
	}{
		{"", 0}, {".5", 1}, {".123", 1}, {".1234", 2}, {".000001", 2}, {".1234567", 3}, {".000000001", 3},
	} {
		s := "1969-12-31T23:59:59" + c.fraction + "Z"
		for i, ty := range units {
			name, e := s+" to "+ty, Cast{Type: ty, Expr: Lit{Cell: CellTimestamp(s)}}
			if i >= c.coarsest {
				answers(name, e, CellTimestamp(s))
			} else {
				refused(name, e, TypeError, finer(s, ty, units[c.coarsest]))
			}
		}
	}
	// A null, and a cell whose text is no canonical instant, are cast as they were.
	for _, ty := range units {
		for _, c := range []Cell{Null, CellTimestamp("2026-12-25"), CellTimestamp("2026-12-25T10:20:30.50Z")} {
			answers(fmt.Sprint(c, " to ", ty), Cast{Type: ty, Expr: Lit{Cell: c}}, c)
		}
	}

	// The refusal is the cast's own, though no column takes its answer.
	half, whole := CellTimestamp("2026-12-25T10:20:30.5Z"), CellTimestamp("2026-12-25T10:20:30Z")
	over := func(c Cell, e ColExpr) (Table, *EvalError) {
		return EvalPipeline([]Transform{Derive{Name: "o", Expr: e}}, Table{
			Schema:  Schema{{Name: "t", Type: TypeTimestampMs}},
			Columns: []Column{{Name: "t", Type: TypeTimestampMs, Cells: []Cell{c}}},
		})
	}
	toSecond := Cast{Type: TypeTimestamp, Expr: Col{Name: "t"}}
	want := EvalError{Code: TypeError, Detail: finer("2026-12-25T10:20:30.5Z", TypeTimestamp, TypeTimestampMs)}
	for name, e := range map[string]ColExpr{
		"written": toSecond,
		"eq":      Binary{Op: "eq", Left: toSecond, Right: Col{Name: "t"}},
		"isNull":  IsNull{Expr: toSecond},
		"back":    Cast{Type: TypeTimestampMs, Expr: toSecond},
		"string":  Cast{Type: TypeString, Expr: toSecond},
		"date":    Cast{Type: TypeDate, Expr: toSecond},
	} {
		if got, err := over(half, e); err == nil || *err != want {
			t.Errorf("%s = %v, %v; want %v", name, got, err, &want)
		}
		if _, err := over(whole, e); err != nil {
			t.Errorf("%s over a whole second is refused: %v", name, err)
		}
	}
}

// Phase 3267: dateDiffDays reads the first ten characters of a text and datePart
// the characters of its part, both counted in UTF-16 units, as the reference does.
func TestDateTextIsReadAsTheReference(t *testing.T) {
	refused, answers := exprChecks(t)
	apply := func(fn string, a, b Cell) (string, ColExpr) {
		return fmt.Sprintf("%s(%q, %q)", fn, a.Value, b.Value), ApplyFn{Fn: fn, Args: []ColExpr{Lit{Cell: a}, Lit{Cell: b}}}
	}
	good := CellStr("2026-12-25")

	for _, c := range []Cell{
		// Days that do not exist.
		CellStr("2026-02-31"), CellStr("2026-04-31"), CellStr("2025-02-29"), CellStr("1900-02-29"),
		CellStr("2026-13-01"), CellStr("2026-00-10"), CellStr("2026-01-00"), CellStr("2026-01-32"),
		CellStr("2026-02-31T10:20:30Z"), CellDate("2026-02-31"), CellTimestamp("2026-02-31T10:20:30Z"),
		// A signed or padded part, and other forms that are no date.
		CellStr("+026-01-01"), CellStr("-026-01-01"), CellStr("2026-+1-01"), CellStr("2026-01-+1"),
		CellStr(" 026-01-01"), CellStr("2026- 1-01"), CellStr("2026-1 -01"), CellStr("2026-01- 1"),
		CellStr("2026/01/01"), CellStr("2026-1-1"), CellStr("2026-01-0"), CellStr(""),
		// A character outside ASCII in the first ten.
		CellStr("202\u00e9-12-25"), CellStr("2026-12-2\u00e9"), CellStr("2026-12-2\u65e5"),
		CellStr("2026-12-2\U0001f600"), CellStr("\u00e92026-12-25"), CellStr("2026-12-\u0662\u0665"),
	} {
		detail := "dateDiffDays: '" + c.Value.(string) + "' is not YYYY-MM-DD[...]"
		name, e := apply("dateDiffDays", c, good)
		refused(name, e, TypeError, detail)
		name, e = apply("dateDiffDays", good, c)
		refused(name, e, TypeError, detail)
	}
	for _, c := range []struct {
		from, to Cell
		want     int64
	}{
		{CellStr("1970-01-01"), CellStr("1970-01-02"), 1},
		{CellStr("1970-01-01"), CellStr("1969-12-31"), -1},
		{CellStr("1969-12-31"), CellStr("1970-01-01"), 1},
		{CellStr("2024-02-28"), CellStr("2024-02-29"), 1},
		{CellStr("2024-02-28"), CellStr("2024-03-01"), 2},
		{CellStr("1900-02-28"), CellStr("1900-03-01"), 1},
		{CellStr("0000-02-28"), CellStr("0000-03-01"), 2},
		{CellStr("0000-01-01"), CellStr("1970-01-01"), 719528},
		{CellStr("0000-01-01"), CellStr("9999-12-31"), 3652424},
		{CellDate("2026-12-24"), CellTimestamp("2026-12-25T23:59:59.5Z"), 1},
		// What follows the first ten characters is not read.
		{CellStr("2026-12-24\u65e5"), CellStr("2026-12-25 25:61\U0001f600"), 1},
	} {
		name, e := apply("dateDiffDays", c.from, c.to)
		answers(name, e, CellInt(c.want))
	}

	for _, c := range []struct {
		part, text string
		want       int64
	}{
		{"year", "0000-01-01", 0}, {"year", "9999-12-31", 9999},
		{"month", "2024-02-29", 2}, {"day", "2024-02-29", 29}, {"day", "1969-12-31", 31},
		// Text that names no day, which datePart answers.
		{"day", "2026-02-31", 31}, {"month", "2026-13-01", 13},
		// A character counts its UTF-16 units: one below U+10000, two above.
		{"month", "202\u00e9-12-25", 12}, {"day", "202\u00e9-12-25", 25},
		{"month", "202\u65e5-12-25", 12}, {"day", "202\u65e5-12-25", 25},
		{"month", "2026\u65e512\u65e525", 12}, {"day", "2026\u65e512\u65e525", 25},
		{"month", "\U0001f60026-12-25", 12}, {"day", "\U0001f60026-12-25", 25},
		{"day", "2026-12-25\U0001f600", 25},
	} {
		name, e := apply("datePart", CellStr(c.part), CellStr(c.text))
		answers(name, e, CellInt(c.want))
	}
	for _, c := range []struct {
		part, text string
		tooShort   bool
	}{
		{"year", "202\u00e9-12-25", false},
		{"month", "2026-1\u65e5-25", false},
		// The slice cuts a surrogate pair: at its end, and at its start.
		{"year", "202\U0001f600-12-25", false},
		{"day", "2026-12-2\U0001f600", false},
		{"day", "2026-12\U0001f60025", false},
		{"year", "\U0001f600\U0001f600", false},
		// Enough bytes that are fewer units than the part ends at.
		{"year", "\u65e52", true},
		{"month", "2026\u00e91", true},
		{"day", "2026-12\u00e92", true},
	} {
		name, e := apply("datePart", CellStr(c.part), CellStr(c.text))
		detail := "datePart: unparseable component in '" + c.text + "'"
		if c.tooShort {
			detail = "datePart: '" + c.text + "' too short for " + c.part
		}
		refused(name, e, TypeError, detail)
	}
}

// Phase 3268: length and substr count UTF-16 units, substr refuses a cut between
// the two halves of a character above U+FFFF, and datePart reads a part that is
// all ASCII digits, as the reference does.
func TestTextIsCountedAndCutAsTheReference(t *testing.T) {
	refused, answers := exprChecks(t)
	apply := func(fn string, args ...Cell) (string, ColExpr) {
		name, lits := fn, []ColExpr{}
		for _, a := range args {
			name += fmt.Sprintf(" %q", fmt.Sprint(a.Value))
			lits = append(lits, Lit{Cell: a})
		}
		return name, ApplyFn{Fn: fn, Args: lits}
	}

	for s, want := range map[string]int64{
		"": 0, "abc": 3, "caf\u00e9": 4, "\u20ac": 1, "\uffff": 1, "a\U0001f600b": 4, "\U00010000\U0010ffff": 4,
	} {
		name, e := apply("length", CellStr(s))
		answers(name, e, CellInt(want))
	}

	for _, c := range []struct {
		text          string
		start, length int64
		want          string
	}{
		// No character above U+FFFF: these answers do not move.
		{"hello", 1, 3, "ell"}, {"hello", -2, 2, "he"}, {"hello", 3, 99, "lo"}, {"hello", 99, 1, ""},
		{"hello", 2, 0, ""}, {"hello", 2, -1, ""}, {"", 0, 1, ""}, {"\u00e9\u20ac\uffff", 1, 2, "\u20ac\uffff"},
		{"\u00e9\u20acb", 1, 1, "\u20ac"},
		// One above it is two units, taken whole.
		{"a\U0001f600b", 1, 2, "\U0001f600"}, {"a\U0001f600b", 3, 1, "b"}, {"\U0001f600hello", 0, 3, "\U0001f600h"},
		{"a\U0001f600b", 1, 0, ""}, {"a\U0001f600b", 3, -1, ""}, {"a\U0001f600", 1, 99, "\U0001f600"},
		{"\U0001f600\U0001f601", 2, 2, "\U0001f601"}, {"\U0001f600", 99, 1, ""},
	} {
		name, e := apply("substr", CellStr(c.text), CellInt(c.start), CellInt(c.length))
		answers(name, e, CellStr(c.want))
	}
	for _, c := range []struct {
		text          string
		start, length int64
		at            string
	}{
		{"a\U0001f600b", 2, 2, "2"},  // the start
		{"a\U0001f600b", 1, 1, "2"},  // the end
		{"a\U0001f600b", -5, 2, "2"}, // the end, from a start below zero
		{"a\U0001f600b", 2, 0, "2"},  // no length
		{"a\U0001f600b", 2, -1, "2"}, // a negative length
		{"a\U0001f600b", 2, 99, "2"}, // a length past the end
		// Both: the start is named.
		{"\U0001f600\U0001f601", 1, 2, "1"},
		// The end alone, inside the second.
		{"\U0001f600\U0001f601", 0, 3, "3"},
	} {
		name, e := apply("substr", CellStr(c.text), CellInt(c.start), CellInt(c.length))
		refused(name, e, TypeError, "substr: a cut at position "+c.at+" splits a character above U+FFFF")
	}

	for _, c := range [][2]string{
		// A signed part, and one with white space beside its digits.
		{"year", "+026-12-25"}, {"year", "-026-12-25"}, {"month", "2026--5-07"}, {"month", "2026-+5-07"},
		{"day", "2026-12-+5"}, {"year", " 026-12-25"}, {"month", "2026- 5-07"}, {"month", "2026-\t5-07"},
		{"day", "2026-12-5 "}, {"month", "2026-0\u0665-07"}, {"month", "\u00e92026-12-25"},
	} {
		name, e := apply("datePart", CellStr(c[0]), CellStr(c[1]))
		refused(name, e, TypeError, "datePart: unparseable component in '"+c[1]+"'")
	}
	for _, c := range []struct {
		part string
		date Cell
		want int64
	}{
		{"year", CellStr("2026-12-25"), 2026}, {"month", CellDate("2026-05-07"), 5},
		{"day", CellTimestamp("2026-05-07T23:59:59Z"), 7}, {"year", CellStr("0000-00-00"), 0},
		// A part is not held to a range.
		{"day", CellStr("2026-02-31"), 31}, {"month", CellStr("2026-99-01"), 99},
	} {
		name, e := apply("datePart", CellStr(c.part), c.date)
		answers(name, e, CellInt(c.want))
	}
}

// Phase 3277: a text of any length reads to the nearest float, a digit past the
// eight hundredth counted where it decides which that is.
func TestLongTextIsReadToItsValue(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	// The midpoint of 1 and the float above it, and of that float and the next.
	low, high := "100000000000000011102230246251565404236316680908203125", "100000000000000033306690738754696212708950042724609375"
	above, next := math.Nextafter(1, 2), math.Nextafter(math.Nextafter(1, 2), 2)
	for name, c := range map[string]struct {
		text string
		want float64
	}{
		"1, 5000 zeros, e-5000":            {"1" + zeros(5000) + "e-5000", 1},
		"801 digits, a tenth of the value": {"1" + zeros(800) + "e-800", 1},
		"past an exponent of 10000":        {"1" + zeros(200000) + "e-200000", 1},
		"a point and an exponent":          {"0." + zeros(200000) + "1e200001", 1},
		"negative":                         {"-25" + zeros(900) + ".5e-901", -2.5},
		"at a midpoint, to even":           {low + zeros(900) + "e-953", 1},
		"just above it":                    {low + zeros(900) + "1e-954", above},
		"just below it":                    {low[:53] + "4" + strings.Repeat("9", 900) + "e-953", 1},
		"at the next midpoint, to even":    {high + zeros(900) + "e-953", next},
		"just below that":                  {high[:53] + "4" + strings.Repeat("9", 900) + "e-953", above},
		"an infinity past the range":       {"1" + zeros(900) + "e-500", math.Inf(1)},
		"zero below it":                    {"-1" + zeros(900) + "e-1300", math.Copysign(0, -1)},
		"every digit zero":                 {zeros(900) + "." + zeros(900) + "e99999999999999999999", 0},
		"an exponent past int64":           {"1" + zeros(900) + "e-99999999999999999999", 0},
		"white space around it":            {" 1" + zeros(900) + "e-900\n", 1},
	} {
		if got, ok := textToFloat(c.text); !ok || math.Float64bits(got) != math.Float64bits(c.want) {
			t.Errorf("%s = %v, %v; want %v", name, got, ok, c.want)
		}
	}
	for _, s := range []string{zeros(900) + "e", "1" + zeros(900) + "e-", "1." + zeros(900) + ".5", strings.Repeat("+", 900)} {
		if got, ok := textToFloat(s); ok {
			t.Errorf("a %d-character text that is no number = %v", len(s), got)
		}
	}

	// Drawn texts, against exact arithmetic.
	draw := rand.New(rand.NewPCG(3277, 0))
	for range 500 {
		digits := make([]byte, 801+draw.IntN(1500))
		for i := range digits {
			digits[i] = byte('0' + draw.IntN(10)*draw.IntN(2))
		}
		at := draw.IntN(len(digits) + 1)
		text := string(digits[:at]) + "." + string(digits[at:]) + "e" + strconv.Itoa(draw.IntN(660)-330-at)
		exact, ok := new(big.Rat).SetString(text)
		if !ok {
			t.Fatalf("%q is no number", text)
		}
		want, _ := exact.Float64()
		if got, ok := textToFloat(text); !ok || got != want {
			t.Errorf("%q = %v, %v; want %v", text, got, ok, want)
		}
	}
}

// Phase 3277: a float that is not finite is written as its token, the quote marks
// part of the text, wherever a cell becomes text.
func TestNonFiniteFloatIsWrittenAsItsToken(t *testing.T) {
	refused, answers := exprChecks(t)
	for _, c := range []struct {
		f    float64
		want string
	}{{math.NaN(), `"NaN"`}, {math.Inf(1), `"Infinity"`}, {math.Inf(-1), `"-Infinity"`}} {
		lit := Lit{Cell: CellFloat(c.f)}
		answers("cast "+c.want, Cast{Type: TypeString, Expr: lit}, CellStr(c.want))
		answers("concat "+c.want, ApplyFn{Fn: "concat", Args: []ColExpr{Lit{Cell: CellStr("a")}, lit, Lit{Cell: CellFloat(1.5)}}}, CellStr("a"+c.want+"1.5"))
		for _, ty := range []string{TypeTimestamp, TypeTimestampMs, TypeTimestampUs, TypeTimestampNs} {
			refused("cast "+c.want+" to "+ty, Cast{Type: ty, Expr: lit}, TypeError, "cannot cast to timestamp")
		}
	}
}

// textsInOrder is texts in the reference's order, by UTF-16 unit: a character above
// U+FFFF stands below U+E000 to U+FFFF, alone and after a shared opening. The texts
// that hold none above U+FFFF stand in the order of their bytes.
var textsInOrder = []string{
	"", "A", "a", "ab", "a\u00e9", "a\ud7ff", "a\U0001f600", "a\ue000", "a\uff21", "a\uffff", "b", "\u00e9", "\ud7ff",
	"\U00010000", "\U0001f600", "\U0001f600a", "\U0001f601", "\U0010ffff", "\ue000", "\uff21", "\uff21a", "\uffff",
}

// Phase 3278: every step that orders text orders it by UTF-16 unit, as the reference does.
func TestTextIsOrderedAsTheReference(t *testing.T) {
	texts := make([]Cell, len(textsInOrder))
	for i, s := range textsInOrder {
		texts[i] = CellStr(s)
	}
	// x is the texts from the last to the first, k one key, n the place of each.
	in := Table{Schema: Schema{{Name: "x", Type: TypeString}, {Name: "k", Type: TypeString}, {Name: "n", Type: TypeInt}}}
	x, k, n := make([]Cell, len(texts)), make([]Cell, len(texts)), make([]Cell, len(texts))
	for i := range texts {
		at := len(texts) - 1 - i
		x[i], k[i], n[i] = texts[at], CellStr("k"), CellInt(int64(at+1))
	}
	in.Columns = []Column{{Name: "x", Type: TypeString, Cells: x}, {Name: "k", Type: TypeString, Cells: k}, {Name: "n", Type: TypeInt, Cells: n}}
	column := func(name string, step Transform, of string) []Cell {
		t.Helper()
		out, err := EvalPipeline([]Transform{step}, in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, c := range out.Columns {
			if c.Name == of {
				return c.Cells
			}
		}
		t.Fatalf("%s answers no column %q", name, of)
		return nil
	}
	same := func(name string, got, want []Cell) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	backwards := slices.Clone(texts)
	slices.Reverse(backwards)
	up, down := []OrderKey{{Col: "x", Dir: "asc"}}, []OrderKey{{Col: "x", Dir: "desc"}}
	same("sort up", column("sort up", Sort{By: up}, "x"), texts)
	same("sort down", column("sort down", Sort{By: down}, "x"), backwards)
	same("a second key", column("a second key", Sort{By: append([]OrderKey{{Col: "k", Dir: "asc"}}, up...)}, "x"), texts)

	window := func(fn string) []Cell {
		return column(fn, Window{Spec: WindowSpec{PartitionBy: []string{"k"}, OrderBy: up, Fn: fn, Of: "x", As: "o"}}, "o")
	}
	same("rank", window("rank"), n)
	same("rowNumber", window("rowNumber"), n)
	same("lag", window("lag"), append(slices.Clone(backwards[1:]), Null))
	same("lead", window("lead"), append([]Cell{Null}, backwards[:len(backwards)-1]...))

	pivoted, err := EvalPipeline([]Transform{Pivot{Spec: PivotSpec{Index: []string{"k"}, On: "x", Values: "n", Agg: "min"}}}, in)
	if err != nil {
		t.Fatalf("pivot: %v", err)
	}
	var names []string
	for _, e := range pivoted.Schema[1:] {
		names = append(names, e.Name)
	}
	if !slices.Equal(names, textsInOrder) {
		t.Errorf("the columns of a pivot = %q, want %q", names, textsInOrder)
	}

	_, answers := exprChecks(t)
	for i, a := range texts {
		for j, b := range texts {
			for op, want := range map[string]bool{"eq": i == j, "ne": i != j, "lt": i < j, "le": i <= j, "gt": i > j, "ge": i >= j} {
				answers(fmt.Sprintf("%q %s %q", a.Value, op, b.Value), Binary{Op: op, Left: Lit{Cell: a}, Right: Lit{Cell: b}}, CellBool(want))
			}
			low, high := texts[min(i, j)], texts[max(i, j)]
			answers(fmt.Sprintf("least of %q and %q", a.Value, b.Value), ApplyFn{Fn: "least", Args: []ColExpr{Lit{Cell: a}, Lit{Cell: b}}}, low)
			answers(fmt.Sprintf("greatest of %q and %q", a.Value, b.Value), ApplyFn{Fn: "greatest", Args: []ColExpr{Lit{Cell: a}, Lit{Cell: b}}}, high)
			if got := extreme(true, []Cell{a, b}); got != low {
				t.Errorf("min of %q and %q = %q", a.Value, b.Value, got.Value)
			}
			if got := extreme(false, []Cell{a, b}); got != high {
				t.Errorf("max of %q and %q = %q", a.Value, b.Value, got.Value)
			}
		}
	}
}

// Phase 3278: compareText reads bytes and encodes nothing. Over drawn texts it answers
// what the canonical key order answers, which encodes both; and over texts with no
// character above U+FFFF, what the order of the bytes answers.
func TestCompareTextIsTheOrderOfTheUnits(t *testing.T) {
	below := []rune{0, 'a', 'b', 0x7f, 0x80, 0xe9, 0x7ff, 0x800, 0xd7ff, 0xe000, 0xefff, 0xf000, 0xff21, 0xffff}
	all := append([]rune{0x10000, 0x1f600, 0x1f601, 0xfffff, 0x100000, 0x10ffff}, below...)
	draw := rand.New(rand.NewPCG(3278, 0))
	text := func(from []rune, opening string) string {
		out := []rune(opening)
		for range draw.IntN(4) {
			out = append(out, from[draw.IntN(len(from))])
		}
		return string(out)
	}
	for range 50000 {
		// An opening of up to forty characters, so the sixteen-byte steps end anywhere.
		opening := strings.Repeat("a\u00e9", draw.IntN(21))
		a, b := text(all, opening), text(all, opening)
		if got, want := compareText(a, b), canonical.OrdinalCompare(a, b); got != want {
			t.Fatalf("compareText(%q, %q) = %d, want %d", a, b, got, want)
		}
		a, b = text(below, opening), text(below, opening)
		if got, want := compareText(a, b), strings.Compare(a, b); got != want {
			t.Fatalf("compareText(%q, %q) = %d, want the order of the bytes, %d", a, b, got, want)
		}
	}
}

// Phase 3280: a float that is not finite is a key. Every NaN is one key however its bits
// stand, each infinity its own, -0 and 0 one, and null its own, in every operation that
// keys by a cell.
func TestNonFiniteFloatIsAKey(t *testing.T) {
	float := func(name string, fs ...any) Column {
		c := Column{Name: name, Type: TypeFloat}
		for _, f := range fs {
			if f == nil {
				c.Cells = append(c.Cells, Null)
			} else {
				c.Cells = append(c.Cells, CellFloat(f.(float64)))
			}
		}
		return c
	}
	table := func(cols ...Column) Table {
		out := Table{Columns: cols}
		for _, c := range cols {
			out.Schema = append(out.Schema, SchemaEntry{Name: c.Name, Type: c.Type})
		}
		return out
	}
	nan, inf := math.NaN(), math.Inf(1)
	v := float("v", nan, math.Float64frombits(math.Float64bits(nan)^1), inf, -inf, inf, math.Copysign(0, -1), 0.0, 1.0, nil)
	i, k := Column{Name: "i", Type: TypeInt}, Column{Name: "k", Type: TypeString}
	for n := range v.Cells {
		i.Cells, k.Cells = append(i.Cells, CellInt(int64(n))), append(k.Cells, CellStr("a"))
	}
	other := Embedded{Table: table(float("v", nan, inf, 0.0))}
	groups := `v="NaN" "Infinity" "-Infinity" 0 1 null`
	for name, c := range map[string]struct {
		in   Table
		step Transform
		want string
	}{
		"groupBy":       {table(v, i), GroupBy{Keys: []string{"v"}, Aggs: []Agg{{Name: "n", Fn: "sum", Of: "i"}}}, groups + "; n=1 6 3 11 7 8"},
		"distinct":      {table(v), Distinct{}, groups},
		"countDistinct": {table(v), GroupBy{Aggs: []Agg{{Name: "n", Fn: "countDistinct", Of: "v"}}}, "n=5"},
		"window": {table(v, i), Window{Spec: WindowSpec{PartitionBy: []string{"v"}, OrderBy: []OrderKey{{Col: "i", Dir: "asc"}}, Fn: "rowNumber", Of: "i", As: "o"}},
			`v="NaN" "NaN" "Infinity" "-Infinity" "Infinity" 0 0 1 null; i=0 1 2 3 4 5 6 7 8; o=1 2 1 1 2 1 2 1 1`},
		"pivot index": {table(v, i, k), Pivot{Spec: PivotSpec{Index: []string{"v"}, On: "k", Values: "i", Agg: "sum"}}, groups + "; a=1 6 3 11 7 8"},
		"pivot on": {table(v, i, k), Pivot{Spec: PivotSpec{Index: []string{"k"}, On: "v", Values: "i", Agg: "sum"}},
			`k=a; "-Infinity"=3; "Infinity"=6; "NaN"=1; 0=11; 1=7`},
		"intersect": {table(v), Intersect{Source: other}, `v="NaN" "NaN" "Infinity" "Infinity" 0 0`},
		"except":    {table(v), Except{Source: other}, `v="-Infinity" 1 null`},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := EvalPipeline([]Transform{c.step}, c.in)
			if err != nil {
				t.Fatal(err)
			}
			var cols []string
			for _, col := range out.Columns {
				cells := make([]string, len(col.Cells))
				for n, cell := range col.Cells {
					if cells[n] = cellString(cell); isNull(cell) {
						cells[n] = "null"
					}
				}
				cols = append(cols, col.Name+"="+strings.Join(cells, " "))
			}
			if got := strings.Join(cols, "; "); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
	// A text that spells a float's key is not that float, and no finite float is either.
	keys := map[string]string{}
	for _, c := range []Cell{CellFloat(nan), CellFloat(inf), CellFloat(-inf), CellFloat(math.MaxFloat64), CellFloat(0), Null,
		CellStr("NaN"), CellStr("Inf"), CellStr("-Inf"), CellStr("f\x00NaN"), CellStr(""), CellInt(0)} {
		if at, taken := keys[cellKey(c)]; taken {
			t.Errorf("%v and %s share a key", c, at)
		}
		keys[cellKey(c)] = cellString(c)
	}
}
