package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// The curve input's SSR floor (Phase 2755).

func TestCurveFieldRendersTheDrawingAndOneRowPerKnot(t *testing.T) {
	html := formWith(t,
		`{"id":"c","kind":{"$type":"Curve","method":"step","value":{"$type":"Static","value":[[0,0],[5,0.5],[10,1]]},"x":{"max":10,"min":0},"y":{"max":1,"min":0}},"label":"Curve","required":false}`)
	for _, want := range []string{
		`class="fuaran-curve"`, `class="fuaran-curve-plot"`, `class="fuaran-curve-line"`,
		`class="fuaran-curve-table"`, `name="c[2][y]"`, `aria-label="Curve, knot 3 of 3, y"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q:\n%s", want, html)
		}
	}
	if n := strings.Count(html, `class="fuaran-curve-knot"`); n != 3 {
		t.Errorf("want 3 knot dots, got %d", n)
	}
	// No handle is drawn without a script, so no slider role is claimed.
	mustNotContain(t, html, `role="slider"`)
}

func TestCurveFieldSeedsTheStraightLineWhenNothingIsBound(t *testing.T) {
	html := formWith(t, `{"id":"c","kind":{"$type":"Curve","x":{"max":10,"min":0},"y":{"max":1,"min":0}},"label":"Curve","required":false}`)
	if !strings.Contains(html, `name="c[1][x]"`) || strings.Contains(html, `name="c[2][x]"`) {
		t.Errorf("the seeded line has exactly two knots:\n%s", html)
	}
}

func TestCurveFieldDrawsABoundValueThatBreaksTheRuleAsTheSeededLine(t *testing.T) {
	bad := wire.Arr{wire.Arr{wire.Int(5), wire.Int(0)}, wire.Arr{wire.Int(5), wire.Int(1)}}
	html := formWithSources(t,
		`{"id":"c","kind":{"$type":"Curve","value":{"$type":"State","key":"k"},"x":{"max":10,"min":0},"y":{"max":1,"min":0}},"label":"Curve","required":false}`,
		map[string]wire.Value{"k": bad})
	if !strings.Contains(html, `name="c[1][x]" min="0" max="10" step="any"`) || !strings.Contains(html, `value="10"`) {
		t.Errorf("a value the knot rule refuses is drawn as the line across the scales:\n%s", html)
	}
}
