package wire

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const drawingHandlesFull = `{"id":"drawing-handles","kind":{"$type":"Drawing","handles":[{"hitRadius":4.5,"id":"pA","label":"Point A","step":1,"x":18,"xBounds":{"max":96,"min":4},"xStateKey":"pt.a.x","y":20,"yBounds":{"max":60,"min":4},"yStateKey":"pt.a.y"},{"id":"pB","label":{"$type":"Bound","binding":{"$type":"State","defaultValue":"Point B","key":"pt.b.label"}},"x":74,"xBounds":{"max":96,"min":4},"xStateKey":"pt.b.x","y":44,"yBounds":{"max":60,"min":4},"yStateKey":"pt.b.y"}],"shapes":[{"$type":"Line","style":{"fill":{"$type":"Static","value":"#3366cc"},"opacity":{"$type":"Static","value":0.9},"stroke":{"$type":"Static","value":"#102040"},"strokeWidth":{"$type":"Static","value":1.5}},"x1":18,"x2":74,"y1":20,"y2":44}],"style":{},"title":"Draggable control points","viewBox":{"height":64,"minX":0,"minY":0,"width":100}}}`

const drawingHandles1D = `{"id":"drawing-handles-1d","kind":{"$type":"Drawing","handles":[{"id":"hx","label":"Horizontal guide","x":25,"xBounds":{"max":90,"min":10},"xStateKey":"guide.x","y":32},{"id":"hy","label":"Vertical guide","x":50,"y":16,"yStateKey":"guide.y"}],"shapes":[],"style":{},"viewBox":{"height":64,"minX":0,"minY":0,"width":100}}}`

const drawingManipulationAndHandles = `{"id":"drawing-manipulation-and-handles","kind":{"$type":"Drawing","handles":[{"id":"focus","label":"Focus point","step":2,"x":50,"xStateKey":"focus.x","y":34,"yStateKey":"focus.y"}],"manipulation":{"reset":true,"x":{"stateKey":"canvas.x"},"y":{"stateKey":"canvas.y"},"zoom":{"stateKey":"canvas.zoom"}},"shapes":[{"$type":"Circle","cx":50,"cy":34,"r":10,"style":{"fill":{"$type":"Static","value":"#3366cc"},"opacity":{"$type":"Static","value":0.9},"stroke":{"$type":"Static","value":"#102040"},"strokeWidth":{"$type":"Static","value":1.5}}}],"style":{},"title":"Surface with handles","viewBox":{"height":68,"minX":0,"minY":0,"width":100}}}`

const drawingExplicitEmptyHandles = `{"id":"drawing-plain","kind":{"$type":"Drawing","handles":[],"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`

func TestDrawingHandlesRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"full-2d", drawingHandlesFull, drawingHandlesFull},
		{"1d-horizontal-and-vertical", drawingHandles1D, drawingHandles1D},
		{"combined-manipulation-and-handles", drawingManipulationAndHandles, drawingManipulationAndHandles},
		{"empty-handles-normalises-to-omitted", drawingExplicitEmptyHandles, drawingWithoutManipulation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, err := DecodeNode(tc.in)
			if err != nil {
				t.Fatalf("DecodeNode failed: %v", err)
			}
			got, err := EncodeNode(node)
			if err != nil {
				t.Fatalf("EncodeNode failed: %v", err)
			}
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestDrawingHandlesEmptyAndNullOmittedOnEncode(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  Value
	}{
		{"empty-array", Arr{}},
		{"null", Null{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := Node{
				ID: "drawing-plain",
				Kind: Obj{
					Tag: "Drawing",
					Fields: map[string]Value{
						"handles": tc.val,
						"shapes":  Arr{},
						"style":   Obj{Fields: map[string]Value{}},
						"viewBox": Obj{Fields: map[string]Value{
							"height": Int(100),
							"minX":   Int(0),
							"minY":   Int(0),
							"width":  Int(100),
						}},
					},
				},
			}
			got, err := EncodeNode(node)
			if err != nil {
				t.Fatalf("EncodeNode: %v", err)
			}
			if got != drawingWithoutManipulation {
				t.Errorf("%s handles must be omitted:\n got  %s\n want %s", tc.name, got, drawingWithoutManipulation)
			}
		})
	}
}

