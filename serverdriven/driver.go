package serverdriven

import (
	"strings"

	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The server-side driver: it holds the current tree, validates each inbound
// event default-deny by shape (the G1 trust boundary), lets the host handler
// decide the TreeOps, applies them via the Phase-415 apply engine to keep the
// server tree authoritative, and returns the applied ops as the frame content.
// The state beyond the tree lives in the host handler's closure — the natural
// Go shape (the driver owns the tree; the host owns any model).

// RejectReason classifies a refused event (parity with the sibling driver's
// reject vocabulary). A reject mutates no state and pushes no frame.
type RejectReason string

const (
	// ReasonUnknownNode — the event targets a node absent from the current
	// server tree (a stale or forged id).
	ReasonUnknownNode RejectReason = "UnknownNode"
	// ReasonNodeUnavailable — the target node exists in the server tree, but is
	// not currently shown (hidden via visible=false, inside a closed disclosure
	// or modal, an inactive tab or stepper step, an untaken switch branch, or
	// an unexpanded fragment declaration) or is disabled against the session's
	// current state (Phase 3354).
	ReasonNodeUnavailable RejectReason = "NodeUnavailable"
	// ReasonIllegitimateEvent — the event is not one the node's kind accepts
	// (a Button does not accept a value-change, etc.).
	ReasonIllegitimateEvent RejectReason = "IllegitimateEvent"
	// ReasonDispatchDenied — the host handler refused the event, or produced
	// TreeOps that do not apply to the current tree (default-deny by shape).
	ReasonDispatchDenied RejectReason = "DispatchDenied"
	// ReasonCapabilityDenied — a driven op was refused by the capability gate
	// (it introduced a Mount declaring capabilities the host has not granted).
	ReasonCapabilityDenied RejectReason = "CapabilityDenied"
	// ReasonHandlerPanicked — the host handler panicked. Recovered at this
	// boundary and reported as a refusal: the connection survives, the tree is
	// untouched, and the failure is named rather than taking the process.
	ReasonHandlerPanicked RejectReason = "HandlerPanicked"
)

// Reject is a structured refusal: a reason plus a human/AI-readable detail.
type Reject struct {
	Reason  RejectReason
	NodeID  string
	Message string
	// MissingCapabilities names the ungranted ids for a
	// ReasonCapabilityDenied reject; empty for every other reason.
	MissingCapabilities []string
}

// Handler is the host's per-event decision function: given the current tree
// and a structurally-validated event, it returns the TreeOps to apply (the
// frame), or an error to refuse the event (the dispatch gate — default-deny).
// The host holds its model in the handler's closure.
type Handler func(tree wire.Node, ev Event) ([]wire.Obj, error)

var legitimateEventsByKind = map[string]map[string]bool{
	"Button":     {"click": true},
	"Select":     {"change": true},
	"Form":       {"submit": true, "change": true, "input": true},
	"Filters":    {"change": true, "input": true, "click": true},
	"FileUpload": {"change": true, "file-read": true},
	"Tabs":       {"click": true, "change": true},
	"Stepper":    {"click": true, "change": true},
	"Disclosure": {"click": true, "change": true, "toggle": true},
}

// legitimateEvents returns the event names a node's kind accepts (the G1
// event-legitimacy check). Mirrors the sibling driver's table; a kind not
// listed accepts nothing (default-deny — only interactive kinds take events).
// Backed by the read-only package table above so per-event checks do not
// allocate.
func legitimateEvents(kind string) map[string]bool {
	return legitimateEventsByKind[kind]
}

// Session is the server-held tree plus the host event handler. It is not
// safe for concurrent Step calls — a Connection owns one Session and
// serialises events (a live connection is one evolving model).
type Session struct {
	tree    wire.Node
	handler Handler
	gate    *CapabilityGate
	sources func() renderer.BindingSources
	onPanic func(nodeID string, recovered any)
}

// NewSession builds a session over an initial tree and the host's event
// handler. No capability gate is applied until WithCapabilityGate is called —
// see the gate.go header for why this host opts in rather than denying by
// default.
func NewSession(tree wire.Node, handler Handler) *Session {
	return &Session{tree: tree, handler: handler}
}

// WithCapabilityGate turns on the authority gate: every op the handler produces
// is vetted before it can touch the tree, and one introducing a Mount whose
// declared capabilities are not granted is refused as CapabilityDenied.
// Builder-style — call it at construction.
func (s *Session) WithCapabilityGate(gate CapabilityGate) *Session {
	s.gate = &gate
	return s
}

// WithSources configures static binding sources for dispatch-gate evaluation
// (disabled controls, node visibility, disclosure/modal open state, active
// tab/step, and switch selectors). For state that mutates across steps, use
// WithSourcesProvider.
func (s *Session) WithSources(sources renderer.BindingSources) *Session {
	s.sources = func() renderer.BindingSources { return sources }
	return s
}

// WithSourcesProvider configures a per-step provider of the session's current
// binding sources so dispatch-gate checks resolve state-bound disabled and
// visibility slots against live host state on every Step.
func (s *Session) WithSourcesProvider(provider func() renderer.BindingSources) *Session {
	s.sources = provider
	return s
}

func (s *Session) currentSources() renderer.BindingSources {
	if s.sources != nil {
		return s.sources()
	}
	return renderer.BindingSources{}
}

// WithOnHandlerPanic registers a sink for a recovered handler panic. The reject
// already names it; this is for the host that wants the recovered value and a
// stack in its own logs, which the reject deliberately does not carry (a panic
// message can hold anything, and it goes to a client).
func (s *Session) WithOnHandlerPanic(sink func(nodeID string, recovered any)) *Session {
	s.onPanic = sink
	return s
}

// Tree is the current server-held tree.
func (s *Session) Tree() wire.Node { return s.tree }

// Step drives one inbound event: validate structurally (G1), run the host
// handler for the ops, apply each op to advance the server tree, and return
// the applied ops (the frame content). A refused event returns a non-nil
// *Reject and leaves the tree untouched. An empty op list is a legitimate
// no-op (the caller pushes no frame).
//
// NEVER PANICS, and that is now true rather than merely written down. The
// handler is host code this package cannot vouch for, and a panic from it used
// to propagate — on the WebSocket transport, straight out of a goroutine
// net/http does not recover, ending the process. It is recovered here, at the
// boundary that knows which event caused it, and reported as a
// HandlerPanicked reject: the connection survives, the tree is untouched.
func (s *Session) Step(ev Event) ([]wire.Obj, *Reject) {
	node, found := ops.FindNode(s.tree, ev.NodeID)
	if !found {
		return nil, &Reject{Reason: ReasonUnknownNode, NodeID: ev.NodeID,
			Message: "unknown node '" + ev.NodeID + "' (stale or forged id)"}
	}
	if reject := checkNodeAvailability(s.tree, s.currentSources(), node, ev); reject != nil {
		return nil, reject
	}
	if !legitimateEvents(node.Kind.Tag)[ev.Event] {
		return nil, &Reject{Reason: ReasonIllegitimateEvent, NodeID: ev.NodeID,
			Message: "event '" + ev.Event + "' is not legitimate for a " + node.Kind.Tag}
	}
	if node.Kind.Tag == "Button" {
		if idx, hasMenuIdx := buttonMenuTargetIndex(ev.Payload); hasMenuIdx {
			menu, hasMenu := node.Kind.Fields["menu"].(wire.Arr)
			if !hasMenu || idx < 0 || idx >= len(menu) {
				return nil, &Reject{Reason: ReasonIllegitimateEvent, NodeID: ev.NodeID,
					Message: "menuIndex is out of range for Button '" + ev.NodeID + "'"}
			}
		}
	}

	opsList, err, panicked := s.runHandler(ev)
	if panicked != nil {
		return nil, panicked
	}
	if err != nil {
		return nil, &Reject{Reason: ReasonDispatchDenied, NodeID: ev.NodeID,
			Message: "dispatch denied for node '" + ev.NodeID + "': " + err.Error()}
	}

	// Authority gate — every driven op is vetted before it can touch the tree.
	// A denied op names the ungranted capabilities, so the host learns which
	// grant is missing rather than only that something was refused.
	if s.gate != nil {
		for _, op := range opsList {
			if missing := s.gate.opMissingCapabilities(op); len(missing) > 0 {
				return nil, &Reject{
					Reason:              ReasonCapabilityDenied,
					NodeID:              ev.NodeID,
					Message:             "driven op refused by the capability gate; ungranted: " + strings.Join(missing, ", "),
					MissingCapabilities: missing,
				}
			}
		}
	}

	// Apply each op to advance the authoritative tree; an op the handler
	// produced that does not apply is a rejected step (never a panic, no
	// partial mutation — the tree only advances on a fully-applying set).
	next := s.tree
	for _, op := range opsList {
		applied, applyErr := ops.Apply(op, next)
		if applyErr != nil {
			return nil, &Reject{Reason: ReasonDispatchDenied, NodeID: ev.NodeID,
				Message: "handler produced an inapplicable op: " + applyErr.Error()}
		}
		next = applied
	}
	s.tree = next
	return opsList, nil
}

// asNode coerces a child value to a node envelope (typed-decoded children are
// wire.Node; structurally-decoded children are raw tagged Objs).
func asNode(value wire.Value) (wire.Node, bool) {
	switch t := value.(type) {
	case wire.Node:
		return t, true
	case wire.Obj:
		id, idOK := t.Fields["id"].(wire.Str)
		kind, kindOK := t.Fields["kind"].(wire.Obj)
		if !idOK || !kindOK {
			return wire.Node{}, false
		}
		extras := make(map[string]wire.Value)
		for _, key := range []string{"state", "style", "accessibility"} {
			if v, ok := t.Fields[key]; ok {
				extras[key] = v
			}
		}
		return wire.Node{ID: string(id), Kind: kind, Extras: extras}, true
	}
	return wire.Node{}, false
}

// runHandler calls the host handler under a recover boundary.
//
// The recovered value is NOT put in the reject message. A panic string can
// carry anything the handler happened to be holding — a query, a token, a file
// path — and a reject travels to the client. The host gets the value through
// WithOnHandlerPanic, where it belongs; the client gets the fact.
func (s *Session) runHandler(ev Event) (opsList []wire.Obj, err error, panicked *Reject) {
	defer func() {
		if r := recover(); r != nil {
			if s.onPanic != nil {
				s.onPanic(ev.NodeID, r)
			}
			opsList = nil
			err = nil
			panicked = &Reject{
				Reason:  ReasonHandlerPanicked,
				NodeID:  ev.NodeID,
				Message: "the host handler panicked while handling '" + ev.Event + "' on node '" + ev.NodeID + "'",
			}
		}
	}()
	opsList, err = s.handler(s.tree, ev)
	return opsList, err, nil
}
