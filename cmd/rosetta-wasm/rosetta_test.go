package main

import (
	"strings"
	"testing"
)

// referenceWire IS the canonical wire the whole Rosetta parity strip pins for the
// default holes (the same bytes every other host reproduces). A failure here
// means the Go host would show "diverges" on the live page — the regression the
// parity lock exists to catch. Keep it in lockstep with the reference pin in the
// other hosts when a canonical-format rev lands.
const referenceWire = `{"id":"rosetta-root","kind":{"$type":"Box","children":[{"id":"rosetta-strip",` +
	`"kind":{"$type":"Box","children":[{"id":"rosetta-m-a","kind":{"$type":"Metric",` +
	`"label":"Signups","value":{"$type":"Static","value":1280}}},{"id":"rosetta-m-b",` +
	`"kind":{"$type":"Metric","label":"Revenue","value":{"$type":"Static","value":42.5}}},` +
	`{"id":"rosetta-m-c","kind":{"$type":"Metric","label":"Churn %","value":` +
	`{"$type":"Static","value":12.4}}}],"layout":{"$type":"Flex","direction":"Horizontal",` +
	`"wrap":true}}}],"heading":"Revenue snapshot","layout":` +
	`{"$type":"Flex","direction":"Vertical"},"role":"Section"}}`

const defaultHoles = `{"labelA":"Signups","valueA":1280,"labelB":"Revenue","valueB":42.5,"labelC":"Churn %","valueC":12.4}`

func TestEncodesReferenceBytesForDefaultHoles(t *testing.T) {
	got, err := encodeFromHoles(defaultHoles)
	if err != nil {
		t.Fatalf("default holes must encode: %v", err)
	}
	if got != referenceWire {
		t.Errorf("canonical wire mismatch\n got: %s\nwant: %s", got, referenceWire)
	}
}

func TestReflectsEditedHoles(t *testing.T) {
	edited := `{"labelA":"Active users","valueA":9001,"labelB":"Revenue","valueB":42.5,"labelC":"Churn %","valueC":12.4}`
	got, err := encodeFromHoles(edited)
	if err != nil {
		t.Fatalf("edited holes must encode: %v", err)
	}
	if !strings.Contains(got, `"label":"Active users"`) || !strings.Contains(got, `"value":{"$type":"Static","value":9001}`) {
		t.Errorf("edit did not flow through: %s", got)
	}
}

func TestMalformedHolesError(t *testing.T) {
	if _, err := encodeFromHoles("not json"); err == nil {
		t.Error("malformed holes JSON must return an error")
	}
}

// Phase 3280: a hole's number reads to its value whatever its length, and one past the
// finite range is refused.
func TestLongHoleReadsToItsValue(t *testing.T) {
	holes := func(n string) string { return strings.Replace(defaultHoles, "1280", n, 1) }
	if got, err := encodeFromHoles(holes("128" + strings.Repeat("0", 900) + "e-899")); err != nil || got != referenceWire {
		t.Errorf("1280, spelt long, encodes as %s, %v", got, err)
	}
	for _, n := range []string{"1" + strings.Repeat("0", 900) + "e-500", "1e400", `"5"`, "true"} {
		if got, err := encodeFromHoles(holes(n)); err == nil {
			t.Errorf("a value of %.8s, %d characters, encodes as %s", n, len(n), got)
		}
	}
	if _, err := encodeFromHoles(holes("null")); err != nil {
		t.Errorf("a null is read as before, not refused: %v", err)
	}
}
