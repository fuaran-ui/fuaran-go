# fuaran-go

A **headless Go host of the Fuaran UI wire format** — a dependency-light,
idiomatic-Go reference implementation of the canonical-JSON contract a Go service
or AI orchestrator needs to read, write, and drive Fuaran UI trees.

`fuaran-go` is a **sibling reference implementation**, not a transpile of any
other host: it is built to the language-neutral wire-format specification
(`WIRE_FORMAT.md`) and certified against the shared conformance corpus.
Conformance to the spec is the contract; idiomatic Go is the deliverable.

## Get started

```sh
go get github.com/fuaran-ui/fuaran-go
```

Author a UI tree as typed data, then encode it byte-identically to every host:

```go
import "github.com/fuaran-ui/fuaran-go/wire"

tree := wire.Node{
	ID: "root",
	Kind: wire.Obj{Tag: "Box", Fields: map[string]wire.Value{
		"children": wire.Arr{
			wire.Node{ID: "title", Kind: wire.Obj{Tag: "Heading", Fields: map[string]wire.Value{
				"level": wire.Int(2), "text": wire.Str("Channel performance"),
			}}},
		},
		"layout": wire.Obj{Tag: "Auto"},
		"role":   wire.Str("Dashboard"),
	}},
}

wireJSON, _ := wire.EncodeNode(tree)   // canonical wire JSON, byte-identical to every host
```

Render it server-side with `html, err := renderer.RenderHTML(tree, nil)`. Full
walkthrough — author → encode → render → playground:
<https://fuaran-ui.io/get-started/go>.

The error is a **binding-resolution** error, and it is returned ALONGSIDE the
HTML rather than instead of it: the render is a pure function of the tree and
always completes, so a caller gets both what could be rendered and the reason
the rest could not. It is non-nil only where the document asked for something no
decoded tree can answer — today exactly `Binding.Computed`, whose whole payload
is a host closure that crosses the wire as `"<closure>"`. `WIRE_FORMAT.md` §5
says such a binding resolves to an error naming its replacements
(`Binding.Expr` / `Transform` / `State`) and never to a value, because a slot
answering `0` / `""` / `false` there would render a wrong answer a reader cannot
tell from a right one. Classify it with
`errors.Is(err, renderer.ErrDecodedComputed)`.

What it is **not**: a report that a pipeline could not be evaluated. An unbound
`Transform` param or an ambiguous non-1×1 scalar result is the renderer unable to
answer, which renders as the slot's empty state and reports nothing — that
distinction is the whole reason the error is narrow enough to be worth checking.

## Why a Go host

