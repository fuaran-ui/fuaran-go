package dataframe

import (
	"cmp"
	"errors"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	canonical "github.com/Fuaran-Core/fuaran-core-go/json"
)

// The pure columnar reference evaluator — a fold over the pipeline threading a
// row-oriented working frame, with pinned semantics every host reproduces
// byte-for-byte: null/NA propagates through arithmetic + comparison (Kleene
// three-valued logic); int+int stays int, any float widens; sort is stable and
// nulls sort last regardless of direction; groups appear in first-appearance
// order; count is the non-null count; round is half-away-from-zero; division by
// zero is null (not an error); a decimal is exact everywhere it is not cast
// away, and a float beside a decimal is refused by name. Totality: every verb returns a value or a named
// *EvalError, never panics.

// A row is a slice of cells co-indexed with the frame's columns.
type row = []Cell

// Frame is the row-oriented working frame.
type Frame struct {
	Cols Schema
	Rows []row
}

func toFrame(t Table) Frame {
	byName := make(map[string]Column, len(t.Columns))
	for _, c := range t.Columns {
		byName[c.Name] = c
	}
	n := 0
	if len(t.Columns) > 0 {
		n = len(t.Columns[0].Cells)
	}
	rows := make([]row, n)
	for i := 0; i < n; i++ {
		r := make(row, len(t.Schema))
		for j, e := range t.Schema {
			if c, ok := byName[e.Name]; ok && i < len(c.Cells) {
				r[j] = c.Cells[i]
			} else {
				r[j] = Null
			}
		}
		rows[i] = r
	}
	return Frame{Cols: append(Schema(nil), t.Schema...), Rows: rows}
}

func ofFrame(f Frame) Table {
	columns := make([]Column, len(f.Cols))
	for ci, e := range f.Cols {
		cells := make([]Cell, len(f.Rows))
		for ri, r := range f.Rows {
			cells[ri] = r[ci]
		}
		columns[ci] = Column{Name: e.Name, Type: e.Type, Cells: cells}
	}
	return Table{Schema: append(Schema(nil), f.Cols...), Columns: columns}
}

func colIndex(cols Schema, name string) int {
	for i, e := range cols {
		if e.Name == name {
			return i
		}
	}
	return -1
}

func colType(cols Schema, name string) string {
	for _, e := range cols {
		if e.Name == name {
			return e.Type
		}
	}
	return ""
}

func available(cols Schema) []string {
	out := make([]string, len(cols))
	for i, e := range cols {
		out[i] = e.Name
	}
	return out
}

func unknownColumn(name string, cols Schema) *EvalError {
	return &EvalError{Code: UnknownColumn, Detail: "unknown column '" + name + "'"}
}

func evalErr(code, detail string) *EvalError { return &EvalError{Code: code, Detail: detail} }

// ── pinned scalar semantics ──────────────────────────────────────────────────

// cellString is the canonical text of a cell, the reference's cellString: a float
// that is not finite is its token with the quote marks part of the text, `"NaN"`.
func cellString(c Cell) string {
	switch c.Kind {
	case TypeInt:
		return strconv.FormatInt(c.Value.(int64), 10)
	case TypeFloat:
		return canonical.FormatNumber(c.Value.(float64))
	case TypeBool:
		if c.Value.(bool) {
			return "true"
		}
		return "false"
	case TypeString, TypeDate, TypeTimestamp:
		return c.Value.(string)
	case TypeDecimal:
		return decimalCanonicalOrSelf(c.Value.(string))
	}
	return "" // null
}

// decimalCanonicalOrSelf reads a decimal cell's text canonically, keeping a
// text that is not decimal as it stands (it then never equals a decimal).
func decimalCanonicalOrSelf(s string) string {
	if c, ok := DecimalCanonical(s); ok {
		return c
	}
	return s
}

// decimalText is a cell as exact-decimal text — a decimal's, or an int's digits
// (the lossless promotion) — or ok=false for any other cell.
func decimalText(c Cell) (string, bool) {
	switch c.Kind {
	case TypeDecimal:
		return c.Value.(string), true
	case TypeInt:
		return strconv.FormatInt(c.Value.(int64), 10), true
	}
	return "", false
}

func isDecimalFloatPair(a, b Cell) bool {
	return (a.Kind == TypeDecimal && b.Kind == TypeFloat) || (a.Kind == TypeFloat && b.Kind == TypeDecimal)
}

// decimalFloatMismatch is the refusal a decimal beside a float meets, naming the
// cast that resolves it: neither type widens into the other, so nothing converts
// between them unless the pipeline says which way.
func decimalFloatMismatch(what string) *EvalError {
	return evalErr(TypeError, what+" between a decimal and a float: cast one to the other's type first — "+
		"Cast(decimal, …) to keep the digits exact, Cast(float, …) to compute approximately")
}

func asNum(c Cell) (float64, bool) {
	switch c.Kind {
	case TypeInt:
		return float64(c.Value.(int64)), true
	case TypeFloat:
		return c.Value.(float64), true
	}
	return 0, false
}

