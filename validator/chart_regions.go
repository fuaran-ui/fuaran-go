package validator

import (
	"fmt"
	"math"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// What a map is given to draw (Phase 3131, WIRE_FORMAT.md section 3.6.52): the regions
// a Choropleth states, and one row at most for each.

const (
	// The most regions a map holds, and the most points their outlines hold between
	// them, which keep it inside what a drawing may be as text.
	maxRegions      = 2_000
	maxRegionPoints = 30_000
	// The most rings one region holds.
	maxRegionRings = 500
)

// regions is the regions the chart states.
func (c aChart) regions() []wire.Obj {
	stated, _ := c["regions"].(wire.Arr)
	regions := make([]wire.Obj, len(stated))
	for i, region := range stated {
		regions[i], _ = region.(wire.Obj)
	}
	return regions
}

// ringsOf is a region's outline: its rings, each a run of x and y.
func ringsOf(region wire.Obj) []wire.Arr {
	outline, _ := region.Fields["outline"].(wire.Arr)
	rings := make([]wire.Arr, len(outline))
	for i, ring := range outline {
		rings[i], _ = ring.(wire.Arr)
	}
	return rings
}

// placed is whether a map can place a number: it is finite, and far enough from the
// largest a float holds that two of them can be subtracted.
func placed(v wire.Value) bool {
	number, ok := wireFiniteFloat(v)
	return ok && math.Abs(number) < 1e100
}

// outlineProblem is what is wrong with one region, or "".
func outlineProblem(region wire.Obj) string {
	key := textAt(region.Fields, "key")
	if key == "" {
		return "has a region with no key, which no row can name"
	}
	say := func(words string, values ...any) string {
		return fmt.Sprintf("has a region %s %s", quoted(key), fmt.Sprintf(words, values...))
	}
	rings := ringsOf(region)
	switch {
	case len(rings) == 0:
		return say("with no outline; give it at least one ring")
	case len(rings) > maxRegionRings:
		return say("with an outline of %d rings, and a region holds at most %d", len(rings), maxRegionRings)
	}
	for _, ring := range rings {
		if len(ring)%2 != 0 {
			return say("with a ring of %d numbers; a ring is points, so each needs an x and a y", len(ring))
		}
		if len(ring) < 6 {
			return say("with a ring of %d points; a ring needs at least 3", len(ring)/2)
		}
	}
	least := [2]float64{math.Inf(1), math.Inf(1)}
	most := [2]float64{math.Inf(-1), math.Inf(-1)}
	for _, ring := range rings {
		for i, v := range ring {
			if !placed(v) {
				return say("with a coordinate that is no finite number")
			}
			number, _ := wireFiniteFloat(v)
			least[i%2], most[i%2] = math.Min(least[i%2], number), math.Max(most[i%2], number)
		}
	}
	if at, named := region.Fields["labelAt"].(wire.Obj); named && !(placed(at.Fields["x"]) && placed(at.Fields["y"])) {
		return say("with a place for its label that is no finite number")
	}
	if !(most[0]-least[0] > 1e-100 && most[1]-least[1] > 1e-100) {
		return say("whose outline has no area")
	}
	return ""
}

// regionProblem is what is wrong with the regions a map states, or "".
func (c aChart) regionProblem() string {
	if c.kind() != "Choropleth" {
		return ""
	}
	regions := c.regions()
	if len(regions) == 0 {
		return "has no regions; a map colours the outlines it is given, so state them in regions"
	}
	if len(regions) > maxRegions {
		return fmt.Sprintf("has %d regions, and a map holds at most %d", len(regions), maxRegions)
	}
	points := 0
	keyed := map[string]int{}
	for _, region := range regions {
		keyed[textAt(region.Fields, "key")]++
		for _, ring := range ringsOf(region) {
			points += len(ring) / 2
		}
	}
	if points > maxRegionPoints {
		return fmt.Sprintf("has outlines of %d points between them, and a map holds at most %d; simplify them",
			points, maxRegionPoints)
	}
	for _, region := range regions {
		if problem := outlineProblem(region); problem != "" {
			return problem
		}
	}
	for _, region := range regions {
		if key := textAt(region.Fields, "key"); keyed[key] > 1 {
			return fmt.Sprintf("has %d regions with the key %s; each needs its own", keyed[key], quoted(key))
		}
	}
	return ""
}

// regionRowsProblem is what is wrong with the rows of a map whose regions are in order,
// or "". A row that names no region is counted by the drawing and is no fault.
func (c aChart) regionRowsProblem(rows []markRow) string {
	about := map[string]int{}
	for _, region := range c.regions() {
		about[textAt(region.Fields, "key")] = 0
	}
	column := textAt(c, "xField")
	for _, row := range rows {
		key := row.text(column)
		if _, stated := about[key]; stated {
			about[key]++
		}
	}
	for _, row := range rows {
		if key := row.text(column); about[key] > 1 {
			return fmt.Sprintf("has %d rows for the region %s; a region has one fill, so give it one row",
				about[key], quoted(key))
		}
	}
	return ""
}