Go is a first-class language for backends and, increasingly, AI agents — but it
has no idiomatic way to *produce* rich, dynamic UI without adopting a separate
JavaScript frontend. `fuaran-go` lets a Go service or orchestrator emit and
manipulate UI **as typed data**: the canonical wire tree. That tree is rendered
by any conformant client, and **go emits complete static output** — its
static-HTML and islands emission resolve compute (`Transform` bindings, a
preselected `Selection`'s default) at render time (Phase 651), so a page's
computed values are correct before any JS runs. **Live interactivity stays
client-side** (islands hydration, or a thin generic client for the server-driven
mode); the Go program never owns a frontend codebase.

Two server-friendly delivery modes fit a Go host especially well:

- **Static + partial hydration** — emit a mostly-static HTML page whose values
  are already resolved (correct-before-hydration), and hydrate only the
  interactive regions with a small, generic client bundle.
- **Server-driven** — hold the tree and its state in Go, stream tree-op diffs to
  a thin generic client, and let interactions round-trip to the server.

In both, Go emits complete static output and drives; live interactivity is the
client's. `render(tree, data) → bytes` stays a pure function — no UI session
state, no server-side interaction handling.

## Status — full headless host stack shipped

Shipped:

- **`canonical`** — the canonical-JSON primitives: the make-or-break number
  formatter (the `.NET "R"` float layout the wire form requires, corpus
  divergence-zone vectors under test) and the rule-6 string escaping.
- **`wire`** — the Node / TreeOp codec: `DecodeNode` / `EncodeNode` /
  `DecodeOp` / `EncodeOp` over a structural typed model with per-kind typed
  field schemas, a hand-written canonical encoder (Ordinal key sort, canonical
  number layout — never `encoding/json`), the six-code decode-error envelope
  with `$`-rooted paths, the §16 lenient AI-ingest shorthands, and the legacy
  container decode-upgrades.
- **`ops`** — the tree-op apply engine: `Apply(op, tree)` over the full 11-op
  algebra with typed, recoverable `ApplyError`s (never a panic), the §3.4
  nested `UpdateProp` path surface, and the `CanApply` dry-run
  (canApply ≡ apply success by construction). It also ships the **placement algebra**
  (`PlaceOp` / `MoveOp` / `NudgeOp` / `ReorderOp` / `CanPlace`) and the **clone
  verbs** (`DuplicateOp` / `PasteOp`) — see below.
- **`validator`** — the pre-emit, default-deny-by-shape structural validator:
  empty/duplicate ids, unrecognised kinds, missing wire-required slots, and
  the bounded-primitive advisory, with structured findings at `$`-rooted paths.
- **`renderer`** — the headless server-HTML renderer: a body-fragment HTML
  walk emitting the reference `fuaran-*` class vocabulary (parity-locked to
  the reference renderer, styled by the byte-copied reference CSS), the
  deterministic GFM markdown renderer (byte-pinned by the shared markdown
  corpus), the URL/markdown sanitiser floor, the **ambient default-deny
  destination policy** (§14.1 — every emitted `href` / `src`, in a node or a
  markdown body, checked with no caller opt-in; see below), and **islands
  partial-hydration emission** (`RenderWithIslands`: per-island boundary
  wrappers + scoped hydrate payloads; zero islands ⇒ byte-identical to a plain
  render).
- **`serverdriven`** — the server-driven interactivity tier: a driver that
  holds the tree + state, validates each client event default-deny by shape,
  runs the host handler for the TreeOps, applies them (Phase-415 apply) to keep
  the tree authoritative, and pushes the applied ops as a canonical **TreeOp
  frame** over the transport-neutral `Channel` seam. Ships an in-memory
  reference channel, an SSE backend, and a **stdlib-only WebSocket backend**
  (hand-written RFC 6455 handshake + frame codec — no third-party module). Each
  frame carries a per-connection `Seq`; a bounded replay buffer re-pushes
  frames newer than the client's last-applied `Seq` on reconnect
  (`Resync`). A conformant client re-renders by applying the frame's TreeOps —
  the Go host authors no client code.
- **`conformance`** — the corpus certification legs: node/op round-trips
  byte-identical, rejects with the canonical code + path prefix,
  lenient-accept normalisation, apply-envelope conformance, the markdown
  corpus, and class-vocabulary + reference-CSS parity. The decoder's structural
  layer — every kind, field table, enum and op — is generated from the
  corpus's `idl.json` (`wire/idl`, `go generate ./wire/idl`), and two drift
  tests go red when `idl.json` moves and the generated code has not. The
  harness skips cleanly when the repo is checked out alone.

Every roadmap tier for this host (codec → apply → validator → renderer →
server-driven driver) is now shipped.

## Destination policy — ambient default-deny

A rendered URL is checked against a typed **destination policy** before it is
emitted (`WIRE_FORMAT.md` §14.1). The scheme floor answers "is this URL safe to
*have*"; the policy answers "is this destination one the composition
*declared*", and only the second closes exfiltration:
`https://collector.example/?s=<bound state>` passes every scheme check —
allowlisted scheme, well-formed host, no script anywhere — and an `<img src>`
pointed at it is contacted with **no user act at all**, because rendering *is*
the request.

**The policy is ambient, and the default is deny.** `RenderHTML` and
`RenderWithIslands` render under `DenyNonLocalEgress()`: a decoded tree may
point at its own origin and nowhere else, with no caller opt-in. A decoded tree
is untrusted input and an emission cannot declare its own egress (a policy an
emission can supply is one a hostile emission can widen), so absent a host's
declaration it gets none.

A host that needs a wider posture reaches for it **by name**:

```go
// Declares WHAT may be reached and FOR WHAT; default-deny for everything else.
policy := renderer.DenyNonLocalEgress().
    AllowOrigin(renderer.HostSuffix("cdn.example"), renderer.EgressMedia).
    AllowOrigin(renderer.ExactHost("docs.example"), renderer.EgressHyperlink)

html, err := renderer.RenderHTMLWithEgress(tree, sources, policy)
// islands: renderer.RenderWithIslandsAndEgress(tree, sources, islands, policy)
```

`renderer.PermissiveEgress()` permits every destination — correct for a
hand-authored tree where the author is the trust boundary, wrong for anything
that renders a decoded one. Naming it is deliberate: a grep for `permissive`
finds every host that widened its egress, in that host's own source.

A refused destination renders `about:blank#fuaran-egress-refused` plus a
`data-fuaran-egress-refused="<class>:<host>"` marker, so the refusal is visible
in the document rather than only in the logs. The marker value carries the class
and the host (or the scheme, or `local`) and **never the path or the query** —
the query string of a refused exfiltration attempt is the payload itself.

Five things about this host's adoption are declared rather than incidental:

- **No route class.** `EgressRoute` exists in the policy vocabulary, but this
  host is headless and static: it has no navigation runtime, emits no
  tree-declared route as a URL, and renders every action-bearing node inert. So
  there is no route call site to check here. The class stays in the vocabulary
  because a policy must be able to *speak* about a route it hands to a client.
- **No grid link column.** A bound `DataGrid` renders rich cell kinds
  (including `Link`) as their **text** projection — this host's inert server
  semantics — so no `href` is emitted from a grid cell and there is no
  egress call site there. If a grid cell ever emits a real `href`, it takes the
  `EgressHyperlink` class, like every other hyperlink.
- **A `download` link is still a hyperlink.** `EgressHyperlink` is the class
  even when `download` is set. The class names the **sink the browser reaches**,
  and flipping one boolean on a tree must not change which rule applies.
- **A refused URL is COLLAPSED at some call sites and DROPPED at others**, and
  which is which follows from whether the element can do without it. `Link`
  href, `Image` src and `Media` src collapse to the refusal URL and carry the
  marker — an `<img>` or a `<video>` must have a source. An `Image` `srcSet`
  candidate, a `Media` `poster` and an `Image` `expandable` anchor are dropped
  outright: a candidate has no such obligation and offering a rendition
  guaranteed to fail is worse than offering one fewer, a `<video>` with no
  poster shows its first frame while a poster at the refusal URL is a broken
  image over the player, and a link to the refusal URL is a dead affordance
  rather than an expansion. The image or player still renders, carrying its own
  refusal marker where the primary source was the one refused.
- **The two seams spell an UNSAFE url differently, on purpose.** At a node call
  site (`Link` href, `Image` src, `Media` src) a URL the *scheme floor* refuses renders the
  inert refusal URL plus an `unsafe-url` marker; inside a **markdown body** it
  keeps the bare `about:blank` it has always emitted. The markdown bytes are
  pinned by a cross-host corpus, and re-spelling them inside a change about
  egress would churn a shared contract — which is where a real divergence
  hides. The floor's own answer (`SanitizeURL` / `SanitizeURLOrBlank`) is
  unchanged either way.

One consequence worth stating because it surprises: a **protected email link**
(`protection: "email"`) needs a policy that permits non-network destinations.
`mailto:` is an egress channel — a body parameter carries arbitrary text off the
machine — and it has no host a rule can name, so `DenyNonLocalEgress()` refuses
it and the link renders as an ordinary refused anchor with **no address in the
output at all**. The narrowest widening is `DenyNonLocalEgress()` with
`AllowNonNetwork` set.

The **island hydrate payload is deliberately unfiltered**: it is the island
subtree's canonical wire JSON — the tree, not a rendering of it — and the client
that consumes it is a conformant host applying its own policy at its own
emission sites. Rewriting a destination inside the payload would hand the client
a tree that no longer round-trips.

Pinned by the corpus legs in `conformance/render_test.go`
(`TestMarkdownCorpus` certifies the seam; `TestMarkdownCorpusAmbient` and
`TestAmbientEgressAtTheNodeCallSites` certify that the ordinary entry points
*reach* it with no policy named) and the policy tests in
`renderer/egress_test.go`.

## Bound-grid posture — completeness

A `DataGrid` bound to data renders its **rows**, server-side. The `source` is
resolved through the same render-time compute path every other bound slot uses
(a `Transform` pipeline is evaluated by the certified `dataframe` evaluator; a
`Selection` / `Filter` default resolves), and the resolved rows are emitted as
the reference grid's own `<table class="fuaran-grid">` markup — the same element
shape and class vocabulary a conformant client renders.

That last part is what makes it more than a nicety here. The islands emission's
mismatch-freedom property holds because an island boundary's static children are
byte-identical to what the client re-renders into the wrapper; a placeholder
where the client draws a table is markup the client must *replace*, not attach
to. And on a genuinely no-JS surface — an email digest, an ops report, a crawler
— a row count is all the reader ever gets, while the host had the rows in hand.

One boundary remains, and it is declared rather than incidental. A column
projects its cell either **declaratively**, by `field` (a row property name that
rides the wire), or through a **host closure** (`value`) — and a closure does not
survive serialisation; it decodes as an opaque sentinel. So:

| Bound grid | Rendered |
|---|---|
| at least one `field`-projected column, source resolves to rows | the rows, as a `fuaran-grid` table (closure-projected cells empty) |
| no `field`-projected column (including no columns at all) | the `[Grid: N rows — hydrates client-side]` placeholder, with `N` the *resolved* row count |
| source does not resolve to rows | the same placeholder |

Rich cell kinds (`TonedPill`, `Checkbox`, `Link`, `Progress`, …) render their
**text** projection — this host's inert server semantics for every interactive
node, not a special case for grids. The line stays where Phase 651 drew it:
`render(tree, data) → bytes` is a pure function, the rendered grid is inert
markup, and sorting / paging / editing remain the client's. Pinned by the
bound-grid tests in `renderer/transform_test.go`.

### List-valued Transform params — what a static render shows with nothing selected

A `Transform` param whose source resolves to an **array** is a LIST param — the
multi-select chip's selection, read by the pipeline through the membership test's
`param` form (`{"$type":"in","expr":…,"param":"<name>"}`). This host resolves it
at render time, on the same completeness posture as every other bound slot, and
three rules govern it. All three are the wire format's; none is a Go choice.

- **Resolution is by SUBSTITUTION, never through the evaluation env.** Each bound
  occurrence is rewritten to the literal `in`/`items` form *before* the pipeline
  is evaluated. The evaluator itself resolves no param at all: one that reaches
  it still naming a param is a strict `UNBOUND_PARAM`, so a selection either
  scopes the rows correctly or refuses — there is no path to a silent pass.
- **An empty selection is UNBOUND, not an empty membership set.** Deselecting
  everything shows the **unfiltered** table, not an empty one: nothing selected
  is the absence of a constraint, not a constraint no row satisfies. It takes the
  same lenient prune an unset scalar chip already gets, so one rule covers both
  param kinds. A selection that *is* set and matches no row still renders empty —
  that is a real constraint, and the two cases are deliberately distinguished.
- **A kind mismatch reaches the strict refusal.** The scalar env never binds a
  list param and the list env never binds a scalar one, so a scalar bound to a
  name read as `in`/`param` — or a list bound to one read as a scalar `param` —
  substitutes nothing and refuses, rather than being coerced into a plausible
  and wrong scoping.

A param that names a `field` takes that one member of its source's value, so two
params read the two ends of one date range (`{"field":"from","from":…,"name":"since"}`).
A member that is absent or null is unbound, and its filter step is pruned; a member
that is a list is a list param. `renderer/transform_params_test.go` pins it over the
shared corpus family.

Reactivity is not part of this host's share of the rule, and the omission is the
library-not-a-runtime line rather than a gap: the chip-to-grid edge is derived
from the pipeline's params and lives wherever the selection is *held*, which is
never here. Pinned by `internal/core/dataframe/listparams_test.go` (the mechanism) and
`conformance/listparam_test.go` (the emitted rows, over the shared corpus
fixture).

## Server-driven hand-off — what the driver hands a client, and what it never holds

The bound-grid section above ends on "sorting / paging / editing remain the
client's". That sentence is easy to read as a limitation of the *renderer*. It is
not: it is a line that runs through the whole host, and the server-driven driver
is where a reader would most reasonably expect it to have been quietly crossed.
So, stated for each interactive verb the declarative grid + form vocabulary adds.

**The driver's total state is the tree plus the host's closure.** `Session` holds
a `wire.Node` and a `Handler`; `Connection` adds a frame sequence number and a
bounded replay buffer, which are *transport* state — what to resend after a
reconnect — and carry no UI meaning. There is no page cursor, no sort cursor, no
per-field validity or dirty set, no focus, no scroll position, and no per-user
model. A frame is the applied `TreeOp` list itself; a conformant client
re-renders by applying those ops with the same apply engine every host ships.

**Sorting, paging and cell-edit commits do not reach this driver at all.** The
event-legitimacy table (`legitimateEvents`) has no `DataGrid` entry, so a sort
click, a page change or an edit commit addressed to a grid is refused as
`IllegitimateEvent` before any handler runs. That is default-deny working as
designed rather than a gap, and it is the reference driver's table too — neither
host routes grid interaction through the live channel. What the client is handed
instead is the **declaration**: `sortable` per column, the grid's sort and page
state keys, the declared read-only columns and the edit destination all ride the
wire as data, and the *resolved initial state* — the declared sort applied, page
one resolved — is already in the emitted bytes. A host that wants a server
round-trip for a sort drives the corresponding State key from a node that does
take an event, which is a composition the vocabulary already supports.

**Form events do reach it, and the driver decides nothing about them.** A `Form`
accepts `submit`, `change` and `input`; the driver checks the node exists and the
event is legitimate, then hands the event to the host's `Handler`, applies
whatever ops come back, and refuses the step if any of them does not apply. It
runs no field rule. A `rule` declared on a form field — `format`, `pattern`, the
length bounds, a cross-field `compare` — is decoded, re-encoded and (for the
slots a control can honour) validated pre-emit, but it is **not enforced by this
driver**: enforcement is the host's decision function. This is a real divergence
from the reference driver, which re-checks declared rules server-side
unconditionally, and it is recorded rather than closed — see "Known gaps" below.

**Known gaps, named so their absence is a decision rather than a claim.** The
form projection draws a real control for `Choice`, `SegmentedChoice`, `Combobox`,
`Tokens`, `Rating`, `Color`, `Slider` and `Curve`. Every other field kind is a
generic labelled `<input>` with neither the control's `type` nor its `required`
state (a password `Text` has its `type`), and no kind emits its declared `rule` as HTML
constraint attributes, so adding rule attributes alone would put one constraint
on a control that models none of the others. And the driver has no server-side
re-check of field rules. Both are form-fidelity work, older and wider than the
rule vocabulary that made them visible.

## Chart-lowering posture — require-pre-lowered

A resolved `Drawing` node renders as first-party inline SVG on every host, this
headless one included. A raw `Chart` node is a *semantic* wire kind that must be
*lowered* to a `Drawing` before it can paint. `fuaran-go` takes the
**require-pre-lowered** posture: it does **not** lower `Chart → Drawing` in-host.
A `Chart` reaching the SSR boundary renders a **documented typed passthrough** — a
marked client-hydration placeholder (`fuaran-chart-ssr-placeholder` carrying
`data-fuaran-ssr-placeholder="Chart"`, a `data-fuaran-row-count`, and a visible
`[Chart: N rows — hydrates client-side]` fallback), **never a silent empty region**.

A go SSR consumer that wants a *rendered* chart either pre-lowers the `Chart` to a
`Drawing` upstream (which this renderer then paints as inline SVG), or lets a
conformant client render the emitted wire. This is the cheap posture and it fits the
host's headless-orchestrator role: go emits static output but paints no client-library
visualisation in-host (a chart hydrates client-side), so in-host lowering
would earn no pixel here — unlike the `fuaran-rs` WASM client, which *does* lower
in-host so its browser renderer reaches chart parity. The posture is contract, not
accident: it is pinned by `TestChartRequiresPreLoweredPosture` (`renderer/render_test.go`).
Demand-gated — revisit only if a go SSR consumer needs in-host lowering.

**Data-addressed annotations do not move it.** `ChartSpec.annotations` carries a
closed union — a horizontal `ReferenceLine` at a value, a vertical `EventMarker`
at an x address, and a shaded `RangeBand` over a pair on either axis — and it is
the first chart vocabulary whose lowering is stated as a *draw order* (bands
behind the grid, lines and markers in front of the series, labels last), so it
reads more like an instruction to draw than anything before it. This host still
does not: a raw `Chart` carrying annotations is the same typed passthrough, and a
pre-lowered `Drawing` carrying the annotation marks renders as ordinary inline
SVG. `TestChartAnnotationsDoNotMoveTheRequirePreLoweredPosture` pins both halves
— the second is what makes the first mean something, since a host that simply
*could not* draw annotations would pass the refusal on its own.

**Nor do the values a reader may drag.** `ChartSpec.handles` round-trips, and a chart
lowered elsewhere arrives as a `Drawing` whose own `handles` carry each value and the scale
it stands on. The page this host serves draws that chart whole, with no control on it and no
state key in it. The decoder refuses a number that is not finite and a date that names no
day, and the validator names a handle that could not be dragged (`FUARAN217`) and a scale
that could not be turned back into a value (`FUARAN216`), so an author is told here and not
by the client that leaves the handle out.

**Nor do the kinds drawn from what their rows hold.** `BoxPlot`, `RangeBar`, `Treemap` and
`Sankey` round-trip and pass through as every other chart does. The validator reads their
columns, and their rows where they are in the tree, and refuses (`FUARAN218`) in the words a
host that draws them does: a box out of order, a span that ends before it starts, a negative
tile, flows in a circle. `Choropleth`, a map of regions, is the same: its regions are read too,
wherever its rows are, and one with no ring to draw or a key it shares is refused.

**The CODEC leg is adopted, and that is a separate obligation.** The decoder
carries the slot structurally — so a conformant document round-trips
byte-for-byte — and refuses three things at the wire boundary: a non-finite
reference-line value or value-band end, an unparseable event date, and an
unordered value or date pair. Each is refused rather than normalised because an
annotation's address participates in the domain it addresses: a non-finite one
would take every gridline, tick and mark to NaN on whichever host *does* draw it,
and a typo'd date would drag that axis back to the epoch. Two category keys order
only through the rows, so that pair's order is the authoring path's question
rather than the wire's. Refusing here is not in tension with painting nothing:
this host is a codec host first, and what it hands a conformant client has to be
a document that client can draw.

## Retired wire vocabulary — the positional slot on `InsertChild` / `MoveNode`

`InsertChild` and `MoveNode` both **append**; `ReorderChildren` states order by naming
child ids. The integer `position` / `newPosition` these two ops once carried was removed
from the wire format, and this host **REFUSES** it: `WRONG_TYPE` at `$.position` /
`$.newPosition`, with a message naming `ReorderChildren`. Placing a node anywhere but
last is `Batch [InsertChild …, ReorderChildren …]`.

There was a migration window during which every host accepted and ignored the field so
the hosts could adopt independently. It is **closed**. How it closed is worth knowing,
because it is not the obvious thing: this decoder walks each op's schema table and never
looks at anything else, so *not reading* the ordinal **was** the tolerance — there was
never a read to delete. Closing the window therefore meant ADDING a refusal, not removing
an acceptance; a host that merely stopped mentioning the field would have gone on
accepting it forever, indistinguishable from one that had never adopted.

The refusal is **by name** and is the enumerated-near-miss narrowing of §2 rule 2: a
genuinely unknown key is still tolerated, because a slot a future profile may add must
stay addable. It is checked **before** the schema loop, so an op carrying both a retired
ordinal and another defect names the ordinal — identically ordered in every host, so
which defect surfaces first is deterministic. Certified by the corpus fixtures
`reject-op-insertchild-retired-position` / `reject-op-movenode-retired-newposition` and
pinned by `wire/retired_position_test.go`.

This host declares no stability policy yet (pre-1.0), so the change is
recorded here rather than in a `STABILITY.md` it does not have.

## Placement algebra and clone verbs — helpers, not wire

The consequence of the section above is that a caller who wants a node anywhere but
last has to derive the whole sibling permutation itself. A Go service composing
server-driven updates is exactly that caller, so `ops` ships the derivation once:

```go
target := ops.Target{ParentID: "sidebar", Placement: ops.Before("filters")}

op, err := ops.MoveOp(tree, "legend", target)   // re-parent or re-place
op, err = ops.PlaceOp(tree, node, target)       // placed insert
op, err = ops.NudgeOp(tree, "legend", -1)       // keyboard move-up / move-down
op, err = ops.DuplicateOp(tree, "card", target) // subtree clone, ids remapped
op, err = ops.PasteOp(tree, lifted, target)     // a subtree lifted from another tree
err = ops.CanPlace(tree, "legend", target)      // the pre-check, no dry-run apply
```

**These are helpers over the EXISTING op vocabulary — no wire change, no new
`TreeOp` case, and no new conformance-fixture family.** Every helper emits an
ordinary `InsertChild` / `MoveNode` / `ReorderChildren`, or a `Batch` of two of
them, and the emitted op passes the host's standard apply gate unchanged. The
reorder leg is **dropped** whenever appending already yields the wanted order, so
the common case stays one bare op rather than a Batch restating an order the tree
is already in.

Three things are worth knowing before calling them:

- **Refusals are typed and mirror the apply engine 1:1.** A `*PlaceError` carries
  a code that pre-states the apply-time refusal the emitted op would have met
  (`ParentNotFound`, `ChildlessKind`, `NodeNotFound`, `DuplicateNodeId`,
  `MoveIntoSelf`, `MoveIntoDescendant`). That correspondence is established by
  exhaustion rather than asserted: `ops/placement_test.go` sweeps every
  (node, destination) pair over a fixture tree and fails if the helper and the
  apply engine ever disagree about whether the move is legal. Nothing here panics.
- **An unknown anchor is REFUSED, not silently appended** — the one deliberate
  tightening. The only op that could honour an anchor which is not a post-op
  sibling is a `ReorderChildren` naming it, and the apply engine refuses that as
  `OrderingMismatch`; saying so before emission is friendlier than a rejection
  after it. Three refusals claim no apply-side counterpart and have none:
  `CannotNudgeRoot` and `NudgeOutOfRange` describe a nudge that yields no op at
  all, and `UnknownPlacement` is a Go-only shape defect — the zero `Placement` is
  reachable here where the reference host's closed union makes it unrepresentable,
  so it is refused rather than read as a synonym for `Last`.
- **The clone verbs take an injectable id strategy.** `DerivedIDs` (the default)
  mints `"<id>-copy"`, probing `-copy-2`, `-copy-3` past anything taken;
  `SequentialIDs(prefix)` is the deterministic-replay option, its sequence
  depending only on the prefix and the order of requests. Both are handed a
  predicate covering the target tree, the incoming subtree and ids minted earlier
  in the same remap, so a clone can never re-introduce the duplicate the remap
  exists to remove. The remap walks the **whole** traversal surface, not just
  layout children — a clone that kept an old id inside a `Switch` case would
  smuggle a duplicate past the tree-wide id contract.

Ids are rewritten; references to ids are not. A cloned subtree that names another
node by id (a teleport target, a fragment reference) keeps pointing where it
pointed, which is the reference host's behaviour and is the caller's to fix up
where it is not what was wanted.

## Typed actor on the DAG record — a re-addressing change

`dag.Record` carried a bare-string `UserID` until Phase 1144 replaced it with the typed
`Actor` the linear op-stream chain has carried since Phase 320 — the same
`HumanActor | AgentActor` value, in the same **pinned** canonical encoding
(`opstream.EncodeActor`), nested verbatim exactly as the `op` is. Top-level keys are
Ordinal-sorted, so `actor` sorts to the **front** where `userId` sat at the back. This
host adopts it in Phase 1168, byte-identical to the regenerated
`wire-format-fixtures/dag/` family.

**It re-addresses every DAG node.** The reference host folds the attribution member into
the DAG content address, so substituting a typed actor for a bare id changes the
pre-image — a pre-1144 `hash` is no longer reproducible and is not a valid parent link
for a post-1144 node. **Pre-1144 DAG addresses do not carry forward, and there is no
in-place upgrade for a persisted DAG.**

Decoding is deliberately **not** dual-read: a pre-1144 `userId` envelope is refused **by
name** rather than lifted to a `HumanActor`. A lift would mint a record carrying a stored
`hash` no host can reproduce, turning a clear refusal here into a silent verification
failure somewhere else. It is checked **before** the required-field sweep, so a record
carrying the retired member names it rather than reporting a bare missing `actor`. Every
malformed actor is likewise named and never defaulted — a non-object is `WRONG_TYPE`, a
missing `kind` or case field is `MISSING_FIELD`, and a `kind` outside the closed pair is
`UNKNOWN_DU_CASE`.

One encoder detail is load-bearing. The shared canonical encoder sorts **every** object's
keys, and the nested actor's member order is deliberately pinned rather than sorted — so
`EncodeDagRecord` assembles the outer object itself, taking each member's *value* from
that same shared encoder. Nothing re-implements canonical rendering; only the outer key
order is assembled, and `TestDagRecordTopLevelKeysAreOrdinalSorted` asserts it is still
Ordinal-sorted over a record carrying every optional member.

One thing this host does **not** do: it mints no DAG content address and verifies none.
The only pre-images `fuaran-go` computes are the linear chain's (`opstream`), so `Hash` is
an opaque string it round-trips. The reference pre-image and the exact member substitution
are recorded beside the type in `dag/dag.go`; a Go DAG addresser would be a new
capability, not part of this adoption.

Certified by the four `dag/` corpus fixtures (both actor cases — the family carries a
human and an agent deliberately) and pinned by `dag/dag_test.go`.

This host declares no stability policy yet (pre-1.0), so the change is recorded here
rather than in a `STABILITY.md` it does not have; the version advances `0.0.1-alpha` ->
`0.0.2-alpha`.

## Two number tokens refused at decode — Phase 2286

The corpus amended two decode answers when the reference host moved its parse onto the
substrate's token reader, and this host moved with it in the same change-set. Both tokens are
now `INVALID_JSON`:

- an **overflowing exponent** (`1e999`, `-1e999`), which read as an infinity (WIRE_FORMAT.md
  §20.2 row 7, amended). The wire has no non-finite float and §7's quoted sentinels are the one
  spelling of an infinity. An underflowing exponent (`1e-999`) still reads, as zero;
- an **integer token past 2^53** that is not the canonical float layout of the double it reads
  as (`9007199254740993`, a 19-digit identifier), which read as the nearest double (§2 rule 5,
  amended). The test is on the token, never the double, because 2^53 + 1 reads as 2^53; a token
  that IS a canonical layout (`10000000000000000`, the fixed-point layout of `1E+16`) still reads.

Neither token can be written by a conformant encoder, so the narrowing costs no conformant
document. Certified by the corpus fixtures `reject-json-number-overflow-exponent` and
`reject-json-integer-beyond-int53` (the lenient fixture that pinned the rounding is gone) and
pinned by `wire/determinism_test.go`.

This host declares no stability policy yet (pre-1.0), so the change is recorded here rather than
in a `STABILITY.md` it does not have; it rides the current unreleased version.

## A Mount's inputs are typed, and the fold reaches them — Phase 2701

A `Mount`'s `inputs` used to decode as an opaque JSON passthrough, so a `SlotArg` subtree inside
them was bytes this host carried and never read as a tree. They now decode by their table row, the
`Map<string, FragmentArg>` a `FragmentRef`'s `args` already decoded by: a slot input's `tree` is a
node, and every walk that visits a node held in a slot argument (a `FragmentRef`'s `args`, a
`Mount`'s `inputs`) now visits it — the apply engine's lookup (`ops`, so an op naming such a node
applies, as it does on the reference host) and the merge footprint's keyed walk (`merge`), per
WIRE_FORMAT.md §34.2.

**Conformance statement — additive.** A document re-encodes byte-identically as before (the
corpus round-trip legs are the check; a `Mount` with inputs is among their fixtures), and nothing
in a `Mount` stays opaque. What changes is reach: an op on a node held only in a `Mount`'s inputs
used to stop the fold before any judgement (`DeltaDoesNotApply`, the node not found), so a merge
the policy derives was refused and one it refuses was refused for the wrong reason. The fold now
answers as the policy does: it derives `fold-mount-input-insert`, and refuses
`fold-refusal-mount-input-tone`, `-disjoint` and `-delete-modify` with the committed envelopes.
The footprint reports more, never less: a host program that merged trees with a `Mount` may now
see a pair refused that it could not judge before. Certified by `conformance/fold_test.go` over
the corpus's `merge-conformance/` family, at corpus commit `0b2ec20`.

One input this host still reads as authored rather than as a tree: a value argument (`Int`,
`Float`, `Bool`, `Str`) holds no node, so the walks skip it. A `FragmentDecl`'s `holes` and
`effect` remain structural passthrough, as before — neither holds a node.

This host declares no stability policy yet (pre-1.0), so the change is recorded here rather than
in a `STABILITY.md` it does not have; it rides the current unreleased version.

## Layout

```
fuaran-go/
├── go.mod
├── doc.go             # package doc + Version
├── canonical/         # canonical-JSON primitives — number form + string escaping (forwards to internal/core)
├── dataframe/         # Compute-layer model, Transform evaluator + codec (forwards to internal/core; keeps the bounded parse)
├── function/          # function registry + capability model (forwards to internal/core; keeps the bounded parse)
├── internal/core/     # the Core twins behind a test-held import boundary — see CONTRIBUTING.md
├── wire/              # Node / TreeOp codec + structural model + DecodeError envelope
├── ops/               # tree-op apply engine — Apply / CanApply + typed ApplyError
├── validator/         # pre-emit default-deny structural validator
├── renderer/          # server-HTML + markdown + sanitiser + islands emission + reference CSS
├── serverdriven/      # server-driven driver + transport-neutral channel (SSE + stdlib WebSocket)
├── conformance/       # shared-corpus certification: all fixture legs + parity locks
├── run.ps1            # gofmt check -> go vet -> go build -> go test
├── LICENSE            # Apache-2.0
├── README.md
└── CLAUDE.md
```

## Build / verify

```powershell
.\run.ps1              # gofmt check -> go vet -> go build -> go test
.\run.ps1 -SkipTests   # fast-iteration switches: -SkipFormat / -SkipBuild / -SkipTests
```

Requires the Go toolchain (see `go.mod` for the pinned language floor). The
runtime host uses the **standard library only** — no third-party dependencies.

## Licence

Apache-2.0. See [`LICENSE`](LICENSE).

## An unchanged reorder writes nothing — Phase 2719

The merge footprint's reorder arm follows the reference host (WIRE_FORMAT.md §34.3): a
`ReorderChildren` whose list is its parent's child order in the tree it applies to (the same
ids, in the same order, of the same length) changes nothing where it applies, so it reads its
parent's `kind` and child-list slots and writes neither. Every op that changes the child list
writes one of those slots, so the reorder stays ordered against it: an append to the parent, a
removal or move of a listed child, and a real reorder of the same parent (replayed second, the
unchanged one would put its order back).

**Conformance statement — additive.** Two reorders of one parent that each restate the order
their own branch already holds used to be refused at the child-list slot; they now derive.
Nothing that derived changes. Certified by `conformance/fold_test.go` over the corpus's
`merge-conformance/` family (§34.6): it derives `fold-two-restated-orders` and refuses
`fold-refusal-two-reorders` and `fold-refusal-two-real-reorders` with the committed envelopes,
at corpus commit `5a9b4bb` (Phase 2732 since retired `fold-refusal-two-reorders`: that case now
derives, below). The same file pins that an unchanged reorder still conflicts with a
removal of a listed child and with an append to its parent. This host bundles no corpus
snapshot, so there is none to re-sync.

This host declares no stability policy yet (pre-1.0), so the change is recorded here rather than
in a `STABILITY.md` it does not have; it rides the current unreleased version.

## An unchanged reorder yields to a real one — Phase 2732

`merge.ReconcileFold` applies the yield rule of WIRE_FORMAT.md §34.3 before Core's conflict
report is read, as the reference host does: a top-level `ReorderChildren` that leaves its
parent's order as it was in the tree its own branch applies it to (the same ids, in the same
order, of the same length) is dropped from its delta when the other delta holds a top-level
`ReorderChildren` of the same parent that really changes the order on its own branch. The real
order survives, and the merge script records it for that parent, because a merge node's replay
still applies the yielded op in Core's drain order. `merge.YieldUnchangedReorders` exposes the
step. Nothing else yields: an unchanged reorder beside an append to its parent, a removal of a
child it lists, another unchanged reorder, or a reorder inside a `Batch` is judged as before.

