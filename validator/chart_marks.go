package validator

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf16"

	"github.com/fuaran-ui/fuaran-go/canonical"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// What a box plot, a range bar, a treemap and a flow diagram (Phase 3130,
// WIRE_FORMAT.md section 3.6.51) and a map (Phase 3131, chart_regions.go) are given to
// draw: their columns, and their rows where they are in the tree. This host draws no chart, so an author is told here, in the
// words a host that draws it refuses it with. Those words follow "the chart".

// markColumns is how many value columns each of the five reads, by position, and
// what they are.
var markColumns = map[string]struct {
	reads int
	are   string
}{
	"BoxPlot": {5, "a box is five numbers, so name the columns of its lowest value, " +
		"first quartile, median, third quartile and highest, in that order"},
	"RangeBar": {2, "a span has two ends, so name the columns of its start and its end, in that order"},
	"Treemap":  {1, "a tile has one size, so name the one column that holds its value"},
	"Sankey": {2, "a flow has an end and a size, so name the columns of its target and its value, " +
		"in that order"},
	"Choropleth": {1, "a region has one fill, so name the one column that holds its value"},
	"Fan": {1, "a fan compares two series across its vertical, so name the clockwise column in yFields " +
		"and the mirrored column in series2"},
	"NestedFunnel": {1, "a funnel measures one primary stage series in yFields " +
		"(and an optional reference outline in series2)"},
	"Dumbbell": {1, "a dumbbell joins two series per category, so name the primary column in yFields " +
		"and the paired column in series2"},
	"Waterfall": {1, "a waterfall decomposes one value column step by step, so name that one column in yFields"},
	"Slope": {1, "a slope chart joins two periods per entity, so name the first period in yFields " +
		"and the second in series2"},
	"CorrespondenceMap": {1, "a correspondence map plots Dimension 1 from xField and Dimension 2 from one column in yFields"},
}

// endsOn is the calendar a range bar's two ends stand on, "Temporal" or "Instant",
// and "" where they are numbers.
func (c aChart) endsOn() string {
	scale, _ := c["yScale"].(wire.Obj)
	if c.kind() != "RangeBar" || (scale.Tag != "Temporal" && scale.Tag != "Instant") {
		return ""
	}
	return scale.Tag
}

// columns is the value columns the chart names.
func (c aChart) columns() []string {
	named, _ := c["yFields"].(wire.Arr)
	columns := make([]string, len(named))
	for i, column := range named {
		text, _ := column.(wire.Str)
		columns[i] = string(text)
	}
	return columns
}

// markFieldProblem is what is wrong with the columns the chart names, or "".
func (c aChart) markFieldProblem() string {
	kind, isOne := markColumns[c.kind()]
	named := len(c.columns())
	if !isOne || named == kind.reads {
		return ""
	}
	noun := "columns"
	if named == 1 {
		noun = "column"
	}
	return fmt.Sprintf("names %d value %s; %s", named, noun, kind.are)
}

// markRow is a row as these charts read it. Nothing reads a withheld row's values.
type markRow map[string]wire.Value

func (c aChart) withheld(row markRow) bool {
	field, declared := c["withheldField"].(wire.Str)
	gone, _ := row[string(field)].(wire.Bool)
	return declared && bool(gone)
}

// text is a cell as a chart writes it, and "" for one with nothing to write.
func (r markRow) text(column string) string {
	switch cell := r[column].(type) {
	case wire.Str:
		return string(cell)
	case wire.Bool:
		return fmt.Sprint(bool(cell))
	}
	if v, ok := wireFiniteFloat(r[column]); ok {
		return canonical.FormatFiniteDouble(v)
	}
	return ""
}

// number is a cell as a value: NaN where it holds none, and 1 or 0 for a boolean.
func (r markRow) number(column string) float64 {
	if on, ok := r[column].(wire.Bool); ok {
		if on {
			return 1
		}
		return 0
	}
	return numberAt(r, column)
}

// quoted is a name in a refusal's words, cut to the 32 UTF-16 units a chart's own
// summary gives one, and never through a surrogate pair.
func quoted(name string) string {
	const most = 32
	if units := utf16.Encode([]rune(name)); len(units) > most {
		cut := most - 1
		if units[cut-1] >= 0xD800 && units[cut-1] <= 0xDBFF {
			cut--
		}
		name = string(utf16.Decode(units[:cut])) + "\u2026"
	}
	return "'" + name + "'"
}

