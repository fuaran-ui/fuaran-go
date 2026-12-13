package renderer

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fuaran-ui/fuaran-go/wire"
)

// Deterministic GFM markdown → HTML renderer, stdlib only — a faithful port
// of the reference renderer, byte-identical to the sibling hosts and verified
// against the shared corpus at wire-format-fixtures/markdown/corpus.json.
//
// The three feature buckets: IN — CommonMark core + GFM tables /
// strikethrough / task lists / bare-URL autolinks. OUT — raw/inline HTML is
// escaped (no passthrough); math + Mermaid are client-only passes. DEFERRED —
// emoji / footnotes / heading anchors / the full named-entity table render
// escaped-literal until added.
//
// Cross-host parity primitives: explicit ASCII whitespace / digit / punct
// classes (never the host language's Unicode classifiers — their sets differ
// at the edges). Byte-wise iteration is safe: every branch character is ASCII
// and multi-byte UTF-8 bytes classify as "other" on every host.
//
// DESTINATION POLICY (WIRE_FORMAT.md §14.1). The scheme floor answers "is this
// URL safe to have"; it does not answer "is this destination one the
// composition declared". MarkdownToHTMLWithEgress consults an EgressPolicy for
// every link (EgressHyperlink) and image (EgressMedia) destination, and a
// refused one renders the inert about:blank#fuaran-egress-refused href plus a
// data-fuaran-egress-refused marker naming the class and the host, never the
// path or the query. The policy is THREADED through the renderers rather than
// held in a package-level variable: a mutable global would be non-reentrant
// under concurrent server renders, which is the one thing this host does all
// the time. MarkdownToHTML survives as the permissive case — see its doc.
//
// THE SCHEME FLOOR'S OWN ANSWER IS UNCHANGED. A URL the floor rejects
// (javascript:, an unknown scheme, a protocol-relative reference) still renders
// the bare about:blank it always has, with no marker — see markdownDestination
// for why that is a decision rather than an inconsistency.

func mdIsWS(c byte) bool {
	return c == ' ' || (c >= 9 && c <= 13)
}

func mdIsDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func mdIsASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

// mdEscape matches the reference escape set exactly: & < > " (and NOT ').
func mdEscape(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}

// ── Destination policy at the link / image seam ─────────────────────────────

// egressMarker is one refusal attribute to splice in after every attribute the
// element already carries.
type egressMarker struct{ name, value string }

// markdownDestination returns the href / src a markdown destination emits under
// policy, plus the refusal markers to append.
//
// Three verdict groups, and the middle one is a deliberate decision rather than
// an oversight:
//
//   - ALLOWED — the normalised URL, no marker. Identical to what
//     SanitizeURLOrBlank returned before this seam existed, so a permissive
//     render is byte-for-byte what it always was.
//   - UNSAFE (the SCHEME FLOOR refused) — the bare "about:blank", no marker.
//     The floor's answer is a different fact from a policy refusal: it says
//     "this URL is not safe to render at all", it has said it in that exact
//     spelling in every conformant host since the renderer shipped, and it is
//     pinned by the shared sanitization corpus. Re-spelling it here would churn
//     that corpus inside a change about EGRESS — mixing two decisions into one
//     set of bytes, which is where a genuine divergence hides. The floor is
//     unchanged; only the questions it never asked get the new shape.
//   - REFUSED BY POLICY — the inert EgressRefusalURL plus a marker naming the
//     class and, where there is one, the host. Never the path or the query: the
//     query string of a refused exfiltration attempt is the payload itself.
func markdownDestination(policy EgressPolicy, cls EgressClass, url string) (string, []egressMarker) {
	verdict := policy.CheckDestination(cls, url)
	switch verdict.Kind {
	case EgressAllowed:
		return verdict.URL, nil
	case EgressUnsafeURL:
		return "about:blank", nil
	}
	name, value, ok := verdict.RefusalMarker()
	if !ok {
		return EgressRefusalURL, nil
	}
	return EgressRefusalURL, []egressMarker{{name, value}}
}

// egressAttrs renders refusal markers as trailing HTML attributes. Emitted LAST
// on the element so an adopting host's diff against the pre-policy bytes is a
// pure suffix — every attribute that was there is still where it was.
func egressAttrs(markers []egressMarker) string {
	if len(markers) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, m := range markers {
		sb.WriteString(` ` + m.name + `="` + mdEscape(m.value) + `"`)
	}
	return sb.String()
}

// ── Entity decoding (common subset; the rest is DEFERRED) ───────────────────

var namedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": `"`, "apos": "'", "nbsp": " ",
	"copy": "©", "reg": "®", "trade": "™", "hellip": "…", "mdash": "—", "ndash": "–",
	"lsquo": "‘", "rsquo": "’", "ldquo": "“", "rdquo": "”",
	"deg": "°", "plusmn": "±", "times": "×", "divide": "÷",
	"frac12": "½", "frac14": "¼", "frac34": "¾", "sup2": "²", "sup3": "³",
	"middot": "·", "bull": "•", "dagger": "†",
	"euro": "€", "pound": "£", "cent": "¢", "yen": "¥", "sect": "§", "para": "¶",
}

// tryDecodeEntity decodes an entity at text[i] ('&'), returning (chars, next, ok).
// Bounded scan (at most 36 bytes to ';') so unmatched '&' runs are O(1).
func tryDecodeEntity(text string, i int) (string, int, bool) {
	limit := i + 36
	if limit > len(text) {
		limit = len(text)
	}
	semi := strings.IndexByte(text[i:limit], ';')
	if semi < 0 {
		return "", 0, false
	}
	semi += i
	if semi == i+1 {
		return "", 0, false
	}
	body := text[i+1 : semi]
	if strings.HasPrefix(body, "#") {
		isHex := len(body) > 1 && (body[1] == 'x' || body[1] == 'X')
		digits := body[1:]
		if isHex {
			digits = body[2:]
		}
		if digits == "" {
			return "", 0, false
		}
		base := 10
		if isHex {
			base = 16
		}
		code, err := strconv.ParseInt(digits, base, 64)
		if err != nil || code < 0 {
			return "", 0, false
		}
		cp := rune(code)
		if code == 0 || code > 0x10FFFF {
			cp = 0xFFFD
		}
		return string(cp), semi + 1, true
	}
	if s, ok := namedEntities[body]; ok {
		return s, semi + 1, true
	}
	return "", 0, false
}

// ── Inline AST & O(N) scan index ─────────────────────────────────────────────

type inline struct {
	kind string // "text" | "raw" | "emph" | "strong" | "strike" | "soft" | "hard"
	text string
	kids []inline
}

type refDef struct {
	url      string
	title    string
	hasTitle bool
}

type inlineIndex struct {
	text         string
	btEnd        []int
	runsByLen    map[int][]int
	bracketClose []int
	parenClose   []int
	nextGt       []int
	nextDq       []int
	nextSq       []int
	nextWS       []int
	nextNonWS    []int
	nextSemi     []int
}

func buildInlineIndex(text string) *inlineIndex {
	n := len(text)
	idx := &inlineIndex{
		text:         text,
		btEnd:        make([]int, n),
		runsByLen:    make(map[int][]int),
		bracketClose: make([]int, n),
		parenClose:   make([]int, n),
		nextGt:       make([]int, n+1),
		nextDq:       make([]int, n+1),
		nextSq:       make([]int, n+1),
		nextWS:       make([]int, n+1),
		nextNonWS:    make([]int, n+1),
		nextSemi:     make([]int, n+1),
	}
	for i := range n {
		idx.bracketClose[i] = -1
		idx.parenClose[i] = -1
	}

	// Pass 1: backtick runs (left-to-right).
	for i := 0; i < n; {
		if text[i] == '`' {
			j := i + 1
			for j < n && text[j] == '`' {
				j++
			}
			idx.btEnd[i] = j
			rLen := j - i
			idx.runsByLen[rLen] = append(idx.runsByLen[rLen], i)
			i = j
		} else {
			i++
		}
	}

	// Pass 2: backward next-byte indices in O(N).
	idx.nextGt[n] = -1
	idx.nextDq[n] = -1
	idx.nextSq[n] = -1
	idx.nextSemi[n] = -1
	idx.nextWS[n] = n
	idx.nextNonWS[n] = n
	for i := n - 1; i >= 0; i-- {
		c := text[i]
		if c == '>' {
			idx.nextGt[i] = i
		} else {
			idx.nextGt[i] = idx.nextGt[i+1]
		}
		if c == '"' {
			idx.nextDq[i] = i
		} else {
			idx.nextDq[i] = idx.nextDq[i+1]
		}
		if c == '\'' {
			idx.nextSq[i] = i
		} else {
			idx.nextSq[i] = idx.nextSq[i+1]
		}
		if c == ';' {
			idx.nextSemi[i] = i
		} else {
			idx.nextSemi[i] = idx.nextSemi[i+1]
		}
		if c == ' ' || c == '\t' || c == '\n' {
			idx.nextWS[i] = i
		} else {
			idx.nextWS[i] = idx.nextWS[i+1]
		}
		if mdIsWS(c) {
			idx.nextNonWS[i] = idx.nextNonWS[i+1]
		} else {
			idx.nextNonWS[i] = i
		}
	}

	// Pass 3: O(N) bracket matching (skipping \x and matching code spans).
	var bStack []int
	for i := 0; i < n; {
		c := text[i]
		switch {
		case c == '\\' && i+1 < n:
			i += 2
		case c == '`':
			if _, next, ok := idx.scanCodeSpan(i); ok {
				i = next
			} else {
				i++
			}
		case c == '[':
			bStack = append(bStack, i)
			i++
		case c == ']':
			if len(bStack) > 0 {
				openPos := bStack[len(bStack)-1]
				bStack = bStack[:len(bStack)-1]
				idx.bracketClose[openPos] = i
			}
			i++
		default:
			i++
		}
	}

	// Pass 4: O(N) inline-destination parenthesis matching before whitespace.
	var pStack []int
	for i := 0; i < n; {
		c := text[i]
		switch {
		case c == '\\' && i+1 < n && mdIsASCIIPunct(text[i+1]):
			i += 2
		case c == ' ' || c == '\t' || c == '\n':
			pStack = pStack[:0]
			i++
		case c == '(':
			pStack = append(pStack, i)
			i++
		case c == ')':
			if len(pStack) > 0 {
				openPos := pStack[len(pStack)-1]
				pStack = pStack[:len(pStack)-1]
				idx.parenClose[openPos] = i
			}
			i++
		default:
			i++
		}
	}

	return idx
}

