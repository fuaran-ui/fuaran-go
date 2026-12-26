package renderer

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/wire"
)

func limitsCorpusRoot(t *testing.T) string {
	t.Helper()
	root, err := corpusroot.Find()
	if err != nil {
		t.Fatal(err)
	}
	if root == "" {
		t.Skip("corpus not available")
	}
	return root
}

func makeInMemoryBoxChain(levels int) wire.Node {
	cur := wire.Node{
		ID: "leaf",
		Kind: wire.Obj{
			Tag:    "Markdown",
			Fields: map[string]wire.Value{"text": wire.Str("ok")},
		},
	}
	for i := levels - 1; i >= 1; i-- {
		cur = wire.Node{
			ID: "n",
			Kind: wire.Obj{
				Tag: "Box",
				Fields: map[string]wire.Value{
					"role":     wire.Str("Group"),
					"layout":   wire.Obj{Tag: "Flex", Fields: map[string]wire.Value{"direction": wire.Str("Vertical"), "wrap": wire.Bool(false)}},
					"children": wire.Arr{cur},
				},
			},
		}
	}
	return cur
}

func makeInMemoryLocalChain(levels int) wire.Value {
	cur := wire.Value(wire.Obj{Tag: "Static", Fields: map[string]wire.Value{"value": wire.Str("at-max")}})
	for i := 1; i < levels; i++ {
		cur = wire.Obj{
			Tag:    "Local",
			Fields: map[string]wire.Value{"initialFrom": cur},
		}
	}
	return cur
}

func makeInMemoryShapeChain(levels int) wire.Value {
	cur := wire.Value(wire.Obj{
		Tag:    "Circle",
		Fields: map[string]wire.Value{"cx": wire.Int(5), "cy": wire.Int(5), "r": wire.Int(3), "style": wire.Obj{}},
	})
	for i := 1; i < levels; i++ {
		cur = wire.Obj{
			Tag:    "Group",
			Fields: map[string]wire.Value{"children": wire.Arr{cur}, "style": wire.Obj{}},
		}
	}
	return cur
}