**Conformance statement — additive.** An unchanged reorder beside a real reorder of the same
parent used to be refused; it now derives. Nothing that derived changes. Certified by
`conformance/fold_test.go` over the corpus's `merge-conformance/` family (§34.6), at corpus
commit `ff3b637`: it derives `fold-reorder-beside-restated-order`,
`fold-restated-order-beside-reorder` and `fold-append-restated-beside-reorder` to the fixtures'
bytes in both branch orders, still refuses `fold-refusal-two-real-reorders`, and reads the
manifest's `retiredFoldFixtures` (the retired `fold-refusal-two-reorders` is never a live id, and
its successors are). This host offers no precedence merge, so it does not read
`precedenceFixtures` and certifies nothing from that array.

## A theme manifest is read under §21.1's syntactic limits — Phase 2721

`thememanifest.Decode` reads a manifest under WIRE_FORMAT.md §21.1's syntactic limits — JSON
depth 256, string length 1,048,576 code points, array length and object members 100,000, and
document bytes 33,554,432 — the sentence the specification carries under the Phase 2133 byte law
(the node bounds do not apply: a manifest has no nodes). A manifest at each bound decodes; one past
it is refused as `LIMIT_EXCEEDED` at `$`, as a `*wire.DecodeError` naming the limit.

Two changes, measured before they were made:

