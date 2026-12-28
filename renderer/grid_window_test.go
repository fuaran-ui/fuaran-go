package renderer

// The DataGrid row window and the declared total (WIRE_FORMAT.md, "Row window
// and declared total"; the contract is Phase 1892, this host's adoption Phase
// 1912).
//
// Two halves. The corpus half runs the grid-window/ behaviour vectors — whose
// expected answers the corpus computes from the specification's rules, not from
// any host — through THIS host's own grid sort, page slice, descriptor reader
// and window function, exactly as the family's description prescribes. The
// render half pins what the vectors cannot reach: the ARIA annotations, the
// declared-total pager, and that a grid naming no window key is unchanged.
//
// Why the render half lives HERE and not in render-fidelity.json (decided in
// Phase 1919): the shared fidelity table's DataGrid entry carries no window
// obligation, deliberately. The specification states the annotations as a
// SHOULD, and the table's obligations are closed-vocabulary claims every host
// that renders the kind must assert or be red over; the rows and the total —
// the part every host MUST agree on — are already certified cross-host by the
// grid-window/ vectors above. Promoting the annotations to an obligation is a
// specification change first (SHOULD to MUST), not a table edit.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// findGridWindowCorpus returns the corpus root (internal/corpusroot), or ""
// when there is none (a standalone checkout, where the leg skips). A declared
// root that holds no manifest is a misconfiguration and fails rather than
// skipping.
func findGridWindowCorpus(t *testing.T) string {
	t.Helper()
	return corpusroot.ForTest(t)
}

// vectorValue lifts a JSON value into the wire model the way a host store
// holds one: an integer literal is an Int, any other number a Float.
func vectorValue(raw any) wire.Value {
	switch v := raw.(type) {
	case nil:
		return wire.Null{}
	case bool:
		return wire.Bool(v)
	case string:
		return wire.Str(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return wire.Int(i)
		}
		f, _ := v.Float64()
		return wire.Float(f)
	case []any:
		out := make(wire.Arr, len(v))
		for i, item := range v {
			out[i] = vectorValue(item)
		}
		return out
	case map[string]any:
		tag, _ := v["$type"].(string)
		fields := make(map[string]wire.Value, len(v))
		for k, item := range v {
			if tag != "" && k == "$type" {
				continue
			}
			fields[k] = vectorValue(item)
		}
		return wire.Obj{Tag: tag, Fields: fields}
	}
	return nil
}

// gridWindowExpected is a vector's four answers; Total is nil (JSON null)
// where the range's size is unknown.
type gridWindowExpected struct {
	Windowed bool     `json:"windowed"`
	Offset   int      `json:"offset"`
	RowIDs   []string `json:"rowIds"`
	Total    *int     `json:"total"`
}

type gridWindowVector struct {
	ID       string             `json:"id"`
	Input    map[string]any     `json:"input"`
	Expected gridWindowExpected `json:"expected"`
}

