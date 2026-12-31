package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func mustDecode(t *testing.T, canonicalJSON string) wire.Node {
	t.Helper()
	node, err := wire.DecodeNode(canonicalJSON)
	if err != nil {
		t.Fatalf("DecodeNode: %v", err)
	}
	return node
}

func TestHeadingRendersLevelAndClassVocabulary(t *testing.T) {
	node := mustDecode(t, `{"id":"h1","kind":{"$type":"Heading","level":2,"text":"Revenue & Cost","variant":"Standard"}}`)
	html := renderHTML(t, node, BindingSources{})
	for _, want := range []string{
		`<div id="h1" data-fuaran-node-id="h1" class="fuaran-kind-heading fuaran-node fuaran-tone-default fuaran-weight-standard fuaran-emphasis-normal">`,
		`<h2 class="fuaran-heading">Revenue &amp; Cost</h2>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("html missing %q:\n%s", want, html)
		}
	}
}

func TestLinkSanitisesScriptScheme(t *testing.T) {
	node := mustDecode(t, `{"id":"l","kind":{"$type":"Link","download":false,"href":{"$type":"Static","value":"javascript:alert(1)"},"label":"Click"}}`)
	html := renderHTML(t, node, BindingSources{})
	// The scheme floor still refuses it; what changed is the SPELLING of the
	// refusal at a node call site. Before the ambient policy landed this was a
	// bare about:blank, indistinguishable from an authoring mistake; the call
	// site now runs through SanitizeURLForEgress, so the floor's own refusal is
	// recorded like every other one — the inert refusal URL plus an
	// `unsafe-url` marker. The floor's ANSWER is unchanged (SanitizeURL and the
	// sanitization corpus both still say about:blank); only this emission site
	// says it in the fuller spelling. The markdown seam deliberately keeps the
	// bare form — see SanitizeURLForEgress for why the two seams differ.
	if !strings.Contains(html, `href="`+EgressRefusalURL+`"`) {
		t.Errorf("script-scheme href not neutralised:\n%s", html)
	}
	if !strings.Contains(html, `data-fuaran-egress-refused="unsafe-url"`) {
		t.Errorf("script-scheme refusal was not recorded in the document:\n%s", html)
	}
	// A safe REMOTE href is a policy question, not a floor question, so it needs
	// the named opt-out — the ambient default denies it (see the ambient legs in
	// conformance/render_test.go).
	safe := mustDecode(t, `{"id":"l","kind":{"$type":"Link","download":false,"href":{"$type":"Static","value":"https://example.org/x"},"label":"Click"}}`)
	if !strings.Contains(renderHTMLWithEgress(t, safe, BindingSources{}, PermissiveEgress()), `href="https://example.org/x"`) {
		t.Error("https href was not preserved under a permissive policy")
	}
	if !strings.Contains(renderHTML(t, safe, BindingSources{}), `data-fuaran-egress-refused="hyperlink:example.org"`) {
		t.Error("the ambient default did not refuse an undeclared remote href")
	}
}

func TestLinkProtectedEmailEmitsNoPlaintextAddress(t *testing.T) {
	// Phase 812 — the protected emission: wrapper span + protected anchor with
	// every href/label character a decimal entity; no plaintext address or
	// scheme anywhere in the output.
	node := mustDecode(t, `{"id":"plk","kind":{"$type":"Link","download":false,"href":{"$type":"Static","value":"mailto:contact@example.com"},"label":"Email us","protection":"email"}}`)
	// The narrowest widening — a policy that permits non-network destinations
	// and nothing else. Under the ambient default the mailto: is refused before
	// the protected arm is reached (see TestProtectedEmailNeedsANonNetworkPolicy).
	html := renderHTMLWithEgress(t, node, BindingSources{}, allowNonNetworkEgress())
	for _, want := range []string{
		`<span class="fuaran-link-protected-wrap">`,
		`<a class="fuaran-link fuaran-link-protected" href="&#109;&#97;&#105;&#108;&#116;&#111;&#58;`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("html missing %q:\n%s", want, html)
		}
	}
	for _, banned := range []string{"mailto:", "contact@example.com", "@example", "Email us"} {
		if strings.Contains(html, banned) {
			t.Errorf("protected output leaks plaintext %q:\n%s", banned, html)
		}
	}
}

func TestButtonRendersInert(t *testing.T) {
	node := mustDecode(t, `{"id":"b","kind":{"$type":"Button","label":"Go","onClick":{"$type":"Navigate","route":"/x"},"variant":"Primary"}}`)
	html := renderHTML(t, node, BindingSources{})
	if !strings.Contains(html, `<button class="fuaran-button fuaran-button-primary">Go</button>`) {
		t.Errorf("button did not render inert:\n%s", html)
	}
	if strings.Contains(html, "onclick") {
		t.Error("server render must carry no event handlers")
	}
}