- **Document bytes are now bounded.** A 33,554,433-byte manifest decoded. `Decode` now calls
  `wire.CheckDocumentBytes` (new, exported) before the parse allocates, as §21.7 requires.
  `wire.ParseBounded` bounds shape and not size, so a reader of untrusted text calls it first.
- **One loosening, on every reader.** The shared shape guard in `wire/limits.go` tested the depth
  bound on every value, scalars included, so a scalar at the bottom of a container 256 deep was
  refused, where §21.1 counts only `{` and `[`. Only a container is tested now. That guard serves
  `ParseBounded` (manifests, column pipelines, capability declarations, DAG records) and the node
  and op decoders, so each now accepts that document at the bound; one past it is still refused.

**Conformance statement — additive.** A manifest past the byte bound is refused where it was
accepted; a document whose deepest container is exactly 256 deep with a scalar inside is accepted
where it was refused. Nothing else moves. Pinned by `thememanifest/limits_test.go` (each bound,
at it and one past it, plus the code-point and UTF-8-byte units) and
`wire/limits_json_depth_test.go` (the depth edge on `ParseBounded` and the node decoder, and
`CheckDocumentBytes`). Host-local vectors, as §21.7 prescribes; there is no corpus snapshot to
re-sync. It rides the current unreleased version.

