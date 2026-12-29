package renderer

// The number text of a FIGURE — a Metric's value, trend and comparisons, a
// LabelValueRow's value, a formatted grid cell (WIRE_FORMAT §27.8.2, the
// `formatting` family). The text is the hydrating JavaScript's, so its three
// spellings are written here exactly: String(x), x.toFixed(d) and
// Number(x.toPrecision(d)). strconv alone writes none of them: its shortest form
// turns exponential at other magnitudes, and its fixed places round an exact tie
// to even. A plain text slot has another number text, plainNumber.

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// maxPlaces is the most places toFixed, and the most digits toPrecision, takes.
// A document asking for more, or for fewer than the least, gets the nearest.
const maxPlaces = 100

// numberText is String(x): the shortest digits that round-trip, positional from
// 1e-6 up to 1e21 and exponential outside it, and a zero without a sign.
func numberText(x float64) string {
	switch {
	case math.IsNaN(x):
		return "NaN"
	case math.IsInf(x, 1):
		return "Infinity"
	case math.IsInf(x, -1):
		return "-Infinity"
	case x == 0:
		return "0"
	}
	if abs := math.Abs(x); abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	// strconv pads the exponent to two digits, and String(x) does not.
	text := strconv.FormatFloat(x, 'e', -1, 64)
	sign := strings.IndexByte(text, 'e') + 2
	return text[:sign] + strings.TrimLeft(text[sign:], "0")
}

// fixedText is x.toFixed(places): the double's exact value to that many places,
// and String(x) from 1e21 up. A negative number keeps its sign when it rounds to
// zero; a negative zero has none.
func fixedText(x float64, places int64) string {
	if math.IsNaN(x) || math.Abs(x) >= 1e21 {
		return numberText(x)
	}
	n := int(min(max(places, 0), maxPlaces))
	digits, exponent := exactDigits(x)
	text := roundedDigits(digits, exponent+1+n)
	if pad := n + 1 - len(text); pad > 0 {
		text = strings.Repeat("0", pad) + text
	}
	if n > 0 {
		text = text[:len(text)-n] + "." + text[len(text)-n:]
	}
	if x < 0 {
		return "-" + text
	}
	return text
}

// significantText is Number(x.toPrecision(digits)).toString(): the double's
// exact value to that many significant digits, then spelled by String(x).
func significantText(x float64, digits int64) string {
	if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
		return numberText(x)
	}
	n := int(min(max(digits, 1), maxPlaces))
	exact, exponent := exactDigits(x)
	// Past the float range the result is an infinity, as Number(…) gives, so the
	// range error carries nothing more.
	rounded, _ := strconv.ParseFloat(roundedDigits(exact, n)+"e"+strconv.Itoa(exponent-n+1), 64)
	return numberText(math.Copysign(rounded, x))
}

// exactDigits is every significant digit of a finite |x| and the power of ten of
// the first. No double has more than 767, so nothing is rounded here.
func exactDigits(x float64) (digits string, exponent int) {
	mantissa, power, _ := strings.Cut(strconv.FormatFloat(math.Abs(x), 'e', 766, 64), "e")
	exponent, _ = strconv.Atoi(power)
	return strings.Replace(mantissa, ".", "", 1), exponent
}

// roundedDigits keeps the first n digits as a whole number, a tie going up.
func roundedDigits(digits string, n int) string {
	if n < 0 {
		return "0"
	}
	if n >= len(digits) {
		return digits + strings.Repeat("0", n-len(digits))
	}
	kept := digits[:n]
	if digits[n] < '5' {
		return kept
	}
	up, _ := new(big.Int).SetString("0"+kept, 10)
	return up.Add(up, big.NewInt(1)).String()
}

// intField is a format's integer member, or fallback where it states none.
func intField(format wire.Obj, name string, fallback int64) int64 {
	if n, ok := format.Fields[name].(wire.Int); ok {
		return int64(n)
	}
	return fallback
}
