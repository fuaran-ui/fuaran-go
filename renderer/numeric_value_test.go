package renderer

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Phase 3280: a text reads to its value whatever its length, one past the finite range
// is no number, and the spellings taken are those they were.
func TestNumericValueReadsALongNumber(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	for text, want := range map[string]float64{
		"1" + zeros(5000) + "e-5000": 1, "1" + zeros(900) + "e-899": 10, "7" + zeros(900) + ".0e-900": 7,
		"0x1p4": 16, "1_0": 10, "5.": 5, ".5": 0.5, "+5": 5,
	} {
		if got, ok := numericValue(wire.Str(text)); !ok || got != want {
			t.Errorf("%.12q, %d characters, = %v, %v; want %v", text, len(text), got, ok, want)
		}
	}
	for _, text := range []string{"1" + zeros(900) + "e-500", "1e999", " 5", "5 ", "", "1" + zeros(900) + "e"} {
		if got, ok := numericValue(wire.Str(text)); ok {
			t.Errorf("%.12q, %d characters, = %v; want no number", text, len(text), got)
		}
	}
}
