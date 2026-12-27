package numtext

import (
	"errors"
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// drawnTexts is how many texts each drawn test reads.
const drawnTexts = 6000

func zeros(n int) string { return strings.Repeat("0", n) }

// exact is the float nearest a decimal text, by exact arithmetic: an infinity past the
// range. It shares nothing with the reading it checks.
func exact(t *testing.T, text string) float64 {
	t.Helper()
	mantissa, e, _ := strings.Cut(strings.ToLower(text), "e")
	exponent := new(big.Int)
	if e != "" {
		if _, ok := exponent.SetString(e, 10); !ok {
			t.Fatalf("%.60q has no exponent", text)
		}
	}
	unsigned := strings.TrimLeft(mantissa, "+-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	exponent.Sub(exponent, big.NewInt(int64(len(fraction))))
	// The value is digits times ten to the exponent, below ten to the magnitude.
	magnitude := new(big.Int).Add(exponent, big.NewInt(int64(len(digits))))
	value := 0.0
	switch {
	case digits == "" || magnitude.Cmp(big.NewInt(-400)) < 0:
	case magnitude.Cmp(big.NewInt(400)) > 0:
		value = math.Inf(1)
	default:
		n, _ := new(big.Int).SetString(digits, 10)
		power := new(big.Int).Exp(big.NewInt(10), new(big.Int).Abs(exponent), nil)
		r := new(big.Rat).SetInt(n)
		if exponent.Sign() < 0 {
			r.SetFrac(n, power)
		} else {
			r.SetInt(n.Mul(n, power))
		}
		value, _ = r.Float64()
	}
	if mantissa[0] == '-' {
		return math.Copysign(value, -1)
	}
	return value
}

// spell writes digits times ten to the exponent with the point somewhere, zeros
// perhaps before and behind, and a sign perhaps.
func spell(draw *rand.Rand, digits string, exponent int) string {
	if draw.IntN(3) == 0 {
		n := draw.IntN(3000)
		digits, exponent = digits+zeros(n), exponent-n
	}
	if draw.IntN(4) == 0 {
		digits = zeros(1+draw.IntN(2000)) + digits
	}
	if at := draw.IntN(len(digits) + 1); draw.IntN(2) == 0 && at < len(digits) {
		exponent += len(digits) - at
		if at == 0 {
			digits = "0." + digits
		} else {
			digits = digits[:at] + "." + digits[at:]
		}
	}
	text := []string{"", "", "-", "+"}[draw.IntN(4)] + digits
	if exponent != 0 || draw.IntN(8) == 0 {
		text += []string{"e", "E"}[draw.IntN(2)] + strconv.Itoa(exponent)
	}
	return text
}

func drawnDigits(draw *rand.Rand, n int) string {
	digits := make([]byte, n)
	for i := range digits {
		digits[i] = byte('0' + draw.IntN(10))
	}
	return string(digits)
}

// drawnFloat is a finite float: any, a subnormal, or one at an end of the range.
func drawnFloat(draw *rand.Rand) float64 {
	switch draw.IntN(6) {
	case 0:
		return math.Float64frombits(draw.Uint64N(1 << 52))
	case 1:
		return math.Float64frombits(math.Float64bits(math.MaxFloat64) - draw.Uint64N(3))
	case 2:
		return math.Float64frombits(draw.Uint64N(3))
	}
	return math.Float64frombits(draw.Uint64N(math.Float64bits(math.Inf(1))))
}

// midpoint is the value halfway between f and the float above it, to n digits; past
// the largest float the one above stands where the next binade opens.
func midpoint(f float64, n int) (digits string, exponent int) {
	above := new(big.Float).SetPrec(2200)
	if f == math.MaxFloat64 {
		above.SetMantExp(big.NewFloat(1), 1024)
	} else {
		above.SetFloat64(math.Nextafter(f, math.Inf(1)))
	}
	sum := new(big.Float).SetPrec(2200).SetFloat64(f)
	sum.Add(sum, above)
	text := sum.Quo(sum, big.NewFloat(2)).Text('e', n-1)
	mantissa, e, _ := strings.Cut(text, "e")
	at, _ := strconv.Atoi(e)
	return strings.Replace(mantissa, ".", "", 1), at - (n - 1)
}

func sameFloat(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }

// Phase 3280: over drawn texts the reading is the nearest float of exact arithmetic,
// and past the range it says so.
func TestDrawnTextReadsToTheNearestFloat(t *testing.T) {
	draw := rand.New(rand.NewPCG(3280, 1))
	for i := range drawnTexts {
		var text string
		switch i % 6 {
		case 0: // any digits, any exponent
			text = spell(draw, drawnDigits(draw, 1+draw.IntN(6000)), draw.IntN(50001)-25000)
		case 1: // any digits, a value near the range
			digits := drawnDigits(draw, 1+draw.IntN(6000))
			text = spell(draw, digits, draw.IntN(700)-360-len(digits))
		case 2: // halfway between two neighbours, to 17 to 1100 digits
			digits, exponent := midpoint(drawnFloat(draw), 17+draw.IntN(1084))
			text = spell(draw, digits, exponent)
		case 3: // exactly halfway, and one digit far behind it
			digits, exponent := midpoint(drawnFloat(draw), 800)
			n := draw.IntN(1200)
			text = spell(draw, digits+zeros(n)+strconv.Itoa(draw.IntN(2)), exponent-n-1)
		case 4: // a float's own shortest digits, padded
			mantissa, e, _ := strings.Cut(strconv.FormatFloat(drawnFloat(draw), 'e', -1, 64), "e")
			_, fraction, _ := strings.Cut(mantissa, ".")
			at, _ := strconv.Atoi(e)
			n := draw.IntN(6000)
			text = spell(draw, strings.Replace(mantissa, ".", "", 1)+zeros(n), at-len(fraction)-n)
		case 5: // zeros, and an exponent past int64
			digits := []string{zeros(1 + draw.IntN(2000)), drawnDigits(draw, 1+draw.IntN(2000))}[draw.IntN(2)]
			text = digits + []string{"e", "e-"}[draw.IntN(2)] + strconv.Itoa(1+draw.IntN(9)) + drawnDigits(draw, draw.IntN(40))
		}
		want := exact(t, text)
		got, err := ParseFloat(text)
		if !sameFloat(got, want) || (err != nil) != math.IsInf(want, 0) || (err != nil && !errors.Is(err, strconv.ErrRange)) {
			t.Fatalf("case %d: a text of %d characters, %.40q to %q, = %v, %v; want %v",
				i%6, len(text), text, text[max(0, len(text)-40):], got, err, want)
		}
	}
}

// A short text reads as strconv reads it, bit for bit, and so does its refusal.
func TestShortTextReadsAsStrconv(t *testing.T) {
	draw := rand.New(rand.NewPCG(3280, 2))
	for i := range drawnTexts {
		text := spell(draw, drawnDigits(draw, 1+draw.IntN(25)), draw.IntN(700)-350)
		if i%2 == 0 {
			text = strconv.FormatFloat(drawnFloat(draw), 'g', -1, 64)
		}
		if len(text) > shortText {
			continue
		}
		want, wantErr := strconv.ParseFloat(text, 64)
		if got, err := ParseFloat(text); !sameFloat(got, want) || (err == nil) != (wantErr == nil) {
			t.Fatalf("%q = %v, %v; want %v, %v", text, got, err, want, wantErr)
		}
	}
}

// The texts taken are strconv's own, short and long: what strconv refuses is refused,
// and what is no plain decimal number reads as strconv reads it.
func TestTheTextsTakenAreStrconvs(t *testing.T) {
	long := zeros(900)
	for _, text := range []string{
		"", "+", "-", ".", "e", "e5", "1e", "1e+", "5.", ".5", "+5", " 5", "5 ", "1.2.3", "abc", "0x1p4", "0x1", "1_0", "1__0",
		"inf", "+Inf", "-Infinity", "NaN", "nan", "-nan", "1e999", "-1e999",
		long, "." + long, long + ".", long + "e", "e" + long, "-" + long + "e-", "1" + long + ".5.", "1" + long + " ",
		strings.Repeat("+", 900), strings.Repeat(".", 900), strings.Repeat("e", 900),
		"0x1" + long + "p-3600", "0x" + long, "1_" + long, "1__" + long, "inf" + long,
	} {
		want, wantErr := strconv.ParseFloat(text, 64)
		got, err := ParseFloat(text)
		if !(sameFloat(got, want) || math.IsNaN(got) && math.IsNaN(want)) ||
			errors.Is(err, strconv.ErrSyntax) != errors.Is(wantErr, strconv.ErrSyntax) ||
			errors.Is(err, strconv.ErrRange) != errors.Is(wantErr, strconv.ErrRange) {
			t.Errorf("%.20q, %d characters, = %v, %v; want %v, %v", text, len(text), got, err, want, wantErr)
		}
	}
}
