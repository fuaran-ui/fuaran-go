package validator

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// What a reader may drag on a chart (Phase 3129, WIRE_FORMAT.md section 3.6.50):
// why one of a chart's handles could not be dragged, and why a drawing handle's
// scale could not be turned back into a value. This host draws no chart, so an
// author's tree is told here, before a host that draws it leaves the handle out.

const noLogarithm = "moves down to zero or below, which a logarithmic axis has no place for"

// aChart reads the members of a constructed Chart a handle depends on. A member
// of the wrong type reads as an absent one: naming that is not these rules' work.
type aChart map[string]wire.Value

func textAt(fields map[string]wire.Value, name string) string {
	text, _ := fields[name].(wire.Str)
	return string(text)
}

func numberAt(fields map[string]wire.Value, name string) float64 {
	if v, ok := wireFiniteFloat(fields[name]); ok {
		return v
	}
	return math.NaN()
}

func (c aChart) flag(name string) bool {
	on, _ := c[name].(wire.Bool)
	return bool(on)
}

func (c aChart) kind() string { return textAt(c, "kind") }

func (c aChart) onTime() bool {
	scale := textAt(c, "xScale")
	return scale == "Temporal" || scale == "Instant"
}

func (c aChart) isLog(right bool) bool {
	name := "yScale"
	if right {
		name = "y2Scale"
	}
	scale, _ := c[name].(wire.Obj)
	return scale.Tag == "Log10"
}

func (c aChart) hasTimeAxis() bool {
	switch c.kind() {
	case "Pie", "Donut", "Histogram", "Heatmap",
		"BoxPlot", "RangeBar", "Treemap", "Sankey", "Choropleth",
		"Fan", "NestedFunnel", "Dumbbell", "Waterfall", "Slope", "CorrespondenceMap":
		return false
	case "Bar":
		return c.onTime() && textAt(c, "orientation") != "Horizontal"
	}
	return c.onTime()
}

func (c aChart) hasNumberAxis() bool {
	return c.kind() == "Histogram" || (c.kind() == "Scatter" && !c.onTime())
}

var timestamp = regexp.MustCompile(
	`^\d{4}-\d\d-\d\d(T([01]\d|2[0-3]):[0-5]\d(:[0-5]\d(\.\d+)?)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)?)?$`)

// place is where the chart's time axis puts a date.
func (c aChart) place(iso string) float64 { return timePlace(iso, textAt(c, "xScale") == "Instant") }

// timePlace is where an axis of dates puts one: a day on a Temporal axis, which
// discards the time of day, and a millisecond of UTC on an Instant one. NaN where the
// axis has no place for it.
func timePlace(iso string, instant bool) float64 {
	if !instant && len(iso) >= 10 && (len(iso) == 10 || iso[10] == 'T') {
		iso = iso[:10]
	}
	if !timestamp.MatchString(iso) {
		return math.NaN()
	}
	for _, layout := range []string{
		"2006-01-02", "2006-01-02T15:04", "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", time.RFC3339,
	} {
		if at, err := time.Parse(layout, iso); err == nil {
			return float64(at.UnixMilli())
		}
	}
	return math.NaN()
}

// ends is the two values a handle moves between; rest is where a line of its own
// starts, and NaN for a value of the chart's.
func (c aChart) ends(moves wire.Obj) (least, most, rest float64) {
	switch moves.Tag {
	case "EventMarker":
		return c.place(textAt(moves.Fields, "min")), c.place(textAt(moves.Fields, "max")), c.place(textAt(moves.Fields, "at"))
	case "Point":
		return numberAt(moves.Fields, "min"), numberAt(moves.Fields, "max"), math.NaN()
	}
	return numberAt(moves.Fields, "min"), numberAt(moves.Fields, "max"), numberAt(moves.Fields, "value")
}

// chartHandleProblem is why the chart's index-th handle could not be dragged, in
// words that follow handles[n], or "" where it could: whether the chart has
// anything to move, then what is moved, then its two ends, then where it is held.
func chartHandleProblem(c aChart, handles wire.Arr, index int) string {
	handle, _ := handles[index].(wire.Obj)
	moves, _ := handle.Fields["moves"].(wire.Obj)
	earlier := handles[:index]
	switch c.kind() {
	case "Pie", "Donut", "Heatmap", "Treemap", "Fan", "Dumbbell", "Waterfall":
		return "has nothing to move on a " + strings.ToLower(c.kind())
	case "BoxPlot":
		return "has nothing to move on a box plot"
	case "RangeBar":
		return "has nothing to move on a range bar"
	case "Sankey":
		return "has nothing to move on a flow diagram"
	case "Choropleth":
		return "has nothing to move on a map"
	case "NestedFunnel":
		return "has nothing to move on a funnel"
	case "Slope":
		return "has nothing to move on a slope chart"
	case "CorrespondenceMap":
		return "has nothing to move on a correspondence map"
	}
	if _, faceted := optPresentField(c, "facetField"); faceted {
		return "cannot move on a faceted chart, which has an axis in every panel"
	}
	if problem := c.moveProblem(moves, earlier); problem != "" {
		return problem
	}
	least, most, rest := c.ends(moves)
	if !(least < most) {
		return "moves between two ends that are not in order; min must be below max"
	}
	if moves.Tag != "Point" && !(rest >= least && rest <= most) {
		return "rests outside the two ends it moves between"
	}
	return c.heldProblem(handle, moves, earlier)
}