// runGridWindowVector takes one vector through this host's own pieces, in the
// family's order: sort, then (client slicing only) page, then the window.
func runGridWindowVector(t *testing.T, input map[string]any) presentedWindow {
	t.Helper()
	slicing, _ := input["slicing"].(string)
	var columns []wire.Obj
	for _, c := range input["columns"].([]any) {
		columns = append(columns, wire.Obj{Fields: map[string]wire.Value{"field": wire.Str(c.(string))}})
	}
	rows := gridObjRows(vectorValue(input["rows"]).(wire.Arr))
	if sortSpec, ok := input["sort"].(map[string]any); ok {
		direction, _ := sortSpec["direction"].(string)
		// sort.column is an index into input.columns.
		column, ok := gridJSONInt(vectorValue(sortSpec["column"]))
		if !ok || column < 0 || column >= len(columns) {
			t.Fatalf("sort column %v does not index the columns", sortSpec["column"])
		}
		rows = sortGridRows(columns, column, direction, rows)
	}
	if page, ok := input["page"].(map[string]any); ok && slicing == "client" {
		size, _ := gridJSONInt(vectorValue(page["size"]))
		number, _ := gridJSONInt(vectorValue(page["page"]))
		rows = sliceGridRowsToPage(size, number, rows)
	}
	// The raw descriptor and total go through the STATE read, as the renderer's do.
	values := map[string]wire.Value{}
	if w, ok := input["window"]; ok {
		values["vector-window"] = vectorValue(w)
	}
	if total, ok := input["rowTotal"]; ok {
		values["vector-total"] = vectorValue(total)
	}
	r := &renderer{sources: Sources(values)}
	hostWindows := slicing == "hostWindows"
	total, hasTotal := 0, false
	if hostWindows {
		total, hasTotal = r.resolveRowTotal(wire.Obj{Tag: "State", Fields: map[string]wire.Value{"key": wire.Str("vector-total")}})
	}
	descriptor, hasWindow := gridWindowOfValue(r.sources.Values["vector-window"])
	return presentGridWindow(hostWindows, total, hasTotal, descriptor, hasWindow, rows)
}