func (idx *inlineIndex) scanCodeSpan(i int) (inline, int, bool) {
	end := idx.btEnd[i]
	if end == 0 {
		return inline{}, 0, false
	}
	openLen := end - i
	starts := idx.runsByLen[openLen]
	pos := sort.SearchInts(starts, end)
	if pos >= len(starts) {
		return inline{}, 0, false
	}
	closeStart := starts[pos]
	raw := idx.text[end:closeStart]
	collapsed := strings.ReplaceAll(raw, "\r\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\r", " ")
	if len(collapsed) >= 2 && collapsed[0] == ' ' && collapsed[len(collapsed)-1] == ' ' && strings.TrimSpace(collapsed) != "" {
		collapsed = collapsed[1 : len(collapsed)-1]
	}
	return inline{kind: "raw", text: "<code>" + mdEscape(collapsed) + "</code>"}, closeStart + openLen, true
}

func lookupRefIdx(refs map[string]refDef, maxRefLen int, idx *inlineIndex, lo, hi int) (refDef, bool) {
	if len(refs) == 0 || lo >= hi {
		return refDef{}, false
	}
	p := idx.nextNonWS[lo]
	if p >= hi {
		return refDef{}, false
	}
	var sb strings.Builder
	inWS := false
	for p < hi {
		c := idx.text[p]
		if mdIsWS(c) {
			np := idx.nextNonWS[p]
			if np >= hi {
				break
			}
			inWS = true
			p = np
			continue
		}
		if inWS {
			sb.WriteByte(' ')
			if sb.Len() > maxRefLen {
				return refDef{}, false
			}
			inWS = false
		}
		if c < 128 {
			if c >= 'A' && c <= 'Z' {
				sb.WriteByte(c + ('a' - 'A'))
			} else {
				sb.WriteByte(c)
			}
			if sb.Len() > maxRefLen {
				return refDef{}, false
			}
			p++
		} else {
			r, w := utf8.DecodeRuneInString(idx.text[p:hi])
			sb.WriteString(strings.ToLower(string(r)))
			if sb.Len() > maxRefLen {
				return refDef{}, false
			}
			p += w
		}
	}
	key := strings.TrimSpace(sb.String())
	def, ok := refs[key]
	return def, ok
}

// normLabel trims, collapses internal whitespace, and lowercases (the
// CommonMark reference-label match).
func normLabel(s string) string {
	var sb strings.Builder
	inWS := false
	for _, r := range strings.TrimSpace(s) {
		if r < 128 && mdIsWS(byte(r)) {
			inWS = true
			continue
		}
		if inWS {
			sb.WriteByte(' ')
		}
		inWS = false
		sb.WriteString(strings.ToLower(string(r)))
	}
	return sb.String()
}

func scanCodeSpan(text string, i int) (inline, int, bool) {
	n := len(text)
	j := i
	for j < n && text[j] == '`' {
		j++
	}
	openLen := j - i
	k := j
	closeStart := -1
	for k < n && closeStart < 0 {
		if text[k] == '`' {
			m := k
			for m < n && text[m] == '`' {
				m++
			}
			if m-k == openLen {
				closeStart = k
			}
			k = m
		} else {
			k++
		}
	}
	if closeStart < 0 {
		return inline{}, 0, false
	}
	raw := text[j:closeStart]
	collapsed := strings.ReplaceAll(raw, "\r\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\r", " ")
	if len(collapsed) >= 2 && collapsed[0] == ' ' && collapsed[len(collapsed)-1] == ' ' && strings.TrimSpace(collapsed) != "" {
		collapsed = collapsed[1 : len(collapsed)-1]
	}
	return inline{kind: "raw", text: "<code>" + mdEscape(collapsed) + "</code>"}, closeStart + openLen, true
}

func isSchemeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '.' || c == '-'
}

func scanAutolink(policy EgressPolicy, text string, i int) (inline, int, bool) {
	close := strings.IndexByte(text[i:], '>')
	if close < 0 {
		return inline{}, 0, false
	}
	close += i
	body := text[i+1 : close]
	if body == "" || strings.ContainsAny(body, " <") {
		return inline{}, 0, false
	}
	colon := strings.IndexByte(body, ':')
	looksURI := colon >= 2 && colon <= 32 &&
		((body[0] >= 'a' && body[0] <= 'z') || (body[0] >= 'A' && body[0] <= 'Z'))
	if looksURI {
		for k := 0; k < colon; k++ {
			if !isSchemeChar(body[k]) {
				looksURI = false
				break
			}
		}
	}
	looksEmail := !looksURI && strings.Contains(body, "@") && !strings.Contains(body, ":") && strings.IndexByte(body, '@') > 0
	if looksURI {
		safe, markers := markdownDestination(policy, EgressHyperlink, body)
		return inline{kind: "raw",
			text: `<a href="` + mdEscape(safe) + `"` + egressAttrs(markers) + ">" + mdEscape(body) + "</a>"}, close + 1, true
	}
	if looksEmail {
		// An email autolink has no URL of its own — the `mailto:` is the
		// renderer's, so the policy is asked about the destination the renderer
		// is about to emit. On acceptance the ORIGINAL bytes are emitted rather
		// than the normalised form, so a permissive render is unchanged to the
		// byte.
		verdict := policy.CheckDestination(EgressHyperlink, "mailto:"+body)
		if verdict.Kind == EgressAllowed {
			return inline{kind: "raw", text: `<a href="mailto:` + mdEscape(body) + `">` + mdEscape(body) + "</a>"}, close + 1, true
		}
		var markers []egressMarker
		if name, value, ok := verdict.RefusalMarker(); ok {
			markers = []egressMarker{{name, value}}
		}
		return inline{kind: "raw",
			text: `<a href="` + mdEscape(EgressRefusalURL) + `"` + egressAttrs(markers) + ">" + mdEscape(body) + "</a>"}, close + 1, true
	}
	return inline{}, 0, false
}

