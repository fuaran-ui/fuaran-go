// Package numtext is the one place this host reads the text of a number.
//
// Every reader of a number, whether from a wire document, a cast, an argument or a
// binding, asks ParseFloat here and never strconv, because strconv misreads some long
// texts: it keeps 800 digits and loses the place of the point when more stand before
// it, so a 1 with 900 zeros and e-899 reads as 1e-100 where it is 10, and it stops
// reading an exponent past 10000.
package numtext

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
)

// shortText is the longest text strconv reads rightly whatever it holds: it has at
// most the 800 digits strconv keeps, and an exponent past 10000 is past the range on
// either side of so few.
const shortText = 800

// ParseFloat is strconv.ParseFloat(text, 64) with a decimal number of any length read
// to the nearest float. It takes exactly the texts strconv takes and fails as strconv
// fails: strconv.ErrSyntax for no number, and strconv.ErrRange beside an infinity for
// one past the finite range. A number below the range is a zero of its sign and no
// error. A hexadecimal number, or one with underscores, reads as strconv reads it.
func ParseFloat(text string) (float64, error) {
	f, err := strconv.ParseFloat(text, 64)
	if len(text) <= shortText || errors.Is(err, strconv.ErrSyntax) ||
		strings.Trim(text, "0123456789+-.eE") != "" {
		return f, err
	}
	return strconv.ParseFloat(shortFloatText(text), 64)
}

// OutsideInt32 is whether a number lies past either end of the signed 32-bit range, so
// that a slot typed as an integer cannot hold it.
func OutsideInt32(f float64) bool { return f < math.MinInt32 || f > math.MaxInt32 }

// Int32Token is the value of an integer token (no point, no exponent) inside the signed
// 32-bit range, or ok=false. It reads by spelling, not by value: a literal, a row limit,
// an op's index and the end of an integer range refuse 10.0, an int column does not.
func Int32Token(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(string(n), 10, 32)
	return i, err == nil
}

// floatDigits is more significant digits than the midpoint of two neighbouring
// floats has (768 at most), so of the digits past it a reading depends only on
// whether one is not zero.
const floatDigits = 780

// shortFloatText is a decimal number of at most floatDigits+1 significant digits
// that reads to the float t does, t being a decimal number strconv accepts. The digits
// are counted, whatever their number, and the point's place and the exponent are one
// sum.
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