func TestGridWindowVectorsAgreeWithThisHostsWindowFunction(t *testing.T) {
	corpus := findGridWindowCorpus(t)
	if corpus == "" {
		t.Skipf("wire-format-fixtures corpus not found and %s is unset; "+
			"NO grid-window vector was certified in this run (standalone checkout)", corpusroot.EnvVar)
	}
	raw, err := os.ReadFile(filepath.Join(corpus, "grid-window", "grid-window-vectors.json"))
	if err != nil {
		t.Fatalf("the corpus at %s holds no grid-window/grid-window-vectors.json - "+
			"a behaviour family cannot be certified by reading nothing: %v", corpus, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var family struct {
		Vectors []gridWindowVector `json:"vectors"`
	}
	if err := dec.Decode(&family); err != nil {
		t.Fatalf("decoding the grid-window family: %v", err)
	}
	if len(family.Vectors) < 20 {
		t.Fatalf("the family carries its full vector set; read %d", len(family.Vectors))
	}
	for _, v := range family.Vectors {
		t.Run(v.ID, func(t *testing.T) {
			got := runGridWindowVector(t, v.Input)
			ids := make([]string, 0, len(got.rows))
			for _, row := range got.rows {
				id, _ := row.Fields["id"].(wire.Str)
				ids = append(ids, string(id))
			}
			if got.windowed != v.Expected.Windowed {
				t.Errorf("windowed = %v, want %v", got.windowed, v.Expected.Windowed)
			}
			if got.offset != v.Expected.Offset {
				t.Errorf("offset = %d, want %d", got.offset, v.Expected.Offset)
			}
			if strings.Join(ids, ",") != strings.Join(v.Expected.RowIDs, ",") {
				t.Errorf("rowIds = %v, want %v", ids, v.Expected.RowIDs)
			}
			switch {
			case v.Expected.Total == nil && got.hasTotal:
				t.Errorf("total = %d, want unknown", got.total)
			case v.Expected.Total != nil && !got.hasTotal:
				t.Errorf("total unknown, want %d", *v.Expected.Total)
			case v.Expected.Total != nil && got.total != *v.Expected.Total:
				t.Errorf("total = %d, want %d", got.total, *v.Expected.Total)
			}
		})
	}
}

// ─── The static renderer ──────────────────────────────────────────────────────

// windowGridRows is twelve rows r00..r11 with distinct scores.
func windowGridRows() string {
	parts := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		id := "r" + string(rune('0'+i/10)) + string(rune('0'+i%10))
		score := (i * 37) % 101
		parts = append(parts, `{"id":"`+id+`","score":`+strconv.Itoa(score)+`}`)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// windowGridJSON is a bound grid over those rows; extra is spliced into the
// kind as further members (a leading comma included by the caller's fragment).
func windowGridJSON(source, extra string) string {
	if source == "" {
		source = `{"$type":"State","defaultValue":` + windowGridRows() + `,"key":"rows"}`
	}
	return `{"id":"g","kind":{"$type":"DataGrid","columns":[` +
		`{"field":"id","kind":{"$type":"Text"},"label":"Id"},` +
		`{"field":"score","kind":{"$type":"Numeric"},"label":"Score"}],` +
		`"rowKeyField":"id","source":` + source + extra + `}}`
}

func renderWindowGrid(t *testing.T, doc string, values map[string]wire.Value) string {
	t.Helper()
	return renderHTML(t, mustDecode(t, doc), Sources(values))
}

func windowDescriptor(offset, count int) wire.Value {
	return wire.Obj{Fields: map[string]wire.Value{"offset": wire.Int(offset), "count": wire.Int(count)}}
}

var presentedRowIDs = regexp.MustCompile(`<td class="fuaran-grid-cell"><span>(r\d\d)</span>`)

func rowIDsOf(html string) []string {
	var out []string
	for _, m := range presentedRowIDs.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestAnUnwindowedGridCarriesNoRowAnnotations(t *testing.T) {
	html := renderWindowGrid(t, windowGridJSON("", ""), nil)
	mustNotEmit(t, html, "aria-rowcount", "an unwindowed grid is unchanged")
	mustNotEmit(t, html, "aria-rowindex", "an unwindowed grid is unchanged")
	if got := len(rowIDsOf(html)); got != 12 {
		t.Errorf("presented %d rows, want 12", got)
	}
}

func TestAWindowKeyWithNoDescriptorRendersWhatTheGridRenderedBeforeSaveTheRange(t *testing.T) {
	// No descriptor is no window: every row, no annotation.
	html := renderWindowGrid(t, windowGridJSON("", `,"windowStateKey":"w"`), nil)
	if strings.Join(rowIDsOf(html), ",") != strings.Join(rowIDsOf(renderWindowGrid(t, windowGridJSON("", ""), nil)), ",") {
		t.Errorf("a window key with nothing held presents a different row set:\n%s", html)
	}
	mustNotEmit(t, html, "aria-rowindex", "no window is in effect")
}

func TestAClientWindowPresentsItsSliceWithRowAnnotations(t *testing.T) {
	html := renderWindowGrid(t, windowGridJSON("", `,"windowStateKey":"w"`),
		map[string]wire.Value{"w": windowDescriptor(4, 3)})
	mustEmit(t, html, `<table class="fuaran-grid" aria-rowcount="13">`, "the total plus the header row")
	if got := strings.Join(rowIDsOf(html), ","); got != "r04,r05,r06" {
		t.Errorf("rows = %s, want r04,r05,r06", got)
	}
	mustEmit(t, html, `aria-rowindex="6"`, "the first presented row is range row 4, aria row 6")
	mustEmit(t, html, `aria-rowindex="8"`, "the last presented row is range row 6, aria row 8")
}

func TestAWindowRangesOverTheSortedRows(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON("", `,"defaultSort":{"column":1,"direction":"desc"},"windowStateKey":"w"`),
		map[string]wire.Value{"w": windowDescriptor(0, 1)})
	top, best := 0, -1
	for i := 0; i < 12; i++ {
		if s := (i * 37) % 101; s > best {
			top, best = i, s
		}
	}
	want := "r" + string(rune('0'+top/10)) + string(rune('0'+top%10))
	if got := strings.Join(rowIDsOf(html), ","); got != want {
		t.Errorf("rows = %s, want %s (the highest score first)", got, want)
	}
}

func TestAWindowWithinAClientPageHasAnInertPager(t *testing.T) {
	html := renderWindowGrid(t, windowGridJSON("", `,"pageSize":5,"pageStateKey":"p","windowStateKey":"w"`),
		map[string]wire.Value{
			"w": windowDescriptor(0, 2),
			"p": wire.Obj{Fields: map[string]wire.Value{"page": wire.Int(3)}},
		})
	if got := strings.Join(rowIDsOf(html), ","); got != "r10,r11" {
		t.Errorf("rows = %s, want r10,r11 (page 3 of 12 rows at 5 a page)", got)
	}
	mustEmit(t, html, `<div class="fuaran-grid-paged">`, "a paged grid carries the pager")
	mustEmit(t, html, `Page 3 of 3`, "a client-paged grid counts its own rows")
	if got := strings.Count(html, `disabled=""`); got != 2 {
		t.Errorf("%d disabled steps, want 2 (the static floor's pager is inert)", got)
	}
}

func pageRowsValue() wire.Value {
	rows := vectorValueFromJSON(windowGridRows()).(wire.Arr)
	return rows[:5]
}

func vectorValueFromJSON(s string) wire.Value {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		panic(err)
	}
	return vectorValue(raw)
}

func TestAHostPagedWindowedGridWithADeclaredTotalStatesAndClampsItsPageCount(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON(`{"$type":"Query","dependsOn":["p"],"name":"orders"}`,
			`,"pageSize":5,"pageStateKey":"p","rowTotal":{"$type":"Query","name":"orders.total"},"windowStateKey":"w"`),
		map[string]wire.Value{
			"orders":       pageRowsValue(),
			"orders.total": wire.Int(42),
			"p":            wire.Obj{Fields: map[string]wire.Value{"page": wire.Int(99)}},
		})
	mustEmit(t, html, "Page 9 of 9", "a declared total states and clamps the page count")
	if got := len(rowIDsOf(html)); got != 5 {
		t.Errorf("presented %d rows, want 5 (the host returned the page; the grid does not slice it again)", got)
	}
}

func TestAHostPagedWindowedGridWithoutADeclaredTotalKeepsToPreviousAndNext(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON(`{"$type":"Query","dependsOn":["p"],"name":"orders"}`,
			`,"pageSize":5,"pageStateKey":"p","windowStateKey":"w"`),
		map[string]wire.Value{
			"orders": pageRowsValue(),
			"p":      wire.Obj{Fields: map[string]wire.Value{"page": wire.Int(4)}},
		})
	mustEmit(t, html, ">Page 4<", "no declared total, no page count")
	mustNotEmit(t, html, " of ", "no declared total, no page count")
}