// scanInlineDestination scans the "(url "title")" tail of an inline link.
func scanInlineDestination(text string, start int) (url, title string, hasTitle bool, next int, ok bool) {
	n := len(text)
	i := start
	for i < n && (text[i] == ' ' || text[i] == '\n' || text[i] == '\t') {
		i++
	}
	parseOK := true
	if i < n && text[i] == '<' {
		closeIdx := strings.IndexByte(text[i:], '>')
		if closeIdx < 0 {
			parseOK = false
		} else {
			url = text[i+1 : i+closeIdx]
			i += closeIdx + 1
		}
	} else {
		depth := 0
		var parts strings.Builder
		for go_ := true; go_ && i < n; {
			c := text[i]
			switch {
			case c == ' ' || c == '\t' || c == '\n':
				go_ = false
			case c == '(':
				depth++
				parts.WriteByte(c)
				i++
			case c == ')':
				if depth == 0 {
					go_ = false
				} else {
					depth--
					parts.WriteByte(c)
					i++
				}
			case c == '\\' && i+1 < n && mdIsASCIIPunct(text[i+1]):
				parts.WriteByte(text[i+1])
				i += 2
			default:
				parts.WriteByte(c)
				i++
			}
		}
		url = parts.String()
	}
	if parseOK {
		j := i
		for j < n && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n') {
			j++
		}
		if j < n && (text[j] == '"' || text[j] == '\'') {
			q := text[j]
			tClose := strings.IndexByte(text[j+1:], q)
			if tClose >= 0 {
				title = text[j+1 : j+1+tClose]
				hasTitle = true
				i = j + 1 + tClose + 1
				for i < n && (text[i] == ' ' || text[i] == '\t' || text[i] == '\n') {
					i++
				}
			}
		}
	}
	if !parseOK {
		return "", "", false, 0, false
	}
	if i < n && text[i] == ')' {
		return url, title, hasTitle, i + 1, true
	}
	return "", "", false, 0, false
}

func matchBracket(text string, open0 int) int {
	n := len(text)
	i := open0 + 1
	depth := 1
	for i < n {
		c := text[i]
		switch {
		case c == '\\' && i+1 < n:
			i += 2
		case c == '`':
			if _, next, ok := scanCodeSpan(text, i); ok {
				i = next
			} else {
				i++
			}
		case c == '[':
			depth++
			i++
		case c == ']':
			depth--
			if depth == 0 {
				return i
			}
			i++
		default:
			i++
		}
	}
	return -1
}

func (idx *inlineIndex) scanAutolink(policy EgressPolicy, i int) (inline, int, bool) {
	close := idx.nextGt[i]
	if close < 0 {
		return inline{}, 0, false
	}
	body := idx.text[i+1 : close]
	if body == "" || strings.ContainsAny(body, " <") {
		return inline{}, 0, false
	}
	colon := strings.IndexByte(body, ':')
	looksURI := colon >= 2 && colon <= 32 &&
		((body[0] >= 'a' && body[0] <= 'z') || (body[0] >= 'A' && body[0] <= 'Z'))
	if looksURI {
		for k := 0; k < colon; k++ {
			if !isSchemeChar(body[k]) {
				looksURI = false
				break
			}
		}
	}
	looksEmail := !looksURI && strings.Contains(body, "@") && !strings.Contains(body, ":") && strings.IndexByte(body, '@') > 0
	if looksURI {
		safe, markers := markdownDestination(policy, EgressHyperlink, body)
		return inline{kind: "raw",
			text: `<a href="` + mdEscape(safe) + `"` + egressAttrs(markers) + ">" + mdEscape(body) + "</a>"}, close + 1, true
	}
	if looksEmail {
		verdict := policy.CheckDestination(EgressHyperlink, "mailto:"+body)
		if verdict.Kind == EgressAllowed {
			return inline{kind: "raw", text: `<a href="mailto:` + mdEscape(body) + `">` + mdEscape(body) + "</a>"}, close + 1, true
		}
		var markers []egressMarker
		if name, value, ok := verdict.RefusalMarker(); ok {
			markers = []egressMarker{{name, value}}
		}
		return inline{kind: "raw",
			text: `<a href="` + mdEscape(EgressRefusalURL) + `"` + egressAttrs(markers) + ">" + mdEscape(body) + "</a>"}, close + 1, true
	}
	return inline{}, 0, false
}

func (idx *inlineIndex) scanInlineDestination(start int) (url, title string, hasTitle bool, next int, ok bool) {
	text := idx.text
	n := len(text)
	i := idx.nextNonWS[start]
	if i >= n {
		return "", "", false, 0, false
	}
	if text[i] == '<' {
		closeIdx := idx.nextGt[i]
		if closeIdx < 0 {
			return "", "", false, 0, false
		}
		url = text[i+1 : closeIdx]
		i = closeIdx + 1
	} else {
		// start-1 is the opening '(' of `](`.
		if i == start {
			if rp := idx.parenClose[start-1]; rp >= 0 {
				var parts strings.Builder
				for p := i; p < rp; {
					if text[p] == '\\' && p+1 < rp && mdIsASCIIPunct(text[p+1]) {
						parts.WriteByte(text[p+1])
						p += 2
					} else {
						parts.WriteByte(text[p])
						p++
					}
				}
				return parts.String(), "", false, rp + 1, true
			}
		} else {
			wsLim := idx.nextWS[i]
			pdepth := 0
			for p := i; p < wsLim; {
				ch := text[p]
				if ch == '\\' && p+1 < wsLim && mdIsASCIIPunct(text[p+1]) {
					p += 2
				} else if ch == '(' {
					pdepth++
					p++
				} else if ch == ')' {
					if pdepth == 0 {
						var parts strings.Builder
						for q := i; q < p; {
							if text[q] == '\\' && q+1 < p && mdIsASCIIPunct(text[q+1]) {
								parts.WriteByte(text[q+1])
								q += 2
							} else {
								parts.WriteByte(text[q])
								q++
							}
						}
						return parts.String(), "", false, p + 1, true
					}
					pdepth--
					p++
				} else {
					p++
				}
			}
		}
		ws := idx.nextWS[i]
		if ws >= n {
			return "", "", false, 0, false
		}
		// Check trailing whitespace/title/`)` BEFORE allocating URL builder.
		j := idx.nextNonWS[ws]
		if j < n && (text[j] == '"' || text[j] == '\'') {
			q := text[j]
			tClose := -1
			if q == '"' {
				tClose = idx.nextDq[j+1]
			} else {
				tClose = idx.nextSq[j+1]
			}
			if tClose >= 0 {
				afterTitle := idx.nextNonWS[tClose+1]
				if afterTitle >= n || text[afterTitle] != ')' {
					return "", "", false, 0, false
				}
				title = text[j+1 : tClose]
				hasTitle = true
				next = afterTitle + 1
			} else {
				if j >= n || text[j] != ')' {
					return "", "", false, 0, false
				}
				next = j + 1
			}
		} else {
			if j >= n || text[j] != ')' {
				return "", "", false, 0, false
			}
			next = j + 1
		}
		var parts strings.Builder
		for p := i; p < ws; {
			if text[p] == '\\' && p+1 < ws && mdIsASCIIPunct(text[p+1]) {
				parts.WriteByte(text[p+1])
				p += 2
			} else {
				parts.WriteByte(text[p])
				p++
			}
		}
		return parts.String(), title, hasTitle, next, true
	}

	j := idx.nextNonWS[i]
	if j < n && (text[j] == '"' || text[j] == '\'') {
		q := text[j]
		tClose := -1
		if q == '"' {
			tClose = idx.nextDq[j+1]
		} else {
			tClose = idx.nextSq[j+1]
		}
		if tClose >= 0 {
			title = text[j+1 : tClose]
			hasTitle = true
			i = idx.nextNonWS[tClose+1]
		} else {
			i = j
		}
	} else {
		i = j
	}
	if i < n && text[i] == ')' {
		return url, title, hasTitle, i + 1, true
	}
	return "", "", false, 0, false
}