func TestModalClosedCarriesHiddenAttribute(t *testing.T) {
	node := mustDecode(t, `{"id":"m","kind":{"$type":"Modal","children":[],"dismissable":true,"open":{"$type":"Static","value":false}}}`)
	html := renderHTML(t, node, BindingSources{})
	if !strings.Contains(html, `<div class="fuaran-modal-overlay" hidden="">`) {
		t.Errorf("closed modal must stay in the DOM behind [hidden]:\n%s", html)
	}
	if !strings.Contains(html, `role="dialog"`) || !strings.Contains(html, `aria-modal="true"`) {
		t.Error("modal ARIA structure missing")
	}
}

// TestUnresolvedBindingPlaceholdersAndSourcesResolve pins the em-dash placeholder
// for a binding that genuinely CANNOT resolve, and the host-source path that
// resolves one that can.
//
// The fixture carries a State with NO defaultValue, and that is the whole point of
// the change fuaran#1064 made here. Until then this test used a State carrying
// `defaultValue: 0` and asserted the em-dash — which pinned the carve-out, not the
// placeholder. Under WIRE_FORMAT §24 a declared default RESOLVES (see
// TestStateDefaultResolvesAtTheRenderFloor below), so a defaulted State is no
// longer an example of "unresolved" and asserting the placeholder on one would be
// asserting the opposite of the rule. Absence of a default is what "unresolved"
// means now, and that is what this pins.
func TestUnresolvedBindingPlaceholdersAndSourcesResolve(t *testing.T) {
	tree := `{"id":"m1","kind":{"$type":"Metric","label":"Users","value":{"$type":"State","key":"users"}}}`
	bare := renderHTML(t, mustDecode(t, tree), BindingSources{})
	if !strings.Contains(bare, `<div class="fuaran-metric-value">—</div>`) {
		t.Errorf("a State with no declared default must placeholder to the em-dash:\n%s", bare)
	}
	resolved := renderHTML(t, mustDecode(t, tree), Sources(map[string]wire.Value{"users": wire.Int(42)}))
	if !strings.Contains(resolved, `<div class="fuaran-metric-value">42</div>`) {
		t.Errorf("host source did not resolve:\n%s", resolved)
	}
}

// TestStateDefaultResolvesAtTheRenderFloor pins WIRE_FORMAT §24 — the operator
// ruling of 2026-08-26 (fuaran#1064), which closed the one place this host rendered
// differently from every other tier.
//
// Three legs, because the rule has three edges and a single assertion would pin the
// easy one:
//
//   - a declared default RESOLVES with no sources at all — the rule itself, and the
//     leg that would have failed before the ruling;
//   - a host source still WINS over the default — hydration re-resolves, it does not
//     lose to authored data, and a naive implementation that checked the default
//     before the sources map would pass leg 1 and silently break every live State;
//   - no default and no source still placeholders — the ruling widened what resolves,
//     it did not abolish the unresolved branch.
func TestStateDefaultResolvesAtTheRenderFloor(t *testing.T) {
	withDefault := `{"id":"m1","kind":{"$type":"Metric","label":"Users","value":{"$type":"State","defaultValue":7,"key":"users"}}}`

	bare := renderHTML(t, mustDecode(t, withDefault), BindingSources{})
	if !strings.Contains(bare, `<div class="fuaran-metric-value">7</div>`) {
		t.Errorf("an unwritten State must resolve to its declared default (WIRE_FORMAT §24):\n%s", bare)
	}

	written := renderHTML(t, mustDecode(t, withDefault), Sources(map[string]wire.Value{"users": wire.Int(42)}))
	if !strings.Contains(written, `<div class="fuaran-metric-value">42</div>`) {
		t.Errorf("a written State must beat its declared default — hydration re-resolves:\n%s", written)
	}

	noDefault := `{"id":"m1","kind":{"$type":"Metric","label":"Users","value":{"$type":"State","key":"users"}}}`
	if html := renderHTML(t, mustDecode(t, noDefault), BindingSources{}); !strings.Contains(html, `<div class="fuaran-metric-value">—</div>`) {
		t.Errorf("a State with neither a default nor a source is still unresolved:\n%s", html)
	}
}

