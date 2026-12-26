package dataframe

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"
)

// The reference's case table, a byte-for-byte copy: each pair is a code point and
// the one it maps to, and a code point in no pair maps to itself. unicode/pin.json
// beside it gives its checksum. Made from Unicode data; see NOTICE.
//
//go:embed unicode/case-mapping.json
var caseMappingJSON []byte

// caseMap is one direction of the table: every ASCII character's answer, and the
// answer of each character above ASCII that moves.
type caseMap struct {
	ascii [utf8.RuneSelf]byte
	moved map[rune]rune
}

func newCaseMap(pairs [][2]rune) *caseMap {
	m := &caseMap{moved: make(map[rune]rune, len(pairs))}
	for i := range m.ascii {
		m.ascii[i] = byte(i)
	}
	for _, p := range pairs {
		if p[0] < utf8.RuneSelf {
			m.ascii[p[0]] = byte(p[1])
		} else {
			m.moved[p[0]] = p[1]
		}
	}
	return m
}

// caseMaps reads the embedded table once, on the first text whose case changes.
var caseMaps = sync.OnceValues(func() (upper, lower *caseMap) {
	var table struct{ Upper, Lower [][2]rune }
	if err := json.Unmarshal(caseMappingJSON, &table); err != nil {
		panic("the embedded case table does not parse: " + err.Error())
	}
	return newCaseMap(table.Upper), newCaseMap(table.Lower)
})

func upperText(s string) string {
	upper, _ := caseMaps()
	return upper.text(s)
}

func lowerText(s string) string {
	_, lower := caseMaps()
	return lower.text(s)
}

// text maps s one character to one character, whatever stands beside it, so no
// answer depends on a neighbour, a locale or this toolchain's Unicode data. Bytes
// that are not a character are left as they are.
func (m *caseMap) text(s string) string {
	from := 0
	for from < len(s) && s[from] < utf8.RuneSelf && m.ascii[s[from]] == s[from] {
		from++
	}
	if from == len(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:from])
	for i := from; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			b.WriteByte(m.ascii[c])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if to, ok := m.moved[r]; ok {
			b.WriteRune(to)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}