func renderInlines(nodes []inline) string {
	type frame struct {
		node    inline
		closing string
	}
	stack := make([]frame, 0, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		stack = append(stack, frame{node: nodes[i]})
	}
	var sb strings.Builder
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if f.closing != "" {
			sb.WriteString(f.closing)
			continue
		}
		switch f.node.kind {
		case "text":
			sb.WriteString(mdEscape(f.node.text))
		case "raw":
			sb.WriteString(f.node.text)
		case "emph", "strong", "strike":
			openTag, closeTag := "<em>", "</em>"
			if f.node.kind == "strong" {
				openTag, closeTag = "<strong>", "</strong>"
			} else if f.node.kind == "strike" {
				openTag, closeTag = "<del>", "</del>"
			}
			sb.WriteString(openTag)
			stack = append(stack, frame{closing: closeTag})
			for i := len(f.node.kids) - 1; i >= 0; i-- {
				stack = append(stack, frame{node: f.node.kids[i]})
			}
		case "soft":
			sb.WriteString("\n")
		case "hard":
			sb.WriteString("<br />\n")
		}
	}
	return sb.String()
}

func plainText(nodes []inline) string {
	stack := make([]inline, 0, len(nodes))
	for i := len(nodes) - 1; i >= 0; i-- {
		stack = append(stack, nodes[i])
	}
	var sb strings.Builder
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch node.kind {
		case "text":
			sb.WriteString(node.text)
		case "emph", "strong", "strike":
			for i := len(node.kids) - 1; i >= 0; i-- {
				stack = append(stack, node.kids[i])
			}
		case "soft", "hard":
			sb.WriteByte(' ')
		}
	}
	return sb.String()
}

func scanBareAutolink(policy EgressPolicy, text string, i int) (inline, int, bool) {
	n := len(text)
	starts := func(p string) bool { return strings.HasPrefix(text[i:], p) }
	if !starts("https://") && !starts("http://") && !starts("www.") {
		return inline{}, 0, false
	}
	j := i
	for j < n && !mdIsWS(text[j]) && text[j] != '<' {
		j++
	}
	for j > i && strings.IndexByte(`.,;:!?)"'`, text[j-1]) >= 0 {
		j--
	}
	if j <= i+4 {
		return inline{}, 0, false
	}
	raw := text[i:j]
	href := raw
	if strings.HasPrefix(raw, "www.") {
		href = "http://" + raw
	}
	safe, markers := markdownDestination(policy, EgressHyperlink, href)
	return inline{kind: "raw",
		text: `<a href="` + mdEscape(safe) + `"` + egressAttrs(markers) + ">" + mdEscape(raw) + "</a>"}, j, true
}

// ── Tokenizer + emphasis resolution ─────────────────────────────────────────

type mdToken struct {
	isDelim  bool
	node     inline
	ch       byte
	count    int
	canOpen  bool
	canClose bool
	active   bool
}

func nodeToken(node inline) *mdToken { return &mdToken{node: node} }

// Citation is one figure a text cites, its label already a string (Phase 2591,
// WIRE_FORMAT.md §3.6.32).
type Citation struct {
	Name      string
	Reference string
	Label     string
}

// citedSpan is the span a cited figure draws, in the line of text. The reference
// stylesheet hides the label visually, so it reaches a screen reader without
// being printed in the sentence.
func citedSpan(citation Citation, titleAttr, inner string) string {
	label := ""
	if citation.Label != "" {
		label = `<span class="fuaran-cited-label">` + mdEscape(citation.Label) + ` </span>`
	}
	return `<span class="fuaran-cited" data-fact="` + mdEscape(citation.Reference) + `"` + titleAttr + ">" + label + inner + "</span>"
}

func tokenize(refs map[string]refDef, policy EgressPolicy, citations []Citation, text string) []*mdToken {
	return tokenizeDepth(refs, policy, citations, text, 0)
}