// TestChartRequiresPreLoweredPosture pins the Phase 551 chart-lowering posture
// for the go host: REQUIRE-PRE-LOWERED. A raw Chart at the headless SSR boundary is
// a documented typed passthrough (a marked client-hydration placeholder), never
// lowered in-host to a Drawing and never a silent empty region. If a future change
// makes go lower Chart→Drawing in-host, this test must be revisited deliberately —
// the posture is contract, not accident.
func TestChartRequiresPreLoweredPosture(t *testing.T) {
	node := mustDecode(t, `{"id":"chart-1","kind":{"$type":"Chart","kind":"Line","source":{"$type":"Static","value":"<opaque>"},"stacked":true,"title":{"$type":"Literal","text":"Channel mix"},"xField":"month","yFields":["revenue","cost"]}}`)
	html := renderHTML(t, node, BindingSources{})

	// The passthrough is a MARKED placeholder — the documented typed outcome.
	for _, want := range []string{
		`data-fuaran-ssr-placeholder="Chart"`, // the typed passthrough marker
		`class="fuaran-chart fuaran-chart-ssr-placeholder"`,
		`hydrates client-side`, // the visible, non-empty fallback text
		`Channel mix`,          // the title survives so the region is never blank
	} {
		if !strings.Contains(html, want) {
			t.Errorf("chart passthrough missing %q:\n%s", want, html)
		}
	}

	// NOT lowered in-host: a raw Chart must never emit inline Drawing SVG on this
	// headless host (that is the fuaran-rs lower-in-host posture, not go's).
	for _, forbidden := range []string{
		`<svg`,           // no inline SVG
		`fuaran-drawing`, // no Drawing class vocabulary
	} {
		if strings.Contains(html, forbidden) {
			t.Errorf("require-pre-lowered posture violated — found %q:\n%s", forbidden, html)
		}
	}
}

// TestChartAnnotationsDoNotMoveTheRequirePreLoweredPosture is Phase 1493's leg of
// the Phase 551 posture, against the vocabulary that most invites a host to break
// it. §4l's annotations are the first chart members whose lowering is stated as a
// DRAW ORDER — bands behind the grid, lines in front of the series, labels last —
// so a host tempted to lower in-host has, for the first time, a spec paragraph
// that reads like an instruction to draw. This test says the posture is unmoved:
// a raw `Chart` carrying annotations is the same typed passthrough it always was.
//
// Two halves, and the second is what makes the first mean something. A raw Chart
// must refuse (no inline `fuaran-drawing` SVG, no silent drop of the region), AND
// a PRE-LOWERED `Drawing` carrying the annotation marks must render — otherwise a
// host that simply could not draw annotations at all would pass the first half.
func TestChartAnnotationsDoNotMoveTheRequirePreLoweredPosture(t *testing.T) {
	// A raw Chart with all three annotation members at the SSR boundary.
	raw := `{"id":"chart-annotated","kind":{"$type":"Chart",` +
		`"annotations":[{"$type":"ReferenceLine","label":"Target","value":140},` +
		`{"$type":"EventMarker","at":{"$type":"Category","key":"Q3"},"label":"Repricing"},` +
		`{"$type":"RangeBand","label":"Freeze","range":{"$type":"XRange","from":{"$type":"Category","key":"Q2"},"to":{"$type":"Category","key":"Q3"}}}],` +
		`"kind":"Bar","source":{"$type":"Static","value":"<opaque>"},"stacked":false,` +
		`"title":{"$type":"Literal","text":"Revenue by quarter"},"xField":"quarter","yFields":["revenue"]}}`
	node := mustDecode(t, raw)
	html := renderHTML(t, node, BindingSources{})

	// The typed passthrough is unchanged — a marked, non-empty placeholder.
	for _, want := range []string{
		`data-fuaran-ssr-placeholder="Chart"`,
		`class="fuaran-chart fuaran-chart-ssr-placeholder"`,
		`hydrates client-side`,
		`Revenue by quarter`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("annotated chart passthrough missing %q:\n%s", want, html)
		}
	}

	// NOT lowered in-host, and specifically not for the annotation marks: no
	// inline SVG, no Drawing class vocabulary, and no annotation mark identity.
	// The mark ids are named explicitly because they are the one string that would
	// appear if a future change lowered the annotations alone.
	for _, forbidden := range []string{
		`<svg`,
		`fuaran-drawing`,
		`annotation|reference|`,
		`annotation|event|`,
		`annotation|band|`,
	} {
		if strings.Contains(html, forbidden) {
			t.Errorf("require-pre-lowered posture violated — found %q:\n%s", forbidden, html)
		}
	}

	// The annotations must not leak into the placeholder as text either: a
	// passthrough that printed the author's labels would be neither the chart nor
	// an honest placeholder.
	for _, leaked := range []string{"Target", "Repricing", "Freeze"} {
		if strings.Contains(html, leaked) {
			t.Errorf("annotation label leaked into the SSR placeholder: %q\n%s", leaked, html)
		}
	}

	// The other half: a PRE-LOWERED Drawing from an annotation golden renders as
	// real inline SVG on this host, annotation marks and all. Skipped on a
	// standalone checkout, like every other corpus-reading leg here.
	corpus := findFixtureCorpus()
	if corpus == "" {
		t.Skip("wire-format-fixtures corpus not found alongside the repo; skipping the pre-lowered half")
	}
	golden, err := os.ReadFile(filepath.Join(corpus, "chart-lowering", "bar-band-x-categories.expected.json"))
	if err != nil {
		t.Skipf("annotation golden not found: %v", err)
	}
	lowered := renderHTML(t, mustDecode(t, strings.TrimSpace(string(golden))), BindingSources{})
	for _, want := range []string{
		`<svg`,
		`fuaran-drawing`,
		`annotation|band|0`,      // the range band, drawn behind everything
		`annotation|reference|0`, // the reference line, drawn in front of the series
	} {
		if !strings.Contains(lowered, want) {
			t.Errorf("pre-lowered annotation drawing missing %q:\n%s", want, lowered)
		}
	}
	if strings.Contains(lowered, `data-fuaran-ssr-placeholder="Chart"`) {
		t.Errorf("a pre-lowered Drawing must render, not fall back to the Chart placeholder:\n%s", lowered)
	}
}

