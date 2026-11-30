package wire

import (
	"encoding/json"
	"math"
	"strconv"
)

// The knot rule a `Curve` form field's value is held to (Phase 2755,
// WIRE_FORMAT.md §3.6.39). A curve value is the knot list an `Interpolate`
// expression reads, so the one rule it answers to is that expression's: at
// least two knots, every coordinate finite, x strictly increasing, and every
// gap, rise and secant between neighbours finite. Each refusal names the knot
// the way the compute layer's InvalidKnots does, word for word.

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// IsCurveScale reports a declared scale a curve can be drawn in: both ends
// finite, min below max.
func IsCurveScale(lo, hi float64) bool { return finite(lo) && finite(hi) && lo < hi }

// CheckKnots applies the knot rule: "" when the knots pass, otherwise the
// detail InvalidKnots carries after its "interpolate: " prefix.
func CheckKnots(knots [][2]float64) string {
	n := len(knots)
	if n < 2 {
		return strconv.Itoa(n) + " knot(s); a curve needs at least two"
	}
	for k := 0; k < n; k++ {
		x, y := knots[k][0], knots[k][1]
		if !(finite(x) && finite(y)) {
			return "knot " + strconv.Itoa(k) + " is not finite"
		}
		if k > 0 {
			px, py := knots[k-1][0], knots[k-1][1]
			if !(x > px) {
				return "knot " + strconv.Itoa(k) + "'s x does not strictly increase on knot " + strconv.Itoa(k-1) + "'s"
			}
			if !(finite(x-px) && finite(y-py) && finite((y-py)/(x-px))) {
				return "the segment from knot " + strconv.Itoa(k-1) + " to knot " + strconv.Itoa(k) + " overflows"
			}
		}
	}
	return ""
}

// NumberOf reads a decoded number value (an Int or a Float) as a float64.
func NumberOf(v Value) (float64, bool) {
	switch n := v.(type) {
	case Int:
		return float64(n), true
	case Float:
		return float64(n), true
	}
	return 0, false
}

// KnotsOf reads a decoded knot list — an Arr of two-number Arrs — or reports
// false for any other shape.
func KnotsOf(v Value) ([][2]float64, bool) {
	arr, ok := v.(Arr)
	if !ok {
		return nil, false
	}
	out := make([][2]float64, len(arr))
	for k, item := range arr {
		pair, ok := item.(Arr)
		if !ok || len(pair) != 2 {
			return nil, false
		}
		x, okx := NumberOf(pair[0])
		y, oky := NumberOf(pair[1])
		if !okx || !oky {
			return nil, false
		}
		out[k] = [2]float64{x, y}
	}
	return out, true
}

// knotListStatic decodes a Curve field's Static knot list and holds it to the
// knot rule. Every refusal is reported at the value slot with the rule's own
// sentence: a member that is not a pair of numbers is the same mistake as two
// knots out of order (a value no Interpolate reads), so it is one refusal at one
// path rather than a type error at an element.
func knotListStatic(w *walkState, raw any, path string) Value {
	refuse := func(why string) {
		fail(CodeWrongType, path, "a knot list an Interpolate accepts ("+why+") (WIRE_FORMAT.md §3.6.39)")
	}
	arr, ok := raw.([]any)
	if !ok {
		refuse("a knot list is an array of [x, y] pairs")
	}
	out := make(Arr, len(arr))
	for k, item := range arr {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			refuse("knot " + strconv.Itoa(k) + " is not an [x, y] pair of numbers")
		}
		vals := Arr{nil, nil}
		for i := range pair {
			if !isNumberLike(pair[i]) {
				refuse("knot " + strconv.Itoa(k) + " is not an [x, y] pair of numbers")
			}
			vals[i] = expectNumber(w, pair[i], path)
		}
		out[k] = vals
	}
	knots, _ := KnotsOf(out)
	if why := CheckKnots(knots); why != "" {
		refuse(why)
	}
	return out
}

func decodeBindingKnots(w *walkState, raw any, path string) Value {
	return decodeBindingWith(w, raw, path, knotListStatic)
}

// decodeCurveScale decodes a Curve's x or y: the {max, min} record, refused as
// a whole when it is no scale — a control with no extent has nothing to draw its
// knots between (the Rating max-of-zero line).
func decodeCurveScale(w *walkState, raw any, path string) Value {
	v := decodeRangePair(w, raw, path)
	o, _ := v.(Obj)
	lo, okl := NumberOf(o.Fields["min"])
	hi, okh := NumberOf(o.Fields["max"])
	if !okl || !okh || !IsCurveScale(lo, hi) {
		fail(CodeWrongType, path,
			"a scale {max, min} with finite ends and min below max — a curve needs an extent to draw its knots in (WIRE_FORMAT.md §3.6.39)")
	}
	return v
}

// SeededCurve is "no curve shaped yet": the straight line across the declared
// scales, the auto-bind placeholder, as its decoded wire shape.
func SeededCurve(xs, ys Obj) Value {
	return Arr{Arr{xs.Fields["min"], ys.Fields["min"]}, Arr{xs.Fields["max"], ys.Fields["max"]}}
}

// isNumberLike reports a raw JSON number, or one of the three non-finite
// sentinel strings a float slot admits (WIRE_FORMAT.md §7).
func isNumberLike(raw any) bool {
	if _, ok := raw.(json.Number); ok {
		return true
	}
	if s, ok := raw.(string); ok {
		_, sentinel := nonFiniteSentinel(s)
		return sentinel
	}
	return false
}
