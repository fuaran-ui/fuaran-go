package wire

import (
	"errors"
	"fmt"
	"testing"
)

// Phase 3129 — a chart's handles: what the decoder refuses, and what it keeps.
func TestChartHandlesRefuseWhatNamesNoPlace(t *testing.T) {
	chart := func(moves string) string {
		return fmt.Sprintf(`{"id":"c","kind":{"$type":"Chart","handles":[{"label":"L","moves":%s,"stateKey":"k"}],"kind":"Line","source":{"$type":"Static","value":[]},"xField":"day","yFields":[]}}`, moves)
	}
	marker := `{"$type":"EventMarker","at":"%s","max":"2026-02-01","min":"2026-01-01"}`
	scaled := func(scale string) string {
		return fmt.Sprintf(`{"id":"d","kind":{"$type":"Drawing","handles":[{"id":"h","label":"H","xScale":%s,"xStateKey":"h"}],"shapes":[],"style":{},"viewBox":{"height":9,"minX":0,"minY":0,"width":9}}}`, scale)
	}
	for _, tc := range []struct{ json, path string }{
		{chart(`{"$type":"ReferenceLine","max":"NaN","min":0,"value":5}`), "$.kind.handles[0].moves.max"},
		{chart(fmt.Sprintf(marker, "2026-02-30")), "$.kind.handles[0].moves.at"},
		{scaled(`{"kind":{"$type":"Linear"},"placeFrom":0,"placeTo":"Infinity","valueFrom":0,"valueTo":5}`), "$.kind.handles[0].xScale.placeTo"},
		{scaled(`{"kind":{"$type":"SymLog","linearThreshold":"NaN"},"placeFrom":0,"placeTo":9,"valueFrom":0,"valueTo":5}`), "$.kind.handles[0].xScale.kind.linearThreshold"},
	} {
		_, err := DecodeNode(tc.json)
		var refused *DecodeError
		if !errors.As(err, &refused) || refused.Code != CodeWrongType || refused.Path != tc.path {
			t.Errorf("%s: got %v", tc.path, err)
		}
	}
	good := chart(fmt.Sprintf(marker, "2026-01-15T09:00Z"))
	node, err := DecodeNode(good)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := EncodeNode(node); err != nil || got != good {
		t.Errorf("round trip: %v\n%s\n%s", err, got, good)
	}
}