func TestStaticDataGridRendersSemanticTable(t *testing.T) {
	node := mustDecode(t, `{"id":"t","kind":{"$type":"DataGrid","columns":[],"editable":false,"source":{"$type":"Static","value":"<opaque>"},"staticRows":{"headers":[{"$type":"Literal","text":"Term"}],"rows":[[{"$type":"Literal","text":"MVU"}]]}}}`)
	html := renderHTML(t, node, BindingSources{})
	for _, want := range []string{
		`<table class="fuaran-table">`,
		`<th class="fuaran-table-header">Term</th>`,
		`<td class="fuaran-table-cell">MVU</td>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("html missing %q:\n%s", want, html)
		}
	}
}

func TestSwitchRendersMatchingCaseFromSources(t *testing.T) {
	tree := `{"id":"sw","kind":{"$type":"Switch","cases":[{"child":{"id":"a","kind":{"$type":"Markdown","text":"case A"}},"match":"a"}],"default":{"id":"d","kind":{"$type":"Markdown","text":"default"}},"stateKey":"view"}}`
	withDefault := renderHTML(t, mustDecode(t, tree), BindingSources{})
	if !strings.Contains(withDefault, "default") || strings.Contains(withDefault, "case A") {
		t.Errorf("unset state must render the default:\n%s", withDefault)
	}
	withCase := renderHTML(t, mustDecode(t, tree), Sources(map[string]wire.Value{"view": wire.Str("a")}))
	if !strings.Contains(withCase, "case A") {
		t.Errorf("matching case did not render:\n%s", withCase)
	}
}

func TestFragmentRefResolvesDeclaredBody(t *testing.T) {
	tree := `{"id":"root","kind":{"$type":"Box","children":[{"id":"decl","kind":{"$type":"FragmentDecl","body":{"id":"body-md","kind":{"$type":"Markdown","text":"template body"}},"name":"tpl"}},{"id":"use","kind":{"$type":"FragmentRef","name":"tpl"}}],"layout":{"$type":"Flex","direction":"Vertical","wrap":false},"role":"Group"}}`
	html := renderHTML(t, mustDecode(t, tree), BindingSources{})
	if !strings.Contains(html, "template body") {
		t.Errorf("fragment ref did not resolve the declared body:\n%s", html)
	}
	if strings.Count(html, "template body") != 1 {
		t.Errorf("the decl itself must be zero-paint (body rendered once via the ref):\n%s", html)
	}
}

// TestDrawingLabelRotation pins the Phase 877 rotation emission cross-host: the
// transform is anchored at the label's OWN (x, y), so the rotation composes with
// textAnchor rather than fighting it, and the numbers use the shared canonical
// form. These are byte-for-byte the strings the F# reference emitter produces
// for the same shapes — the corpus is the oracle for the codec, and this is the
// emission half it does not cover.
func TestDrawingLabelRotation(t *testing.T) {
	node := mustDecode(t, `{"id":"d","kind":{"$type":"Drawing","shapes":[`+
		`{"$type":"Label","style":{"rotation":-30},"text":"Q1","x":30,"y":100},`+
		`{"$type":"Label","style":{"rotation":12.34},"text":"F","x":110,"y":100},`+
		`{"$type":"Label","style":{"rotation":0},"text":"Z","x":150,"y":100},`+
		`{"$type":"Label","style":{},"text":"U","x":100,"y":20}`+
		`],"style":{},"viewBox":{"height":120,"minX":0,"minY":0,"width":200}}}`)
	html := renderHTML(t, node, BindingSources{})

	for _, want := range []string{
		`<text class="fuaran-drawing-label" x="30" y="100" transform="rotate(-30 30 100)"`,
		`transform="rotate(12.34 110 100)"`,
		// An explicit 0 is a PRESENT value and must still emit — absent and zero
		// are different wire shapes, and a renderer that conflates them
		// re-introduces the distinction the codec is careful to preserve.
		`transform="rotate(0 150 100)"`,
		// The unrotated label carries no transform at all — the byte-unchanged
		// guarantee for every pre-877 drawing.
		`<text class="fuaran-drawing-label" x="100" y="20">U</text>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rotation emission missing %q:\n%s", want, html)
		}
	}

	if got := strings.Count(html, `transform="rotate(`); got != 3 {
		t.Errorf("expected exactly 3 rotate transforms, got %d:\n%s", got, html)
	}
}

