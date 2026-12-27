package elicitation

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestOutcomeRoundTrip(t *testing.T) {
	in := `{"$type":"Answered","answer":{"grade":"a","salary":52000},"elicitationId":"elc-full"}`
	o, err := DecodeOutcome(in)
	if err != nil {
		t.Fatalf("DecodeOutcome: %v", err)
	}
	if o.Kind != "Answered" || o.ElicitationID != "elc-full" {
		t.Errorf("decoded outcome wrong: %+v", o)
	}
	got, err := EncodeOutcome(o)
	if err != nil {
		t.Fatalf("EncodeOutcome: %v", err)
	}
	if got != in {
		t.Errorf("round trip diverged:\n got %s\nwant %s", got, in)
	}
}

func TestDeclinedRejectsSmuggledAnswer(t *testing.T) {
	// A Declined outcome cannot carry an answer — default-deny by shape.
	_, err := DecodeOutcome(`{"$type":"Declined","answer":{"x":1},"elicitationId":"e"}`)
	var derr *wire.DecodeError
	if !errors.As(err, &derr) || derr.Code != CodeUndeclaredField {
		t.Errorf("expected UNDECLARED_FIELD, got %v", err)
	}
}

func TestAnswerDocAcceptAndReject(t *testing.T) {
	contract := `"contract":{"fields":[{"name":"rating","nodeId":"n","required":true,"space":{"$type":"intRange","max":5,"min":1},"stateKey":"r"}]}`
	if err := DecodeAnswerDoc(`{"answer":{"rating":4},` + contract + `}`); err != nil {
		t.Errorf("expected acceptance, got %v", err)
	}
	// Out of range → ANSWER_OUT_OF_SPACE at $.answer.rating.
	err := DecodeAnswerDoc(`{"answer":{"rating":9},` + contract + `}`)
	var derr *wire.DecodeError
	if !errors.As(err, &derr) || derr.Code != CodeAnswerOutOfSpace || derr.Path != "$.answer.rating" {
		t.Errorf("expected ANSWER_OUT_OF_SPACE at $.answer.rating, got %v", err)
	}
	// A string where an integer is required → ANSWER_TYPE_MISMATCH.
	err = DecodeAnswerDoc(`{"answer":{"rating":"4"},` + contract + `}`)
	if !errors.As(err, &derr) || derr.Code != CodeAnswerTypeMismatch {
		t.Errorf("expected ANSWER_TYPE_MISMATCH, got %v", err)
	}
}

// Phase 3280: a bound, and an answer judged against it, reads to its value whatever its
// length, and an answer past the finite range is refused.
func TestLongNumberReadsToItsValue(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	past := json.Number("1" + zeros(900) + "e-500")
	for want, n := range map[float64]json.Number{
		1: json.Number("1" + zeros(5000) + "e-5000"), 10: json.Number("1" + zeros(900) + "e-899"), 7: json.Number("7" + zeros(900) + ".0e-900"),
	} {
		space, err := decodeSpace(map[string]any{"$type": "floatRange", "min": n, "max": n}, "$")
		if err != nil || space.Min != want || space.Max != want {
			t.Errorf("a bound of %v reads as %v, %v", want, space, err)
		}
		if !isWholeInt32(n) {
			t.Errorf("%v is not read as a whole number", want)
		}
		for _, kind := range []string{"intRange", "floatRange"} {
			if err := conformsToSpace(n, Space{Kind: kind, Min: want, Max: want}, "$"); err != nil {
				t.Errorf("%v is outside its own %s: %v", want, kind, err)
			}
		}
	}
	if _, err := decodeSpace(map[string]any{"$type": "floatRange", "min": json.Number("0"), "max": past}, "$"); err == nil {
		t.Error("a bound of 1e400, spelt long, is read")
	}
	if _, ok := numOf(past); ok {
		t.Error("an answer of 1e400, spelt long, is read")
	}
}

// Phase 3286: the bounds of an intRange and of a stringLen, and timeoutMs, are 32-bit
// integers, and one outside that range is refused. A floatRange keeps it.
func TestANumberOutsideInt32IsRefused(t *testing.T) {
	doc := func(space, timeout string) string {
		return `{"$elicitation":"1","contract":{"fields":[{"name":"a","nodeId":"m","required":false,"space":` + space +
			`,"stateKey":"a"}]},"id":"e","timeoutMs":` + timeout +
			`,"tree":{"id":"m","kind":{"$type":"Metric","label":"L","value":{"$type":"Static","value":1}}}}`
	}
	bounds := func(kind, lo, hi string) string {
		return `{"$type":"` + kind + `","max":` + hi + `,"min":` + lo + `}`
	}
	const lowest, highest = "-2147483648", "2147483647"
	for _, text := range []string{
		doc(bounds("intRange", lowest, highest), highest),
		doc(bounds("stringLen", lowest, highest), "1"),
		doc(bounds("floatRange", "-2147483649", "2147483648"), "1"),
	} {
		e, err := DecodeElicitation(text)
		if err != nil {
			t.Errorf("%s refused: %v", text, err)
			continue
		}
		if got, err := EncodeElicitation(e); err != nil || got != text {
			t.Errorf("encodes as %s, %v; want %s", got, err, text)
		}
	}
	const space = "$.contract.fields[0].space"
	for _, c := range []struct{ text, path string }{
		{doc(bounds("intRange", "0", "2147483648"), "1"), space + ".max"},
		{doc(bounds("intRange", "-2147483649", "0"), "1"), space + ".min"},
		{doc(bounds("stringLen", "0", "2147483648"), "1"), space + ".max"},
		{doc(bounds("stringLen", "-2147483649", "0"), "1"), space + ".min"},
		{doc(bounds("intRange", "0", "1"), "2147483648"), "$.timeoutMs"},
	} {
		_, err := DecodeElicitation(c.text)
		var refused *wire.DecodeError
		if !errors.As(err, &refused) || refused.Code != wire.CodeWrongType || refused.Path != c.path {
			t.Errorf("%s answers %v; want %s at %s", c.text, err, wire.CodeWrongType, c.path)
		}
	}
}