// markRowsProblem is what is wrong with the rows of a chart whose columns are in
// order, or "": the first thing wrong, in the order the rows come.
func (c aChart) markRowsProblem(rows []markRow) string {
	switch c.kind() {
	case "BoxPlot":
		return c.boxesProblem(rows)
	case "RangeBar":
		return c.spansProblem(rows)
	case "Treemap":
		for _, row := range rows {
			if column := c.columns()[0]; !c.withheld(row) && row.number(column) < 0 {
				return fmt.Sprintf("holds the negative value %s for %s; a tile's area has no meaning below zero",
					row.text(column), quoted(row.text(textAt(c, "xField"))))
			}
		}
	case "Sankey":
		return c.flowsProblem(rows)
	case "Choropleth":
		return c.regionRowsProblem(rows)
	case "Fan":
		return c.fanRowsProblem(rows)
	case "NestedFunnel":
		return c.funnelRowsProblem(rows)
	case "Dumbbell":
		return c.pairedRowsProblem(rows, "a dumbbell gives each category one pair")
	case "Waterfall":
		return c.waterfallRowsProblem(rows)
	case "Slope":
		return c.pairedRowsProblem(rows, "a slope chart gives each entity one line")
	case "CorrespondenceMap":
		return c.correspondenceRowsProblem(rows)
	}
	return ""
}

// promotedSpecProblem is what is wrong with the kind-specific members a promoted chart
// states (Phase 2656, D106), whatever its rows hold: (member, problem) or ("", "").
func (c aChart) promotedSpecProblem() (string, string) {
	switch c.kind() {
	case "Fan":
		if textAt(c, "series2") == "" {
			return "series2", "names no series2; a fan mirrors two share series about its vertical, so name the mirrored column in series2"
		}
	case "Dumbbell":
		if textAt(c, "series2") == "" {
			return "series2", "names no series2; a dumbbell joins two series per category, so name the paired column in series2"
		}
	case "Slope":
		if textAt(c, "series2") == "" {
			return "series2", "names no series2; a slope chart compares two periods per entity, so name the second period in series2"
		}
		if present, t, finite := optAxisFloat(c, "moverThreshold"); present && (!finite || t < 0) {
			return "moverThreshold", "declares a moverThreshold that is below zero or not a finite number; state a finite threshold >= 0"
		}
	case "NestedFunnel":
		if s2, has := optPresentField(c, "series2"); has {
			if str, ok := s2.(wire.Str); ok && string(str) == "" {
				return "series2", "declares an empty series2; name the reference entity's column, or drop series2"
			}
		}
		if rawStages, has := optPresentField(c, "stages"); has {
			stages, _ := rawStages.(wire.Arr)
			if len(stages) < 2 {
				noun := "stages"
				if len(stages) == 1 {
					noun = "stage"
				}
				return "stages", fmt.Sprintf("states %d %s in stages; a funnel needs at least 2 nested stages", len(stages), noun)
			}
			counts := map[string]int{}
			var order []string
			for _, item := range stages {
				s, _ := item.(wire.Str)
				name := string(s)
				if name == "" {
					return "stages", "states an empty stage name in stages; give every stage a name"
				}
				if counts[name] == 0 {
					order = append(order, name)
				}
				counts[name]++
			}
			for _, name := range order {
				if counts[name] > 1 {
					return "stages", fmt.Sprintf("names stage %s %d times in stages; each stage appears once", quoted(name), counts[name])
				}
			}
		}
	case "Waterfall":
		if rawSteps, has := optPresentField(c, "steps"); has {
			steps, _ := rawSteps.(wire.Arr)
			counts := map[string]int{}
			var order []string
			for _, item := range steps {
				stepObj, _ := item.(wire.Obj)
				key := textAt(stepObj.Fields, "key")
				if key == "" {
					return "steps", "has a step in steps with no key, which no row can name"
				}
				if counts[key] == 0 {
					order = append(order, key)
				}
				counts[key]++
			}
			for _, key := range order {
				if counts[key] > 1 {
					return "steps", fmt.Sprintf("has %d entries in steps with the key %s; each step needs at most one role", counts[key], quoted(key))
				}
			}
		}
	case "CorrespondenceMap":
		if textAt(c, "rowField") == "" {
			return "rowField", "names no rowField; a correspondence map plots row and column entities together, so name the row-entity column in rowField"
		}
		if textAt(c, "columnField") == "" {
			return "columnField", "names no columnField; a correspondence map plots row and column entities together, so name the column-entity column in columnField"
		}
		if rawInertia, has := optPresentField(c, "inertia"); has {
			shares, _ := rawInertia.(wire.Arr)
			if len(shares) != 2 {
				noun := "shares"
				if len(shares) == 1 {
					noun = "share"
				}
				return "inertia", fmt.Sprintf("states %d inertia %s; state exactly 2 shares [dim1, dim2]", len(shares), noun)
			}
			s0, ok0 := wireFiniteFloat(shares[0])
			s1, ok1 := wireFiniteFloat(shares[1])
			if !ok0 || !ok1 || !(s0 > 0 && s0 <= 1) || !(s1 > 0 && s1 <= 1) {
				return "inertia", "states an inertia share outside (0, 1]; each axis explains a positive share at most 1"
			}
			if s0+s1 > 1.0+1e-6 {
				return "inertia", "states two inertia shares whose sum exceeds 1; the two axes together cannot explain more than 100% of total inertia"
			}
		}
	}
	return "", ""
}