func TestAHostWindowedGridSlicesNothingAndReportsTheDeclaredTotal(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON(`{"$type":"Query","dependsOn":["w"],"name":"orders"}`,
			`,"rowTotal":{"$type":"Query","name":"orders.total"},"windowStateKey":"w"`),
		map[string]wire.Value{
			"orders":       pageRowsValue(),
			"orders.total": wire.Int(5000),
			"w":            windowDescriptor(100, 5),
		})
	mustEmit(t, html, `<table class="fuaran-grid" aria-rowcount="5001">`, "the declared total plus the header row")
	mustEmit(t, html, `aria-rowindex="102"`, "the host's window starts at range row 100")
	mustEmit(t, html, `aria-rowindex="106"`, "and holds five rows")
	if got := strings.Count(html, "aria-rowindex="); got != 5 {
		t.Errorf("%d annotated rows, want 5", got)
	}
}

func TestAHostWindowedGridWithNoDeclaredTotalReportsAnUnknownCount(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON(`{"$type":"Query","dependsOn":["w"],"name":"orders"}`, `,"windowStateKey":"w"`),
		map[string]wire.Value{"orders": pageRowsValue(), "w": windowDescriptor(20, 5)})
	mustEmit(t, html, `<table class="fuaran-grid" aria-rowcount="-1">`, "an unknown total is -1, never guessed")
}

// ─── The order of text (Phase 3279) ──────────────────────────────────────────
//
// A text column in the grid's order is the column in the order the evaluator
// gives it, sorted by its lower-cased value. Both sides are rendered grids.