// TestDrawingRotationInertOffLabel pins that rotation is ignored on non-text
// shapes. This is load-bearing rather than cosmetic: unlike the other text-only
// DrawStyle fields, an SVG transform on a <rect> would MOVE GEOMETRY, so a
// renderer that emitted it uniformly would silently distort drawings.
func TestDrawingRotationInertOffLabel(t *testing.T) {
	node := mustDecode(t, `{"id":"d","kind":{"$type":"Drawing","shapes":[`+
		`{"$type":"Rectangle","height":10,"style":{"rotation":45},"width":10,"x":0,"y":0},`+
		`{"$type":"Circle","cx":5,"cy":5,"r":2,"style":{"rotation":45}}`+
		`],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`)
	html := renderHTML(t, node, BindingSources{})

	if strings.Contains(html, "transform=") {
		t.Errorf("rotation must be inert on non-Label shapes:\n%s", html)
	}
}

// TestDrawingMarkIdEmission pins the Phase 642 keyed mark identity in the
// emitted SVG. The codec has carried `markId` since 642 and this renderer
// decoded it without ever emitting it, so a Go-served chart's marks were the
// only ones in the estate that a client could not address by key — the object-
// constancy contract the field exists for, silently absent. The other four
// hosts emit `data-fuaran-mark` LAST in the fixed attribute order; this test
// pins the same position, the same escaping, and that an absent markId leaves
// the emitted bytes unchanged (chrome shapes carry no identity).
func TestDrawingMarkIdEmission(t *testing.T) {
	node := mustDecode(t, `{"id":"d","kind":{"$type":"Drawing","shapes":[`+
		`{"$type":"Rectangle","height":10,"style":{"fill":"#1a86ac","markId":"revenue/Q1"},"width":10,"x":0,"y":0},`+
		`{"$type":"Label","style":{"emphasis":"Loud","markId":"a<b>&\"c\""},"text":"L","x":5,"y":5},`+
		`{"$type":"Line","style":{"stroke":"currentColor"},"x1":0,"y1":0,"x2":9,"y2":9}`+
		`],"style":{},"viewBox":{"height":20,"minX":0,"minY":0,"width":20}}}`)
	html := renderHTML(t, node, BindingSources{})

	for _, want := range []string{
		// Last in the order: after fill, and after the text-only cluster.
		`fill="#1a86ac" data-fuaran-mark="revenue/Q1"`,
		`font-weight="700" data-fuaran-mark="a&lt;b&gt;&amp;&quot;c&quot;"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("mark-identity emission missing %q:\n%s", want, html)
		}
	}

	// The chrome Line declares no markId, so it gains no attribute — exactly two
	// marks are addressable, not three.
	if got := strings.Count(html, `data-fuaran-mark=`); got != 2 {
		t.Errorf("expected exactly 2 data-fuaran-mark attributes, got %d:\n%s", got, html)
	}
}

// TestDrawingDashAndFactEmission pins the Phase 3126 pair: a dash after the stroke
// width, the fact after the mark and escaped as the mark is, and a solid stroke for a
// list that is no dash.
func TestDrawingDashAndFactEmission(t *testing.T) {
	line := func(style string) string {
		node := mustDecode(t, `{"id":"d","kind":{"$type":"Drawing","shapes":[`+
			`{"$type":"Line","style":{"stroke":"red","strokeWidth":2`+style+`},"x1":0,"x2":9,"y1":0,"y2":0}`+
			`],"style":{},"viewBox":{"height":20,"minX":0,"minY":0,"width":20}}}`)
		return renderHTML(t, node, BindingSources{})
	}
	want := `stroke-width="2" stroke-dasharray="6 2.5" data-fuaran-mark="m" data-fuaran-fact="f&quot;&lt;&amp;"`
	if html := line(`,"factId":"f\"<&","markId":"m","strokeDash":[6,2.5]`); !strings.Contains(html, want) {
		t.Errorf("want %q in:\n%s", want, html)
	}
	for _, dash := range []string{`[]`, `[0]`, `[4,-1]`, `[1,1,1,1,1,1,1,1,1]`} {
		if html := line(`,"strokeDash":` + dash); strings.Contains(html, "dasharray") {
			t.Errorf("%s is no dash, yet:\n%s", dash, html)
		}
	}
}

// TestDrawingRootAriaLabel pins the Phase 921 root wiring cross-host.
//
// role="img" (the drawing renderer's a11y posture) presents the drawing as ONE
// graphic and does not traverse into it, and <desc> is not uniformly mapped to
// the accessible description (Chromium has never exposed it) — so the
// description the markup carried was a value no reader could reach. The root now
// emits aria-label composing the title and the description. These strings are
// byte-for-byte what the reference emitter produces.
func TestDrawingRootAriaLabel(t *testing.T) {
	drawingRoot := func(extra string) string {
		return renderHTML(t, mustDecode(t, `{"id":"d","kind":{"$type":"Drawing","shapes":[],`+
			`"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":200}`+extra+`}}`), BindingSources{})
	}

	both := drawingRoot(`,"title":"Sales vs target","description":"Bar chart. 2 series: sales, target."`)
	want := `<svg class="fuaran-drawing" role="img" viewBox="0 0 200 100" ` +
		`aria-label="Sales vs target. Bar chart. 2 series: sales, target.">` +
		`<title>Sales vs target</title>` +
		`<desc>Bar chart. 2 series: sales, target.</desc></svg>`
	if !strings.Contains(both, want) {
		t.Errorf("root wiring drifted:\nwant %q\ngot  %s", want, both)
	}

	// The title is terminated only when it needs to be.
	for _, c := range []struct{ title, want string }{
		{"Ends in a period.", `aria-label="Ends in a period. D."`},
		{"Really?", `aria-label="Really? D."`},
		{"Now!", `aria-label="Now! D."`},
		{"Plain", `aria-label="Plain. D."`},
		// An EMPTY title contributes nothing rather than a bare period.
		{"", `aria-label="D."`},
	} {
		got := drawingRoot(`,"title":"` + c.title + `","description":"D."`)
		if !strings.Contains(got, c.want) {
			t.Errorf("title %q: want %q in\n%s", c.title, c.want, got)
		}
	}

	// A title-only or bare root is byte-identical to the pre-921 emission.
	titled := drawingRoot(`,"title":"Bars"`)
	if !strings.Contains(titled, `<svg class="fuaran-drawing" role="img" viewBox="0 0 200 100"><title>Bars</title></svg>`) {
		t.Errorf("a title-only root gained an attribute:\n%s", titled)
	}
	if strings.Contains(drawingRoot(""), "aria-label") {
		t.Error("a bare root must carry no aria-label")
	}

	// A description-only root announces the description alone.
	descOnly := drawingRoot(`,"description":"One filled circle."`)
	if !strings.Contains(descOnly,
		`<svg class="fuaran-drawing" role="img" viewBox="0 0 200 100" aria-label="One filled circle.">`+
			`<desc>One filled circle.</desc></svg>`) {
		t.Errorf("description-only wiring drifted:\n%s", descOnly)
	}

	// Hostile text is inert inside the ATTRIBUTE — the builder emits raw markup,
	// so its own XML escape is the whole defence, and the chart lowering feeds
	// this seam untrusted series and category strings straight off the data feed.
	hostile := drawingRoot(`,"title":"a\"b","description":"<script>alert('x') & \"y\"</script>"`)
	if !strings.Contains(hostile,
		`aria-label="a&quot;b. &lt;script&gt;alert(&#39;x&#39;) &amp; &quot;y&quot;&lt;/script&gt;"`) {
		t.Errorf("hostile text is not fully escaped in the attribute:\n%s", hostile)
	}
	if strings.Contains(hostile, "<script>") {
		t.Errorf("raw markup survived:\n%s", hostile)
	}
}

// ── Test helpers for the Phase 1667 error return ────────────────────────────
//
// RenderHTML / RenderHTMLWithEgress answer (string, error) since Phase 1667.
// These wrap them and FAIL the test on a resolution error, rather than each
// site discarding it: a suite that ignored the error would be blind to the one
// thing the phase added, and every tree in this package resolves cleanly, so a
// non-nil error here is a regression and not an expectation.

func renderHTML(t *testing.T, node wire.Node, sources BindingSources) string {
	t.Helper()
	html, err := RenderHTML(node, sources)
	if err != nil {
		t.Fatalf("RenderHTML: %v", err)
	}
	return html
}

func renderHTMLWithEgress(t *testing.T, node wire.Node, sources BindingSources, policy EgressPolicy) string {
	t.Helper()
	html, err := RenderHTMLWithEgress(node, sources, policy)
	if err != nil {
		t.Fatalf("RenderHTMLWithEgress: %v", err)
	}
	return html
}

func TestEscapeTextAndAttrSinglePassSliceParity(t *testing.T) {
	if got := escapeText(""); got != "" {
		t.Errorf("escapeText empty = %q", got)
	}
	if got := escapeAttr(""); got != "" {
		t.Errorf("escapeAttr empty = %q", got)
	}
	clean := "Revenue 2026 — Café 🚀"
	if got := escapeText(clean); got != clean {
		t.Errorf("escapeText clean = %q, want %q", got, clean)
	}
	if got := escapeAttr(clean); got != clean {
		t.Errorf("escapeAttr clean = %q, want %q", got, clean)
	}
	if allocs := testing.AllocsPerRun(20, func() { _ = escapeText(clean); _ = escapeAttr(clean) }); allocs != 0 {
		t.Errorf("clean escapeText/escapeAttr allocated %.1f objects/run, want 0", allocs)
	}
	sample := `&<>"' middle <&> "' end&`
	if got, want := escapeText(sample), `&amp;&lt;&gt;"' middle &lt;&amp;&gt; "' end&amp;`; got != want {
		t.Errorf("escapeText = %q, want %q", got, want)
	}
	if got, want := escapeAttr(sample), `&amp;&lt;&gt;&quot;&#x27; middle &lt;&amp;&gt; &quot;&#x27; end&amp;`; got != want {
		t.Errorf("escapeAttr = %q, want %q", got, want)
	}
}

