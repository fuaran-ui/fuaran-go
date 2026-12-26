package dataframe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// releasedCaseTable is the checksum of the table the reference released.
const releasedCaseTable = "1dc465368b67be29ee2fc0388d1376e065c06d3e96bd6a6002cbee053a1dca79"

// Phase 3269: the embedded table is the released one, byte for byte, and so says
// the pin that was released beside it.
func TestCaseTableIsTheReleasedOne(t *testing.T) {
	sum := sha256.Sum256(caseMappingJSON)
	if got := hex.EncodeToString(sum[:]); got != releasedCaseTable {
		t.Errorf("unicode/case-mapping.json has the checksum %s, and the released table %s: take the released file, never edit the copy", got, releasedCaseTable)
	}
	raw, err := os.ReadFile("unicode/pin.json")
	if err != nil {
		t.Fatal(err)
	}
	var pin struct {
		Files []struct{ File, Sha256 string }
	}
	if err := json.Unmarshal(raw, &pin); err != nil {
		t.Fatal(err)
	}
	if len(pin.Files) != 1 || pin.Files[0].File != "case-mapping.json" || pin.Files[0].Sha256 != releasedCaseTable {
		t.Errorf("unicode/pin.json does not name case-mapping.json at %s: %+v", releasedCaseTable, pin.Files)
	}
}

// Phase 3269: upper and lower map each character by the reference's table, whatever
// stands beside it.
func TestTextChangesCaseAsTheReference(t *testing.T) {
	_, answers := exprChecks(t)
	check := func(fn, text, want string) {
		t.Helper()
		answers(fmt.Sprintf("%s %+q", fn, text), ApplyFn{Fn: fn, Args: []ColExpr{Lit{Cell: CellStr(text)}}}, CellStr(want))
	}

	var ascii, asciiUpper, asciiLower strings.Builder
	for c := byte(0); c < 0x80; c++ {
		ascii.WriteByte(c)
		up, low := c, c
		if 'a' <= c && c <= 'z' {
			up = c - 32
		}
		if 'A' <= c && c <= 'Z' {
			low = c + 32
		}
		asciiUpper.WriteByte(up)
		asciiLower.WriteByte(low)
	}

	for _, c := range []struct{ text, upper, lower string }{
		{"", "", ""},
		{ascii.String(), asciiUpper.String(), asciiLower.String()},
		{"stra\u00dfe", "STRA\u00dfE", "stra\u00dfe"},                                  // no second character
		{"\ufb01", "\ufb01", "\ufb01"},                                                 // the ligature fi
		{"\u0130I", "\u0130I", "ii"},                                                   // I with a dot above
		{"\u0131i", "II", "\u0131i"},                                                   // the dotless i
		{"\u039f\u03a3", "\u039f\u03a3", "\u03bf\u03c3"},                               // a last sigma is as any other
		{"\u03c2", "\u03a3", "\u03c2"},                                                 // the final form
		{"\u01c5", "\u01c4", "\u01c6"},                                                 // a title-case letter
		{"\u017f\u2c65", "S\u023a", "\u017f\u2c65"},                                    // answers of another length in UTF-8
		{"\u0264\U00010d70", "\ua7cb\U00010d50", "\u0264\U00010d70"},                   // letters Unicode 16 paired
		{"\ua7cf\U00016ebb", "\ua7cf\U00016ebb", "\ua7cf\U00016ebb"},                   // lower-case letters Unicode 17 added
		{"\ua7ce\U00016ea0", "\ua7ce\U00016ea0", "\ua7ce\U00016ea0"},                   // and their capitals
		{"a\U00010428b", "A\U00010400B", "a\U00010428b"},                               // above U+FFFF
		{"A\U00010400B", "A\U00010400B", "a\U00010428b"},                               // and back
		{"\U0001f600\u65e5\u20ac", "\U0001f600\u65e5\u20ac", "\U0001f600\u65e5\u20ac"}, // no letter
		{"a\xffb\xed\xa0\x80", "A\xffB\xed\xa0\x80", "a\xffb\xed\xa0\x80"},             // bytes that are no character
	} {
		check("upper", c.text, c.upper)
		check("lower", c.text, c.lower)
	}

	// A character and the one it maps to count the same UTF-16 units, so `length` does not move.
	upper, lower := caseMaps()
	for _, m := range []*caseMap{upper, lower} {
		if len(m.moved) < 1000 {
			t.Fatalf("the table holds %d characters above ASCII", len(m.moved))
		}
		for from, to := range m.moved {
			if len(utf16Units(string(from))) != len(utf16Units(string(to))) {
				t.Errorf("%U and %U count different UTF-16 units", from, to)
			}
		}
	}
}

// Phase 3269: the evaluator asks no library to change the case of text. The two
// calls that remain spell the name of an operator or a function.
func TestNoLibraryChangesTheCaseOfText(t *testing.T) {
	names := regexp.MustCompile(`strings\.ToLower\(x\.(Op|Fn)\)`)
	library := regexp.MustCompile(`\b(strings|bytes|unicode|cases)\.(To|Upper|Lower|Title|SpecialCase)`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	spelled := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			spelled += len(names.FindAllString(line, -1))
			if library.MatchString(names.ReplaceAllString(line, "")) {
				t.Errorf("%s:%d changes case by a library function: %s", file, i+1, strings.TrimSpace(line))
			}
		}
	}
	if spelled != 2 {
		t.Errorf("%d calls spell an operator's or a function's name, not 2: the sweep reads the wrong files", spelled)
	}
}