var renderedIndex = regexp.MustCompile(`>@(\d+)@<`)

// textOrder is the authored index of each row of texts, in the order the grid
// renders them.
func textOrder(t *testing.T, texts []string, pipeline, grid string) []int {
	t.Helper()
	ids, valid := make([]string, len(texts)), make([]bool, len(texts))
	for i := range texts {
		ids[i], valid[i] = "@"+strconv.Itoa(i)+"@", true
	}
	text := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	html := renderWindowGrid(t, `{"id":"g","kind":{"$type":"DataGrid","columns":[{"field":"t","kind":{"$type":"Text"},"label":"T"},{"field":"i","kind":{"$type":"Text"},"label":"I"}]`+grid+
		`,"rowKeyField":"i","source":{"$type":"Transform","pipeline":`+pipeline+`,"source":{"columns":{"i":{"validity":`+text(valid)+`,"values":`+text(ids)+
		`},"t":{"validity":`+text(valid)+`,"values":`+text(texts)+`}},"schema":[{"name":"i","type":"string"},{"name":"t","type":"string"}]}}}}`, nil)
	order := []int{}
	for _, m := range renderedIndex.FindAllStringSubmatch(html, -1) {
		i, _ := strconv.Atoi(m[1])
		order = append(order, i)
	}
	if len(order) != len(texts) {
		t.Fatalf("%q: %d rows rendered, want %d", texts, len(order), len(texts))
	}
	return order
}

func gridTextOrder(t *testing.T, texts []string, direction string) []int {
	t.Helper()
	return textOrder(t, texts, "[]", `,"defaultSort":{"column":0,"direction":"`+direction+`"},"sortStateKey":"k","windowStateKey":"w"`)
}

// drawnTexts is lists of two to eight texts drawn from pool, the same on every run.
func drawnTexts(pool string, lists int) [][]string {
	letters, draw := []rune(pool), rand.New(rand.NewPCG(3279, 1))
	out := make([][]string, lists)
	for i := range out {
		out[i] = make([]string, 2+draw.IntN(7))
		for j := range out[i] {
			for range draw.IntN(5) {
				out[i][j] += string(letters[draw.IntN(len(letters))])
			}
		}
	}
	return out
}

func TestAGridSortsTextAsTheEvaluatorDoes(t *testing.T) {
	// Letters a runtime's own table may move otherwise, among their neighbours.
	const rare = "\u0130iI\u0131\u03a3\u03c2\u03c3\ua7cb\u0264\u0265\ua7ce\ua7cf\ua7d2\ua7d4\ua7da\ua7dc\u019b\u1c89\u1c8a\U00010d50\U00010d70\u1e9e\u00df"
	// Either side of the surrogates: UTF-16 orders these otherwise than code points do.
	const wide = "\ud7ff\ue000\uff21\ufffd\U00010400\U00010428\U0001f600\U0010ffffaB"
	for _, c := range []struct {
		name  string
		lists [][]string
	}{
		{"dotted I", [][]string{{"\u0130a", "ib"}}},
		{"final sigma", [][]string{{"\u039f\u0394\u039f\u03a3", "\u03bf\u03b4\u03bf\u03c2"}}},
		{"U+A7CB", [][]string{{"\ua7cba", "\u0265a"}}},
		{"U+A7CF", [][]string{{"\ua7cfa", "\ua7ceb"}}},
		{"above U+FFFF", [][]string{{"\uff21", "\U0001f600"}}},
		{"drawn, rare letters", drawnTexts(rare, 200)},
		{"drawn, above U+FFFF", drawnTexts(wide, 200)},
	} {
		t.Run(c.name, func(t *testing.T) {
			differ, first := 0, ""
			for _, texts := range c.lists {
				for _, direction := range []string{"asc", "desc"} {
					evaluated := textOrder(t, texts, `[{"$type":"derive","expr":{"$type":"apply","args":[{"$type":"col","name":"t"}],"fn":"lower"},"name":"s"},{"$type":"sort","by":[{"column":"s","dir":"`+direction+`"}]}]`, "")
					if got := gridTextOrder(t, texts, direction); !slices.Equal(got, evaluated) {
						if differ++; differ == 1 {
							first = fmt.Sprintf("%q %s: grid %v, evaluator %v", texts, direction, got, evaluated)
						}
					}
				}
			}
			if differ > 0 {
				t.Errorf("%d orders differ, the first %s", differ, first)
			}
		})
	}
}