func TestStreamingFragmentRefCyclesAndDiamondReuse(t *testing.T) {
	direct := mustDecode(t, `{"id":"root","kind":{"$type":"Box","children":[`+
		`{"id":"decl-a","kind":{"$type":"FragmentDecl","body":{"id":"body-a","kind":{"$type":"FragmentRef","name":"A"}},"name":"A"}},`+
		`{"id":"ref-a","kind":{"$type":"FragmentRef","name":"A"}}`+
		`],"layout":{"$type":"Auto"},"role":"Group"}}`)
	directHTML := renderHTML(t, direct, BindingSources{})
	if !strings.Contains(directHTML, `data-fuaran-fragment-cycle="A"`) {
		t.Errorf("direct FragmentRef cycle missing cycle placeholder:\n%s", directHTML)
	}

	mutual := mustDecode(t, `{"id":"root","kind":{"$type":"Box","children":[`+
		`{"id":"decl-a","kind":{"$type":"FragmentDecl","body":{"id":"to-b","kind":{"$type":"FragmentRef","name":"B"}},"name":"A"}},`+
		`{"id":"decl-b","kind":{"$type":"FragmentDecl","body":{"id":"to-a","kind":{"$type":"FragmentRef","name":"A"}},"name":"B"}},`+
		`{"id":"start","kind":{"$type":"FragmentRef","name":"A"}}`+
		`],"layout":{"$type":"Auto"},"role":"Group"}}`)
	mutualHTML := renderHTML(t, mutual, BindingSources{})
	if !strings.Contains(mutualHTML, `data-fuaran-fragment-cycle="A"`) {
		t.Errorf("mutual FragmentRef cycle missing cycle placeholder:\n%s", mutualHTML)
	}

	diamond := mustDecode(t, `{"id":"root","kind":{"$type":"Box","children":[`+
		`{"id":"decl-chip","kind":{"$type":"FragmentDecl","body":{"id":"b","kind":{"$type":"Badge","label":"Shared"}},"name":"Chip"}},`+
		`{"id":"r1","kind":{"$type":"FragmentRef","name":"Chip"}},`+
		`{"id":"r2","kind":{"$type":"FragmentRef","name":"Chip"}}`+
		`],"layout":{"$type":"Auto"},"role":"Group"}}`)
	diamondHTML := renderHTML(t, diamond, BindingSources{})
	if strings.Contains(diamondHTML, "fuaran-fragment-cycle") {
		t.Errorf("diamond FragmentRef reuse falsely triggered cycle guard:\n%s", diamondHTML)
	}
	if count := strings.Count(diamondHTML, "Shared"); count != 2 {
		t.Errorf("diamond FragmentRef rendered %d copies of Shared, want 2:\n%s", count, diamondHTML)
	}
}

