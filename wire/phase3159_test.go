package wire

import (
	"strings"
	"testing"
)

func TestPhase3159StrictBoxRoleDecodeAndLenientLowering(t *testing.T) {
	// Unknown BoxRole rejects
	if _, err := DecodeNode(`{"id":"b","kind":{"$type":"Box","children":[],"layout":{"$type":"Auto"},"role":"Banner"}}`); err == nil {
		t.Fatal("expected unknown BoxRole Banner to fail decode")
	}

	// Legacy Dashboard lowers layout=Auto, role=Section (never Main)
	dash, err := DecodeNode(`{"id":"d","kind":{"$type":"Box","children":[],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Dashboard"}}`)
	if err != nil {
		t.Fatalf("legacy Dashboard decode failed: %v", err)
	}
	encDash, err := EncodeNode(dash)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	if !strings.Contains(encDash, `"layout":{"$type":"Auto"}`) || !strings.Contains(encDash, `"role":"Section"`) || strings.Contains(encDash, `"Main"`) {
		t.Fatalf("unexpected Dashboard lowering: %s", encDash)
	}

	// Legacy Card lowers role=Section and adds Surface=Region, Appearance=Outline when absent
	card, err := DecodeNode(`{"id":"c","kind":{"$type":"Box","children":[],"layout":{"$type":"Flex","direction":"Vertical"},"role":"Card"}}`)
	if err != nil {
		t.Fatalf("legacy Card decode failed: %v", err)
	}
	encCard, err := EncodeNode(card)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	if !strings.Contains(encCard, `"role":"Section"`) || !strings.Contains(encCard, `"surface":"Region"`) || !strings.Contains(encCard, `"appearance":"Outline"`) {
		t.Fatalf("unexpected Card lowering: %s", encCard)
	}

	// Childless Separator lowers to Divider; non-empty Separator rejects at $.kind.children
	sep, err := DecodeNode(`{"id":"s","kind":{"$type":"Box","children":[],"heading":"Or","layout":{"$type":"Flex","direction":"Vertical"},"role":"Separator"}}`)
	if err != nil {
		t.Fatalf("legacy Separator decode failed: %v", err)
	}
	encSep, err := EncodeNode(sep)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	if !strings.Contains(encSep, `"$type":"Divider"`) || !strings.Contains(encSep, `"orientation":"Vertical"`) || !strings.Contains(encSep, `"label":"Or"`) {
		t.Fatalf("unexpected Separator lowering: %s", encSep)
	}

	if _, err := DecodeNode(`{"id":"sb","kind":{"$type":"Box","children":[{"id":"k","kind":{"$type":"Text","text":"x"}}],"layout":{"$type":"Auto"},"role":"Separator"}}`); err == nil {
		t.Fatal("expected non-empty Separator to reject")
	} else if de, ok := err.(*DecodeError); !ok || de.Code != CodeWrongType || de.Path != "$.kind.children" {
		t.Fatalf("unexpected Separator non-empty error: %v", err)
	}
}