func TestAGridSortsASCIIAndLatinTextAsItDid(t *testing.T) {
	for _, pool := range []string{"abcXYZ019 _-~", "aZ\u00c0\u00e0\u00c9\u00e9\u00df\u00ff\u0178\u0100\u0101\u0141\u0142\u017d\u017e\u017f"} {
		for _, texts := range drawnTexts(pool, 100) {
			for direction, sign := range map[string]int{"asc": 1, "desc": -1} {
				before := make([]int, len(texts))
				for i := range before {
					before[i] = i
				}
				slices.SortStableFunc(before, func(a, b int) int {
					return sign * strings.Compare(strings.ToLower(texts[a]), strings.ToLower(texts[b]))
				})
				if got := gridTextOrder(t, texts, direction); !slices.Equal(got, before) {
					t.Errorf("%q %s: %v, want %v", texts, direction, got, before)
				}
			}
		}
	}
}

func TestEveryRowOfAMixedColumnKeepsItsPlace(t *testing.T) {
	// The decoder refuses bytes that are not text, but a host's own rows have met no decoder.
	column := []wire.Obj{{Fields: map[string]wire.Value{"field": wire.Str("t")}}}
	rows := []wire.Obj{}
	for _, v := range []wire.Value{wire.Str("\xff"), wire.Null{}, wire.Str("\xed\xa0\x80"), wire.Int(5), wire.Str("A")} {
		rows = append(rows, wire.Obj{Fields: map[string]wire.Value{"t": v}})
	}
	want := map[string][]wire.Value{
		"asc":  {wire.Int(5), wire.Str("A"), wire.Str("\xed\xa0\x80"), wire.Str("\xff"), wire.Null{}},
		"desc": {wire.Str("\xff"), wire.Str("\xed\xa0\x80"), wire.Str("A"), wire.Int(5), wire.Null{}},
	}
	for direction, cells := range want {
		for i, row := range sortGridRows(column, 0, direction, rows) {
			if row.Fields["t"] != cells[i] {
				t.Errorf("%s: row %d holds %q, want %q", direction, i, row.Fields["t"], cells[i])
			}
		}
	}
}

// authoredOrder and byScoreDescending are the ids windowGridRows gives.
func authoredOrder() []string {
	ids := make([]string, 12)
	for i := range ids {
		ids[i] = fmt.Sprintf("r%02d", i)
	}
	return ids
}

func byScoreDescending() []string {
	ids := authoredOrder()
	score := func(id string) int { n, _ := strconv.Atoi(id[1:]); return n * 37 % 101 }
	slices.SortFunc(ids, func(a, b string) int { return score(b) - score(a) })
	return ids
}

func heldSort(column int, direction string) wire.Value {
	return wire.Obj{Fields: map[string]wire.Value{"column": wire.Int(column), "direction": wire.Str(direction)}}
}