func (c aChart) duplicateKeyProblem(rows []markRow, what string) string {
	xField := textAt(c, "xField")
	counts := map[string]int{}
	var order []string
	for _, row := range rows {
		key := row.text(xField)
		if counts[key] == 0 {
			order = append(order, key)
		}
		counts[key]++
	}
	for _, key := range order {
		if counts[key] > 1 {
			return fmt.Sprintf("has %d rows for %s; %s", counts[key], quoted(key), what)
		}
	}
	return ""
}

func (c aChart) fanRowsProblem(rows []markRow) string {
	if dup := c.duplicateKeyProblem(rows, "a fan gives each category one mirrored pair"); dup != "" {
		return dup
	}
	primaryField := c.columns()[0]
	mirroredField := textAt(c, "series2")
	xField := textAt(c, "xField")
	for _, row := range rows {
		if c.withheld(row) {
			continue
		}
		name := row.text(xField)
		if v := row.number(primaryField); !math.IsNaN(v) && v < 0 {
			return fmt.Sprintf("holds the negative share %s for %s; a fan wedge has no meaning below zero", row.text(primaryField), quoted(name))
		}
		if v := row.number(mirroredField); !math.IsNaN(v) && v < 0 {
			return fmt.Sprintf("holds the negative share %s for %s; a fan wedge has no meaning below zero", row.text(mirroredField), quoted(name))
		}
	}
	return ""
}

func (c aChart) funnelRowsProblem(rows []markRow) string {
	if len(rows) == 0 {
		return ""
	}
	if dup := c.duplicateKeyProblem(rows, "a funnel gives each stage one row"); dup != "" {
		return dup
	}
	xField := textAt(c, "xField")
	type keyedRow struct {
		name string
		row  markRow
	}
	byKey := map[string]markRow{}
	var indexed []keyedRow
	for _, row := range rows {
		k := row.text(xField)
		byKey[k] = row
		indexed = append(indexed, keyedRow{k, row})
	}
	var ordered []keyedRow
	if rawStages, has := optPresentField(c, "stages"); has {
		stages, _ := rawStages.(wire.Arr)
		for _, item := range stages {
			s, _ := item.(wire.Str)
			k := string(s)
			r, found := byKey[k]
			if !found {
				return fmt.Sprintf("names stage %s in stages, which no row holds", quoted(k))
			}
			ordered = append(ordered, keyedRow{k, r})
		}
	} else {
		if len(rows) == 1 {
			return "has 1 stage; a funnel needs at least 2 nested stages"
		}
		ordered = indexed
	}
	checkLadder := func(col string) string {
		hasPrev := false
		var prevName, prevText string
		var prevVal float64
		for _, item := range ordered {
			if c.withheld(item.row) {
				continue
			}
			v := item.row.number(col)
			if math.IsNaN(v) {
				continue
			}
			if v < 0 {
				return fmt.Sprintf("holds the negative value %s at stage %s; a funnel stage cannot be below zero", item.row.text(col), quoted(item.name))
			}
			if hasPrev && v > prevVal+1e-9 {
				return fmt.Sprintf("is not nested: stage %s (%s) exceeds earlier stage %s (%s)", quoted(item.name), item.row.text(col), quoted(prevName), prevText)
			}
			hasPrev = true
			prevName, prevText, prevVal = item.name, item.row.text(col), v
		}
		return ""
	}
	if err := checkLadder(c.columns()[0]); err != "" {
		return err
	}
	if ref := textAt(c, "series2"); ref != "" {
		return checkLadder(ref)
	}
	return ""
}