func tokenizeDepth(refs map[string]refDef, policy EgressPolicy, citations []Citation, text string, depth int) []*mdToken {
	idx := buildInlineIndex(text)
	maxRefLen := 0
	for k := range refs {
		if len(k) > maxRefLen {
			maxRefLen = len(k)
		}
	}
	var toks []*mdToken
	n := len(text)
	i := 0
	var pending strings.Builder

	flush := func() {
		if pending.Len() > 0 {
			toks = append(toks, nodeToken(inline{kind: "text", text: pending.String()}))
			pending.Reset()
		}
	}
	prevChar := func() byte {
		if i == 0 {
			return ' '
		}
		return text[i-1]
	}
	makeImage := func(labelText, url, title string, hasTitle bool) {
		flush()
		alt := plainText(parseInlinesDepth(refs, policy, citations, labelText, depth+1))
		safe, markers := markdownDestination(policy, EgressMedia, url)
		titleAttr := ""
		if hasTitle {
			titleAttr = ` title="` + mdEscape(title) + `"`
		}
		toks = append(toks, nodeToken(inline{kind: "raw",
			text: `<img src="` + mdEscape(safe) + `" alt="` + mdEscape(alt) + `"` + titleAttr + egressAttrs(markers) + " />"}))
	}
	makeLink := func(labelText, url, title string, hasTitle bool) {
		flush()
		inner := renderInlines(parseInlinesDepth(refs, policy, citations, labelText, depth+1))
		titleAttr := ""
		if hasTitle {
			titleAttr = ` title="` + mdEscape(title) + `"`
		}
		for i := range citations {
			if "cite:"+citations[i].Name == url {
				toks = append(toks, nodeToken(inline{kind: "raw", text: citedSpan(citations[i], titleAttr, inner)}))
				return
			}
		}
		safe, markers := markdownDestination(policy, EgressHyperlink, url)
		toks = append(toks, nodeToken(inline{kind: "raw",
			text: `<a href="` + mdEscape(safe) + `"` + titleAttr + egressAttrs(markers) + ">" + inner + "</a>"}))
	}

	for i < n {
		c := text[i]
		switch {
		case c == '\\' && i+1 < n && text[i+1] == '\n':
			flush()
			toks = append(toks, nodeToken(inline{kind: "hard"}))
			i += 2
		case c == '\\' && i+1 < n && mdIsASCIIPunct(text[i+1]):
			pending.WriteByte(text[i+1])
			i += 2
		case c == '`':
			if node, next, ok := idx.scanCodeSpan(i); ok {
				flush()
				toks = append(toks, nodeToken(node))
				i = next
			} else {
				pending.WriteByte(c)
				i++
			}
		case c == '&':
			if chars, next, ok := tryDecodeEntity(text, i); ok {
				pending.WriteString(chars)
				i = next
			} else {
				pending.WriteByte(c)
				i++
			}
		case c == '<' && depth < wire.MaxMarkdownDepth:
			if node, next, ok := idx.scanAutolink(policy, i); ok {
				flush()
				toks = append(toks, nodeToken(node))
				i = next
			} else {
				pending.WriteByte(c)
				i++
			}
		case c == '!' && i+1 < n && text[i+1] == '[' && depth < wire.MaxMarkdownDepth:
			closeIdx := idx.bracketClose[i+1]
			if closeIdx == -1 {
				pending.WriteByte(c)
				i++
				break
			}
			labelText := text[i+2 : closeIdx]
			if closeIdx+1 < n && text[closeIdx+1] == '(' {
				if url, title, hasTitle, next, ok := idx.scanInlineDestination(closeIdx + 2); ok {
					makeImage(labelText, url, title, hasTitle)
					i = next
				} else {
					pending.WriteByte(c)
					i++
				}
				break
			}
			refLo, refHi, consumedTo := i+2, closeIdx, closeIdx+1
			if closeIdx+1 < n && text[closeIdx+1] == '[' {
				if r2 := idx.bracketClose[closeIdx+1]; r2 > 0 {
					if idx.nextNonWS[closeIdx+2] < r2 {
						refLo, refHi = closeIdx+2, r2
					}
					consumedTo = r2 + 1
				}
			}
			if found, ok := lookupRefIdx(refs, maxRefLen, idx, refLo, refHi); ok {
				makeImage(labelText, found.url, found.title, found.hasTitle)
				i = consumedTo
			} else {
				pending.WriteByte(c)
				i++
			}
		case c == '[' && depth < wire.MaxMarkdownDepth:
			closeIdx := idx.bracketClose[i]
			if closeIdx == -1 {
				pending.WriteByte(c)
				i++
				break
			}
			labelText := text[i+1 : closeIdx]
			if closeIdx+1 < n && text[closeIdx+1] == '(' {
				if url, title, hasTitle, next, ok := idx.scanInlineDestination(closeIdx + 2); ok {
					makeLink(labelText, url, title, hasTitle)
					i = next
				} else {
					pending.WriteByte(c)
					i++
				}
				break
			}
			refLo, refHi, consumedTo := i+1, closeIdx, closeIdx+1
			if closeIdx+1 < n && text[closeIdx+1] == '[' {
				if r2 := idx.bracketClose[closeIdx+1]; r2 > 0 {
					if idx.nextNonWS[closeIdx+2] < r2 {
						refLo, refHi = closeIdx+2, r2
					}
					consumedTo = r2 + 1
				}
			}
			if found, ok := lookupRefIdx(refs, maxRefLen, idx, refLo, refHi); ok {
				makeLink(labelText, found.url, found.title, found.hasTitle)
				i = consumedTo
			} else {
				pending.WriteByte(c)
				i++
			}
		case c == '*' || c == '_' || c == '~':
			j := i
			for j < n && text[j] == c {
				j++
			}
			runLen := j - i
			before := prevChar()
			after := byte(' ')
			if j < n {
				after = text[j]
			}
			beforeWS := mdIsWS(before)
			afterWS := mdIsWS(after)
			beforePunct := mdIsASCIIPunct(before)
			afterPunct := mdIsASCIIPunct(after)
			leftFlank := !afterWS && (!afterPunct || beforeWS || beforePunct)
			rightFlank := !beforeWS && (!beforePunct || afterWS || afterPunct)
			var canOpen, canClose bool
			if c == '_' {
				canOpen = leftFlank && (!rightFlank || beforePunct)
				canClose = rightFlank && (!leftFlank || afterPunct)
			} else {
				canOpen = leftFlank
				canClose = rightFlank
			}
			flush()
			if c == '~' && runLen != 2 {
				toks = append(toks, nodeToken(inline{kind: "text", text: strings.Repeat(string(c), runLen)}))
			} else {
				toks = append(toks, &mdToken{
					isDelim: true, ch: c, count: runLen,
					canOpen: canOpen, canClose: canClose, active: true,
				})
			}
			i = j
		case c == '\n':
			s := pending.String()
			trimmedEnd := strings.TrimRight(s, " ")
			hard := len(s)-len(trimmedEnd) >= 2
			pending.Reset()
			pending.WriteString(trimmedEnd)
			flush()
			if hard {
				toks = append(toks, nodeToken(inline{kind: "hard"}))
			} else {
				toks = append(toks, nodeToken(inline{kind: "soft"}))
			}
			i++
		case (c == 'h' || c == 'w') && depth < wire.MaxMarkdownDepth && (i == 0 || mdIsWS(prevChar()) || strings.IndexByte("(*_~", prevChar()) >= 0):
			if node, next, ok := scanBareAutolink(policy, text, i); ok {
				flush()
				toks = append(toks, nodeToken(node))
				i = next
			} else {
				pending.WriteByte(c)
				i++
			}
		default:
			pending.WriteByte(c)
			i++
		}
	}
	flush()
	return toks
}

func delimBucket(ch byte, canOpen bool, count int) int {
	ci := 0
	if ch == '_' {
		ci = 1
	} else if ch == '~' {
		ci = 2
	}
	oi := 0
	if canOpen {
		oi = 1
	}
	return (ci*2+oi)*3 + (count % 3)
}

func processEmphasis(toks []*mdToken) []inline {
	m := len(toks)
	if m == 0 {
		return nil
	}
	// Work nodes sit in toks; extra nodes for wrapped/leftover fragments append at the tail.
	nodes := make([]*mdToken, m, m+m/2)
	copy(nodes, toks)
	allPrev := make([]int, m, m+m/2)
	allNext := make([]int, m, m+m/2)
	dPrev := make([]int, m)
	dNext := make([]int, m)
	delimAlive := make([]bool, m)
	allHead := 0
	dHead := -1
	dTail := -1

	for i := range m {
		allPrev[i] = i - 1
		if i+1 < m {
			allNext[i] = i + 1
		} else {
			allNext[i] = -1
		}
		dPrev[i] = -1
		dNext[i] = -1
		t := nodes[i]
		if t.isDelim && t.active && t.count > 0 {
			delimAlive[i] = true
			if dHead < 0 {
				dHead = i
			} else {
				dNext[dTail] = i
				dPrev[i] = dTail
			}
			dTail = i
		}
	}

	var openersBottom [18]int
	for i := range openersBottom {
		openersBottom[i] = -1
	}

	unlinkDelim := func(k int) {
		delimAlive[k] = false
		p, nx := dPrev[k], dNext[k]
		if p >= 0 {
			dNext[p] = nx
		} else if dHead == k {
			dHead = nx
		}
		if nx >= 0 {
			dPrev[nx] = p
		} else if dTail == k {
			dTail = p
		}
		dPrev[k] = -1
		dNext[k] = -1
	}

	closerIdx := dHead
	for closerIdx >= 0 {
		closer := nodes[closerIdx]
		if !closer.canClose || !closer.active || closer.count <= 0 {
			closerIdx = dNext[closerIdx]
			continue
		}
		bucket := delimBucket(closer.ch, closer.canOpen, closer.count)
		bottom := openersBottom[bucket]
		found := -1
		for openerIdx := dPrev[closerIdx]; openerIdx >= 0 && openerIdx != bottom; openerIdx = dPrev[openerIdx] {
			o := nodes[openerIdx]
			if o.ch != closer.ch || !o.canOpen || !o.active || o.count <= 0 {
				continue
			}
			sumOK := true
			if (o.canClose || closer.canOpen) && closer.ch != '~' {
				sumOK = (o.count+closer.count)%3 != 0 || (o.count%3 == 0 && closer.count%3 == 0)
			}
			if sumOK {
				found = openerIdx
				break
			}
		}
		if found < 0 {
			openersBottom[bucket] = dPrev[closerIdx]
			nextC := dNext[closerIdx]
			if !closer.canOpen {
				closer.active = false
				nodes[closerIdx] = nodeToken(inline{kind: "text", text: strings.Repeat(string(closer.ch), closer.count)})
				unlinkDelim(closerIdx)
			}
			closerIdx = nextC
			continue
		}

		opener := nodes[found]
		useCount := 1
		if closer.ch == '~' || (opener.count >= 2 && closer.count >= 2) {
			useCount = 2
		}
		var inner []inline
		for k := allNext[found]; k >= 0 && k != closerIdx; k = allNext[k] {
			tk := nodes[k]
			if !tk.isDelim {
				inner = append(inner, tk.node)
			} else if tk.count > 0 {
				inner = append(inner, inline{kind: "text", text: strings.Repeat(string(tk.ch), tk.count)})
			}
		}
		var wrapped inline
		switch {
		case closer.ch == '~':
			wrapped = inline{kind: "strike", kids: inner}
		case useCount == 2:
			wrapped = inline{kind: "strong", kids: inner}
		default:
			wrapped = inline{kind: "emph", kids: inner}
		}
		opener.count -= useCount
		closer.count -= useCount

		// Splice Delim list from `found` through `closerIdx`.
		nextDelimAfter := dNext[closerIdx]
		fallbackBottom := dPrev[found]
		for dk := found; dk >= 0; {
			nx := dNext[dk]
			if delimAlive[dk] {
				unlinkDelim(dk)
			}
			if dk == closerIdx {
				break
			}
			dk = nx
		}
		for b := range openersBottom {
			if openersBottom[b] >= 0 && !delimAlive[openersBottom[b]] {
				openersBottom[b] = fallbackBottom
			}
		}

		// Splice all-nodes list between allPrev[found] and allNext[closerIdx].
		before := allPrev[found]
		after := allNext[closerIdx]
		appendAll := func(prevID int, tok *mdToken) int {
			id := len(nodes)
			nodes = append(nodes, tok)
			allPrev = append(allPrev, prevID)
			allNext = append(allNext, -1)
			if prevID >= 0 {
				allNext[prevID] = id
			} else {
				allHead = id
			}
			return id
		}
		curPrev := before
		if opener.count > 0 {
			curPrev = appendAll(curPrev, nodeToken(inline{kind: "text", text: strings.Repeat(string(opener.ch), opener.count)}))
		}
		curPrev = appendAll(curPrev, nodeToken(wrapped))
		if closer.count > 0 {
			curPrev = appendAll(curPrev, nodeToken(inline{kind: "text", text: strings.Repeat(string(closer.ch), closer.count)}))
		}
		allNext[curPrev] = after
		if after >= 0 {
			allPrev[after] = curPrev
		}
		closerIdx = nextDelimAfter
	}

	var result []inline
	for k := allHead; k >= 0; k = allNext[k] {
		t := nodes[k]
		if !t.isDelim {
			result = append(result, t.node)
		} else if t.count > 0 {
			result = append(result, inline{kind: "text", text: strings.Repeat(string(t.ch), t.count)})
		}
	}
	return result
}

