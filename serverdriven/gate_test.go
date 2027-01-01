package serverdriven

import (
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// A tree whose root Box holds a Button. The handler inserts a Mount declaring
// capabilities; the gate decides whether the mount reaches the tree.
const gateTreeJSON = `{"id":"root","kind":{"$type":"Box","children":[` +
	`{"id":"inc","kind":{"$type":"Button","label":"+","onClick":{"$type":"Navigate","route":"/noop"},"variant":"Primary"}}` +
	`],"layout":{"$type":"Flex","direction":"Vertical","wrap":false},"role":"Group"}}`

// mountOp is an InsertChild introducing a Mount that declares the given
// capabilities — the shape the gate exists to vet.
func mountOp(t *testing.T, capabilities ...string) wire.Obj {
	t.Helper()
	quoted := make([]string, len(capabilities))
	for i, c := range capabilities {
		quoted[i] = `"` + c + `"`
	}
	childJSON := `{"id":"guest","kind":{"$type":"Mount","capabilities":[` +
		strings.Join(quoted, ",") +
		`],"channel":{"direction":"OutOnly"},"onBubble":"noop","scopeId":"s1"}}`
	opJSON := `{"$type":"InsertChild","child":` + childJSON + `,"parentId":"root"}`
	op, err := wire.DecodeOp(opJSON)
	if err != nil {
		t.Fatalf("DecodeOp: %v", err)
	}
	return op
}

func gateSession(t *testing.T, op wire.Obj) *Session {
	t.Helper()
	return NewSession(mustDecodeNode(t, gateTreeJSON), func(tree wire.Node, ev Event) ([]wire.Obj, error) {
		return []wire.Obj{op}, nil
	})
}

func TestGateDeniesAnUngrantedMount(t *testing.T) {
	// The Go driver applied whatever the handler returned. A handler that
	// computes an op from client-supplied values could therefore mount a guest
	// declaring capabilities the host never granted, and the sibling Rust host
	// refused exactly this.
	session := gateSession(t, mountOp(t, "net.fetch", "storage.write")).
		WithCapabilityGate(NewCapabilityGate("storage.write"))

	emitted, reject := session.Step(Event{NodeID: "inc", Event: "click"})

	if reject == nil {
		t.Fatalf("ungranted mount was applied: %d ops", len(emitted))
	}
	if reject.Reason != ReasonCapabilityDenied {
		t.Errorf("reason = %q, want %q", reject.Reason, ReasonCapabilityDenied)
	}
	if len(reject.MissingCapabilities) != 1 || reject.MissingCapabilities[0] != "net.fetch" {
		t.Errorf("missing = %v, want exactly [net.fetch] — the granted one must not be named",
			reject.MissingCapabilities)
	}
	// The tree is untouched: a refused step mutates nothing.
	if _, found := ops.FindNode(session.Tree(), "guest"); found {
		t.Error("the refused mount reached the tree")
	}
}

func TestGateAllowsAFullyGrantedMount(t *testing.T) {
	// A gate that denied everything would be a liveness bug wearing a security
	// fix's clothes.
	session := gateSession(t, mountOp(t, "net.fetch")).
		WithCapabilityGate(NewCapabilityGate("net.fetch"))

	emitted, reject := session.Step(Event{NodeID: "inc", Event: "click"})
	if reject != nil {
		t.Fatalf("granted mount refused: %+v", reject)
	}
	if len(emitted) != 1 {
		t.Fatalf("ops = %d, want 1", len(emitted))
	}
	if _, found := ops.FindNode(session.Tree(), "guest"); !found {
		t.Error("the granted mount did not reach the tree")
	}
}

func TestGateVetsInsideABatch(t *testing.T) {
	// Batch is where a gate that only looked at the top-level op would be
	// bypassed by one extra level of nesting.
	inner := mountOp(t, "net.fetch")
	batch := wire.Obj{Tag: "Batch", Fields: map[string]wire.Value{
		"ops": wire.Arr{inner},
	}}
	session := gateSession(t, batch).WithCapabilityGate(NewCapabilityGate())

	_, reject := session.Step(Event{NodeID: "inc", Event: "click"})
	if reject == nil || reject.Reason != ReasonCapabilityDenied {
		t.Fatalf("a Batch-wrapped ungranted mount was not refused: %+v", reject)
	}
}

func TestNoGateLeavesBehaviourUnchanged(t *testing.T) {
	// The gate is opt-in on this host: a session built without one behaves as
	// it always has, so turning it on stays a deliberate act rather than a
	// silent runtime break for every shipped host.
	session := gateSession(t, mountOp(t, "net.fetch"))

	_, reject := session.Step(Event{NodeID: "inc", Event: "click"})
	if reject != nil {
		t.Fatalf("a gate-less session refused: %+v", reject)
	}
}

func TestAuditMountsNamesEachMountsVerdict(t *testing.T) {
	tree := mustDecodeNode(t, `{"id":"root","kind":{"$type":"Box","children":[`+
		`{"id":"a","kind":{"$type":"Mount","capabilities":["net.fetch"],"channel":{"direction":"OutOnly"},"onBubble":"n","scopeId":"s1"}},`+
		`{"id":"b","kind":{"$type":"Mount","capabilities":["storage.write"],"channel":{"direction":"OutOnly"},"onBubble":"n","scopeId":"s2"}}`+
		`],"layout":{"$type":"Flex","direction":"Vertical","wrap":false},"role":"Group"}}`)

	decisions := NewCapabilityGate("net.fetch").AuditMounts(tree)
	if len(decisions) != 2 {
		t.Fatalf("decisions = %d, want 2", len(decisions))
	}
	if decisions[0].NodeID != "a" || !decisions[0].Allowed() {
		t.Errorf("mount a = %+v, want allowed", decisions[0])
	}
	if decisions[1].NodeID != "b" || decisions[1].Allowed() {
		t.Errorf("mount b = %+v, want denied", decisions[1])
	}
}

// ── The recover boundary ───────────────────────────────────────────────────

func TestPanickingHandlerIsRefusedNotPropagated(t *testing.T) {
	// Step's doc said "Never panics" while a panicking handler propagated —
	// on the WebSocket transport, straight out of a goroutine net/http does
	// not recover, ending the process.
	session := NewSession(mustDecodeNode(t, gateTreeJSON), func(tree wire.Node, ev Event) ([]wire.Obj, error) {
		panic("the host handler dereferenced something it should not have")
	})

	var recoveredNode string
	var recoveredValue any
	session.WithOnHandlerPanic(func(nodeID string, r any) {
		recoveredNode, recoveredValue = nodeID, r
	})

	emitted, reject := session.Step(Event{NodeID: "inc", Event: "click"})

	if reject == nil {
		t.Fatalf("a panicking handler produced %d ops and no reject", len(emitted))
	}
	if reject.Reason != ReasonHandlerPanicked {
		t.Errorf("reason = %q, want %q", reject.Reason, ReasonHandlerPanicked)
	}
	// The panic value goes to the HOST, not into a message bound for a client:
	// a panic string can carry whatever the handler was holding.
	if strings.Contains(reject.Message, "dereferenced") {
		t.Error("the reject message leaked the panic value to the client")
	}
	if recoveredNode != "inc" || recoveredValue == nil {
		t.Errorf("panic sink got (%q, %v), want the node id and the recovered value",
			recoveredNode, recoveredValue)
	}
	// The connection survives and the tree is untouched.
	if _, found := ops.FindNode(session.Tree(), "guest"); found {
		t.Error("the tree advanced through a panicking handler")
	}
}

func TestPanickingHandlerWithNoSinkStillRefuses(t *testing.T) {
	// The recover boundary must not depend on the host having registered a
	// sink — the default path is the one that carries the process.
	session := NewSession(mustDecodeNode(t, gateTreeJSON), func(tree wire.Node, ev Event) ([]wire.Obj, error) {
		panic("boom")
	})
	_, reject := session.Step(Event{NodeID: "inc", Event: "click"})
	if reject == nil || reject.Reason != ReasonHandlerPanicked {
		t.Fatalf("reject = %+v, want a HandlerPanicked refusal", reject)
	}
}

// ── Phase 3354: disabled controls and unshown/hidden subtrees ────────────────

func noopSession(t *testing.T, treeJSON string) (*Session, *int) {
	t.Helper()
	calls := 0
	s := NewSession(mustDecodeNode(t, treeJSON), func(tree wire.Node, ev Event) ([]wire.Obj, error) {
		calls++
		return nil, nil
	})
	return s, &calls
}

func TestGateDisabledButton(t *testing.T) {
	const staticDisabled = `{"id":"btn","kind":{"$type":"Button","disabled":{"$type":"Static","value":true},"label":"Save","onClick":{"$type":"Navigate","route":"/save"}}}`
	s, calls := noopSession(t, staticDisabled)
	_, reject := s.Step(Event{NodeID: "btn", Event: "click"})
	if reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "btn" {
		t.Fatalf("static disabled button: reject = %+v, want ReasonNodeUnavailable for btn", reject)
	}
	if *calls != 0 {
		t.Fatalf("handler ran %d times on disabled button", *calls)
	}

	const staticEnabled = `{"id":"btn","kind":{"$type":"Button","disabled":{"$type":"Static","value":false},"label":"Save","onClick":{"$type":"Navigate","route":"/save"}}}`
	s2, calls2 := noopSession(t, staticEnabled)
	if _, reject := s2.Step(Event{NodeID: "btn", Event: "click"}); reject != nil {
		t.Fatalf("enabled button refused: %+v", reject)
	}
	if *calls2 != 1 {
		t.Fatalf("handler ran %d times on enabled button, want 1", *calls2)
	}

	// State-bound disabled toggled via WithSourcesProvider.
	const stateDisabled = `{"id":"btn","kind":{"$type":"Button","disabled":{"$type":"State","defaultValue":false,"key":"btn.locked"},"label":"Save","onClick":{"$type":"Navigate","route":"/save"}}}`
	locked := true
	s3, calls3 := noopSession(t, stateDisabled)
	s3.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"btn.locked": wire.Bool(locked)})
	})
	if _, reject := s3.Step(Event{NodeID: "btn", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("state-disabled button: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	locked = false
	if _, reject := s3.Step(Event{NodeID: "btn", Event: "click"}); reject != nil {
		t.Fatalf("state-enabled button refused: %+v", reject)
	}
	if *calls3 != 1 {
		t.Fatalf("handler ran %d times, want 1", *calls3)
	}
}

func TestGateDisabledSelect(t *testing.T) {
	const disabledSel = `{"id":"sel","kind":{"$type":"Select","disabled":{"$type":"Static","value":true},"label":"Pick","source":{"$type":"Static","value":[{"label":"A","value":"a"}]},"value":{"$type":"State","key":"choice"}}}`
	s, calls := noopSession(t, disabledSel)
	if _, reject := s.Step(Event{NodeID: "sel", Event: "change", Payload: `{"value":"a"}`}); reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "sel" {
		t.Fatalf("disabled select: reject = %+v, want ReasonNodeUnavailable for sel", reject)
	}
	if *calls != 0 {
		t.Fatalf("handler ran on disabled select")
	}

	const enabledSel = `{"id":"sel","kind":{"$type":"Select","disabled":{"$type":"Static","value":false},"label":"Pick","source":{"$type":"Static","value":[{"label":"A","value":"a"}]},"value":{"$type":"State","key":"choice"}}}`
	s2, calls2 := noopSession(t, enabledSel)
	if _, reject := s2.Step(Event{NodeID: "sel", Event: "change", Payload: `{"value":"a"}`}); reject != nil {
		t.Fatalf("enabled select refused: %+v", reject)
	}
	if *calls2 != 1 {
		t.Fatalf("handler ran %d times, want 1", *calls2)
	}
}

func TestGateDisabledForm(t *testing.T) {
	const disabledForm = `{"id":"frm","kind":{"$type":"Form","disabled":{"$type":"Static","value":true},"fields":[],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	s, calls := noopSession(t, disabledForm)
	if _, reject := s.Step(Event{NodeID: "frm", Event: "submit"}); reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "frm" {
		t.Fatalf("disabled form submit: reject = %+v, want ReasonNodeUnavailable for frm", reject)
	}
	if *calls != 0 {
		t.Fatalf("handler ran on disabled form")
	}

	const enabledForm = `{"id":"frm","kind":{"$type":"Form","disabled":{"$type":"Static","value":false},"fields":[],"onSubmit":{"$type":"Chain","ops":[]},"submitLabel":"Go"}}`
	s2, calls2 := noopSession(t, enabledForm)
	if _, reject := s2.Step(Event{NodeID: "frm", Event: "submit"}); reject != nil {
		t.Fatalf("enabled form submit refused: %+v", reject)
	}
	if *calls2 != 1 {
		t.Fatalf("handler ran %d times, want 1", *calls2)
	}
}

func TestGateDisabledFileUploadAndToggle(t *testing.T) {
	const disabledUpload = `{"id":"up","kind":{"$type":"FileUpload","accept":[],"disabled":{"$type":"Static","value":true},"label":"Attach"}}`
	s, _ := noopSession(t, disabledUpload)
	if _, reject := s.Step(Event{NodeID: "up", Event: "change"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("disabled FileUpload: reject = %+v, want ReasonNodeUnavailable", reject)
	}

	const enabledUpload = `{"id":"up","kind":{"$type":"FileUpload","accept":[],"disabled":{"$type":"Static","value":false},"label":"Attach"}}`
	s2, calls2 := noopSession(t, enabledUpload)
	if _, reject := s2.Step(Event{NodeID: "up", Event: "change"}); reject != nil {
		t.Fatalf("enabled FileUpload refused: %+v", reject)
	}
	if *calls2 != 1 {
		t.Fatalf("handler ran %d times, want 1", *calls2)
	}

	const disabledToggle = `{"id":"tog","kind":{"$type":"Toggle","disabled":{"$type":"Static","value":true},"label":"Flag","value":{"$type":"State","key":"f"}}}`
	s3, _ := noopSession(t, disabledToggle)
	if _, reject := s3.Step(Event{NodeID: "tog", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("disabled Toggle: reject = %+v, want ReasonNodeUnavailable", reject)
	}
}

func TestGateClosedDisclosure(t *testing.T) {
	const closedDisc = `{"id":"disc","kind":{"$type":"Disclosure","children":[` +
		`{"id":"inner","kind":{"$type":"Button","label":"Run","onClick":{"$type":"Navigate","route":"/run"}}}` +
		`],"defaultOpen":false,"heading":"More","open":{"$type":"State","key":"disc.open"}}}`

	isOpen := false
	s, calls := noopSession(t, closedDisc)
	s.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"disc.open": wire.Bool(isOpen)})
	})

	if _, reject := s.Step(Event{NodeID: "inner", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "inner" {
		t.Fatalf("node inside closed disclosure: reject = %+v, want ReasonNodeUnavailable for inner", reject)
	}
	// The closed disclosure node itself must remain interactive so a user can open it.
	if _, reject := s.Step(Event{NodeID: "disc", Event: "toggle", Payload: `{"open":true}`}); reject != nil {
		t.Fatalf("closed disclosure itself refused: %+v", reject)
	}

	isOpen = true
	if _, reject := s.Step(Event{NodeID: "inner", Event: "click"}); reject != nil {
		t.Fatalf("node inside open disclosure refused: %+v", reject)
	}
	if *calls != 2 {
		t.Fatalf("handler ran %d times, want 2 (toggle + inner click)", *calls)
	}
}

func TestGateUntakenSwitchBranch(t *testing.T) {
	const swTree = `{"id":"sw","kind":{"$type":"Switch","cases":[` +
		`{"child":{"id":"sw-a","kind":{"$type":"Button","label":"A","onClick":{"$type":"Navigate","route":"/a"}}},"match":"a"},` +
		`{"child":{"id":"sw-b","kind":{"$type":"Button","label":"B","onClick":{"$type":"Navigate","route":"/b"}}},"match":"b"}` +
		`],"default":{"id":"sw-def","kind":{"$type":"Button","label":"D","onClick":{"$type":"Navigate","route":"/d"}}},` +
		`"on":{"$type":"State","defaultValue":"a","key":"sw.mode"}}}`

	mode := "a"
	s, _ := noopSession(t, swTree)
	s.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"sw.mode": wire.Str(mode)})
	})

	if _, reject := s.Step(Event{NodeID: "sw-a", Event: "click"}); reject != nil {
		t.Fatalf("taken branch sw-a refused: %+v", reject)
	}
	if _, reject := s.Step(Event{NodeID: "sw-b", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "sw-b" {
		t.Fatalf("untaken branch sw-b: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	if _, reject := s.Step(Event{NodeID: "sw-def", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable || reject.NodeID != "sw-def" {
		t.Fatalf("untaken default sw-def: reject = %+v, want ReasonNodeUnavailable", reject)
	}

	mode = "b"
	if _, reject := s.Step(Event{NodeID: "sw-b", Event: "click"}); reject != nil {
		t.Fatalf("newly active branch sw-b refused: %+v", reject)
	}
	if _, reject := s.Step(Event{NodeID: "sw-a", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("now-untaken branch sw-a: reject = %+v, want ReasonNodeUnavailable", reject)
	}

	mode = "other"
	if _, reject := s.Step(Event{NodeID: "sw-def", Event: "click"}); reject != nil {
		t.Fatalf("active default branch sw-def refused: %+v", reject)
	}

	// Predicate `when` branch.
	const predTree = `{"id":"swp","kind":{"$type":"Switch","cases":[` +
		`{"child":{"id":"p-btn","kind":{"$type":"Button","label":"P","onClick":{"$type":"Navigate","route":"/p"}}},"when":{"$type":"State","defaultValue":false,"key":"sw.flag"}}` +
		`],"default":{"id":"p-def","kind":{"$type":"Button","label":"D","onClick":{"$type":"Navigate","route":"/d"}}},"stateKey":""}}`

	flag := false
	sp, _ := noopSession(t, predTree)
	sp.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"sw.flag": wire.Bool(flag)})
	})
	if _, reject := sp.Step(Event{NodeID: "p-btn", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("false predicate branch: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	flag = true
	if _, reject := sp.Step(Event{NodeID: "p-btn", Event: "click"}); reject != nil {
		t.Fatalf("true predicate branch refused: %+v", reject)
	}
}

func TestGateInactiveTabsDisabledTabHeaderStepperModalVisible(t *testing.T) {
	const tabsTree = `{"id":"tabs","kind":{"$type":"Tabs","activeIndex":{"$type":"State","defaultValue":0,"key":"tab.idx"},"children":[` +
		`{"id":"t0","kind":{"$type":"Button","label":"T0","onClick":{"$type":"Navigate","route":"/0"}}},` +
		`{"id":"t1","kind":{"$type":"Button","label":"T1","onClick":{"$type":"Navigate","route":"/1"}}}` +
		`],"tabHeaders":[{"label":"First"},{"disabled":{"$type":"Static","value":true},"label":"Second"}]}}`

	active := 0
	s, _ := noopSession(t, tabsTree)
	s.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"tab.idx": wire.Int(active)})
	})

	if _, reject := s.Step(Event{NodeID: "t0", Event: "click"}); reject != nil {
		t.Fatalf("active tab 0 child refused: %+v", reject)
	}
	if _, reject := s.Step(Event{NodeID: "t1", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("inactive tab 1 child: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	if _, reject := s.Step(Event{NodeID: "tabs", Event: "click", Payload: `{"index":1}`}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("disabled tab header 1: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	if _, reject := s.Step(Event{NodeID: "tabs", Event: "click", Payload: `{"index":0}`}); reject != nil {
		t.Fatalf("enabled tab header 0 refused: %+v", reject)
	}
	active = 1
	if _, reject := s.Step(Event{NodeID: "t1", Event: "click"}); reject != nil {
		t.Fatalf("newly active tab 1 child refused: %+v", reject)
	}

	// Inactive Stepper step.
	const stpTree = `{"id":"stp","kind":{"$type":"Stepper","activeStep":{"$type":"Static","value":0},"children":[` +
		`{"id":"s0","kind":{"$type":"Button","label":"S0","onClick":{"$type":"Navigate","route":"/0"}}},` +
		`{"id":"s1","kind":{"$type":"Button","label":"S1","onClick":{"$type":"Navigate","route":"/1"}}}` +
		`]}}`
	sstp, _ := noopSession(t, stpTree)
	if _, reject := sstp.Step(Event{NodeID: "s0", Event: "click"}); reject != nil {
		t.Fatalf("active step 0 child refused: %+v", reject)
	}
	if _, reject := sstp.Step(Event{NodeID: "s1", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("inactive step 1 child: reject = %+v, want ReasonNodeUnavailable", reject)
	}

	// Closed Modal vs open Modal.
	const modalTree = `{"id":"mod","kind":{"$type":"Modal","children":[` +
		`{"id":"mbtn","kind":{"$type":"Button","label":"OK","onClick":{"$type":"Navigate","route":"/ok"}}}` +
		`],"open":{"$type":"State","defaultValue":false,"key":"mod.open"}}}`
	mOpen := false
	smod, _ := noopSession(t, modalTree)
	smod.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"mod.open": wire.Bool(mOpen)})
	})
	if _, reject := smod.Step(Event{NodeID: "mbtn", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("closed modal child: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	mOpen = true
	if _, reject := smod.Step(Event{NodeID: "mbtn", Event: "click"}); reject != nil {
		t.Fatalf("open modal child refused: %+v", reject)
	}

	// visible=false on node and on ancestor.
	const visTree = `{"id":"root","kind":{"$type":"Box","children":[` +
		`{"id":"vbtn","kind":{"$type":"Button","label":"V","onClick":{"$type":"Navigate","route":"/v"}},"visible":{"$type":"State","defaultValue":false,"key":"v.shown"}}` +
		`],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Group"}}`
	shown := false
	svis, _ := noopSession(t, visTree)
	svis.WithSourcesProvider(func() renderer.BindingSources {
		return renderer.Sources(map[string]wire.Value{"v.shown": wire.Bool(shown)})
	})
	if _, reject := svis.Step(Event{NodeID: "vbtn", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("visible=false node: reject = %+v, want ReasonNodeUnavailable", reject)
	}
	shown = true
	if _, reject := svis.Step(Event{NodeID: "vbtn", Event: "click"}); reject != nil {
		t.Fatalf("visible=true node refused: %+v", reject)
	}

	// FragmentDecl body is a zero-paint template, never directly shown.
	const fragTree = `{"id":"frag-tpl","kind":{"$type":"FragmentDecl","body":{"id":"fbtn","kind":{"$type":"Button","label":"F","onClick":{"$type":"Navigate","route":"/f"}}},"name":"card"}}`
	sfrag, _ := noopSession(t, fragTree)
	if _, reject := sfrag.Step(Event{NodeID: "fbtn", Event: "click"}); reject == nil || reject.Reason != ReasonNodeUnavailable || !strings.Contains(reject.Message, "fragment") {
		t.Fatalf("FragmentDecl body: reject = %+v, want ReasonNodeUnavailable mentioning fragment", reject)
	}
}

func TestGateCheckOrder(t *testing.T) {
	// Hidden + disabled + illegitimate event -> shown runs before enabled and event.
	const hiddenDisabled = `{"id":"hd","kind":{"$type":"Button","disabled":{"$type":"Static","value":true},"label":"HD","onClick":{"$type":"Navigate","route":"/hd"}},"visible":{"$type":"Static","value":false}}`
	s, _ := noopSession(t, hiddenDisabled)
	_, reject := s.Step(Event{NodeID: "hd", Event: "change"})
	if reject == nil || reject.Reason != ReasonNodeUnavailable || !strings.Contains(reject.Message, "hidden") {
		t.Fatalf("hidden+disabled+illegitimate: reject = %+v, want ReasonNodeUnavailable mentioning hidden", reject)
	}

	// Disabled + illegitimate event -> enabled runs before event legitimacy.
	const disabledOnly = `{"id":"d","kind":{"$type":"Button","disabled":{"$type":"Static","value":true},"label":"D","onClick":{"$type":"Navigate","route":"/d"}}}`
	s2, _ := noopSession(t, disabledOnly)
	_, reject2 := s2.Step(Event{NodeID: "d", Event: "change"})
	if reject2 == nil || reject2.Reason != ReasonNodeUnavailable || !strings.Contains(reject2.Message, "disabled") {
		t.Fatalf("disabled+illegitimate: reject = %+v, want ReasonNodeUnavailable mentioning disabled", reject2)
	}
}