func TestBoundGridRowVaryingActionCells(t *testing.T) {
	node := mustDecode(t, `{"id":"grid-row-varying-actions","kind":{"$type":"DataGrid","columns":[`+
		`{"field":"name","kind":{"$type":"Text"},"label":"Name"},`+
		`{"kind":{"$type":"ButtonGroup","buttons":[`+
		`{"disabledField":"isPending","label":"Archive","labelField":"archiveLabel","onClick":"<closure>","whenEquals":"active","whenField":"status"},`+
		`{"disabledField":"isPending","label":"Restore","onClick":"<closure>","whenEquals":"archived","whenField":"status"},`+
		`{"disabledField":"isPending","label":"Delete","onClick":"<closure>","whenEquals":"archived","whenField":"status"}`+
		`]},"label":"Actions"},`+
		`{"kind":{"$type":"Button","disabledField":"isPending","label":"Promote","labelField":"promoteLabel","onClick":"<closure>","whenField":"canPromote"},"label":"Promote"}`+
		`],"rowKeyField":"name","source":{"$type":"Transform","pipeline":[],"source":{"columns":{`+
		`"archiveLabel":{"validity":[true,true,true,true],"values":["","Archiving...","",""]},`+
		`"canPromote":{"validity":[true,true,true,true],"values":[true,false,false,false]},`+
		`"isPending":{"validity":[true,true,true,true],"values":[false,true,false,false]},`+
		`"name":{"validity":[true,true,true,true],"values":["Alpha","Beta","Gamma","Delta"]},`+
		`"promoteLabel":{"validity":[true,true,true,true],"values":["Promote now","","",""]},`+
		`"status":{"validity":[true,true,true,true],"values":["active","active","archived","pending"]}`+
		`},"schema":[{"name":"name","type":"string"},{"name":"status","type":"string"},{"name":"isPending","type":"bool"},{"name":"canPromote","type":"bool"},{"name":"archiveLabel","type":"string"},{"name":"promoteLabel","type":"string"}]}}}}`)
	html := renderHTML(t, node, BindingSources{})
	wants := []string{
		`<span class="fuaran-grid-cell-button-group"><button class="fuaran-grid-cell-button">Archive</button></span>`,
		`<td class="fuaran-grid-cell"><button class="fuaran-grid-cell-button">Promote now</button></td>`,
		`<span class="fuaran-grid-cell-button-group"><button class="fuaran-grid-cell-button" disabled="">Archiving...</button></span>`,
		`<span class="fuaran-grid-cell-button-group"><button class="fuaran-grid-cell-button">Restore</button><button class="fuaran-grid-cell-button">Delete</button></span>`,
		`<span class="fuaran-grid-cell-button-group"></span>`,
	}
	for _, want := range wants {
		if !strings.Contains(html, want) {
			t.Errorf("missing expected HTML %q in:\n%s", want, html)
		}
	}
	if emptyCells := strings.Count(html, `<td class="fuaran-grid-cell"></td>`); emptyCells != 3 {
		t.Errorf("got %d empty hidden-button <td> cells, want 3:\n%s", emptyCells, html)
	}
}