func (c aChart) pairedRowsProblem(rows []markRow, what string) string {
	return c.duplicateKeyProblem(rows, what)
}

func canonicalSumText(v float64) string {
	rounded := 0.0
	if math.Abs(v) >= 1e-12 {
		mag := math.Floor(math.Abs(v)*1e6+0.5) / 1e6
		if v < 0 {
			rounded = -mag
		} else {
			rounded = mag
		}
	}
	return canonical.FormatFiniteDouble(rounded)
}

func (c aChart) waterfallRowsProblem(rows []markRow) string {
	if dup := c.duplicateKeyProblem(rows, "a waterfall gives each step one bar"); dup != "" {
		return dup
	}
	roles := map[string]string{}
	if rawSteps, has := optPresentField(c, "steps"); has {
		steps, _ := rawSteps.(wire.Arr)
		for _, item := range steps {
			stepObj, _ := item.(wire.Obj)
			roles[textAt(stepObj.Fields, "key")] = textAt(stepObj.Fields, "kind")
		}
	}
	xField := textAt(c, "xField")
	valueField := c.columns()[0]
	running := 0.0
	tainted := false
	for i, row := range rows {
		name := row.text(xField)
		kind := roles[name]
		if kind == "" {
			kind = "Delta"
		}
		if kind == "Start" && i > 0 {
			return fmt.Sprintf("places Start step %s after the opening step; Start may appear only first", quoted(name))
		}
		if c.withheld(row) {
			tainted = true
			continue
		}
		v := row.number(valueField)
		if math.IsNaN(v) {
			tainted = true
			continue
		}
		switch kind {
		case "Start":
			running = v
			tainted = false
		case "Delta":
			running += v
		case "Subtotal", "Total":
			tol := 1e-6 * math.Max(1.0, math.Max(math.Abs(running), math.Abs(v)))
			if !tainted && math.Abs(running-v) > tol {
				return fmt.Sprintf("does not reconcile at %s: the steps sum to %s, not %s", quoted(name), canonicalSumText(running), row.text(valueField))
			}
			running = v
			tainted = false
		}
	}
	return ""
}

func (c aChart) correspondenceRowsProblem(rows []markRow) string {
	rowField := textAt(c, "rowField")
	colField := textAt(c, "columnField")
	for _, row := range rows {
		if c.withheld(row) {
			continue
		}
		rName := row.text(rowField)
		cName := row.text(colField)
		if rName != "" && cName != "" {
			return fmt.Sprintf("names both row %s and column %s on one row; give each row either a rowField label or a columnField label", quoted(rName), quoted(cName))
		}
	}
	return ""
}

func (c aChart) boxesProblem(rows []markRow) string {
	columns := c.columns()
	boxes := map[string][][]float64{}
	var names []string
	for _, row := range rows {
		name := row.text(textAt(c, "xField"))
		if _, met := boxes[name]; !met {
			names = append(names, name)
			boxes[name] = nil
		}
		five := make([]float64, 0, len(columns))
		for _, column := range columns {
			if v := row.number(column); !math.IsNaN(v) {
				five = append(five, v)
			}
		}
		if len(five) == len(columns) && !c.withheld(row) {
			boxes[name] = append(boxes[name], five)
		}
	}
	for _, name := range names {
		own := boxes[name]
		if len(own) > 1 {
			return fmt.Sprintf("has %d boxes for %s; a group has one, so give each its own name", len(own), quoted(name))
		}
		for _, five := range own {
			for i := range five[1:] {
				if five[i] > five[i+1] {
					return fmt.Sprintf("has a box for %s whose five numbers are not in order; "+
						"they run from lowest to highest", quoted(name))
				}
			}
		}
	}
	return ""
}

