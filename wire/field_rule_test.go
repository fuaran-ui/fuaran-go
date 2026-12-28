package wire

import (
	"errors"
	"testing"
)

// Phase 3296 — the write-path field rules read a value with a fresh walk state, as
// every other decode entry point does.

func parsedValue(t *testing.T, text string) Value {
	t.Helper()
	raw, err := ParseCanonical(text)
	if err != nil {
		t.Fatal(err)
	}
	return ValueFromParsed(raw)
}

func codeOf(err error) string {
	var de *DecodeError
	if errors.As(err, &de) {
		return string(de.Code)
	}
	return ""
}

type fieldRuleCase struct{ in, out, code string }

func assertFieldRule(t *testing.T, rule func(Value) (Value, error), cases []fieldRuleCase) {
	t.Helper()
	for _, c := range cases {
		got, err := rule(parsedValue(t, c.in))
		if codeOf(err) != c.code || (err != nil && c.code == "") {
			t.Errorf("%s: answered error %v, want code %q", c.in, err, c.code)
			continue
		}
		if err != nil {
			continue
		}
		if text, encErr := EncodeValue(got); encErr != nil || text != c.out {
			t.Errorf("%s: read as %s (%v), want %s", c.in, text, encErr, c.out)
		}
	}
}

func TestDecodeSelectOptionsReadsABoundLabel(t *testing.T) {
	assertFieldRule(t, DecodeSelectOptions, []fieldRuleCase{
		{in: `["A"]`, out: `[{"label":"A","value":"A"}]`},
		{in: `[{"label":{"$type":"Bound","binding":{"$type":"State","defaultValue":"S","key":"l"}},"value":"a"}]`,
			out: `[{"label":{"$type":"Bound","binding":{"$type":"State","defaultValue":"S","key":"l"}},"value":"a"}]`},
		{in: `[{"label":{"$type":"Bound","binding":{"$type":"Filter","name":"f"}},"value":"a"}]`,
			out: `[{"label":{"$type":"Bound","binding":{"$type":"Filter","name":"f"}},"value":"a"}]`},
		{in: `[{"label":{"$type":"I18n","args":{"n":{"$type":"State","key":"l"}},"key":"k"},"value":"a"}]`,
			out: `[{"label":{"$type":"I18n","args":{"n":{"$type":"State","key":"l"}},"key":"k"},"value":"a"}]`},
		{in: `[{"label":{"$type":"Bound","binding":{"$type":"Nope"}},"value":"a"}]`, code: string(CodeUnknownDUCase)},
		{in: `7`, code: string(CodeWrongType)},
	})
}

func TestDecodeIntSlotAnswers(t *testing.T) {
	assertFieldRule(t, DecodeIntSlot, []fieldRuleCase{
		{in: `3`, out: `3`},
		{in: `3.0`, out: `3`},
		{in: `-2147483648`, out: `-2147483648`},
		{in: `3.5`, code: string(CodeWrongType)},
		{in: `2147483648`, code: string(CodeWrongType)},
		{in: `"3"`, code: string(CodeWrongType)},
	})
}

func TestDecodeSkeletonRowsAnswers(t *testing.T) {
	assertFieldRule(t, DecodeSkeletonRows, []fieldRuleCase{
		{in: `10000`, out: `10000`},
		{in: `10001`, code: string(CodeLimitExceeded)},
		{in: `3.5`, code: string(CodeWrongType)},
		{in: `true`, code: string(CodeWrongType)},
	})
}
