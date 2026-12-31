package renderer

import (
	"math"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// The curve input's SSR floor (Phase 2755, WIRE_FORMAT.md §3.6.39): the
// drawing — the declared method's curve through the knots, the knots as plain
// dots, decoration only — above a table of number inputs that is both the
// assistive-technology reading of the value and the form-submittable one. With
// no script there is no gesture that moves a knot, so no handle is drawn and no
// slider role is claimed; the table is the control a reader can edit. The
// geometry is the reference host's CurveModel, so every host draws the same
// curve.

const (
	curveWidth  = 320.0
	curveHeight = 200.0
	curvePad    = 10.0
)

func curveFigure(v float64) string {
	return strconv.FormatFloat(math.Round(v*10000)/10000, 'f', -1, 64)
}

type curveScale struct{ lo, hi float64 }

func curveScaleOf(v wire.Value) (curveScale, bool) {
	o, ok := v.(wire.Obj)
	if !ok {
		return curveScale{}, false
	}
	lo, okl := wire.NumberOf(o.Fields["min"])
	hi, okh := wire.NumberOf(o.Fields["max"])
	if !okl || !okh || !wire.IsCurveScale(lo, hi) {
		return curveScale{}, false
	}
	return curveScale{lo, hi}, true
}

func curveToView(xs, ys curveScale, x, y float64) (float64, float64) {
	px := curvePad + (x-xs.lo)/(xs.hi-xs.lo)*(curveWidth-2*curvePad)
	py := curvePad + (ys.hi-y)/(ys.hi-ys.lo)*(curveHeight-2*curvePad)
	return px, py
}

// curveSlopes — the compute layer's pinned monotone-cubic slope rule
// (Fritsch–Carlson): the end segments' secants at the ends, the mean of two
// secants of one strict sign inside and zero otherwise; then a flat segment
// zeroes both its tangents and a tangent over three times its secant is brought
// down to three times it.
func curveSlopes(knots [][2]float64) []float64 {
	n := len(knots)
	m := make([]float64, n)
	if n < 2 {
		return m
	}
	d := make([]float64, n-1)
	for k := 0; k < n-1; k++ {
		d[k] = (knots[k+1][1] - knots[k][1]) / (knots[k+1][0] - knots[k][0])
	}
	m[0], m[n-1] = d[0], d[n-2]
	for k := 1; k < n-1; k++ {
		if (d[k-1] > 0 && d[k] > 0) || (d[k-1] < 0 && d[k] < 0) {
			m[k] = (d[k-1] + d[k]) / 2
		}
	}
	for k := 0; k < n-1; k++ {
		if d[k] == 0 {
			m[k], m[k+1] = 0, 0
			continue
		}
		if m[k]/d[k] > 3 {
			m[k] = 3 * d[k]
		}
		if m[k+1]/d[k] > 3 {
			m[k+1] = 3 * d[k]
		}
	}
	return m
}

// curvePath is the SVG path the method draws through the knots: straight
// segments, a flat step from each knot to the next, or the monotone cubic as
// one Bézier segment per span (a cubic Hermite segment IS a cubic Bézier).
func curvePath(method string, xs, ys curveScale, knots [][2]float64) string {
	if len(knots) == 0 {
		return ""
	}
	pt := func(x, y float64) string {
		px, py := curveToView(xs, ys, x, y)
		return curveFigure(px) + " " + curveFigure(py)
	}
	parts := []string{"M " + pt(knots[0][0], knots[0][1])}
	m := []float64(nil)
	if method == "monotoneCubic" {
		m = curveSlopes(knots)
	}
	for k := 0; k < len(knots)-1; k++ {
		xa, ya, xb, yb := knots[k][0], knots[k][1], knots[k+1][0], knots[k+1][1]
		switch method {
		case "step":
			parts = append(parts, "L "+pt(xb, ya)+" L "+pt(xb, yb))
		case "monotoneCubic":
			h := xb - xa
			parts = append(parts, "C "+pt(xa+h/3, ya+m[k]*h/3)+", "+pt(xb-h/3, yb-m[k+1]*h/3)+", "+pt(xb, yb))
		default:
			parts = append(parts, "L "+pt(xb, yb))
		}
	}
	return strings.Join(parts, " ")
}

func curveKnotLabel(label string, k, n int) string {
	own := "knot " + strconv.Itoa(k+1) + " of " + strconv.Itoa(n)
	if label == "" {
		return own
	}
	return label + ", " + own
}

// curveField renders a form field or filter chip's Curve control. A value that
// breaks the knot rule is drawn as the seeded straight line across the scales,
// never as given.
func (r *renderer) curveField(name, label string, lead []attr, kind wire.Obj, value wire.Value, isDisabled bool) string {
	xs, okx := curveScaleOf(kind.Fields["x"])
	ys, oky := curveScaleOf(kind.Fields["y"])
	if !okx || !oky {
		return voidElement("input", append([]attr{{"class", "fuaran-form-field-control"}}, lead...))
	}
	method := "linear"
	if m, ok := kind.Fields["method"].(wire.Str); ok {
		method = string(m)
	}
	knots, ok := wire.KnotsOf(r.resolve(value))
	if !ok || wire.CheckKnots(knots) != "" {
		knots = [][2]float64{{xs.lo, ys.lo}, {xs.hi, ys.hi}}
	}
	n := len(knots)

	var dots strings.Builder
	for _, kn := range knots {
		px, py := curveToView(xs, ys, kn[0], kn[1])
		dots.WriteString(element("circle", []attr{
			{"class", "fuaran-curve-knot"}, {"cx", curveFigure(px)}, {"cy", curveFigure(py)}, {"r", "5"},
		}, ""))
	}
	svg := element("svg", []attr{
		{"class", "fuaran-curve-plot"},
		{"viewBox", "0 0 " + curveFigure(curveWidth) + " " + curveFigure(curveHeight)},
		{"aria-hidden", "true"},
		{"focusable", "false"},
	}, element("rect", []attr{
		{"class", "fuaran-curve-frame"},
		{"x", curveFigure(curvePad)}, {"y", curveFigure(curvePad)},
		{"width", curveFigure(curveWidth - 2*curvePad)}, {"height", curveFigure(curveHeight - 2*curvePad)},
	}, "")+element("path", []attr{{"class", "fuaran-curve-line"}, {"d", curvePath(method, xs, ys, knots)}}, "")+dots.String())

	cell := func(k int, axis string, v float64, s curveScale) string {
		cellAttrs := []attr{
			{"class", "fuaran-form-input fuaran-curve-figure"},
			{"type", "number"},
			{"name", name + "[" + strconv.Itoa(k) + "][" + axis + "]"},
			{"min", curveFigure(s.lo)},
			{"max", curveFigure(s.hi)},
			{"step", "any"},
			{"aria-label", curveKnotLabel(label, k, n) + ", " + axis},
			{"data-fuaran-curve-knot", strconv.Itoa(k)},
			{"data-fuaran-curve-axis", axis},
			{"value", curveFigure(v)},
		}
		if isDisabled {
			cellAttrs = append(cellAttrs, attr{"disabled", ""})
		}
		return element("td", nil, voidElement("input", cellAttrs))
	}
	var rows strings.Builder
	for k, kn := range knots {
		rows.WriteString(element("tr", nil, cell(k, "x", kn[0], xs)+cell(k, "y", kn[1], ys)))
	}
	table := element("table", []attr{{"class", "fuaran-curve-table"}},
		element("thead", nil, element("tr", nil,
			textElement("th", []attr{{"scope", "col"}}, "x")+textElement("th", []attr{{"scope", "col"}}, "y")))+
			element("tbody", nil, rows.String()))

	wrapperAttrs := append([]attr{{"class", "fuaran-curve"}}, lead...)
	if isDisabled {
		wrapperAttrs = append(wrapperAttrs, attr{"aria-disabled", "true"})
	}
	return element("span", wrapperAttrs,
		element("span", []attr{{"class", "fuaran-curve-drawing"}}, svg)+table)
}
