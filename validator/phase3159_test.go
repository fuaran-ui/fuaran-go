package validator

import (
	"testing"

	"github.com/fuaran-ui/fuaran-go/wire"
)

func TestPhase3159MainLandmarkValidationFUARAN199(t *testing.T) {
	mustDecode := func(s string) wire.Node {
		t.Helper()
		n, err := wire.DecodeNode(s)
		if err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		return n
	}

	dup := mustDecode(`{"id":"root","kind":{"$type":"Box","children":[` +
		`{"id":"m1","kind":{"$type":"Box","children":[{"id":"t1","kind":{"$type":"Text","text":"A"}}],"layout":{"$type":"Auto"},"role":"Main"}},` +
		`{"id":"m2","kind":{"$type":"Box","children":[{"id":"t2","kind":{"$type":"Text","text":"B"}}],"layout":{"$type":"Auto"},"role":"Main"}}` +
		`],"layout":{"$type":"Auto"},"role":"Section"}}`)
	findings := ValidateNode(dup)
	if len(findings) != 1 || findings[0].Code != "FUARAN199" {
		t.Fatalf("expected 1 FUARAN199 finding for duplicate Main, got %+v", findings)
	}

	nested := mustDecode(`{"id":"m1","kind":{"$type":"Box","children":[` +
		`{"id":"m2","kind":{"$type":"Box","children":[{"id":"t1","kind":{"$type":"Text","text":"A"}}],"layout":{"$type":"Auto"},"role":"Main"}}` +
		`],"layout":{"$type":"Auto"},"role":"Main"}}`)
	findings = ValidateNode(nested)
	if len(findings) != 1 || findings[0].Code != "FUARAN199" {
		t.Fatalf("expected 1 FUARAN199 finding for nested Main, got %+v", findings)
	}

	hiddenExempt := mustDecode(`{"id":"root","kind":{"$type":"Box","children":[` +
		`{"id":"m1","kind":{"$type":"Box","children":[{"id":"t1","kind":{"$type":"Text","text":"A"}}],"layout":{"$type":"Auto"},"role":"Main"},"visible":{"$type":"Static","value":false}},` +
		`{"id":"m2","kind":{"$type":"Box","children":[{"id":"t2","kind":{"$type":"Text","text":"B"}}],"layout":{"$type":"Auto"},"role":"Main"}}` +
		`],"layout":{"$type":"Auto"},"role":"Section"}}`)
	if got := ValidateNode(hiddenExempt); len(got) != 0 {
		t.Fatalf("expected hidden duplicate Main to pass, got %+v", got)
	}

	mountIsolated := mustDecode(`{"id":"m1","kind":{"$type":"Box","children":[` +
		`{"id":"mnt","kind":{"$type":"Mount","capabilities":[],"channel":{"direction":"OutOnly"},"inputs":{"body":{"$type":"SlotArg","tree":{"id":"gm","kind":{"$type":"Box","children":[{"id":"gt","kind":{"$type":"Text","text":"G"}}],"layout":{"$type":"Auto"},"role":"Main"}}}},"scopeId":"guest"}}` +
		`],"layout":{"$type":"Auto"},"role":"Main"}}`)
	if got := ValidateNode(mountIsolated); len(got) != 0 {
		t.Fatalf("expected Mount-isolated Main to pass, got %+v", got)
	}
}
