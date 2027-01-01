// Package fuarango is the Go host of the Fuaran UI wire format — a
// dependency-light, idiomatic-Go reference implementation of the canonical-JSON
// contract a Go service or AI orchestrator needs to read, write, and drive
// Fuaran UI trees.
//
// fuaran-go is a sibling reference implementation, not a transpile of any other
// host: it is built to the language-neutral wire-format specification
// (WIRE_FORMAT.md) and certified against the shared conformance corpus. See
// README.md and CLAUDE.md.
//
// Status: the full headless host stack is shipped — the wire codec
// (byte-identical round-trip, six-code rejects, lenient-accept normalisation),
// the ops apply engine (the 11-op reducer with typed recoverable errors and a
// dry-run), the pre-emit validator (default-deny by shape), the renderer
// (server-HTML with the reference class vocabulary, the corpus-pinned
// deterministic markdown renderer, and islands partial-hydration emission),
// and the server-driven driver (a transport-neutral live channel — SSE + a
// stdlib WebSocket backend — carrying canonical TreeOp frames with per-frame
// Seq and reconnect-replay).
package fuarango

// Version is the pre-release version of the fuaran-go host.
//
// 0.0.6-alpha also carries Phase 3354, BREAKING on the serverdriven reject
// reason vocabulary: serverdriven.RejectReason gains ReasonNodeUnavailable
// ("NodeUnavailable"), and Session.Step enforces the six-step inbound gate
// order (existence -> shown -> enabled -> event -> payload -> host policy).
// Events addressed to nodes hidden via visible=false or sitting inside a closed
// Disclosure or Modal, an inactive Tabs panel or Stepper step, an untaken
// Switch branch, or an unexpanded FragmentDecl, as well as events addressed to
// disabled controls (Button, Select, Form, FileUpload, Toggle) or a disabled
// Tabs header, are refused with ReasonNodeUnavailable carrying the node id
// before the host handler runs. Session gains WithSources and
// WithSourcesProvider so hosts supply live renderer.BindingSources for gate
// evaluation, and renderer exports read-only ResolveBool, ResolveInt,
// ResolveScalarText, IsNodeVisible, SwitchSelector, and SelectSwitchCase. A
// consumer switching exhaustively over serverdriven.RejectReason adds a case
// for ReasonNodeUnavailable. It rides the untagged draft, which already carries
// a compile-breaking class.
//
// 0.0.6-alpha also carries Phase 2413, WIRE-VISIBLE and rides the announced
// breaking cut: `Select.multiple` joins the omit-at-default rule. Its regenerated
// wire/idl row declares the default `false`, so an explicit `"multiple":false`
// decodes as a single-select (a §16 lenient accept,
// lenient/lenient-2413-select-multiple-false.json) and re-encodes WITHOUT the
// member, reversing Phase 1962's emitted-as-authored ruling below. No exported
// signature moves.
//
// 0.0.6-alpha also carries the Phase 2740 COMPILE-BREAKING raise of the
// capability twin to Core 0.43.0: a capability declares its result.
// function.Capability gains Result (a function.Returns: ReturnsValue(space), or
// ReturnsNothing() for a call made for its effect) and function.NewCapability
// takes it as a fourth argument. The declaration's `result` member is REQUIRED
// on the wire — `{"$type":"nothing"}` or a value space — so a pre-0.43.0
// declaration is refused (a function.DeclarationError, MissingField at
// result), and a result space that admits no value is refused at read
// (OutOfRange at result) and at registration (illFormedCapability with
// emptyResult or nonFiniteResult). The capability pipeline type check arrives
// with it (function.TypeCheckPipeline): an invoke's declared output must admit
// its capability's result, and a capability that answers nothing is no
// pipeline node (pipelineOutputContradicts). Conformance is the corpus's
// capabilityLaws family at its 0.43.0 stamp. It rides the untagged draft,
// which already carries a compile-breaking class.
//
// 0.0.6-alpha also carries Phase 2207, WIRE-VISIBLE: an embedded source's schema
// entry may state a `unit`, `label`, `description` and `ext` (WIRE_FORMAT
// §3.6.26). dataframe.SchemaEntry gains the four members (a nil member is one
// the entry does not state), the decoder reads and validates them — a unit is
// parsed by the new unit-algebra port (dataframe.ParseUnit) and written back as
// its one canonical text, an unparseable one refused MALFORMED_SHAPE — and the
// encoder writes the stated members only, so an entry without metadata keeps
// its bytes. The schema operations those members move arrive with them:
// SchemaFingerprint, DiffSchema / PatchSchema / EncodeSchemaDelta (the delta's
// `amended`) and ClassifySchema. A positional SchemaEntry literal no longer
// compiles; keyed ones are untouched. Conformance is the corpus's fieldLaws
// family. It rides the untagged draft, which already carries a
// compile-breaking class.
//
// 0.0.6-alpha also carries Phase 2300's first rule and Phase 1962, both
// WIRE-VISIBLE: a field holding its declared default is omitted from the
// canonical form on every kind (fifteen rows moved to omit-at-default in the
// corpus IDL — Flex.wrap, Link.download, List.ordered, CodeBlock.lineNumbers /
// copyable / highlightLines, FormField.required, FileUpload.multiple,
// Modal.dismissable, Heading / Image / Badge / Button variant,
// SegmentedChoice.orientation, Stepper.activeStep), read from the regenerated
// wire/idl rows, so an explicit default normalises away on decode and an
// UpdateProp that sets a member to its default stores the absent member; and a
// multi-select Select carries `values` and no `value` (a single-select without
// `value` is MISSING_FIELD; a decoded multi-select `value` is dropped), while
// `Select.multiple` is an ordinary optional member emitted as authored.
// FileUpload.onSelect and Stepper.onSelect are optional closures, written only
// when present. Every decoder still accepts the explicit forms. It rides the
// untagged draft: no exported signature moves.
//
// 0.0.6-alpha also carries the Phase 2001 BREAKING additions to the dataframe
// model's closed unions: the column type set gains `decimal` (an exact decimal,
// each cell its canonical text), the cell union gains the decimal cell, the
// expression union gains Quotient and Rounded (with the seven rounding modes),
// the transform union gains Intersect and Except, and the aggregate set gains
// countDistinct. A consumer switching exhaustively over any of them has a case
// to add. Two behaviours move with them: a derived or unpivoted column is now
// typed by its expression wherever the schema decides it (an empty or all-null
// frame included), and cells spanning two types no widening relates, or a
// float beside a decimal, are refused rather than typed by the first present
// cell. The capability twin also raises to Core 0.39.0's semantics: the
// determinism label is a set of factors, arguments are read strictly, and a
// declaration passes an admission gate. Conformance is the corpus's
// transformLaws, decimal and capabilityLaws families. It rides the untagged
// draft, which already carries a compile-breaking class.
//
// 0.0.6-alpha also carries the Phase 2172 BEHAVIOUR change to ops.Apply: an op
// whose result holds an id the op installed more than once is refused with
// DuplicateNodeId. A ReplaceRoot whose payload repeats an id, an EditNode or
// UpdateState whose new nodes collide with the tree, and an InsertChild whose
// subtree repeats an id within itself were each accepted before, leaving every
// later id-addressed op ambiguous. The check reads the result and charges the op
// only for what it installed, so restating a node the op replaces still applies
// and a duplicate already in the tree is not the op's; LimitExceeded takes
// precedence, and a Batch is checked once, on its result. Conformance is the
// corpus's apply/duplicate-ids-apply.json family. It rides the untagged draft:
// the draft already carries a compile-breaking class, and no exported signature
// moves.
//
// 0.0.6-alpha also carries the Phase 1663 COMPILE-BREAKING change to
// renderer.BindingSources: the bare map[string]wire.Value becomes a STRUCT whose
// Values member is that map, beside two host members the type had nowhere to
// carry — Now (the host instant, an ISO-8601 UTC string) and Locale (the ambient
// BCP-47 tag). Every exported entry point keeps its signature textually
// (RenderHTML, RenderHTMLWithEgress, RenderWithIslands, RenderWithIslandsAndEgress,
// WithStateSeeds all still take a BindingSources); what does not compile is a
// call site that CONSTRUCTED one as a map literal or INDEXED one directly —
// renderer.Sources(map[string]wire.Value{…}) lifts a bare map, and
// sources.Values[k] replaces sources[k]. The zero value behaves exactly as the
// old nil map did.
//
// What it buys: Binding.Now and Format.Since RENDER on this host for the first
// time. Both were decoded faithfully and resolved to nothing — Now fell through
// the identity-key lookup, and Format was unrendered entirely, with the Since arm
// in formatNumber returning the empty string and a comment saying there was
// nowhere for the instant to live. Now resolves the host instant, grain-truncated
// (Second / Minute / Hour / Day) BEFORE anything projects it; Format renders the
// three locale-INDEPENDENT cases (Since, RelativeTime, Duration) and resolves the
// four locale-database ones (Number, Currency, Percent, DateTime) to absence exactly
// as before. ResolveLocaleTag is the new exported seam for the Explicit-wins
// LocaleSource precedence, for a host that wants to render those four itself.
//
// An unset or unreadable instant resolves the slot to ABSENCE, never to a value:
// a relative time computed against an invented "now" is a confidently wrong
// answer, and a raw epoch integer where a reader expects "3 hours ago" is worse.
// It is not the Phase 1667 error channel either — the document is answerable,
// the host simply furnished no clock, which is the same fact as an unwritten
// Query. Conformance is the corpus's render-text family (render-text.json, named
// by the manifest's renderText pointer): every vector pins a fixture, the host
// sources and the exact text this host must produce.
//
// It rides 0.0.6-alpha rather than advancing because that draft is untagged and
// already carries a compile-breaking class; the number is what tells a consumer
// what adopting it costs, and this change costs exactly what that entry already
// says.
//
// 0.0.6-alpha carries the Phase 1667 COMPILE-BREAKING change to the renderer's
// exported entry points: renderer.RenderHTML and renderer.RenderHTMLWithEgress
// answer (string, error) where they answered a bare string. The error is a
// binding-resolution error and rides ALONGSIDE the HTML rather than instead of
// it — the render is a pure function of the tree and always completes — and it
// is non-nil only where the document asked for something no decoded tree can
// answer: today exactly Binding.Computed, which WIRE_FORMAT.md §5 says resolves
// to an error naming its replacements and never to a value. Classify it with
// errors.Is against renderer.ErrDecodedComputed. renderer.RenderWithIslands and
// RenderWithIslandsAndEgress are UNCHANGED in shape — they already answered
// (string, error) — and now report the same class through it. An unevaluable
// pipeline (an unbound Transform param, an ambiguous non-1×1 scalar result) is
// deliberately NOT reported: that is the renderer unable to answer, it renders
// as the slot's empty state exactly as before, and keeping the error narrow is
// what makes it worth checking.
//
// It advances the version rather than riding 0.0.5-alpha because the class is
// higher: that entry describes a re-encode difference every caller still
// compiles against, and this one does not compile.
//
// 0.0.5-alpha carries the Phase 1585 WIRE-VISIBLE change to TabsSpec.activeIndex,
// the second half of the same phase: the member is omit-at-default at the
// identity Static 0, so this host stops emitting it for a tab strip opening on
// its first tab and drops it on decode when a document spells it out. Every
// pre-1585 document still decodes to the same tree — absence already meant
// Static 0 here — but it now re-encodes one member shorter, so a caller
// comparing its own stored bytes against a fresh encode of the same tab strip
// will see the difference. Any other binding is unaffected, including a Static
// carrying a different index and every State / Filter / Selection / Query form.
//
// 0.0.4-alpha carries the Phase 1585 WIRE-VISIBLE change to ChartSpec.stacked:
// the member is omit-at-default (false), so this host stops emitting it for a
// grouped chart and drops it on decode when a document spells it out. Every
// pre-1585 document still decodes to the same tree — absence already meant
// false here — but it now re-encodes one member shorter, so a caller comparing
// its own stored bytes against a fresh encode of the same chart will see the
// difference. Charts with stacked true are unaffected.
//
// 0.0.3-alpha is ADDITIVE over 0.0.2-alpha: the ChartSpec.annotations slot and
// its three wire refusals (a non-finite address, an unparseable event date, an
// unordered pair). A pre-1490 document decodes and re-encodes byte-for-byte as
// before, and the require-pre-lowered chart posture is unmoved.
//
// 0.0.2-alpha carries the Phase 1168 BREAKING change to the DAG record surface:
// dag.Record's bare UserID becomes the typed Actor, and pre-1144 DAG content
// addresses do not carry forward. Recorded in README.md — this host declares no
// STABILITY.md.
const Version = "0.0.6-alpha"