// compareFloat is the float order every numeric comparison is made in: IEEE
// order on the non-NaN values, -0 = 0, and NaN one value ABOVE every other —
// never the host comparison, which does not order NaN at all.
func compareFloat(a, b float64) int {
	an, bn := math.IsNaN(a), math.IsNaN(b)
	switch {
	case an && bn:
		return 0
	case an:
		return 1
	case bn:
		return -1
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareCells is a total comparison between two present, same-family cells;
// ok=false when incomparable. A decimal against a decimal or an int compares
// EXACTLY; against a float it is incomparable (neither widens into the other).
func compareCells(a, b Cell) (int, bool) {
	if an, aok := asNum(a); aok {
		if bn, bok := asNum(b); bok {
			return compareFloat(an, bn), true
		}
	}
	if a.Kind == TypeDecimal || b.Kind == TypeDecimal {
		x, okx := decimalText(a)
		y, oky := decimalText(b)
		if !okx || !oky {
			return 0, false
		}
		return DecimalCompare(x, y)
	}
	if a.Kind == TypeBool && b.Kind == TypeBool {
		return sign(b2i(a.Value.(bool)) - b2i(b.Value.(bool))), true
	}
	if a.Kind == TypeTimestamp && b.Kind == TypeTimestamp {
		return compareText(instantKey(a.Value.(string)), instantKey(b.Value.(string))), true
	}
	if a.Kind == b.Kind && (a.Kind == TypeString || a.Kind == TypeDate) {
		return compareText(a.Value.(string), b.Value.(string)), true
	}
	return 0, false
}

// instantKey orders canonical instant text by the instant it names (WIRE_FORMAT §3.6.25). The
// text drops an all-zero fraction and every trailing zero, so a whole second ("…:00Z") and a
// fraction of that same second ("…:00.5Z") do not order by their bytes: '.' sorts below 'Z'.
// The key pads the fraction to nanoseconds, so its bytes order as the instants do. Text that is
// not canonical keeps its own bytes as the key.
func instantKey(s string) string {
	if len(s) < 20 || s[len(s)-1] != 'Z' {
		return s
	}
	fraction := ""
	if s[19] == '.' {
		fraction = s[20 : len(s)-1]
	} else if len(s) != 20 {
		return s
	}
	if len(fraction) > 9 {
		return s
	}
	return s[:19] + fraction + strings.Repeat("0", 9-len(fraction))
}

func sign(x float64) int {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return 0
}

func b2i(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// compareText is the order of text: by UTF-16 unit, as the reference orders it. A
// character above U+FFFF opens with a unit of U+D800 to U+DBFF, so it stands below
// U+E000 to U+FFFF. Everywhere else the order of the units is the order of the UTF-8
// bytes, so the first two bytes that differ decide, and nothing is encoded: 0xF0 and up
// open a character above U+FFFF, 0xEE and 0xEF one of U+E000 to U+FFFF. An opening the
// two share is passed over sixteen bytes at a time.
func compareText(a, b string) int {
	for len(a) >= 16 && len(b) >= 16 && a[:16] == b[:16] {
		a, b = a[16:], b[16:]
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		if x == y {
			continue
		}
		if x >= 0xEE && y >= 0xEE && (x >= 0xF0) != (y >= 0xF0) {
			x, y = y, x
		}
		return cmp.Compare(x, y)
	}
	return cmp.Compare(len(a), len(b))
}

// cellEq is present-value comparison equality (int 5 == float 5.0). A decimal
// matches only a decimal — the relation join keys match by.
func cellEq(a, b Cell) bool {
	if isNull(a) || isNull(b) {
		return false
	}
	if (a.Kind == TypeDecimal) != (b.Kind == TypeDecimal) {
		return false
	}
	c, ok := compareCells(a, b)
	return ok && c == 0
}

// decimalArith is add / sub / mul / mod over two exact operands, at least one a
// decimal: exact, and a decimal. Div is refused by name — a quotient of
// decimals is not a finite decimal in general, so the pipeline names its
// rounding through Quotient.
func decimalArith(op, x, y string) (Cell, *EvalError) {
	var r string
	var ok bool
	switch op {
	case "add":
		r, ok = DecimalAdd(x, y)
	case "sub":
		r, ok = decimalSub(x, y)
	case "mul":
		r, ok = decimalMul(x, y)
	case "mod":
		if decimalIsZero(y) {
			return Null, nil
		}
		r, ok = decimalRem(x, y)
	case "div":
		return Cell{}, evalErr(TypeError,
			"division of an exact decimal names its rounding: write Quotient(dividend, divisor, { Scale; Mode })")
	default:
		return Cell{}, evalErr(TypeError, "not an arithmetic operator")
	}
	if !ok {
		return Cell{}, evalErr(TypeError, op+": an operand is not decimal text")
	}
	return Cell{Kind: TypeDecimal, Value: r}, nil
}

// overflowed is the refusal of an integer result outside the int32 band: v is
// the exact result, op the operation that reached it.
func overflowed(op, v string) *EvalError {
	return evalErr(OverflowError, op+" overflowed int32: "+v)
}

// checkedInt answers an integer result inside the int32 band and refuses any
// other by name, never wrapped (Phase 2444).
func checkedInt(op string, r int64) (Cell, *EvalError) {
	if r < math.MinInt32 || r > math.MaxInt32 {
		return Cell{}, overflowed(op, strconv.FormatInt(r, 10))
	}
	return CellInt(r), nil
}

// checkedProduct is checkedInt over x*y. Two int32s multiply within int64, but
// an int cell may be wider (a sum is not range-checked) and its product wrap back
// into the band, so the band is tested on the float product: that is exact
// inside the band and, rounding being monotone, outside it wherever the exact
// product is. The message carries the exact product.
func checkedProduct(op string, x, y int64) (Cell, *EvalError) {
	if r := float64(x) * float64(y); r < math.MinInt32 || r > math.MaxInt32 {
		return Cell{}, overflowed(op, new(big.Int).Mul(big.NewInt(x), big.NewInt(y)).String())
	}
	return CellInt(x * y), nil
}

func arith(op string, a, b Cell) (Cell, *EvalError) {
	if isNull(a) || isNull(b) {
		return Null, nil
	}
	if a.Kind == TypeDecimal || b.Kind == TypeDecimal {
		if isDecimalFloatPair(a, b) {
			return Cell{}, decimalFloatMismatch("arithmetic")
		}
		x, okx := decimalText(a)
		y, oky := decimalText(b)
		if !okx || !oky {
			return Cell{}, evalErr(TypeError, "arithmetic on a non-numeric operand")
		}
		return decimalArith(op, x, y)
	}
	x, xok := asNum(a)
	y, yok := asNum(b)
	if !xok || !yok {
		return Cell{}, evalErr(TypeError, "arithmetic on a non-numeric operand")
	}
	bothInt := a.Kind == TypeInt && b.Kind == TypeInt
	switch op {
	case "add":
		if bothInt {
			return checkedInt("add", int64(x)+int64(y))
		}
		return CellFloat(x + y), nil
	case "sub":
		if bothInt {
			return checkedInt("sub", int64(x)-int64(y))
		}
		return CellFloat(x - y), nil
	case "mul":
		if bothInt {
			return checkedProduct("mul", int64(x), int64(y))
		}
		return CellFloat(x * y), nil
	case "div":
		if y == 0 {
			return Null, nil
		}
		return CellFloat(x / y), nil
	case "mod":
		if !bothInt {
			return Cell{}, evalErr(TypeError, "mod requires integer operands")
		}
		if int64(y) == 0 {
			return Null, nil
		}
		return CellInt(int64(x) % int64(y)), nil
	}
	return Cell{}, evalErr(TypeError, "not an arithmetic operator")
}

func comparison(op string, a, b Cell) (Cell, *EvalError) {
	if isNull(a) || isNull(b) {
		return Null, nil
	}
	c, ok := compareCells(a, b)
	if !ok {
		if isDecimalFloatPair(a, b) {
			return Cell{}, decimalFloatMismatch("comparison")
		}
		return Cell{}, evalErr(TypeError, "comparison between incompatible types")
	}
	var r bool
	switch op {
	case "eq":
		r = c == 0
	case "ne":
		r = c != 0
	case "lt":
		r = c < 0
	case "le":
		r = c <= 0
	case "gt":
		r = c > 0
	case "ge":
		r = c >= 0
	}
	return CellBool(r), nil
}

func logical(op string, a, b Cell) (Cell, *EvalError) {
	asBool := func(c Cell) (bool, bool, *EvalError) { // value, present, err
		if c.Kind == TypeBool {
			return c.Value.(bool), true, nil
		}
		if isNull(c) {
			return false, false, nil
		}
		return false, false, evalErr(TypeError, "logical operator on a non-bool operand")
	}
	xv, xp, e := asBool(a)
	if e != nil {
		return Cell{}, e
	}
	yv, yp, e := asBool(b)
	if e != nil {
		return Cell{}, e
	}
	switch op {
	case "and":
		if (xp && !xv) || (yp && !yv) {
			return CellBool(false), nil
		}
		if xp && xv && yp && yv {
			return CellBool(true), nil
		}
		return Null, nil
	case "or":
		if (xp && xv) || (yp && yv) {
			return CellBool(true), nil
		}
		if xp && !xv && yp && !yv {
			return CellBool(false), nil
		}
		return Null, nil
	}
	return Cell{}, evalErr(TypeError, "not a logical operator")
}

// stringPred is the ordinal substring predicates (contains / startsWith /
// endsWith). Null propagates (matching comparison); a non-string operand is a
// typed error. Ordinal byte-wise matching is the cross-host pin.
func stringPred(op string, a, b Cell) (Cell, *EvalError) {
	if isNull(a) || isNull(b) {
		return Null, nil
	}
	if a.Kind != TypeString || b.Kind != TypeString {
		return Cell{}, evalErr(TypeError, "string predicate on a non-string operand")
	}
	s := a.Value.(string)
	t := b.Value.(string)
	var r bool
	switch op {
	case "contains":
		r = strings.Contains(s, t)
	case "startsWith":
		r = strings.HasPrefix(s, t)
	case "endsWith":
		r = strings.HasSuffix(s, t)
	}
	return CellBool(r), nil
}

// civilDays is days since the civil epoch (1970-01-01 = 0) for the first ten
// characters of a date-like cell, which must be a canonical date
// (dateDiffDays) — days-from-civil as pure integer math. No host date library:
// determinism across hosts.
func civilDays(c Cell) (int64, *EvalError) {
	var s string
	switch c.Kind {
	case TypeDate, TypeTimestamp, TypeString:
		s = c.Value.(string)
	default:
		return 0, evalErr(TypeError, "dateDiffDays expects date/timestamp/string operands")
	}
	// Ten characters are ten UTF-16 units; ten bytes are cut here. A canonical date
	// is ASCII, where the two are the same ten, so any text whose ten bytes are not
	// its ten characters is refused either way, a cut inside a character included.
	if len(s) < 10 || !isCanonicalDate(s[:10]) {
		return 0, evalErr(TypeError, "dateDiffDays: '"+s+"' is not YYYY-MM-DD[...]")
	}
	part := func(lo, ln int) int64 {
		v := int64(0)
		for _, digit := range []byte(s[lo : lo+ln]) {
			v = v*10 + int64(digit-'0')
		}
		return v
	}
	y, m, d := part(0, 4), part(5, 2), part(8, 2)
	if m <= 2 {
		y--
	}
	era := y
	if y < 0 {
		era = y - 399
	}
	era /= 400
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468, nil
}

// asciiSpaces is the white space a number may stand in: a space, or U+0009 to
// U+000D.
const asciiSpaces = " \t\n\v\f\r"

// textToInt is the int32 a text holds: an optional sign and ASCII digits, white
// space allowed around them. The reading a cast to int makes; datePart reads digits
// alone.
func textToInt(s string) (int64, bool) {
	i, err := strconv.ParseInt(strings.Trim(s, asciiSpaces), 10, 32)
	return i, err == nil
}

// textToFloat is the float a text holds, white space allowed around it: a decimal
// number, an infinity past the range and a signed zero below it, or NaN / Infinity
// in any case, with an optional sign. The form is checked before strconv is asked
// for the value, because ParseFloat also reads a hexadecimal float and "inf".
func textToFloat(s string) (float64, bool) {
	t := strings.Trim(s, asciiSpaces)
	if strings.Trim(t, "0123456789+-.eE") == "" {
		f, err := strconv.ParseFloat(t, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return 0, false
		}
		if len(t) > 800 {
			f, _ = strconv.ParseFloat(shortFloatText(t), 64)
		}
		return f, true
	}
	word, sign := t, 1
	if t[0] == '+' || t[0] == '-' {
		word = t[1:]
		if t[0] == '-' {
			sign = -1
		}
	}
	switch {
	case strings.EqualFold(word, "nan"):
		return math.NaN(), true
	case strings.EqualFold(word, "infinity"):
		return math.Inf(sign), true
	}
	return 0, false
}

// floatDigits is more significant digits than the midpoint of two neighbouring
// floats has (768 at most), so of the digits past it a reading depends only on
// whether one is not zero.
const floatDigits = 780

// shortFloatText is a decimal number of at most floatDigits+1 significant digits
// that reads to the float t does, t being a number ParseFloat accepts. ParseFloat
// keeps 800 digits and loses the place of the point when more stand before it, and
// it stops reading an exponent past 10000; here the digits are counted, whatever
// their number, and the point's place and the exponent are one sum.
func shortFloatText(t string) string {
	mantissa, exponent := t, int64(0)
	if at := strings.IndexAny(t, "eE"); at >= 0 {
		// Past int64 it is the nearest bound, and past any text's length either way.
		exponent, _ = strconv.ParseInt(t[at+1:], 10, 64)
		exponent = min(max(exponent, math.MinInt64/2), math.MaxInt64/2)
		mantissa = t[:at]
	}
	sign := ""
	if mantissa[0] == '-' {
		sign = "-"
	}
	digits := make([]byte, 0, floatDigits+1)
	point, rest := false, false
	// t is 0.<digits> times ten to the exponent.
	for _, b := range []byte(strings.TrimLeft(mantissa, "+-")) {
		switch {
		case b == '.':
			point = true
			continue
		case b == '0' && len(digits) == 0:
			if point {
				exponent--
			}
			continue
		case len(digits) < floatDigits:
			digits = append(digits, b)
		case b != '0':
			rest = true
		}
		if !point {
			exponent++
		}
	}
	if rest {
		digits = append(digits, '1')
	}
	return sign + "0." + string(digits) + "e" + strconv.FormatInt(exponent, 10)
}

// floatToInt truncates a finite float inside the int32 band toward zero; any
// other is refused by name. The bound is on the float itself, before it is
// truncated.
func floatToInt(f float64) (Cell, *EvalError) {
	if !isFinite(f) {
		return Cell{}, evalErr(TypeError, "cannot cast a non-finite float to int")
	}
	if f < math.MinInt32 || f > math.MaxInt32 {
		return Cell{}, evalErr(OverflowError, "float→int cast out of int32 range: "+canonical.FormatFiniteDouble(f))
	}
	return CellInt(int64(f)), nil
}

// isCanonicalDate is whether s is exactly YYYY-MM-DD and names a day that exists,
// by the codec's own check of an instant.
func isCanonicalDate(s string) bool {
	return len(s) == 10 && instantFractionDigits(s+"T00:00:00Z") == 0
}

func castCell(ty string, c Cell) (Cell, *EvalError) {
	if isNull(c) {
		return Null, nil
	}
	switch ty {
	case TypeString:
		return CellStr(cellString(c)), nil
	case TypeFloat:
		if n, ok := asNum(c); ok {
			return CellFloat(n), nil
		}
		if c.Kind == TypeDecimal {
			// The nearest float — the cast says the pipeline asked for the
			// approximation. A decimal past the float range is refused, never ∞.
			if f, ok := DecimalToFloat(c.Value.(string)); ok {
				return CellFloat(f), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast decimal '"+c.Value.(string)+"' to float: outside the float range")
		}
		if c.Kind == TypeString {
			if f, ok := textToFloat(c.Value.(string)); ok {
				return CellFloat(f), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+c.Value.(string)+"' to float")
		}
		return Cell{}, evalErr(TypeError, "cannot cast to float")
	case TypeInt:
		switch c.Kind {
		case TypeInt:
			return c, nil
		case TypeFloat:
			return floatToInt(c.Value.(float64))
		case TypeDecimal:
			// Truncated toward zero, as a float is; outside int32 a named overflow.
			if v, ok := decimalTruncateToInt64(c.Value.(string)); ok && v >= math.MinInt32 && v <= math.MaxInt32 {
				return CellInt(v), nil
			}
			return Cell{}, evalErr(OverflowError, "decimal→int cast out of int32 range: "+c.Value.(string))
		case TypeBool:
			if c.Value.(bool) {
				return CellInt(1), nil
			}
			return CellInt(0), nil
		case TypeString:
			if i, ok := textToInt(c.Value.(string)); ok {
				return CellInt(i), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+c.Value.(string)+"' to int")
		}
		return Cell{}, evalErr(TypeError, "cannot cast to int")
	case TypeBool:
		switch c.Kind {
		case TypeBool:
			return c, nil
		case TypeInt:
			return CellBool(c.Value.(int64) != 0), nil
		}
		return Cell{}, evalErr(TypeError, "cannot cast to bool")
	case TypeDate:
		switch c.Kind {
		case TypeDate:
			return c, nil
		case TypeString:
			s := c.Value.(string)
			if isCanonicalDate(s) {
				return CellDate(s), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+s+"' to date: not a canonical YYYY-MM-DD")
		case TypeTimestamp:
			// A canonical instant is UTC, so its first ten characters are its day,
			// before 1970 as after.
			s := c.Value.(string)
			if instantFractionDigits(s) >= 0 {
				return CellDate(s[:10]), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+s+"' to date: not a canonical instant")
		}
		return Cell{}, evalErr(TypeError, "cannot cast to date")
	case TypeTimestamp, TypeTimestampMs, TypeTimestampUs, TypeTimestampNs:
		// Phase 2206 — a cast to any unit keeps the instant's one canonical text;
		// the unit is a statement about the column, not the cell.
		if c.Kind == TypeTimestamp {
			return c, nil
		}
		if c.Kind == TypeString {
			s := c.Value.(string)
			if n := instantFractionDigits(s); n >= 0 && n <= TimestampUnitDigits[ty] {
				return CellTimestamp(s), nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+s+"' to timestamp: not a canonical instant of its unit")
		}
		return Cell{}, evalErr(TypeError, "cannot cast to timestamp")
	case TypeDecimal:
		// An int is exactly a decimal; a string is read by the decimal grammar; a
		// FLOAT is the one place an approximation enters a decimal — its shortest
		// round-trip digits, which are the float's.
		switch c.Kind {
		case TypeDecimal, TypeString:
			if d, ok := CellDecimal(c.Value.(string)); ok {
				return d, nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast '"+c.Value.(string)+"' to decimal")
		case TypeInt:
			return Cell{Kind: TypeDecimal, Value: strconv.FormatInt(c.Value.(int64), 10)}, nil
		case TypeFloat:
			if t, ok := decimalOfFloat(c.Value.(float64)); ok {
				return Cell{Kind: TypeDecimal, Value: t}, nil
			}
			return Cell{}, evalErr(TypeError, "cannot cast a non-finite float to decimal")
		}
		return Cell{}, evalErr(TypeError, "cannot cast to decimal")
	}
	return Cell{}, evalErr(TypeError, "unknown cast type "+ty)
}

// checkScale refuses a rounding scale outside 0..MaxRoundingScale by name.
func checkScale(scale int) *EvalError {
	if scale < 0 || scale > MaxRoundingScale {
		return evalErr(TypeError, "rounding scale "+strconv.Itoa(scale)+" is outside 0.."+strconv.Itoa(MaxRoundingScale))
	}
	return nil
}

// roundedCell is THE rounding primitive over cells (Phase 277) — Rounded's, and
// through it the decimal arm of round / floor / ceil, its scale-0
// specialisations. The scale is checked first, then a null propagates, then an
// exact operand is brought to the scale; a float names the cast.
func roundedCell(mode string, scale int, c Cell) (Cell, *EvalError) {
	if e := checkScale(scale); e != nil {
		return Cell{}, e
	}
	if isNull(c) {
		return Null, nil
	}
	if c.Kind == TypeFloat {
		return Cell{}, decimalFloatMismatch("rounding")
	}
	x, ok := decimalText(c)
	if !ok {
		return Cell{}, evalErr(TypeError, "rounding of a non-numeric")
	}
	r, ok := decimalQuantize(mode, scale, x)
	if !ok {
		return Cell{}, evalErr(TypeError, "rounded: an operand is not decimal text")
	}
	return Cell{Kind: TypeDecimal, Value: r}, nil
}

// quotientCell is Quotient's primitive: the scale first, then a null operand
// propagates, then two exact operands divide, correctly rounded; a zero divisor
// answers null, as div's does.
func quotientCell(mode string, scale int, a, b Cell) (Cell, *EvalError) {
	if e := checkScale(scale); e != nil {
		return Cell{}, e
	}
	if isNull(a) || isNull(b) {
		return Null, nil
	}
	if a.Kind == TypeFloat || b.Kind == TypeFloat {
		return Cell{}, decimalFloatMismatch("quotient")
	}
	x, okx := decimalText(a)
	y, oky := decimalText(b)
	if !okx || !oky {
		return Cell{}, evalErr(TypeError, "quotient of a non-numeric")
	}
	q, isNullQ, ok := decimalDivide(mode, scale, x, y)
	switch {
	case !ok:
		return Cell{}, evalErr(TypeError, "quotient: an operand is not decimal text")
	case isNullQ:
		return Null, nil
	}
	return Cell{Kind: TypeDecimal, Value: q}, nil
}

// roundingScale resolves a rounding's scale slot. A param slot reaching the
// evaluator is unbound (params resolve by substitution before evaluation).
func roundingScale(r Rounding) (int, *EvalError) {
	if r.ScaleParam != "" {
		return 0, evalErr(UnboundParam, "unbound parameter '"+r.ScaleParam+"'")
	}
	return r.Scale, nil
}

// The fraction is read EXACTLY, x - floor x (or ceil x - x below zero), and
// compared with one half, as the reference does (fuaran-core#623): floor (x +
// 0.5) rounded the sum first, so 0.49999999999999994 answered 1 and an odd whole
// float between 2^52 and 2^53 answered the next one up.
func roundHalfAway(x float64) float64 {
	if x >= 0 {
		f := math.Floor(x)
		if x-f >= 0.5 {
			return f + 1
		}
		return f + 0
	}
	c := math.Ceil(x)
	if c-x >= 0.5 {
		return c - 1
	}
	return c
}

// ── Phase 2400: the power functions (the reference's D43) ───────────────────
//
// Two guarantees, stated per function. An INTEGER exponent is EXACT on every
// host: one pinned product tree over IEEE-754 multiplication, which every host
// rounds the same way, so the tree and not the host decides the bits. A float
// exponent, exp, ln and log10 are HOST-ROUNDED: the special-value table below
// answers every input the hosts' libraries disagree on BEFORE the host is
// called, and what remains is this host's math package — within the bound the
// transform laws compare in (expected.tolerance, in ulps).

// powGo is binary exponentiation with the accumulator empty until the first set
// bit, so a power takes exactly the multiplies its bits name: x^1 is x, x^2 is
// x*x, x^3 is x*(x*x), x^4 is (x*x)*(x*x). k is the exponent's magnitude, k > 0.
func powGo(b float64, k int64) float64 {
	var acc float64
	have := false
	for {
		if k%2 == 1 {
			if have {
				acc = acc * b
			} else {
				acc, have = b, true
			}
		}
		k /= 2
		if k == 0 {
			if have {
				return acc
			}
			return 1.0
		}
		b = b * b
	}
}

// powIntFloat is a float base under an integer exponent: x^0 is 1 with no
// multiply; a negative exponent is one reciprocal of the positive power, null
// where that power is zero (a zero base, or a power that underflowed), exactly
// as a division by zero is null. The caller has answered a NaN base.
func powIntFloat(x float64, n int64) Cell {
	switch {
	case n == 0:
		return CellFloat(1.0)
	case n > 0:
		return CellFloat(powGo(x, n))
	}
	p := powGo(x, -n)
	if p == 0 {
		return Null
	}
	return CellFloat(1.0 / p)
}

// powIntExact is an int base under a non-negative int exponent: the same product
// tree over int64, every product that leaves the int32 band refused by name, a
// base square that leaves it with exponent bits still to take included (every
// value it would still multiply into is at least as large).
func powIntExact(x, n int64) (Cell, *EvalError) {
	if n == 0 {
		return CellInt(1), nil
	}
	acc, b, k := int64(1), x, n
	for {
		if k%2 == 1 {
			c, err := checkedProduct("pow", acc, b)
			if err != nil {
				return Cell{}, err
			}
			acc = c.Value.(int64)
		}
		k /= 2
		if k == 0 {
			return CellInt(acc), nil
		}
		c, err := checkedProduct("pow", b, b)
		if err != nil {
			return Cell{}, err
		}
		b = c.Value.(int64)
	}
}

// powFloat is a float exponent: the special-value table, then the host. A NaN
// operand propagates (pow(1, NaN) and pow(NaN, 0) included); a zero exponent and
// a base of one answer 1, and so does a base of minus one under an infinite
// exponent; a zero base under a negative exponent and a finite negative base
// under a finite non-integer exponent are outside the reals and answer null.
func powFloat(x, y float64) Cell {
	switch {
	case math.IsNaN(x) || math.IsNaN(y):
		return CellFloat(math.NaN())
	case y == 0 || x == 1:
		return CellFloat(1.0)
	case x == 0 && y < 0:
		return Null
	case x == -1 && math.IsInf(y, 0):
		return CellFloat(1.0)
	case x < 0 && !math.IsInf(x, 0) && !math.IsInf(y, 0) && y != math.Floor(y):
		return Null
	}
	return CellFloat(math.Pow(x, y))
}

// expHost is exp's table: a NaN propagates; above the natural log of the largest
// double the answer is +Inf and below the natural log of half the smallest
// subnormal it is 0 — the two edges where a host's last-ulp rounding decides
// between a finite value and the limit; between them the host answers.
func expHost(x float64) float64 {
	switch {
	case math.IsNaN(x):
		return x
	case x > 709.782712893384:
		return math.Inf(1)
	case x < -745.1332191019412:
		return 0.0
	}
	return math.Exp(x)
}

// logHost is ln's and log10's table over a host logarithm: a NaN propagates,
// zero and below is null, one is exactly 0 and +Inf is +Inf; in between the
// host answers.
func logHost(log func(float64) float64, x float64) Cell {
	switch {
	case math.IsNaN(x):
		return CellFloat(x)
	case x <= 0:
		return Null
	case x == 1:
		return CellFloat(0.0)
	case math.IsInf(x, 1):
		return CellFloat(x)
	}
	return CellFloat(log(x))
}

func applyPower(fn string, args []Cell) (Cell, *EvalError) {
	if fn == "pow" {
		if len(args) != 2 {
			return Cell{}, evalErr(ArityError, "function 'pow' expects 2 args, got "+strconv.Itoa(len(args)))
		}
		x, y := args[0], args[1]
		switch {
		case isNull(x) || isNull(y):
			return Null, nil
		case x.Kind == TypeDecimal || y.Kind == TypeDecimal:
			return Cell{}, evalErr(TypeError, "pow of a decimal is not exact: write Pow(Cast(float, x), n)")
		case x.Kind == TypeInt && y.Kind == TypeInt:
			n := y.Value.(int64)
			if n >= 0 {
				return powIntExact(x.Value.(int64), n)
			}
			return powIntFloat(float64(x.Value.(int64)), n), nil
		case y.Kind == TypeInt:
			f, ok := asNum(x)
			if !ok {
				return Cell{}, evalErr(TypeError, "pow of a non-numeric")
			}
			if math.IsNaN(f) {
				return CellFloat(f), nil
			}
			return powIntFloat(f, y.Value.(int64)), nil
		}
		f, ok1 := asNum(x)
		g, ok2 := asNum(y)
		if !ok1 || !ok2 {
			return Cell{}, evalErr(TypeError, "pow of a non-numeric")
		}
		return powFloat(f, g), nil
	}
	if len(args) != 1 {
		return Cell{}, evalErr(ArityError, "function '"+fn+"' expects 1 args, got "+strconv.Itoa(len(args)))
	}
	c := args[0]
	if isNull(c) {
		return Null, nil
	}
	if c.Kind == TypeDecimal {
		spelled := map[string]string{"exp": "Exp", "ln": "Ln", "log10": "Log10"}[fn]
		return Cell{}, evalErr(TypeError, fn+" of a decimal is not exact: write "+spelled+"(Cast(float, x))")
	}
	f, ok := asNum(c)
	if !ok {
		return Cell{}, evalErr(TypeError, fn+" of a non-numeric")
	}
	switch fn {
	case "exp":
		return CellFloat(expHost(f)), nil
	case "ln":
		return logHost(math.Log, f), nil
	}
	return logHost(math.Log10, f), nil
}

// utf16Units is a text as the reference holds it. Every length and position the text
// functions answer or take is a count of these units, where a character above U+FFFF
// is two.
func utf16Units(s string) []uint16 { return utf16.Encode([]rune(s)) }

func applyScalar(fn string, args []Cell) (Cell, *EvalError) {
	arity := func(n int) *EvalError {
		if len(args) != n {
			return evalErr(ArityError, "function '"+fn+"' expects "+strconv.Itoa(n)+" args, got "+strconv.Itoa(len(args)))
		}
		return nil
	}
	switch fn {
	case "pow", "exp", "ln", "log10":
		return applyPower(fn, args)
	case "abs", "round", "floor", "ceil", "length", "lower", "upper":
		if e := arity(1); e != nil {
			return Cell{}, e
		}
		c := args[0]
		if isNull(c) {
			return Null, nil
		}
		switch fn {
		case "abs":
			switch c.Kind {
			case TypeInt:
				v := c.Value.(int64)
				if v < 0 {
					v = -v
				}
				// fuaran-core#623: the magnitude of the least int32 is past the
				// band, refused by name.
				return checkedInt("abs", v)
			case TypeFloat:
				return CellFloat(math.Abs(c.Value.(float64))), nil
			case TypeDecimal:
				if r, ok := decimalAbs(c.Value.(string)); ok {
					return Cell{Kind: TypeDecimal, Value: r}, nil
				}
				return Cell{}, evalErr(TypeError, "abs: an operand is not decimal text")
			}
			return Cell{}, evalErr(TypeError, "abs of a non-numeric")
		case "round", "floor", "ceil":
			// Over a decimal these are scale-0 Rounded under their pinned modes —
			// exact, through the one rounding kernel.
			if c.Kind == TypeDecimal {
				mode := map[string]string{"round": RoundHalfUp, "floor": RoundFloor, "ceil": RoundCeiling}[fn]
				return roundedCell(mode, 0, c)
			}
			n, ok := asNum(c)
			if !ok {
				return Cell{}, evalErr(TypeError, fn+" of a non-numeric")
			}
			switch fn {
			case "round":
				return CellFloat(roundHalfAway(n)), nil
			case "floor":
				return CellFloat(math.Floor(n)), nil
			default:
				return CellFloat(math.Ceil(n)), nil
			}
		}
		if c.Kind != TypeString {
			return Cell{}, evalErr(TypeError, fn+" of a non-string")
		}
		s := c.Value.(string)
		switch fn {
		case "length":
			return CellInt(int64(len(utf16Units(s)))), nil
		case "lower":
			return CellStr(lowerText(s)), nil
		default:
			return CellStr(upperText(s)), nil
		}
	case "substr":
		if e := arity(3); e != nil {
			return Cell{}, e
		}
		s, start, length := args[0], args[1], args[2]
		if isNull(s) {
			return Null, nil
		}
		sv, ok1 := s.Value.(string)
		stv, ok2 := start.Value.(int64)
		lnv, ok3 := length.Value.(int64)
		if s.Kind == TypeString && ok1 && start.Kind == TypeInt && ok2 && length.Kind == TypeInt && ok3 {
			units := utf16Units(sv)
			st := clampInt(int(stv), 0, len(units))
			end := st + clampInt(int(lnv), 0, len(units)-st)
			// Half a character above U+FFFF is no text, so a cut through one is
			// refused, the start first. A low half always follows its high half here.
			for _, at := range []int{st, end} {
				if at < len(units) && units[at]&0xFC00 == 0xDC00 {
					return Cell{}, evalErr(TypeError, "substr: a cut at position "+strconv.Itoa(at)+" splits a character above U+FFFF")
				}
			}
			return CellStr(string(utf16.Decode(units[st:end]))), nil
		}
		return Cell{}, evalErr(TypeError, "substr expects (string, int, int)")
	case "datePart":
		if e := arity(2); e != nil {
			return Cell{}, e
		}
		part, val := args[0], args[1]
		if isNull(val) {
			return Null, nil
		}
		if part.Kind == TypeString && (val.Kind == TypeString || val.Kind == TypeDate || val.Kind == TypeTimestamp) {
			ds, name := val.Value.(string), part.Value.(string)
			spans := map[string][2]int{"year": {0, 4}, "month": {5, 2}, "day": {8, 2}}
			span, ok := spans[name]
			if !ok {
				return Cell{}, evalErr(TypeError, "datePart: unknown part '"+name+"'")
			}
			lo, ln := span[0], span[1]
			units := utf16Units(ds)
			if len(units) < lo+ln {
				return Cell{}, evalErr(TypeError, "datePart: '"+ds+"' too short for "+name)
			}
			i := int64(0)
			for _, u := range units[lo : lo+ln] {
				if u < '0' || u > '9' {
					return Cell{}, evalErr(TypeError, "datePart: unparseable component in '"+ds+"'")
				}
				i = i*10 + int64(u-'0')
			}
			return CellInt(i), nil
		}
		return Cell{}, evalErr(TypeError, "datePart expects (string part, date/timestamp/string)")
	case "concat":
		// Variadic; any null arg propagates (compose coalesce for
		// treat-as-empty). Non-string args stringify via the same rendering
		// as a cast to string.
		if len(args) == 0 {
			return Cell{}, evalErr(ArityError, "function 'concat' expects at least 1 arg, got 0")
		}
		var sb strings.Builder
		for _, c := range args {
			if isNull(c) {
				return Null, nil
			}
			sb.WriteString(cellString(c))
		}
		return CellStr(sb.String()), nil
	case "trim":
		if e := arity(1); e != nil {
			return Cell{}, e
		}
		c := args[0]
		if isNull(c) {
			return Null, nil
		}
		if c.Kind != TypeString {
			return Cell{}, evalErr(TypeError, "trim of a non-string")
		}
		// Pinned ASCII set — NOT the full Unicode whitespace class, which
		// diverges between hosts (U+0085 et al.).
		return CellStr(strings.Trim(c.Value.(string), " \t\r\n")), nil
	case "replace":
		if e := arity(3); e != nil {
			return Cell{}, e
		}
		if isNull(args[0]) || isNull(args[1]) || isNull(args[2]) {
			return Null, nil
		}
		if args[0].Kind != TypeString || args[1].Kind != TypeString || args[2].Kind != TypeString {
			return Cell{}, evalErr(TypeError, "replace expects (string, string, string)")
		}
		subj := args[0].Value.(string)
		find := args[1].Value.(string)
		repl := args[2].Value.(string)
		// Pinned: empty `find` returns the subject unchanged.
		if find == "" {
			return CellStr(subj), nil
		}
		return CellStr(strings.ReplaceAll(subj, find, repl)), nil
	case "dateDiffDays":
		if e := arity(2); e != nil {
			return Cell{}, e
		}
		if isNull(args[0]) || isNull(args[1]) {
			return Null, nil
		}
		da, ea := civilDays(args[0])
		if ea != nil {
			return Cell{}, ea
		}
		db, eb := civilDays(args[1])
		if eb != nil {
			return Cell{}, eb
		}
		return CellInt(db - da), nil
	case "least", "greatest":
		// Variadic (at least one). Any null propagates, as concat's does;
		// incomparable operands are a typed error through the shared ordering.
		if len(args) == 0 {
			name := "Least"
			if fn == "greatest" {
				name = "Greatest"
			}
			return Cell{}, evalErr(ArityError, "function '"+name+"' expects 1 args, got 0")
		}
		for _, a := range args {
			if isNull(a) {
				return Null, nil
			}
		}
		best := args[0]
		for _, c := range args[1:] {
			k, ok := compareCells(best, c)
			if !ok {
				return Cell{}, evalErr(TypeError, "least/greatest over incompatible types")
			}
			if (fn == "least") != (k <= 0) {
				best = c
			}
		}
		return best, nil
	}
	return Cell{}, evalErr(TypeError, "unknown scalar fn "+fn)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func evalExpr(cols Schema, r row, e ColExpr) (Cell, *EvalError) {
	switch x := e.(type) {
	case Col:
		i := colIndex(cols, x.Name)
		if i < 0 {
			return Cell{}, unknownColumn(x.Name, cols)
		}
		return r[i], nil
	case Lit:
		return x.Cell, nil
	case Binary:
		a, ea := evalExpr(cols, r, x.Left)
		if ea != nil {
			return Cell{}, ea
		}
		b, eb := evalExpr(cols, r, x.Right)
		if eb != nil {
			return Cell{}, eb
		}
		switch x.Op {
		case "add", "sub", "mul", "div", "mod":
			return arith(x.Op, a, b)
		case "eq", "ne", "lt", "le", "gt", "ge":
			return comparison(x.Op, a, b)
		case "contains", "startsWith", "endsWith":
			return stringPred(x.Op, a, b)
		default:
			return logical(x.Op, a, b)
		}
	case Not:
		c, ce := evalExpr(cols, r, x.Expr)
		if ce != nil {
			return Cell{}, ce
		}
		if c.Kind == TypeBool {
			return CellBool(!c.Value.(bool)), nil
		}
		if isNull(c) {
			return Null, nil
		}
		return Cell{}, evalErr(TypeError, "not of a non-bool")
	case Coalesce:
		for _, sub := range x.Exprs {
			c, ce := evalExpr(cols, r, sub)
			if ce != nil {
				return Cell{}, ce
			}
			if !isNull(c) {
				return c, nil
			}
		}
		return Null, nil
	case Case:
		for _, wt := range x.Cases {
			w, ce := evalExpr(cols, r, wt.When)
			if ce != nil {
				return Cell{}, ce
			}
			if w.Kind == TypeBool && w.Value.(bool) {
				return evalExpr(cols, r, wt.Then)
			}
		}
		return evalExpr(cols, r, x.ElseExpr)
	case Cast:
		c, ce := evalExpr(cols, r, x.Expr)
		if ce != nil {
			return Cell{}, ce
		}
		return castCell(x.Type, c)
	case ApplyFn:
		argv := make([]Cell, len(x.Args))
		for i, a := range x.Args {
			c, ce := evalExpr(cols, r, a)
			if ce != nil {
				return Cell{}, ce
			}
			argv[i] = c
		}
		return applyScalar(x.Fn, argv)
	case Param:
		return Cell{}, evalErr(UnboundParam, "unbound parameter '"+x.Name+"'")
	case InList:
		sv, ce := evalExpr(cols, r, x.Subject)
		if ce != nil {
			return Cell{}, ce
		}
		if isNull(sv) {
			return Null, nil
		}
		// SQL three-valued membership: any equal => true; no match having
		// seen a null item => null; else false.
		sawNull := false
		for _, it := range x.Items {
			iv, ce := evalExpr(cols, r, it)
			if ce != nil {
				return Cell{}, ce
			}
			if isNull(iv) {
				sawNull = true
				continue
			}
			c, ok := compareCells(sv, iv)
			if !ok {
				return Cell{}, evalErr(TypeError, "in: comparison between incompatible types")
			}
			if c == 0 {
				return CellBool(true), nil
			}
		}
		if sawNull {
			return Null, nil
		}
		return CellBool(false), nil
	case IsNull:
		v, ce := evalExpr(cols, r, x.Expr)
		if ce != nil {
			return Cell{}, ce
		}
		return CellBool(isNull(v)), nil
	case InParam:
		// List params resolve by substitution before evaluation — one that
		// reaches the evaluator is unbound, same strictness as a scalar Param.
		return Cell{}, evalErr(UnboundParam, "unbound parameter '"+x.Name+"'")
	case Quotient:
		// Evaluation order: the scale, the dividend, the divisor.
		scale, se := roundingScale(x.Rounding)
		if se != nil {
			return Cell{}, se
		}
		if e := checkScale(scale); e != nil {
			return Cell{}, e
		}
		a, ea := evalExpr(cols, r, x.Dividend)
		if ea != nil {
			return Cell{}, ea
		}
		b, eb := evalExpr(cols, r, x.Divisor)
		if eb != nil {
			return Cell{}, eb
		}
		return quotientCell(x.Rounding.Mode, scale, a, b)
	case Rounded:
		scale, se := roundingScale(x.Rounding)
		if se != nil {
			return Cell{}, se
		}
		if e := checkScale(scale); e != nil {
			return Cell{}, e
		}
		c, ce := evalExpr(cols, r, x.Expr)
		if ce != nil {
			return Cell{}, ce
		}
		return roundedCell(x.Rounding.Mode, scale, c)
	case Convert:
		// Every step resolves a conversion before evaluation; one that reaches
		// here is resolved the same way, a mismatch raised when a row reaches it.
		_, resolved, ue := resolveUnits("expression", cols, x)
		if ue != nil {
			return Cell{}, ue
		}
		return evalExpr(cols, r, resolved)
	}
	return Cell{}, evalErr(TypeError, "unknown ColExpr")
}

// ── aggregates ───────────────────────────────────────────────────────────────

func presentNums(cells []Cell) []float64 {
	var out []float64
	for _, c := range cells {
		if n, ok := asNum(c); ok {
			out = append(out, n)
		}
	}
	return out
}

// minNormal is the smallest positive normal float, 2^-1022. A quantity below it
// has lost significand bits.
const minNormal = 0x1p-1022

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// powerOfTwoScale is the power of two that brings the largest magnitude of
// finite values into (1/2, 1]: halved while that magnitude is above one, doubled
// while it is at most a half, up to 2^1000 (past which every square is normal).
// It is one where every value is zero.
func powerOfTwoScale(xs []float64) float64 {
	var maxAbs float64
	for _, x := range xs {
		maxAbs = math.Max(maxAbs, math.Abs(x))
	}
	scale := 1.0
	for maxAbs*scale > 1.0 {
		scale *= 0.5
	}
	for maxAbs > 0 && maxAbs*scale <= 0.5 && scale < 0x1p1000 {
		scale *= 2.0
	}
	return scale
}

// populationStdDev is the plain formula over the values times scale, with the
// mean of their squared deviations. Each product is converted (float64(...)) so
// that no architecture fuses it into the following sum, which would move the
// last bit and with it the wire bytes.
func populationStdDev(xs []float64, scale float64) (deviation, meanSquare float64) {
	n := float64(len(xs))
	var total float64
	for _, x := range xs {
		total += float64(x * scale)
	}
	mean := total / n
	var squares float64
	for _, x := range xs {
		d := float64(x*scale) - mean
		squares += float64(d * d)
	}
	meanSquare = squares / n
	return math.Sqrt(meanSquare), meanSquare
}

// scaledMoments is the mean and the population standard deviation by Welford's
// recurrence over the scaled values, where no intermediate can leave the float
// range. Taken only where a plain formula overflowed over finite values.
func scaledMoments(xs []float64) (mean, deviation float64) {
	scale := powerOfTwoScale(xs)
	var m2 float64
	for i, x := range xs {
		y := float64(x * scale)
		d := y - mean
		mean += d / float64(i+1)
		m2 += float64(d * (y - mean))
	}
	return mean / scale, math.Sqrt(m2/float64(len(xs))) / scale
}

func allFinite(xs []float64) bool {
	for _, x := range xs {
		if !isFinite(x) {
			return false
		}
	}
	return true
}

// finiteOr is a float answer over finite values: itself where it is finite, and
// a named overflow where it is not.
func finiteOr(what string, f float64) (Cell, *EvalError) {
	if !isFinite(f) {
		return Cell{}, evalErr(OverflowError, what+" overflowed the float range")
	}
	return CellFloat(f), nil
}

// floatStdDev is the POPULATION standard deviation, as the reference computes it
// (fuaran-core#623): the plain formula; over finite values, the same formula at
// a power of two where the mean squared deviation fell below the normal range,
// and the scaled recurrence where the plain formula overflowed. A deviation that
// is itself past the float range is refused.
func floatStdDev(nums []float64) (Cell, *EvalError) {
	deviation, meanSquare := populationStdDev(nums, 1.0)
	switch {
	case !allFinite(nums) || (isFinite(deviation) && meanSquare >= minNormal):
		return CellFloat(deviation), nil
	case isFinite(deviation):
		scale := powerOfTwoScale(nums)
		scaled, _ := populationStdDev(nums, scale)
		return CellFloat(scaled / scale), nil
	}
	_, deviation = scaledMoments(nums)
	return finiteOr("stddev", deviation)
}

// floatAgg is sum / mean / median / stddev over the present numbers, in their
// order; null over none. None answers an infinity over finite values (Phase
// 3265): where the plain formula overflows, the mean is taken again by the
// scaled recurrence, the median halves before it adds, and a sum, which has no
// second form, is refused.
func floatAgg(fn string, nums []float64) (Cell, *EvalError) {
	if len(nums) == 0 {
		return Null, nil
	}
	switch fn {
	case "stddev":
		return floatStdDev(nums)
	case "median":
		sorted := append([]float64(nil), nums...)
		sort.SliceStable(sorted, func(i, j int) bool { return compareFloat(sorted[i], sorted[j]) < 0 })
		mid := len(sorted) / 2
		if len(sorted)%2 == 1 {
			return CellFloat(sorted[mid]), nil
		}
		a, b := sorted[mid-1], sorted[mid]
		plain := (a + b) / 2.0
		if isFinite(plain) || !isFinite(a) || !isFinite(b) {
			return CellFloat(plain), nil
		}
		return finiteOr(fn, a/2.0+b/2.0)
	}
	var plain float64
	for _, x := range nums {
		plain += x
	}
	if fn == "mean" {
		plain /= float64(len(nums))
	}
	if isFinite(plain) || !allFinite(nums) {
		return CellFloat(plain), nil
	}
	if fn == "mean" {
		plain, _ = scaledMoments(nums)
	}
	return finiteOr(fn, plain)
}

// extreme is min (keeping the FIRST of equals) or max (keeping the LAST) of the
// present cells; an incomparable pair keeps the incumbent.
func extreme(isMin bool, present []Cell) Cell {
	if len(present) == 0 {
		return Null
	}
	acc := present[0]
	for _, b := range present[1:] {
		c, ok := compareCells(acc, b)
		if ok && !(isMin == (c <= 0)) {
			acc = b
		}
	}
	return acc
}

// distinctCount is the number of distinct present values by the grouping key.
func distinctCount(present []Cell) int64 {
	seen := map[string]bool{}
	for _, c := range present {
		seen[cellKey(c)] = true
	}
	return int64(len(seen))
}

func aggCells(fn, srcType string, cells []Cell) (Cell, *EvalError) {
	if srcType == TypeDecimal {
		return aggDecimals(fn, cells)
	}
	var present []Cell
	for _, c := range cells {
		if !isNull(c) {
			present = append(present, c)
		}
	}
	switch fn {
	case "count":
		return CellInt(int64(len(present))), nil
	case "countDistinct":
		return CellInt(distinctCount(present)), nil
	case "first":
		if len(cells) > 0 {
			return cells[0], nil
		}
		return Null, nil
	case "last":
		if len(cells) > 0 {
			return cells[len(cells)-1], nil
		}
		return Null, nil
	case "sum", "mean", "median", "stddev":
		nums := presentNums(cells)
		if fn != "sum" || srcType != TypeInt || len(nums) == 0 {
			return floatAgg(fn, nums)
		}
		// Exact, and checked ONCE, at the end: a running total may leave the
		// int32 band and return. An int64 holds it, since 2^32 rows of the
		// greatest magnitude an int column holds would be needed to pass one.
		var total int64
		for _, n := range nums {
			total += int64(n)
		}
		return checkedInt(fn, total)
	}
	return extreme(fn == "min", present), nil
}

// aggDecimals is every aggregate over a decimal column. The column is ADMITTED
// first: each present cell is read canonically (an int as the decimal it widens
// to), and a cell that is not decimal text is refused by name, outranking every
// answer. Sum is EXACT and a decimal; min / max compare exactly; mean / median /
// stddev read each value at its nearest float, and a value past the float range
// is refused for them rather than answered as an infinity.
func aggDecimals(fn string, cells []Cell) (Cell, *EvalError) {
	admitted := make([]Cell, len(cells))
	var present []Cell
	for i, c := range cells {
		if isNull(c) {
			admitted[i] = Null
			continue
		}
		text, ok := decimalText(c)
		canonical, okc := DecimalCanonical(text)
		if !ok || !okc {
			return Cell{}, evalErr(AggError, "aggregate over a decimal column met a cell outside its type: "+cellString(c))
		}
		admitted[i] = Cell{Kind: TypeDecimal, Value: canonical}
		present = append(present, admitted[i])
	}
	switch fn {
	case "count":
		return CellInt(int64(len(present))), nil
	case "countDistinct":
		return CellInt(distinctCount(present)), nil
	case "first":
		if len(admitted) > 0 {
			return admitted[0], nil
		}
		return Null, nil
	case "last":
		if len(admitted) > 0 {
			return admitted[len(admitted)-1], nil
		}
		return Null, nil
	case "sum":
		if len(present) == 0 {
			return Null, nil
		}
		total := present[0].Value.(string)
		for _, c := range present[1:] {
			total, _ = DecimalAdd(total, c.Value.(string))
		}
		return Cell{Kind: TypeDecimal, Value: total}, nil
	case "mean", "stddev", "median":
		nums := make([]float64, 0, len(present))
		for _, c := range present {
			f, ok := DecimalToFloat(c.Value.(string))
			if !ok {
				return Cell{}, evalErr(OverflowError, "the decimal "+c.Value.(string)+" is past the float range, and "+fn+" is a float")
			}
			nums = append(nums, f)
		}
		return floatAgg(fn, nums)
	}
	return extreme(fn == "min", present), nil
}

func aggType(fn, srcType string) string {
	switch fn {
	case "count", "countDistinct":
		return TypeInt
	case "mean", "median", "stddev":
		return TypeFloat
	}
	return srcType
}

// ── sort comparator (stable; nulls last regardless of direction) ─────────────

func rowKeyCompare(cols Schema, by []OrderKey, r1, r2 row) int {
	for _, o := range by {
		i := colIndex(cols, o.Col)
		if i < 0 {
			continue
		}
		a, b := r1[i], r2[i]
		an, bn := isNull(a), isNull(b)
		var c int
		switch {
		case an && bn:
			c = 0
		case an:
			c = 1
		case bn:
			c = -1
		default:
			cc, ok := compareCells(a, b)
			if !ok {
				c = 0
			} else if o.Dir == "asc" {
				c = cc
			} else {
				c = -cc
			}
		}
		if c != 0 {
			return c
		}
	}
	return 0
}

// ── structural key for grouping / distinct ──────────────────────────────────

func cellKey(c Cell) string {
	switch c.Kind {
	case TypeInt:
		return "i\x00" + strconv.FormatInt(c.Value.(int64), 10)
	case TypeFloat:
		return "f\x00" + canonical.FormatFiniteDouble(c.Value.(float64))
	case TypeBool:
		if c.Value.(bool) {
			return "b\x001"
		}
		return "b\x000"
	case TypeString, TypeDate, TypeTimestamp:
		return c.Kind + "\x00" + c.Value.(string)
	case TypeDecimal:
		// The CANONICAL text under its own tag: 1.50 and 1.5 are one value, and a
		// decimal never shares a key with an int or a float of the same value.
		return "m\x00" + decimalCanonicalOrSelf(c.Value.(string))
	}
	return "n"
}

// rowKey is the row's identity for groupBy, distinct, the set operations,
// window partitions and pivot: each cell's key LENGTH-PREFIXED (its byte
// length, a colon, the key), as the reference does. A bare separator is not
// injective, because a string cell's key carries its text and that text may
// spell the separator and another cell's tag, so two different rows would
// share one key. Which cells are equal is cellKey's business alone.
func rowKey(cells []Cell) string {
	var b strings.Builder
	for _, c := range cells {
		k := cellKey(c)
		b.WriteString(strconv.Itoa(len(k)))
		b.WriteByte(':')
		b.WriteString(k)
	}
	return b.String()
}

// ── the unit check (Phase 2208, the reference's Phase 429 / D29) ─────────────
//
// A column's unit is a fact of its schema entry, so the check is a static walk
// over the step's schema before any row: an empty frame is checked exactly as a
// full one. The walk answers the expression's unit — nil is UNCONSTRAINED: a
// literal, a param, a column that states no unit; it composes with anything, so
// a unitless pipeline passes and evaluates as it always did — and rewrites every
// Convert to the cast (and factor) it stands for.

// colUnit is the unit a schema states for a column, where it states one.
func colUnit(cols Schema, name string) *Unit {
	if i := colIndex(cols, name); i >= 0 {
		return cols[i].Unit
	}
	return nil
}

// stated is an entry under a stated unit, or as it is.
func stated(u *Unit, e SchemaEntry) SchemaEntry {
	if u != nil {
		e.Unit = u
	}
	return e
}

// renamed is the entry under another name, every metadatum kept.
func renamed(e SchemaEntry, name string) SchemaEntry {
	e.Name = name
	return e
}

// exprText is a compact text of an expression for a refusal — the reference's.
func exprText(e ColExpr) string {
	args := func(xs []ColExpr) string {
		parts := make([]string, len(xs))
		for i, x := range xs {
			parts[i] = exprText(x)
		}
		return strings.Join(parts, ", ")
	}
	switch x := e.(type) {
	case Col:
		return "'" + x.Name + "'"
	case Lit:
		return cellString(x.Cell)
	case Param:
		return "$" + x.Name
	case Binary:
		return strings.ToLower(x.Op) + "(" + exprText(x.Left) + ", " + exprText(x.Right) + ")"
	case Not:
		return "not(" + exprText(x.Expr) + ")"
	case Coalesce:
		return "coalesce(" + args(x.Exprs) + ")"
	case Case:
		var arms []ColExpr
		for _, wt := range x.Cases {
			arms = append(arms, wt.When, wt.Then)
		}
		return "case(" + args(arms) + ", " + exprText(x.ElseExpr) + ")"
	case Cast:
		return "cast(" + x.Type + ", " + exprText(x.Expr) + ")"
	case ApplyFn:
		return strings.ToLower(x.Fn) + "(" + args(x.Args) + ")"
	case InList:
		return "in(" + exprText(x.Subject) + "; " + args(x.Items) + ")"
	case IsNull:
		return "isNull(" + exprText(x.Expr) + ")"
	case InParam:
		return "in(" + exprText(x.Subject) + "; $" + x.Name + ")"
	case Quotient:
		return "quotient(" + exprText(x.Dividend) + ", " + exprText(x.Divisor) + ")"
	case Rounded:
		return "rounded(" + exprText(x.Expr) + ")"
	case Convert:
		return "convert(" + exprText(x.Expr) + ", " + x.Unit.String() + ")"
	}
	return "?"
}

func unitMismatch(step string, at ColExpr, left, right string) *EvalError {
	return evalErr(UnitMismatch, "unit mismatch in "+step+": "+left+" against "+right+" in "+exprText(at))
}

// powerRangeText is what a power, product or quotient whose exponent would
// leave the algebra's range is refused against.
const powerRangeText = "a power the algebra can carry"

// resolveUnits is the unit of e over cols, and e with every Convert resolved —
// the reference's resolveUnitsIn. step names the step a refusal is about.
// Addition, subtraction, comparison, coalesce, case arms, least / greatest and
// in require ONE unit among the operands that state one, and the answer carries
// it; multiplication, division, quotient and mod compose through the algebra;
// cast, abs, round, floor, ceil and rounded keep their operand's unit; a
// boolean, a text and a date carry none; a literal and a param are unconstrained.
func resolveUnits(step string, cols Schema, e ColExpr) (*Unit, ColExpr, *EvalError) {
	mismatch := func(l, r Unit) (*Unit, ColExpr, *EvalError) {
		return nil, nil, unitMismatch(step, e, l.String(), r.String())
	}
	// agree folds units into one: an unconstrained operand takes the other's.
	agree := func(acc *Unit, units []*Unit) (*Unit, *EvalError) {
		for _, u := range units {
			switch {
			case u == nil:
			case acc == nil:
				acc = u
			case !acc.Equal(*u):
				return nil, unitMismatch(step, e, acc.String(), u.String())
			}
		}
		return acc, nil
	}
	many := func(xs []ColExpr) ([]*Unit, []ColExpr, *EvalError) {
		us := make([]*Unit, len(xs))
		out := make([]ColExpr, len(xs))
		for i, x := range xs {
			u, r, ue := resolveUnits(step, cols, x)
			if ue != nil {
				return nil, nil, ue
			}
			us[i], out[i] = u, r
		}
		return us, out, nil
	}
	product := func(a, b *Unit) (*Unit, *EvalError) {
		if a == nil {
			return b, nil
		}
		if b == nil {
			return a, nil
		}
		p, ok := MulUnit(*a, *b)
		if !ok {
			return nil, unitMismatch(step, e, a.String(), powerRangeText)
		}
		return &p, nil
	}
	// quotient: an unconstrained dividend is dimensionless over a stated divisor
	// (1 / s is /s), an unconstrained divisor leaves the dividend's unit.
	quotient := func(a, b *Unit) (*Unit, *EvalError) {
		if b == nil {
			return a, nil
		}
		dividend := Unit{}
		if a != nil {
			dividend = *a
		}
		q, ok := DivUnit(dividend, *b)
		if !ok {
			return nil, unitMismatch(step, e, dividend.String(), powerRangeText)
		}
		return &q, nil
	}
	firstDimensioned := func(units []*Unit) *Unit {
		for _, u := range units {
			if u != nil && !u.Equal(Unit{}) {
				return u
			}
		}
		return nil
	}
	switch x := e.(type) {
	case Col:
		return colUnit(cols, x.Name), e, nil
	case Lit, Param:
		return nil, e, nil
	case Binary:
		us, rs, ue := many([]ColExpr{x.Left, x.Right})
		if ue != nil {
			return nil, nil, ue
		}
		e2 := Binary{Op: x.Op, Left: rs[0], Right: rs[1]}
		var u *Unit
		switch x.Op {
		case "add", "sub":
			u, ue = agree(us[0], us[1:])
		case "mul":
			u, ue = product(us[0], us[1])
		case "div":
			u, ue = quotient(us[0], us[1])
		case "mod":
			u = us[0]
		case "eq", "ne", "lt", "le", "gt", "ge":
			_, ue = agree(us[0], us[1:])
		}
		if ue != nil {
			return nil, nil, ue
		}
		return u, e2, nil
	case Not:
		_, r, ue := resolveUnits(step, cols, x.Expr)
		if ue != nil {
			return nil, nil, ue
		}
		return nil, Not{Expr: r}, nil
	case IsNull:
		_, r, ue := resolveUnits(step, cols, x.Expr)
		if ue != nil {
			return nil, nil, ue
		}
		return nil, IsNull{Expr: r}, nil
	case InParam:
		_, r, ue := resolveUnits(step, cols, x.Subject)
		if ue != nil {
			return nil, nil, ue
		}
		return nil, InParam{Subject: r, Name: x.Name}, nil
	case Coalesce:
		us, rs, ue := many(x.Exprs)
		if ue != nil {
			return nil, nil, ue
		}
		u, ue := agree(nil, us)
		if ue != nil {
			return nil, nil, ue
		}
		return u, Coalesce{Exprs: rs}, nil
	case Case:
		whens := make([]ColExpr, len(x.Cases))
		thens := make([]ColExpr, len(x.Cases))
		for i, wt := range x.Cases {
			whens[i], thens[i] = wt.When, wt.Then
		}
		_, rw, ue := many(whens)
		if ue != nil {
			return nil, nil, ue
		}
		ut, rt, ue := many(thens)
		if ue != nil {
			return nil, nil, ue
		}
		ue2, re, ue := resolveUnits(step, cols, x.ElseExpr)
		if ue != nil {
			return nil, nil, ue
		}
		u, ue := agree(ue2, ut)
		if ue != nil {
			return nil, nil, ue
		}
		cases := make([]WhenThen, len(x.Cases))
		for i := range x.Cases {
			cases[i] = WhenThen{When: rw[i], Then: rt[i]}
		}
		return u, Case{Cases: cases, ElseExpr: re}, nil
	case Cast:
		u, r, ue := resolveUnits(step, cols, x.Expr)
		if ue != nil {
			return nil, nil, ue
		}
		return u, Cast{Type: x.Type, Expr: r}, nil
	case ApplyFn:
		us, rs, ue := many(x.Args)
		if ue != nil {
			return nil, nil, ue
		}
		e2 := ApplyFn{Fn: x.Fn, Args: rs}
		switch x.Fn {
		case "abs", "round", "floor", "ceil":
			if len(us) > 0 {
				return us[0], e2, nil
			}
			return nil, e2, nil
		case "least", "greatest":
			u, ue := agree(nil, us)
			if ue != nil {
				return nil, nil, ue
			}
			return u, e2, nil
		case "pow":
			// An integer-LITERAL exponent composes the unit through the algebra
			// (m squared is m2; to the power zero, unconstrained); any other power
			// takes a dimensionless operand only.
			if len(x.Args) == 2 {
				if l, ok := x.Args[1].(Lit); ok && l.Cell.Kind == TypeInt {
					n := l.Cell.Value.(int64)
					if us[0] == nil || n == 0 {
						return nil, e2, nil
					}
					p, ok := PowUnit(*us[0], n)
					if !ok {
						return nil, nil, unitMismatch(step, e, us[0].String(), powerRangeText)
					}
					return &p, e2, nil
				}
			}
			if u := firstDimensioned(us); u != nil {
				return mismatch(*u, Unit{})
			}
			return nil, e2, nil
		case "exp", "ln", "log10":
			if u := firstDimensioned(us); u != nil {
				return mismatch(*u, Unit{})
			}
			return nil, e2, nil
		}
		return nil, e2, nil
	case InList:
		us, rs, ue := many(append([]ColExpr{x.Subject}, x.Items...))
		if ue != nil {
			return nil, nil, ue
		}
		if _, ue := agree(nil, us); ue != nil {
			return nil, nil, ue
		}
		return nil, InList{Subject: rs[0], Items: rs[1:]}, nil
	case Quotient:
		us, rs, ue := many([]ColExpr{x.Dividend, x.Divisor})
		if ue != nil {
			return nil, nil, ue
		}
		u, ue := quotient(us[0], us[1])
		if ue != nil {
			return nil, nil, ue
		}
		return u, Quotient{Dividend: rs[0], Divisor: rs[1], Rounding: x.Rounding}, nil
	case Rounded:
		u, r, ue := resolveUnits(step, cols, x.Expr)
		if ue != nil {
			return nil, nil, ue
		}
		return u, Rounded{Expr: r, Rounding: x.Rounding}, nil
	case Convert:
		// Over an operand stating no unit, a TAG: the operand as a float under
		// the unit. Over a compatible unit, the float times the exact factor as
		// a float literal. Across dimensions, refused.
		source, r, ue := resolveUnits(step, cols, x.Expr)
		if ue != nil {
			return nil, nil, ue
		}
		target := x.Unit
		asFloat := Cast{Type: TypeFloat, Expr: r}
		if source == nil || source.Equal(target) {
			return &target, asFloat, nil
		}
		num, den, ok := ConversionFactor(*source, target)
		if !ok {
			return mismatch(*source, target)
		}
		return &target, Binary{Op: "mul", Left: asFloat, Right: Lit{Cell: CellFloat(ratioToFloat(num, den))}}, nil
	}
	return nil, e, nil
}

// aggregateUnit is the unit an aggregate's column carries: a count is
// dimensionless, every other aggregate keeps its source's.
func aggregateUnit(fn string, source *Unit) *Unit {
	if fn == "count" || fn == "countDistinct" {
		return nil
	}
	return source
}

// windowUnit is the unit a window column carries: the ranking family none, the
// shifting and running families their source's.
func windowUnit(fn string, source *Unit) *Unit {
	if fn == "rowNumber" || fn == "rank" {
		return nil
	}
	return source
}

// sharedUnit is an unpivot's value unit: the one unit every value column
// states, none where they differ or any states none.
func sharedUnit(cols Schema, valueVars []string) *Unit {
	var first *Unit
	for i, n := range valueVars {
		u := colUnit(cols, n)
		if u == nil || (i > 0 && !first.Equal(*u)) {
			return nil
		}
		if i == 0 {
			first = u
		}
	}
	return first
}

// unitsAgree meets two columns as one (a union's pair, a set op's pair): the
// left entry under the one unit the pair states, or the mismatch.
func unitsAgree(what string, left, right SchemaEntry) (SchemaEntry, *EvalError) {
	switch {
	case left.Unit != nil && right.Unit != nil && !left.Unit.Equal(*right.Unit):
		return left, unitMismatch(what+" '"+left.Name+"'", Col{Name: left.Name}, left.Unit.String(), right.Unit.String())
	case left.Unit == nil && right.Unit != nil:
		left.Unit = right.Unit
	}
	return left, nil
}
