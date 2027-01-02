package serverdriven

import (
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestButtonMenuDisabledItemAndBoundsGate(t *testing.T) {
	const raw = `{"id":"b-menu","kind":{"$type":"Button","label":"Actions","menu":[{"action":{"$type":"Print"},"label":"Open"},{"action":{"$type":"Print"},"disabled":true,"label":"Archive"}]}}`
	tree, err := wire.DecodeNode(raw)
	if err != nil {
		t.Fatalf("DecodeNode: %v", err)
	}
	dispatched := 0
	s := NewSession(tree, func(_ wire.Node, _ Event) ([]wire.Obj, error) {
		dispatched++
		return nil, nil
	})

	// Enabled menu item (menuIndex 0) reaches handler
	if _, reject := s.Step(Event{NodeID: "b-menu", Event: "click", Payload: `{"menuIndex":0}`}); reject != nil {
		t.Fatalf("expected enabled menuIndex 0 to succeed, got %+v", reject)
	}
	if dispatched != 1 {
		t.Fatalf("expected dispatched == 1, got %d", dispatched)
	}

	// Disabled menu item (menuIndex 1) is refused as NodeUnavailable before handler
	if _, reject := s.Step(Event{NodeID: "b-menu", Event: "click", Payload: `{"menuIndex":1}`}); reject == nil || reject.Reason != ReasonNodeUnavailable {
		t.Fatalf("expected NodeUnavailable on disabled menu item, got %+v", reject)
	}
	if dispatched != 1 {
		t.Fatalf("handler must not run on disabled menu item")
	}

	// Out-of-range menuIndex is refused as IllegitimateEvent before handler
	if _, reject := s.Step(Event{NodeID: "b-menu", Event: "click", Payload: `{"menuIndex":2}`}); reject == nil || reject.Reason != ReasonIllegitimateEvent {
		t.Fatalf("expected IllegitimateEvent on out-of-range menuIndex, got %+v", reject)
	}
}