// Phase 3290: a grid sorts, pages and draws its pager whether or not it names
// a window.
func TestAGridWithNoWindowKeySorts(t *testing.T) {
	const byDefault = `,"defaultSort":{"column":1,"direction":"desc"}`
	held := map[string]wire.Value{"s": heldSort(1, "desc")}
	for _, c := range []struct {
		name, extra string
		values      map[string]wire.Value
		want        []string
	}{
		{"by its default", byDefault, nil, byScoreDescending()},
		{"by its default while its key holds nothing", byDefault + `,"sortStateKey":"s"`, nil, byScoreDescending()},
		{"by the held sort", `,"sortStateKey":"s"`, held, byScoreDescending()},
		{"by the held sort over its default", `,"defaultSort":{"column":0,"direction":"asc"},"sortStateKey":"s"`, held, byScoreDescending()},
		{"not at all for a column it does not have", `,"defaultSort":{"column":9,"direction":"asc"}`, nil, authoredOrder()},
		{"not at all for a held sort that is not usable", byDefault + `,"sortStateKey":"s"`,
			map[string]wire.Value{"s": heldSort(9, "asc")}, authoredOrder()},
	} {
		html := renderWindowGrid(t, windowGridJSON("", c.extra), c.values)
		if got := rowIDsOf(html); !slices.Equal(got, c.want) {
			t.Errorf("%s: rows = %v, want %v", c.name, got, c.want)
		}
		mustNotEmit(t, html, "aria-row", c.name+": no window is in effect")
	}
}

func TestAGridWithNoWindowKeyPages(t *testing.T) {
	const extra = `,"defaultSort":{"column":1,"direction":"desc"},"pageSize":5,"pageStateKey":"p"`
	order := byScoreDescending()
	for _, c := range []struct {
		page int // 0 holds nothing
		want []string
		text string
	}{
		{0, order[:5], "Page 1 of 3"},
		{2, order[5:10], "Page 2 of 3"},
		{99, order[10:], "Page 3 of 3"},
	} {
		values := map[string]wire.Value{}
		if c.page != 0 {
			values["p"] = wire.Obj{Fields: map[string]wire.Value{"page": wire.Int(c.page)}}
		}
		html := renderWindowGrid(t, windowGridJSON("", extra), values)
		if got := rowIDsOf(html); !slices.Equal(got, c.want) {
			t.Errorf("page %d: rows = %v, want %v", c.page, got, c.want)
		}
		mustEmit(t, html, `<div class="fuaran-grid-paged">`, "a paged grid carries the pager")
		mustEmit(t, html, c.text, "a client-paged grid counts its own rows")
		mustNotEmit(t, html, "aria-row", "no window is in effect")
	}
}

func TestAHostPagedGridWithNoWindowKeyIsNotSlicedAgain(t *testing.T) {
	html := renderWindowGrid(t,
		windowGridJSON(`{"$type":"Query","dependsOn":["p"],"name":"orders"}`,
			`,"pageSize":5,"pageStateKey":"p","rowTotal":{"$type":"Query","name":"orders.total"}`),
		map[string]wire.Value{
			"orders":       pageRowsValue(),
			"orders.total": wire.Int(42),
			"p":            wire.Obj{Fields: map[string]wire.Value{"page": wire.Int(3)}},
		})
	mustEmit(t, html, "Page 3 of 9", "a declared total states the page count")
	if got := len(rowIDsOf(html)); got != 5 {
		t.Errorf("presented %d rows, want the host's 5", got)
	}
}

func TestAGridThatNeitherSortsNorPagesIsUnchanged(t *testing.T) {
	plain := renderWindowGrid(t, windowGridJSON("", ""), nil)
	mustNotEmit(t, plain, "fuaran-grid-paged", "no page is declared")
	if got := rowIDsOf(plain); !slices.Equal(got, authoredOrder()) {
		t.Errorf("rows = %v, want the authored order", got)
	}
	// A size with no key, a key with no size, and a sort key holding nothing declare nothing.
	for _, extra := range []string{`,"pageSize":5`, `,"pageStateKey":"p"`, `,"sortStateKey":"s"`} {
		if html := renderWindowGrid(t, windowGridJSON("", extra), nil); html != plain {
			t.Errorf("%s: moved the grid:\n%s", extra, html)
		}
	}
}