// moveProblem is why the chart has not got what the handle moves.
func (c aChart) moveProblem(moves wire.Obj, earlier wire.Arr) string {
	switch moves.Tag {
	case "ReferenceLine":
		if c.isLog(false) && numberAt(moves.Fields, "min") <= 0 {
			return noLogarithm
		}
	case "ReferenceLineX":
		if !c.hasNumberAxis() {
			return "moves a line along a numeric x axis, which this chart has not"
		}
	case "EventMarker":
		if !c.hasTimeAxis() {
			return "moves a marker along an x axis of dates or instants, which this chart has not"
		}
	case "Point":
		if c.kind() == "Histogram" {
			return "moves a histogram's bar, whose value belongs to its bin"
		}
		return c.pointProblem(moves, earlier)
	}
	return ""
}

func (c aChart) pointProblem(moves wire.Obj, earlier wire.Arr) string {
	column, x := textAt(moves.Fields, "series"), textAt(moves.Fields, "x")
	series, stated := c["series"].(wire.Arr)
	var one map[string]wire.Value
	for _, s := range series {
		if s, ok := s.(wire.Obj); ok && textAt(s.Fields, "field") == column {
			one = s.Fields
			break
		}
	}
	known := one != nil
	if !stated {
		columns, _ := c["yFields"].(wire.Arr)
		known = len(columns) == 0
		for _, field := range columns {
			known = known || field == wire.Str(column)
		}
	}
	if !known {
		return fmt.Sprintf("moves a point of '%s', which is no series of the chart", column)
	}
	right := textAt(one, "axis") == "Secondary"
	mark := c.kind()
	if one != nil && textAt(one, "kind") != "" {
		mark = textAt(one, "kind")
	}
	_, grouped := optPresentField(one, "stackGroup")
	stacks := mark == "Bar" || mark == "Area"
	if (stacks && (c.flag("stacked") || grouped)) || (one != nil && c.flag("normalized") && !right) {
		return fmt.Sprintf("moves a point of '%s', which is drawn as a part of a stack", column)
	}
	if c.isLog(right) && numberAt(moves.Fields, "min") <= 0 {
		return noLogarithm
	}
	for i, other := range earlier {
		other, _ := other.(wire.Obj)
		theirs, _ := other.Fields["moves"].(wire.Obj)
		if theirs.Tag == "Point" && textAt(theirs.Fields, "series") == column && textAt(theirs.Fields, "x") == x {
			return fmt.Sprintf("moves the point handles[%d] moves", i)
		}
	}
	return ""
}

// heldProblem is why the handle's value has nowhere to be held.
func (c aChart) heldProblem(handle, moves wire.Obj, earlier wire.Arr) string {
	key := textAt(handle.Fields, "stateKey")
	if isBlankLabel(handle.Fields["label"]) {
		return "has an empty label, which is the name a reader is told"
	}
	if strings.TrimSpace(key) == "" {
		return "declares an empty stateKey; name the State key its value is held under"
	}
	if strings.HasPrefix(key, "host.") {
		return fmt.Sprintf("declares stateKey '%s'; a key under 'host.' is the host's own, so a reader's gesture would be refused", key)
	}
	if key == textAt(c, "viewportStateKey") || key == textAt(c, "brushStateKey") {
		return fmt.Sprintf("holds its value under '%s', where the chart holds a stretch of its x axis", key)
	}
	if declared, step, finite := optAxisFloat(handle.Fields, "step"); declared {
		if !finite || step <= 0 {
			return "declares a step that is not above zero"
		}
		if moves.Tag == "EventMarker" && textAt(c, "xScale") == "Temporal" && step != math.Trunc(step) {
			return "declares a step that is not a whole number of days"
		}
	}
	for i, other := range earlier {
		if other, ok := other.(wire.Obj); ok && textAt(other.Fields, "stateKey") == key {
			return fmt.Sprintf("holds its value under '%s', as handles[%d] does; give each its own key", key, i)
		}
	}
	return ""
}

// isBlankLabel is whether a label is a literal with nothing in it.
func isBlankLabel(label wire.Value) bool {
	switch label := label.(type) {
	case wire.Str:
		return strings.TrimSpace(string(label)) == ""
	case wire.Obj:
		return label.Tag == "Literal" && strings.TrimSpace(textAt(label.Fields, "text")) == ""
	}
	return false
}

// drawingScaleProblem is why a place on a drawing handle's scale could not be
// turned back into a value, or "" where it could. least is the lower of the
// axis's bounds, where it has them.
func drawingScaleProblem(scale wire.Obj, bounds wire.Value, axis string) string {
	kind, _ := scale.Fields["kind"].(wire.Obj)
	threshold := 1.0
	if kind.Tag == "SymLog" {
		threshold = numberAt(kind.Fields, "linearThreshold")
	}
	hasPlaceFor := func(v float64) bool { return !math.IsNaN(v) && (kind.Tag != "Log10" || v > 0) }
	along := func(v float64) float64 {
		switch {
		case kind.Tag == "Log10":
			return math.Log10(v)
		case kind.Tag == "SymLog" && math.Abs(v) > threshold:
			return math.Copysign(1+math.Log10(math.Abs(v)/threshold), v)
		case kind.Tag == "SymLog":
			return v / threshold
		}
		return v
	}
	placeFrom, placeTo := numberAt(scale.Fields, "placeFrom"), numberAt(scale.Fields, "placeTo")
	from, to := numberAt(scale.Fields, "valueFrom"), numberAt(scale.Fields, "valueTo")
	apart := placeFrom < placeTo || placeFrom > placeTo
	if !(threshold > 0) || !hasPlaceFor(from) || !hasPlaceFor(to) || !apart || along(from) == along(to) {
		return "it needs two different values, each of which it can place, at two different places"
	}
	if b, ok := bounds.(wire.Obj); ok && !hasPlaceFor(numberAt(b.Fields, "min")) {
		return fmt.Sprintf("it has no place for the lower of its %sBounds", axis)
	}
	return ""
}