## One child enumeration, with the reach stated — Phase 2661

What a node's children are is answered in one place: `ops.Children(n, reach)`,
`ops.MapChildren(n, reach, f)` and the labelled `ops.Slots(n, reach)`, over the one slot list
`wire/idl` derives from the generated tables (`idl.NodeSlots`: each kind's list, arm, case-record
and argument-bag fields). A walk names the positions it descends through — `ops.ReachStructural`
(the ordered child lists), `ops.ReachKindHeld` (plus the kind's arms), `ops.ReachFragmentScope`
(plus `state.onLoading` / `state.onEmpty`) or `ops.ReachKeyed` (plus the envelope `fallback` and
slot arguments) — the reference host's reaches, in its canonical order. The eleven private walks
the host carried are gone; each reads one of these.

**Conformance statement — additive, with five reaches widened and one narrowed.** The copies
disagreed with the reference about reach, and each disagreement is now pinned by a test that failed
before:

- The apply engine (`ops`): node lookup, the structural ops' parent search and the §21 depth and
  count bounds now reach the envelope `fallback`, so an op addressed to a node held there applies,
  and a subtree nested past `MaxNodeDepth` there is refused `LimitExceeded`. `ops.FindNode` is the
  one exported lookup, tree first.
- `elicitation`: a contract may name a node held in a slot argument or a `fallback`.
- `serverdriven`: an event on a node held in a slot argument or a `fallback` reaches the handler,
  and the capability gate vets a `Mount` carried in another's slot input or a `fallback`.
- `validator`: the envelope `fallback` is validated, so a duplicate id there is reported.
- `renderer`: a fragment declared in an `ErrorBoundary`'s fallback, a state alternative or another
  fragment's body resolves.
- `aitools` — the one narrowing: `ChildNodes` / `ChildIDs` / `WalkNodes` and the searches over them
  read what the node's own kind holds (`ReachKindHeld`), as the reference's introspection does, so a
  `FragmentRef`'s or `Mount`'s slot argument is no longer listed as its child. `aitools.FindNode`
  now resolves through every position (`ops.FindNode`), so it also finds a node held in a state
  alternative or a `fallback`.

The island walk, the diff and the merge footprint already read the reference's reaches and are
unchanged. It rides the current unreleased version.

## Pre-emit findings and decode paths — Phase 2381

The corpus gained a `validate` family (WIRE_FORMAT.md §27.8.2) and §29.3 settled how a path names
an array element, and this host moved with both. Each move below is visible to a consumer that
matches a finding's or a refusal's path, count or severity:

- **An array element is `[i]`, in every validator path.** A finding under a list spells the index
  bracketed — `$.kind.children[1]`, `$.kind.fields[0].rule`, `….dependsOn[2]`, `….params[0].from` —
  where it was dotted (`children.1`, `fields.0.rule`). A dotted segment is a member name or a map
  key, written as the key stands (`$.accessibility.aria-hidden`, `….map.On time`, `….map.404`).
- **A defect inside an array-form `params` entry is at `params[i].from…`** (the decoder), where it
  was `params.<name>.from…`: the entry's index is its only name in a path. The map shorthand of
  `params` keeps the spelling it had.
- **The validator walks a node's positions in document order**: the envelope `fallback` before the
  kind, the kind's positions in their table order, then `state.onEmpty` and `state.onLoading`. "The
  first occurrence" of a repeated thing is the first in that order, so an id held by a node's
  `fallback` and by its child is now reported at the child.
- **A repeated thing is one finding at each occurrence after the first, located there.** A repeated
  id is one `FUARAN-DUP-ID` at each later node holding it (unchanged, and now pinned by the corpus).
  A repeated `Switch` match value is one `FUARAN082` at each later case that repeats it, at that
  case's `cases[i].match`, where it was one finding per repeated value at `….cases`: `x, x, x` is
  two findings.
- **`FUARAN083` (an empty `stateKey`) is a Warning**, as the defect vocabulary fixes it, where this
  host reported an Error. A switch on an empty key renders its default: a stuck page, not a
  refused one.

**What the `validate` leg compares, and what it does not.** The capability manifest declares the
family `covered`, and §27.7 gives that answer no qualifier, so the limit is stated here.
`conformance/validate_test.go` compares each finding's code, severity, node and node path with the
vector's: a finding of this host carries no node id, so its node is the deepest node its path
passes through, and that path must address the document in the §29.3 grammar. A node is an object
at a position the vocabulary declares to hold one (§27.8.2); a form field carries an `id` and a
`kind` and is not one, so a finding on a field is located at its `Form`. It does **not** compare:

- a code outside `validator-coverage.json`'s `implemented` set — those rows of a vector, and any
  such finding of this host, are left out on both sides, as §27.8.2 says;
- the part of a finding's path below its node (`.stateKey`, `.cases[2].match`): a vector states
  the node's path only;
- the message, which is diagnostic prose per host.

It rides the current unreleased version.

## The number text of a figure, and the field it reads — Phase 3300

A figure is a Metric's value, trend and comparisons, a LabelValueRow's value and a formatted grid
cell. **Its number text changed**: it is now the text WIRE_FORMAT.md §27.8.2's `formatting` family
states, byte for byte, and `conformance/formatting_test.go` draws every vector in all five places.
A consumer that compares rendered markup sees it move:

| Figure | Before | Now |
|---|---|---|
| 2800581.337, no format | `2.800581337e+06` | `2800581.337` |
| 1234 to three significant digits | `1.23e+03` | `1230` |
| 83.125 to two places | `83.12` | `83.13` |
| a negative zero to two places | `-0.00` | `0.00` |
| an infinity | `+Inf` | `Infinity` |

A `decimals` or `digits` outside the range JavaScript takes (0 to 100, 1 to 100) draws at the
nearest end of it. A plain text slot keeps the number text it had.

A figure also shows more of what it reads:

- **A decimal cell** draws at its nearest float, where it drew the em-dash. A grid's `rowTotal` reads
  a whole decimal the same way. A decimal past the float range still draws the em-dash.
- **A Metric's field** (§3.6.27, read site 3): its unit follows the figure under no format, `None`,
  `Number` and `SignificantDigits` (`1.5 km`), and its label, or its name where it states only a
  unit, is the caption where the Metric's `label` resolves empty. The section's other three read
  sites (a grid header, an axis title, an accessible name) are not drawn by this host yet.

It rides the current unreleased version.

## The options of a choice field — Phase 3301

A form's `Choice` and `SegmentedChoice` fields **now show their options**, where each drew an empty
text box. A consumer that compares rendered markup sees both move:

| Field | Now |
|---|---|
| `Choice` | a `<select class="fuaran-form-select">`: a first option `—` that holds no value, then the options |
| `SegmentedChoice`, horizontal (the default) | a `role="radiogroup"` of `role="radio"` buttons with one tab stop |
| `SegmentedChoice`, vertical | a `<fieldset>` of native radios |

The option the field's value names is the chosen one. A value that no option offers chooses none. A
required `Choice` carries `required`; a required `SegmentedChoice` says so in its label. A field with
no `value` slot reads the state its own id names, as every field does.

All the option lists (`Select`, `Combobox`, `Tokens` and these two) are now read in one place, and
**a source that could not cross the wire** (`"<opaque>"`, WIRE_FORMAT.md §5) offers no option in any
of them, where a `Select`, a `Combobox` and a `Tokens` field each offered one named `<opaque>`.

It rides the current unreleased version.

## The dispatch gate refuses disabled and unshown nodes — Phase 3354

`serverdriven.Session.Step` now checks whether the target node is **shown** and **enabled** against
the session's current `renderer.BindingSources` before event legitimacy and before running the host
handler (check order: existence -> shown -> enabled -> event -> payload -> host policy):

- **Shown:** refuses events targeting a node whose own or ancestor `visible` resolves to `false`, or
  sitting inside a closed `Disclosure`, a closed `Modal`, an inactive `Tabs` panel (`activeTag` /
  `tabTags`, then `activeIndex`), an inactive `Stepper` step, an untaken `Switch` branch (`match` or
  `when` predicate, else `default`), or a zero-paint `FragmentDecl` body. A closed `Disclosure`,
  `Tabs`, or `Stepper` node itself stays interactive; envelope `fallback` / `state` alternatives on a
  visible node remain reachable.
- **Enabled:** refuses events targeting a disabled `Button`, `Select`, `Form`, `FileUpload`, or
  `Toggle`, or a `Tabs` click targeting a disabled `tabHeaders` entry.
- **Rejection reason (breaking on exhaustive switches over `serverdriven.RejectReason`):** adds
  `serverdriven.ReasonNodeUnavailable` (`"NodeUnavailable"`), carrying the target `NodeID` and a
  log-safe detail message. `Session` gains `WithSources` and `WithSourcesProvider` so hosts thread
  live state into the gate.

This host declares no stability policy yet (pre-1.0), so the change is recorded here and in `doc.go`
rather than in a `STABILITY.md` it does not have; it rides the current unreleased version.