func parseInlines(refs map[string]refDef, policy EgressPolicy, citations []Citation, text string) []inline {
	return parseInlinesDepth(refs, policy, citations, text, 0)
}

func parseInlinesDepth(refs map[string]refDef, policy EgressPolicy, citations []Citation, text string, depth int) []inline {
	return processEmphasis(tokenizeDepth(refs, policy, citations, text, depth))
}

func renderInlineText(refs map[string]refDef, policy EgressPolicy, citations []Citation, text string) string {
	return renderInlines(parseInlines(refs, policy, citations, text))
}

// ── Block parsing ───────────────────────────────────────────────────────────

func leadingIndent(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			n++
		case '\t':
			n += 4 - (n % 4)
		default:
			return n
		}
	}
	return n
}

func isBlankLine(s string) bool {
	return strings.TrimSpace(s) == ""
}

func isThematicBreak(line string) bool {
	t := strings.TrimSpace(line)
	t = strings.ReplaceAll(t, " ", "")
	t = strings.ReplaceAll(t, "\t", "")
	if len(t) < 3 {
		return false
	}
	return allBytes(t, '-') || allBytes(t, '*') || allBytes(t, '_')
}

func allBytes(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != c {
			return false
		}
	}
	return true
}

func tryATXHeading(line string) (int, string, bool) {
	if leadingIndent(line) >= 4 {
		return 0, "", false
	}
	t := strings.TrimLeft(line, " ")
	lvl := 0
	for lvl < len(t) && lvl < 7 && t[lvl] == '#' {
		lvl++
	}
	if lvl == 0 || lvl > 6 {
		return 0, "", false
	}
	if lvl < len(t) && t[lvl] != ' ' && t[lvl] != '\t' {
		return 0, "", false
	}
	body := strings.TrimSpace(t[lvl:])
	stripped := strings.TrimRight(strings.TrimRight(body, "#"), " \t")
	final := stripped
	if body != "" && allBytes(body, '#') {
		final = ""
	}
	return lvl, final, true
}

func parseAlignRow(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "-") {
		return nil, false
	}
	body := strings.Trim(trimmed, "|")
	cells := strings.Split(body, "|")
	aligns := make([]string, 0, len(cells))
	for _, raw := range cells {
		core := strings.TrimSpace(raw)
		if core == "" {
			return nil, false
		}
		left := strings.HasPrefix(core, ":")
		right := strings.HasSuffix(core, ":")
		dashes := strings.Trim(core, ":")
		if dashes == "" || !allBytes(dashes, '-') {
			return nil, false
		}
		switch {
		case left && right:
			aligns = append(aligns, "center")
		case left:
			aligns = append(aligns, "left")
		case right:
			aligns = append(aligns, "right")
		default:
			aligns = append(aligns, "none")
		}
	}
	return aligns, true
}

func splitTableRow(line string) []string {
	t := strings.TrimSpace(line)
	body := t
	if strings.HasPrefix(body, "|") {
		body = body[1:]
	}
	if strings.HasSuffix(body, "|") && !strings.HasSuffix(body, `\|`) {
		body = body[:len(body)-1]
	}
	var cells []string
	var buf strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '\\' && i+1 < len(body) && body[i+1] == '|':
			buf.WriteByte('|')
			i++
		case c == '|':
			cells = append(cells, strings.TrimSpace(buf.String()))
			buf.Reset()
		default:
			buf.WriteByte(c)
		}
	}
	cells = append(cells, strings.TrimSpace(buf.String()))
	return cells
}

func indexOfAny(s, chars string) int {
	return strings.IndexAny(s, chars)
}

func extractRefDefs(lines []string) (map[string]refDef, []string) {
	refs := make(map[string]refDef)
	var kept []string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		handled := false
		if strings.HasPrefix(t, "[") && leadingIndent(line) < 4 {
			closeIdx := strings.IndexByte(t, ']')
			if closeIdx > 1 && closeIdx+1 < len(t) && t[closeIdx+1] == ':' {
				label := t[1:closeIdx]
				rest := strings.TrimSpace(t[closeIdx+2:])
				if rest != "" && !strings.Contains(label, "]") {
					spaceIdx := indexOfAny(rest, " \t")
					url, titlePart := rest, ""
					if spaceIdx >= 0 {
						url = rest[:spaceIdx]
						titlePart = strings.TrimSpace(rest[spaceIdx:])
					}
					urlClean := url
					if strings.HasPrefix(url, "<") && strings.HasSuffix(url, ">") {
						urlClean = url[1 : len(url)-1]
					}
					def := refDef{url: urlClean}
					if len(titlePart) >= 2 && (titlePart[0] == '"' || titlePart[0] == '\'') {
						q := titlePart[0]
						if tc := strings.IndexByte(titlePart[1:], q); tc >= 0 {
							def.title = titlePart[1 : 1+tc]
							def.hasTitle = true
						}
					}
					refs[normLabel(label)] = def
					handled = true
				}
			}
		}
		if !handled {
			kept = append(kept, line)
		}
	}
	return refs, kept
}