func (c aChart) spansProblem(rows []markRow) string {
	example := map[string]string{
		"Temporal": "a date such as 2026-03-01",
		"Instant":  "a timestamp such as 2026-03-01T09:30Z",
	}[c.endsOn()]
	columns := c.columns()
	for _, row := range rows {
		if c.withheld(row) {
			continue
		}
		name := quoted(row.text(textAt(c, "xField")))
		ends := [2]float64{}
		for i, column := range columns {
			if example == "" {
				ends[i] = row.number(column)
				continue
			}
			cell := row.text(column)
			ends[i] = timePlace(cell, c.endsOn() == "Instant")
			if math.IsNaN(ends[i]) && cell != "" {
				return fmt.Sprintf("has a span for %s with an end at %s, which is not %s", name, quoted(cell), example)
			}
		}
		if ends[0] > ends[1] {
			return fmt.Sprintf("has a span for %s that ends at %s, before it starts at %s",
				name, row.text(columns[1]), row.text(columns[0]))
		}
	}
	return ""
}

func (c aChart) flowsProblem(rows []markRow) string {
	type route struct{ from, to string }
	columns := c.columns()
	gone := map[route]bool{}
	routeOf := func(row markRow) route { return route{row.text(textAt(c, "xField")), row.text(columns[0])} }
	for _, row := range rows {
		if c.withheld(row) {
			gone[routeOf(row)] = true
		} else if row.number(columns[1]) < 0 {
			return fmt.Sprintf("holds the negative value %s from %s to %s; a flow's thickness has no meaning below zero",
				row.text(columns[1]), quoted(routeOf(row).from), quoted(routeOf(row).to))
		}
	}
	onward := map[string][]string{}
	for _, row := range rows {
		if way := routeOf(row); way.from != "" && way.to != "" && !gone[way] && row.number(columns[1]) > 0 {
			onward[way.from] = append(onward[way.from], way.to)
		}
	}
	round := circleOf(onward)
	if len(round) == 0 {
		return ""
	}
	// A refusal names eight nodes of a circle, and says how many more there are.
	const most = 8
	var words []string
	for _, name := range round[:min(most, len(round))] {
		words = append(words, quoted(name))
	}
	more := ""
	if len(round) > most {
		more = fmt.Sprintf(" and %d more", len(round)-most)
	}
	return fmt.Sprintf("flows in a circle, %s%s to %s; a flow diagram runs one way, so take one of them out",
		strings.Join(words, " to "), more, words[0])
}

// circleOf is the nodes of one circle of flows, in the order they are gone round, or
// none. It is the same circle whatever order the flows come in: of the nodes that lie on
// one or between two, the walk starts at the first by name and takes the first by name at
// every step.
func circleOf(onward map[string][]string) []string {
	back := map[string][]string{}
	left := map[string]bool{}
	for from, tos := range onward {
		left[from] = true
		for _, to := range tos {
			left[to] = true
			back[to] = append(back[to], from)
		}
	}
	// Take away every node no flow of what is left enters, and then every node none leaves.
	peel := func(out, into map[string][]string) {
		enters := map[string]int{}
		var waiting []string
		for node := range left {
			for _, before := range into[node] {
				if left[before] {
					enters[node]++
				}
			}
			if enters[node] == 0 {
				waiting = append(waiting, node)
			}
		}
		for len(waiting) > 0 {
			node := waiting[len(waiting)-1]
			waiting = waiting[:len(waiting)-1]
			delete(left, node)
			for _, after := range out[node] {
				if enters[after]--; left[after] && enters[after] == 0 {
					waiting = append(waiting, after)
				}
			}
		}
	}
	peel(onward, back)
	peel(back, onward)
	if len(left) == 0 {
		return nil
	}
	first := func(names []string) string {
		best, found := "", false
		for _, name := range names {
			if left[name] && (!found || canonical.LessUTF16(name, best)) {
				best, found = name, true
			}
		}
		return best
	}
	var all, walked []string
	for node := range left {
		all = append(all, node)
	}
	met := map[string]int{}
	node := first(all)
	for {
		at, again := met[node]
		if again {
			walked = walked[at:]
			break
		}
		met[node] = len(walked)
		walked = append(walked, node)
		node = first(onward[node])
	}
	at := met[first(walked)] - met[walked[0]]
	return append(append([]string(nil), walked[at:]...), walked[:at]...)
}

// staticRows is the chart's rows, where they are in the tree.
func (c aChart) staticRows() []markRow {
	source, _ := c["source"].(wire.Obj)
	held, _ := source.Fields["value"].(wire.Arr)
	if source.Tag != "Static" {
		return nil
	}
	var rows []markRow
	for _, row := range held {
		if row, ok := row.(wire.Obj); ok {
			rows = append(rows, row.Fields)
		}
	}
	return rows
}