func TestDisabledFilterChipAndFormField(t *testing.T) {
	filtersNode := mustDecode(t, `{"id":"filters-disabled-chip","kind":{"$type":"Filters","items":[`+
		`{"disabled":{"$type":"Static","value":true},"kind":{"$type":"Toggle","value":{"$type":"Static","value":false}},"label":{"$type":"Literal","text":"Locked toggle"},"name":"locked"},`+
		`{"kind":{"$type":"Toggle","value":{"$type":"Static","value":true}},"label":{"$type":"Literal","text":"Active toggle"},"name":"active"}`+
		`]}}`)
	filtersHTML := renderHTML(t, filtersNode, BindingSources{})
	for _, want := range []string{
		`fuaran-filter-disabled`,
		`disabled=""`,
	} {
		if !strings.Contains(filtersHTML, want) {
			t.Errorf("disabled filter chip HTML missing %q:\n%s", want, filtersHTML)
		}
	}

	formNode := mustDecode(t, `{"id":"form-disabled-field","kind":{"$type":"Form","fields":[`+
		`{"disabled":{"$type":"Static","value":true},"id":"lockedEmail","kind":{"$type":"Text","inputType":"Email","value":{"$type":"Static","value":"locked@example.com"}},"label":{"$type":"Literal","text":"Email"},"required":true},`+
		`{"id":"notes","kind":{"$type":"Text","inputType":"Plain","value":{"$type":"Static","value":"Editable"}},"label":{"$type":"Literal","text":"Notes"},"required":false}`+
		`],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Save"}}`)
	formHTML := renderHTML(t, formNode, BindingSources{})
	for _, want := range []string{
		`fuaran-field-disabled`,
		`disabled=""`,
	} {
		if !strings.Contains(formHTML, want) {
			t.Errorf("disabled form field HTML missing %q:\n%s", want, formHTML)
		}
	}
}