func isListMarker(s string) bool {
	if s == "" {
		return false
	}
	if (s[0] == '-' || s[0] == '*' || s[0] == '+') && len(s) >= 2 && (s[1] == ' ' || s[1] == '\t') {
		return true
	}
	k := 0
	for k < len(s) && k < 9 && mdIsDigit(s[k]) {
		k++
	}
	return k > 0 && k+1 < len(s) && (s[k] == '.' || s[k] == ')') && (s[k+1] == ' ' || s[k+1] == '\t')
}

type listItem struct {
	task   int // -1 = plain item; 0 = unchecked task; 1 = checked task
	blocks []mdBlock
}

type mdBlock struct {
	kind    string // "heading" "paragraph" "hr" "fenced" "indented" "blockquote" "bullet" "ordered" "table"
	level   int    // heading level / ordered-list start
	text    string // heading/paragraph text, fenced/indented content
	lang    string
	blocks  []mdBlock // blockquote body
	tight   bool
	items   []listItem
	headers []string
	aligns  []string
	rows    [][]string
}

func splitWSFirst(s string) string {
	if idx := indexOfAny(s, " \t"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func parseBlocks(lines []string) []mdBlock {
	return parseBlocksDepth(lines, 0)
}

func parseBlocksDepth(lines []string, depth int) []mdBlock {
	var blocks []mdBlock
	n := len(lines)
	i := 0
	for i < n {
		line := lines[i]
		if isBlankLine(line) {
			i++
			continue
		}
		if _, _, atxOK := tryATXHeading(line); isThematicBreak(line) && !atxOK {
			blocks = append(blocks, mdBlock{kind: "hr"})
			i++
			continue
		}
		if lvl, text, ok := tryATXHeading(line); ok {
			blocks = append(blocks, mdBlock{kind: "heading", level: lvl, text: text})
			i++
			continue
		}
		indent := leadingIndent(line)
		trimmedStart := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasPrefix(trimmedStart, "```") || strings.HasPrefix(trimmedStart, "~~~"):
			fence := "```"
			if strings.HasPrefix(trimmedStart, "~~~") {
				fence = "~~~"
			}
			info := strings.TrimSpace(trimmedStart[3:])
			lang := ""
			if info != "" {
				lang = splitWSFirst(info)
			}
			var content []string
			j := i + 1
			closed := false
			for j < n && !closed {
				ln := lines[j]
				if strings.HasPrefix(strings.TrimLeft(ln, " \t"), fence) &&
					strings.TrimRight(strings.TrimSpace(ln), string(fence[0])) == "" {
					closed = true
				} else {
					content = append(content, ln)
				}
				j++
			}
			blocks = append(blocks, mdBlock{kind: "fenced", lang: lang, text: strings.Join(content, "\n")})
			i = j
		case indent >= 4:
			var content []string
			j := i
			for j < n && (leadingIndent(lines[j]) >= 4 || isBlankLine(lines[j])) {
				ln := lines[j]
				if isBlankLine(ln) {
					content = append(content, "")
				} else {
					content = append(content, ln[min(4, len(ln)):])
				}
				j++
			}
			for len(content) > 0 && content[len(content)-1] == "" {
				content = content[:len(content)-1]
			}
			blocks = append(blocks, mdBlock{kind: "indented", text: strings.Join(content, "\n")})
			i = j
		case strings.HasPrefix(trimmedStart, ">"):
			var inner []string
			j := i
			for j < n && strings.HasPrefix(strings.TrimLeft(lines[j], " \t"), ">") {
				ln := strings.TrimLeft(lines[j], " \t")[1:]
				ln = strings.TrimPrefix(ln, " ")
				inner = append(inner, ln)
				j++
			}
			if depth >= wire.MaxMarkdownDepth {
				text := strings.TrimSpace(strings.Join(inner, "\n"))
				if text != "" {
					blocks = append(blocks, mdBlock{kind: "paragraph", text: text})
				}
			} else {
				blocks = append(blocks, mdBlock{kind: "blockquote", blocks: parseBlocksDepth(inner, depth+1)})
			}
			i = j
		case tableAhead(lines, i):
			headers := splitTableRow(line)
			aligns, _ := parseAlignRow(lines[i+1])
			var rows [][]string
			j := i + 2
			for j < n && !isBlankLine(lines[j]) && strings.Contains(lines[j], "|") {
				rows = append(rows, splitTableRow(lines[j]))
				j++
			}
			blocks = append(blocks, mdBlock{kind: "table", headers: headers, aligns: aligns, rows: rows})
			i = j
		case isListMarker(trimmedStart):
			if depth >= wire.MaxMarkdownDepth {
				blocks = append(blocks, mdBlock{kind: "paragraph", text: strings.TrimSpace(trimmedStart)})
				i++
			} else {
				listBlock, next := parseListDepth(lines, i, depth+1)
				blocks = append(blocks, listBlock)
				i = next
			}
		default:
			var para []string
			j := i
			stop := false
			setext := 0
			for j < n && !stop {
				ln := lines[j]
				trimmed := strings.TrimSpace(ln)
				_, _, lnATX := tryATXHeading(ln)
				switch {
				case isBlankLine(ln):
					stop = true
				case j > i && leadingIndent(ln) < 4 && trimmed != "" &&
					(allBytes(trimmed, '=') || allBytes(trimmed, '-')):
					if trimmed[0] == '=' {
						setext = 1
					} else {
						setext = 2
					}
					stop = true
					j++
				case j > i && (isThematicBreak(ln) || lnATX ||
					strings.HasPrefix(strings.TrimLeft(ln, " "), ">") ||
					isListMarker(strings.TrimLeft(ln, " \t"))):
					stop = true
				default:
					para = append(para, strings.TrimLeft(ln, " \t"))
					j++
				}
			}
			text := strings.TrimRight(strings.Join(para, "\n"), " \t\n")
			if setext > 0 && text != "" {
				blocks = append(blocks, mdBlock{kind: "heading", level: setext, text: text})
			} else if text != "" {
				blocks = append(blocks, mdBlock{kind: "paragraph", text: text})
			}
			i = j
		}
	}
	return blocks
}

func tableAhead(lines []string, i int) bool {
	if !strings.Contains(lines[i], "|") || i+1 >= len(lines) {
		return false
	}
	aligns, ok := parseAlignRow(lines[i+1])
	return ok && len(aligns) == len(splitTableRow(lines[i]))
}

func parseList(lines []string, start int) (mdBlock, int) {
	return parseListDepth(lines, start, 1)
}

func parseListDepth(lines []string, start int, depth int) (mdBlock, int) {
	n := len(lines)
	first := strings.TrimLeft(lines[start], " \t")
	ordered := mdIsDigit(first[0])
	startNum := 1
	if ordered {
		k := 0
		for k < len(first) && mdIsDigit(first[k]) {
			k++
		}
		if v, err := strconv.Atoi(first[:k]); err == nil {
			startNum = v
		}
	}
	markerWidth := func(s string) int {
		if !ordered {
			return 2
		}
		k := 0
		for k < len(s) && mdIsDigit(s[k]) {
			k++
		}
		return k + 2
	}

	var items []listItem
	i := start
	tight := true
	sawBlankBetween := false
	for go_ := true; go_ && i < n; {
		raw := lines[i]
		trimmed := strings.TrimLeft(raw, " \t")
		baseIndent := leadingIndent(raw)
		switch {
		case isBlankLine(raw):
			sawBlankBetween = true
			i++
		case isListMarker(trimmed) && (ordered == mdIsDigit(trimmed[0])) && baseIndent < 4:
			if sawBlankBetween && len(items) > 0 {
				tight = false
			}
			sawBlankBetween = false
			mw := markerWidth(trimmed)
			contentOffset := baseIndent + mw
			afterMarker := ""
			if len(trimmed) > mw {
				afterMarker = trimmed[mw:]
			}
			task := -1
			firstContent := afterMarker
			switch {
			case strings.HasPrefix(afterMarker, "[ ]"):
				task = 0
				firstContent = strings.TrimLeft(afterMarker[3:], " ")
			case strings.HasPrefix(afterMarker, "[x]") || strings.HasPrefix(afterMarker, "[X]"):
				task = 1
				firstContent = strings.TrimLeft(afterMarker[3:], " ")
			}
			itemLines := []string{firstContent}
			i++
			for inItem := true; inItem && i < n; {
				ln := lines[i]
				switch {
				case isBlankLine(ln):
					itemLines = append(itemLines, "")
					i++
				case leadingIndent(ln) >= contentOffset:
					itemLines = append(itemLines, ln[min(contentOffset, len(ln)):])
					i++
				case isListMarker(strings.TrimLeft(ln, " \t")) && leadingIndent(ln) < 4:
					inItem = false
				case leadingIndent(ln) > 0 && !isListMarker(strings.TrimLeft(ln, " \t")):
					itemLines = append(itemLines, strings.TrimSpace(ln))
					i++
				default:
					inItem = false
				}
			}
			for len(itemLines) > 0 && itemLines[len(itemLines)-1] == "" {
				itemLines = itemLines[:len(itemLines)-1]
				sawBlankBetween = true
			}
			for _, ln := range itemLines {
				if ln == "" {
					tight = false
					break
				}
			}
			items = append(items, listItem{task: task, blocks: parseBlocksDepth(itemLines, depth)})
		default:
			go_ = false
		}
	}

	if ordered {
		return mdBlock{kind: "ordered", level: startNum, tight: tight, items: items}, i
	}
	return mdBlock{kind: "bullet", tight: tight, items: items}, i
}

// ── Block rendering ─────────────────────────────────────────────────────────

func alignAttr(a string) string {
	switch a {
	case "left":
		return ` align="left"`
	case "center":
		return ` align="center"`
	case "right":
		return ` align="right"`
	}
	return ""
}

func renderBlocks(refs map[string]refDef, policy EgressPolicy, citations []Citation, blocks []mdBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		sb.WriteString(renderBlock(refs, policy, citations, b))
	}
	return sb.String()
}