func TestDrawingHandlesRejects(t *testing.T) {
	wrap := func(handlesJSON string) string {
		return `{"id":"d","kind":{"$type":"Drawing","handles":` + handlesJSON + `,"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`
	}
	wrapBoth := func(handlesJSON, manipJSON string) string {
		return `{"id":"d","kind":{"$type":"Drawing","handles":` + handlesJSON + `,"manipulation":` + manipJSON + `,"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`
	}

	var tooMany []string
	for i := 0; i < 65; i++ {
		tooMany = append(tooMany, fmt.Sprintf(`{"id":"h%d","label":"Handle %d","xStateKey":"h.%d.x"}`, i, i, i))
	}

	cases := []struct {
		name     string
		doc      string
		wantCode DecodeErrorCode
		wantPath string
	}{
		{"R7 empty id", wrap(`[{"id":"","label":"Point A","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].id"},
		{"R7 whitespace id", wrap(`[{"id":"   ","label":"Point A","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].id"},
		{"R7 duplicate id", wrap(`[{"id":"pA","label":"Point A","xStateKey":"pt.a.x"},{"id":"pA","label":"Point B","xStateKey":"pt.b.x"}]`), CodeWrongType, "$.kind.handles[1].id"},
		{"missing id", wrap(`[{"label":"Point A","xStateKey":"pt.a.x"}]`), CodeMissingField, "$.kind.handles[0].id"},
		{"missing label", wrap(`[{"id":"pA","xStateKey":"pt.a.x"}]`), CodeMissingField, "$.kind.handles[0].label"},
		{"R8 no bound axis", wrap(`[{"id":"pA","label":"Point A","x":10,"y":20}]`), CodeWrongType, "$.kind.handles[0]"},
		{"R8 whitespace xStateKey", wrap(`[{"id":"pA","label":"Point A","xStateKey":"   "}]`), CodeWrongType, "$.kind.handles[0].xStateKey"},
		{"R8 empty yStateKey", wrap(`[{"id":"pA","label":"Point A","yStateKey":""}]`), CodeWrongType, "$.kind.handles[0].yStateKey"},
		{"R8 host-reserved xStateKey", wrap(`[{"id":"pA","label":"Point A","xStateKey":"host.secret"}]`), CodeWrongType, "$.kind.handles[0].xStateKey"},
		{"R8 host-reserved yStateKey", wrap(`[{"id":"pA","label":"Point A","yStateKey":"host.secret"}]`), CodeWrongType, "$.kind.handles[0].yStateKey"},
		{"R3 non-finite x NaN", wrap(`[{"id":"pA","label":"Point A","x":"NaN","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].x"},
		{"R3 non-finite y Inf", wrap(`[{"id":"pA","label":"Point A","y":"Infinity","yStateKey":"pt.a.y"}]`), CodeWrongType, "$.kind.handles[0].y"},
		{"R3 non-finite xBounds min", wrap(`[{"id":"pA","label":"Point A","xBounds":{"max":50,"min":"-Infinity"},"xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].xBounds.min"},
		{"R3 non-finite yBounds max", wrap(`[{"id":"pA","label":"Point A","yBounds":{"max":"NaN","min":0},"yStateKey":"pt.a.y"}]`), CodeWrongType, "$.kind.handles[0].yBounds.max"},
		{"R3 non-finite step", wrap(`[{"id":"pA","label":"Point A","step":"Infinity","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].step"},
		{"R3 non-finite hitRadius", wrap(`[{"hitRadius":"NaN","id":"pA","label":"Point A","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].hitRadius"},
		{"R4 inverted xBounds", wrap(`[{"id":"pA","label":"Point A","xBounds":{"max":10,"min":20},"xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].xBounds"},
		{"R4 inverted yBounds", wrap(`[{"id":"pA","label":"Point A","yBounds":{"max":5,"min":25},"yStateKey":"pt.a.y"}]`), CodeWrongType, "$.kind.handles[0].yBounds"},
		{"R4 x outside xBounds", wrap(`[{"id":"pA","label":"Point A","x":99,"xBounds":{"max":50,"min":10},"xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].x"},
		{"R4 y outside yBounds", wrap(`[{"id":"pA","label":"Point A","y":-5,"yBounds":{"max":50,"min":10},"yStateKey":"pt.a.y"}]`), CodeWrongType, "$.kind.handles[0].y"},
		{"R6 zero step", wrap(`[{"id":"pA","label":"Point A","step":0,"xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].step"},
		{"R6 negative step", wrap(`[{"id":"pA","label":"Point A","step":-1,"xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].step"},
		{"R6 zero hitRadius", wrap(`[{"hitRadius":0,"id":"pA","label":"Point A","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].hitRadius"},
		{"R6 negative hitRadius", wrap(`[{"hitRadius":-2,"id":"pA","label":"Point A","xStateKey":"pt.a.x"}]`), CodeWrongType, "$.kind.handles[0].hitRadius"},
		{"R9 too many handles (65)", wrap(`[` + strings.Join(tooMany, ",") + `]`), CodeWrongType, "$.kind.handles"},
		{"R10 same-axis stateKey", wrap(`[{"id":"pA","label":"Point A","xStateKey":"pt.shared","yStateKey":"pt.shared"}]`), CodeWrongType, "$.kind.handles[0].yStateKey"},
		{"R10 duplicate stateKey across handles", wrap(`[{"id":"pA","label":"Point A","xStateKey":"pt.shared"},{"id":"pB","label":"Point B","xStateKey":"pt.shared"}]`), CodeWrongType, "$.kind.handles[1].xStateKey"},
		{"R10 cross-slot collision with manipulation", wrapBoth(`[{"id":"pA","label":"Point A","xStateKey":"canvas.x"}]`, `{"x":{"stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.handles[0].xStateKey"},
		{"R10 cross-slot collision on yStateKey", wrapBoth(`[{"id":"pA","label":"Point A","yStateKey":"canvas.zoom"}]`, `{"zoom":{"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.handles[0].yStateKey"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeNode(tc.doc)
			if err == nil {
				t.Fatalf("expected decode refusal, got nil")
			}
			var derr *DecodeError
			if !errors.As(err, &derr) {
				t.Fatalf("expected *DecodeError, got %T: %v", err, err)
			}
			if derr.Code != tc.wantCode {
				t.Errorf("code = %s, want %s (err: %v)", derr.Code, tc.wantCode, derr)
			}
			if derr.Path != tc.wantPath {
				t.Errorf("path = %q, want %q (err: %v)", derr.Path, tc.wantPath, derr)
			}
		})
	}
}