func TestRenderNodeCapsInMemoryDepthPastMaxNodeDepth(t *testing.T) {
	atMax := makeInMemoryBoxChain(wire.MaxNodeDepth)
	htmlMax, err := RenderHTML(atMax, BindingSources{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(htmlMax, "data-fuaran-depth-exceeded") {
		t.Fatalf("tree at MaxNodeDepth must not truncate: %s", htmlMax)
	}

	over := makeInMemoryBoxChain(wire.MaxNodeDepth + 1)
	htmlOver, err := RenderHTML(over, BindingSources{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(htmlOver, `data-fuaran-depth-exceeded="24"`) {
		t.Fatalf("deep tree must emit depth placeholder, got: %s", htmlOver)
	}
}

func TestFragmentRefNamespacesAndStopsCyclesAndBudget(t *testing.T) {
	nsTree := `{"id":"root","kind":{"$type":"Box","role":"Group","layout":{"$type":"Flex","direction":"Vertical","wrap":false},"children":[` +
		`{"id":"d1","kind":{"$type":"FragmentDecl","name":"inner","body":{"id":"leaf","kind":{"$type":"Markdown","text":"hi"}}}},` +
		`{"id":"d2","kind":{"$type":"FragmentDecl","name":"outer","body":{"id":"r2","kind":{"$type":"FragmentRef","name":"inner"}}}},` +
		`{"id":"r1","kind":{"$type":"FragmentRef","name":"outer"}}` +
		`]}}`
	html := renderJSON(t, nsTree)
	if !strings.Contains(html, `id="r1.r2.leaf"`) {
		t.Fatalf("expected namespaced nested fragment id r1.r2.leaf, got: %s", html)
	}

	cycleTree := `{"id":"root","kind":{"$type":"Box","role":"Group","layout":{"$type":"Flex","direction":"Vertical","wrap":false},"children":[` +
		`{"id":"d","kind":{"$type":"FragmentDecl","name":"self","body":{"id":"r","kind":{"$type":"FragmentRef","name":"self"}}}},` +
		`{"id":"entry","kind":{"$type":"FragmentRef","name":"self"}}` +
		`]}}`
	htmlCycle := renderJSON(t, cycleTree)
	if !strings.Contains(htmlCycle, "fuaran-fragment-cycle-placeholder") {
		t.Fatalf("expected fragment cycle placeholder, got: %s", htmlCycle)
	}
}

func TestBindingChainEvalCapsAtMaxNodeDepth(t *testing.T) {
	vMax, err := resolveBinding(makeInMemoryLocalChain(wire.MaxNodeDepth), BindingSources{})
	if err != nil || vMax != wire.Str("at-max") {
		t.Fatalf("depth MaxNodeDepth should resolve to 'at-max', got %v, %v", vMax, err)
	}
	_, errOver := resolveBinding(makeInMemoryLocalChain(wire.MaxNodeDepth+1), BindingSources{})
	if !errors.Is(errOver, ErrBindingDepthExceeded) {
		t.Fatalf("depth MaxNodeDepth+1 should return ErrBindingDepthExceeded, got %v", errOver)
	}

	node := wire.Node{
		ID: "b",
		Kind: wire.Obj{
			Tag: "Markdown",
			Fields: map[string]wire.Value{
				"text": wire.Obj{
					Tag:    "Bound",
					Fields: map[string]wire.Value{"binding": makeInMemoryLocalChain(wire.MaxNodeDepth + 1)},
				},
			},
		},
	}
	if _, err := RenderHTML(node, BindingSources{}); !errors.Is(err, ErrBindingDepthExceeded) {
		t.Fatalf("RenderHTML must surface ErrBindingDepthExceeded, got %v", err)
	}
}

func TestShapeGroupRenderCapsAtMaxNodeDepth(t *testing.T) {
	node := wire.Node{
		ID: "svg",
		Kind: wire.Obj{
			Tag: "Drawing",
			Fields: map[string]wire.Value{
				"shapes":  wire.Arr{makeInMemoryShapeChain(wire.MaxNodeDepth + 1)},
				"style":   wire.Obj{},
				"viewBox": wire.Obj{Fields: map[string]wire.Value{"minX": wire.Int(0), "minY": wire.Int(0), "width": wire.Int(100), "height": wire.Int(100)}},
			},
		},
	}
	html, err := RenderHTML(node, BindingSources{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(html, `data-fuaran-drawing-depth="exceeded"`) {
		t.Fatalf("expected SVG depth marker, got: %s", html)
	}
}

const (
	// growthFactor is how many times larger the full source is than the small
	// one. Both legs of a comparison render the same number of bytes in total,
	// so linear work gives a ratio near 1, quadratic work a ratio near
	// growthFactor, and cubic work a ratio near its square.
	growthFactor = 8

	// linearLimit sits between linear (1) and quadratic (8).
	linearLimit = 4.0

	// cappedNestingLimit sits between quadratic (8) and cubic (64). It is for
	// the short nesting vectors, where each level of nesting may rescan what it
	// contains: depth times length is legitimate there, because the parser's
	// depth cap bounds it.
	cappedNestingLimit = 24.0
)

// checkRenderGrowth fails when rendering full costs more than limit times as
// much as rendering small growthFactor times over.
//
// The cost is wall time, because a quadratic scan shows in neither allocations
// nor output size. It is only ever compared with other wall time taken moments
// before on the same machine, never with a fixed number of seconds. The legs
// are interleaved and each keeps its best round, so a pause has to hit every
// round of one leg and spare the other to matter. The garbage collector is held
// off while a leg runs: only the full source builds a large live heap, so on a
// busy machine waiting for the collector's own threads would fall on that leg
// alone. A ratio over the limit is measured for more rounds before it is
// believed; a real blow-up stays there.
func checkRenderGrowth(t *testing.T, small, full string, limit float64) {
	t.Helper()
	const (
		minRounds    = 5
		giveUpRounds = 12
		// A failure needs both: cheap legs get more rounds until the time is spent.
		giveUpAfter = 10 * time.Second
		// Well above the clock's granularity, so that rounding cannot decide.
		minLeg = 10 * time.Millisecond
	)
	batch := func(source string, times int) time.Duration {
		runtime.GC()
		start := time.Now()
		for range times {
			MarkdownToHTML(source)
		}
		return time.Since(start)
	}

	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	const unmeasured = time.Duration(math.MaxInt64)
	repeats, bestSmall, bestFull, ratio := 1, unmeasured, unmeasured, 0.0
	searchStart := time.Now()
	round := 1
	for ; round <= giveUpRounds || time.Since(searchStart) < giveUpAfter; round++ {
		bestSmall = min(bestSmall, batch(small, repeats*growthFactor))
		if bestSmall < minLeg {
			// Too short to time: start again with twice the work. This is judged
			// on the best round, not on a trial run, because a pause makes a
			// trial look long enough when it is not.
			repeats, bestSmall, bestFull, round = repeats*2, unmeasured, unmeasured, 0
			continue
		}
		bestFull = min(bestFull, batch(full, repeats))
		ratio = float64(bestFull) / float64(bestSmall)
		if round >= minRounds && ratio <= limit {
			return
		}
	}
	t.Fatalf("render cost grows too fast: %d bytes cost %.1f times as much as %d renders of %d bytes, limit %.0f (best of %d: %v against %v)",
		len(full), ratio, growthFactor, len(small), limit, round-1, bestFull/time.Duration(repeats), bestSmall/time.Duration(repeats))
}

func deepEmphasis(pairs int) string {
	return strings.Repeat("*x ", pairs) + "core" + strings.Repeat(" y*", pairs)
}

func TestMarkdownDeepNestingIterativeRenderAndLinearTime(t *testing.T) {
	// 15,000 nested * * pairs must neither stack-overflow renderInlines/plainText nor go quadratic.
	const pairs = 15000
	md := deepEmphasis(pairs)
	html := MarkdownToHTML(md)
	if !strings.Contains(html, "core") {
		t.Fatalf("lost content in deep emphasis render")
	}
	checkRenderGrowth(t, deepEmphasis(pairs/growthFactor), md, linearLimit)

	// Verify iterative plainText on 15,000 nested inline nodes directly.
	cur := []inline{{kind: "text", text: "deep"}}
	for range 15000 {
		cur = []inline{{kind: "emph", kids: cur}}
	}
	if got := plainText(cur); got != "deep" {
		t.Fatalf("iterative plainText got %q, want deep", got)
	}
	rendered := renderInlines(cur)
	if !strings.Contains(rendered, "deep") {
		t.Fatalf("iterative renderInlines missing deep")
	}
}

func TestLimitsCorpusManifestVectors(t *testing.T) {
	root := limitsCorpusRoot(t)
	rawManifest, err := os.ReadFile(filepath.Join(root, "limits", "manifest.json"))
	if err != nil {
		t.Fatalf("read limits/manifest.json: %v", err)
	}
	var manifest struct {
		Groups []struct {
			ID    string `json:"id"`
			File  string `json:"file"`
			Cases []struct {
				ID                   string `json:"id"`
				File                 string `json:"file"`
				Invariant            string `json:"invariant"`
				RequiredMarker       string `json:"requiredMarker"`
				ForbiddenMarker      string `json:"forbiddenMarker"`
				RequiredAttribute    string `json:"requiredAttribute"`
				ForbiddenAttribute   string `json:"forbiddenAttribute"`
				RequiredSvgMarker    string `json:"requiredSvgMarker"`
				MustContain          string `json:"mustContain"`
				MaxSkeletonRows      int    `json:"maxSkeletonRows"`
				ExpectedSkeletonRows int    `json:"expectedSkeletonRows"`
				ExpectedCode         string `json:"expectedCode"`
			} `json:"cases"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("parse limits/manifest.json: %v", err)
	}

	for _, g := range manifest.Groups {
		if g.ID == "markdown-adversarial" && g.File != "" {
			rawMD, err := os.ReadFile(filepath.Join(root, "limits", g.File))
			if err != nil {
				t.Fatalf("read %s: %v", g.File, err)
			}
			var mdVecs struct {
				Cases []struct {
					ID          string `json:"id"`
					Source      string `json:"source"`
					MustContain string `json:"mustContain"`
				} `json:"cases"`
			}
			if err := json.Unmarshal(rawMD, &mdVecs); err != nil {
				t.Fatalf("parse %s: %v", g.File, err)
			}
			for _, c := range mdVecs.Cases {
				t.Run("markdown/"+c.ID, func(t *testing.T) {
					html := MarkdownToHTML(c.Source)
					if c.MustContain != "" && !strings.Contains(html, c.MustContain) {
						t.Fatalf("markdown case %s missing %q", c.ID, c.MustContain)
					}
					// The source is a fixed text, so its smaller self is its two
					// ends joined: that keeps the repeated unit of a flat vector,
					// and the openers and closers of a nested one.
					end := len(c.Source) / (2 * growthFactor)
					small := c.Source[:end] + c.Source[len(c.Source)-end:]
					limit := linearLimit
					if len(c.Source) < 10000 {
						limit = cappedNestingLimit
					}
					checkRenderGrowth(t, small, c.Source, limit)
				})
			}
			continue
		}

		for _, c := range g.Cases {
			if strings.HasPrefix(c.ID, "theme-") {
				continue // verified in thememanifest/limits_test.go
			}
			t.Run(g.ID+"/"+c.ID, func(t *testing.T) {
				raw, err := os.ReadFile(filepath.Join(root, "limits", c.File))
				if err != nil {
					t.Fatalf("read %s: %v", c.File, err)
				}
				switch c.Invariant {
				case "budget-capped", "untruncated", "cycle-stopped", "skeleton-capped", "skeleton-complete":
					node, err := wire.DecodeNode(string(raw))
					if err != nil {
						t.Fatalf("decode %s: %v", c.File, err)
					}
					html, err := RenderHTML(node, BindingSources{})
					if err != nil {
						t.Fatalf("render %s: %v", c.File, err)
					}
					if c.RequiredMarker != "" && !strings.Contains(html, c.RequiredMarker) {
						t.Fatalf("missing requiredMarker %q", c.RequiredMarker)
					}
					if c.ForbiddenMarker != "" && strings.Contains(html, c.ForbiddenMarker) {
						t.Fatalf("unexpected forbiddenMarker %q", c.ForbiddenMarker)
					}
					if c.RequiredAttribute != "" && !strings.Contains(html, c.RequiredAttribute) {
						t.Fatalf("missing requiredAttribute %q", c.RequiredAttribute)
					}
					if c.ForbiddenAttribute != "" && strings.Contains(html, c.ForbiddenAttribute) {
						t.Fatalf("unexpected forbiddenAttribute %q", c.ForbiddenAttribute)
					}
					if c.MustContain != "" && !strings.Contains(html, c.MustContain) {
						t.Fatalf("missing mustContain %q", c.MustContain)
					}
					if c.MaxSkeletonRows > 0 {
						got := strings.Count(html, `class="fuaran-skeleton-row"`)
						if got > c.MaxSkeletonRows || got == 0 {
							t.Fatalf("rendered %d skeleton rows, want 1..%d", got, c.MaxSkeletonRows)
						}
					}
					if c.ExpectedSkeletonRows > 0 {
						got := strings.Count(html, `class="fuaran-skeleton-row"`)
						if got != c.ExpectedSkeletonRows {
							t.Fatalf("rendered %d skeleton rows, want %d", got, c.ExpectedSkeletonRows)
						}
					}
				case "reject-decode-and-cap-render", "reject-decode-and-cap-eval":
					_, err := wire.DecodeNode(string(raw))
					de, ok := err.(*wire.DecodeError)
					if !ok || de.Code != wire.CodeLimitExceeded {
						t.Fatalf("expected LIMIT_EXCEEDED on %s, got %v", c.File, err)
					}
				default:
					t.Fatalf("unhandled invariant %q on %s", c.Invariant, c.ID)
				}
			})
		}
	}
}