func renderBlock(refs map[string]refDef, policy EgressPolicy, citations []Citation, b mdBlock) string {
	switch b.kind {
	case "hr":
		return "<hr />\n"
	case "heading":
		lvl := strconv.Itoa(b.level)
		return "<h" + lvl + ">" + renderInlineText(refs, policy, citations, b.text) + "</h" + lvl + ">\n"
	case "paragraph":
		return "<p>" + renderInlineText(refs, policy, citations, b.text) + "</p>\n"
	case "fenced":
		cls := ""
		if b.lang != "" {
			cls = ` class="language-` + mdEscape(b.lang) + `"`
		}
		return "<pre><code" + cls + ">" + mdEscape(b.text) + "\n</code></pre>\n"
	case "indented":
		return "<pre><code>" + mdEscape(b.text) + "\n</code></pre>\n"
	case "blockquote":
		return "<blockquote>\n" + renderBlocks(refs, policy, citations, b.blocks) + "</blockquote>\n"
	case "table":
		var sb strings.Builder
		sb.WriteString(`<table class="fuaran-table"><thead><tr>`)
		for idx, h := range b.headers {
			a := "none"
			if idx < len(b.aligns) {
				a = b.aligns[idx]
			}
			sb.WriteString(`<th class="fuaran-table-header"` + alignAttr(a) + ">" + renderInlineText(refs, policy, citations, h) + "</th>")
		}
		sb.WriteString("</tr></thead><tbody>")
		for _, row := range b.rows {
			sb.WriteString(`<tr class="fuaran-table-row">`)
			for idx := range b.headers {
				cell := ""
				if idx < len(row) {
					cell = row[idx]
				}
				a := "none"
				if idx < len(b.aligns) {
					a = b.aligns[idx]
				}
				sb.WriteString(`<td class="fuaran-table-cell"` + alignAttr(a) + ">" + renderInlineText(refs, policy, citations, cell) + "</td>")
			}
			sb.WriteString("</tr>")
		}
		sb.WriteString("</tbody></table>\n")
		return sb.String()
	case "bullet":
		return "<ul>\n" + renderItems(refs, policy, citations, b.tight, b.items) + "</ul>\n"
	case "ordered":
		startAttr := ""
		if b.level != 1 {
			startAttr = ` start="` + strconv.Itoa(b.level) + `"`
		}
		return "<ol" + startAttr + ">\n" + renderItems(refs, policy, citations, b.tight, b.items) + "</ol>\n"
	}
	return ""
}

func renderItems(refs map[string]refDef, policy EgressPolicy, citations []Citation, tight bool, items []listItem) string {
	var sb strings.Builder
	for _, item := range items {
		checkbox := ""
		liClass := ""
		switch item.task {
		case 0:
			checkbox = `<input class="fuaran-task-checkbox" disabled="" type="checkbox" /> `
			liClass = ` class="fuaran-task-item"`
		case 1:
			checkbox = `<input class="fuaran-task-checkbox" checked="" disabled="" type="checkbox" /> `
			liClass = ` class="fuaran-task-item"`
		}
		if tight {
			var inner strings.Builder
			for _, blk := range item.blocks {
				if blk.kind == "paragraph" {
					inner.WriteString(renderInlineText(refs, policy, citations, blk.text))
				} else {
					inner.WriteString("\n" + renderBlock(refs, policy, citations, blk))
				}
			}
			sb.WriteString("<li" + liClass + ">" + checkbox + inner.String() + "</li>\n")
		} else {
			sb.WriteString("<li" + liClass + ">\n" + checkbox + renderBlocks(refs, policy, citations, item.blocks) + "</li>\n")
		}
	}
	return sb.String()
}

// MarkdownToHTMLWithEgress renders GFM markdown source to deterministic,
// cross-host HTML, consulting policy for every link (EgressHyperlink) and image
// (EgressMedia) destination the body names (WIRE_FORMAT.md §14.1). A refused
// destination renders the inert EgressRefusalURL plus a marker naming the class
// and the host — never the path or the query.
func MarkdownToHTMLWithEgress(policy EgressPolicy, source string) string {
	return MarkdownToHTMLCited(policy, nil, source)
}

// MarkdownToHTMLCited is MarkdownToHTMLWithEgress with the figures the text cites
// (WIRE_FORMAT.md §3.6.32): a link whose destination is cite:<a declared name>
// draws a span carrying data-fact, and asks no egress question because it has no
// destination. Anything else is the link it always was.
func MarkdownToHTMLCited(policy EgressPolicy, citations []Citation, source string) string {
	if source == "" {
		return ""
	}
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")
	refs, lines := extractRefDefs(rawLines)
	blocks := parseBlocks(lines)
	return sanitizeMarkdownHTML(renderBlocks(refs, policy, citations, blocks))
}

// MarkdownToHTML renders GFM markdown source to deterministic, cross-host
// HTML (the corpus at wire-format-fixtures/markdown/corpus.json pins the
// bytes). Escapes by construction — no raw-HTML passthrough; URLs via the
// sanitiser — and the result still passes through sanitizeMarkdownHTML as
// defence in depth.
//
// It IS the permissive case of MarkdownToHTMLWithEgress, byte-for-byte. Kept as
// the pure source → html function rather than flipped to the denying default,
// for the same reasons every posture inversion here is reached BY NAME: the
// corpus is a cross-host byte-parity contract, so changing this function's
// answer would rewrite existing fixtures in every host at once — a mass churn
// is exactly where a real divergence hides; it is published surface on an
// Apache-2.0 module, so a caller who wants the pure function should reach it
// deliberately rather than meet a silent behaviour swap; and keeping it named
// makes an unpolicied markdown render greppable, which is the property the
// refusal shape exists to give.
func MarkdownToHTML(source string) string {
	return MarkdownToHTMLWithEgress(PermissiveEgress(), source)
}
