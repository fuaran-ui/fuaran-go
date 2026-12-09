package wire

import (
	"errors"
	"testing"
)

const drawingManipulationFull = `{"id":"drawing-manipulation","kind":{"$type":"Drawing","manipulation":{"panX":{"initial":0,"max":50,"min":-50,"stateKey":"canvas.panX"},"panY":{"initial":0,"max":50,"min":-50,"stateKey":"canvas.panY"},"reset":true,"x":{"initial":0,"sensitivity":0.0314,"stateKey":"canvas.x","step":0.05},"y":{"initial":0.4,"max":1.48,"min":-1.48,"sensitivity":-0.0314,"stateKey":"canvas.y","step":0.05},"zoom":{"initial":1,"max":4,"min":0.25,"stateKey":"canvas.zoom"}},"shapes":[{"$type":"Circle","cx":50,"cy":34,"r":12,"style":{"fill":{"$type":"Static","value":"#3366cc"},"opacity":{"$type":"Static","value":0.9},"stroke":{"$type":"Static","value":"#102040"},"strokeWidth":{"$type":"Static","value":1.5}}}],"style":{},"title":"Interactive 2D surface","viewBox":{"height":68,"minX":0,"minY":0,"width":100}}}`

const drawingManipulationMinimal = `{"id":"drawing-manipulation-minimal","kind":{"$type":"Drawing","manipulation":{"x":{"stateKey":"canvas.x"}},"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`

const drawingManipulationExplicitResetFalse = `{"id":"drawing-manipulation-minimal","kind":{"$type":"Drawing","manipulation":{"reset":false,"x":{"stateKey":"canvas.x"}},"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`

const drawingWithoutManipulation = `{"id":"drawing-plain","kind":{"$type":"Drawing","shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`

func TestDrawingManipulationRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"full", drawingManipulationFull, drawingManipulationFull},
		{"minimal", drawingManipulationMinimal, drawingManipulationMinimal},
		{"reset-false-normalises-to-omitted", drawingManipulationExplicitResetFalse, drawingManipulationMinimal},
		{"plain-omits-manipulation", drawingWithoutManipulation, drawingWithoutManipulation},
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

func TestDrawingManipulationNullOmittedOnEncode(t *testing.T) {
	node := Node{
		ID: "drawing-plain",
		Kind: Obj{
			Tag: "Drawing",
			Fields: map[string]Value{
				"manipulation": Null{},
				"shapes":       Arr{},
				"style":        Obj{Fields: map[string]Value{}},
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
		t.Errorf("nil/Null manipulation must be omitted:\n got  %s\n want %s", got, drawingWithoutManipulation)
	}
}

func TestDrawingManipulationRejects(t *testing.T) {
	wrap := func(manipJSON string) string {
		return `{"id":"d","kind":{"$type":"Drawing","manipulation":` + manipJSON + `,"shapes":[],"style":{},"viewBox":{"height":100,"minX":0,"minY":0,"width":100}}}`
	}
	cases := []struct {
		name     string
		doc      string
		wantCode DecodeErrorCode
		wantPath string
	}{
		{"R1 empty object", wrap(`{}`), CodeWrongType, "$.kind.manipulation"},
		{"R1 reset-only empty", wrap(`{"reset":true}`), CodeWrongType, "$.kind.manipulation"},
		{"R2 empty stateKey", wrap(`{"x":{"stateKey":""}}`), CodeWrongType, "$.kind.manipulation.x.stateKey"},
		{"R2 whitespace stateKey", wrap(`{"x":{"stateKey":"   "}}`), CodeWrongType, "$.kind.manipulation.x.stateKey"},
		{"R2 host-reserved stateKey", wrap(`{"x":{"stateKey":"host.dragX"}}`), CodeWrongType, "$.kind.manipulation.x.stateKey"},
		{"missing stateKey", wrap(`{"x":{}}`), CodeMissingField, "$.kind.manipulation.x.stateKey"},
		{"R3 non-finite min NaN", wrap(`{"x":{"min":"NaN","stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.min"},
		{"R3 non-finite max Inf", wrap(`{"x":{"max":"Infinity","stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.max"},
		{"R3 non-finite initial -Inf", wrap(`{"x":{"initial":"-Infinity","stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.initial"},
		{"R3 non-finite sensitivity", wrap(`{"x":{"sensitivity":"NaN","stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.sensitivity"},
		{"R3 non-finite step", wrap(`{"x":{"stateKey":"canvas.x","step":"Infinity"}}`), CodeWrongType, "$.kind.manipulation.x.step"},
		{"R4 inverted bounds", wrap(`{"x":{"max":-10,"min":10,"stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x"},
		{"R4 initial above max", wrap(`{"x":{"initial":20,"max":10,"min":-10,"stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.initial"},
		{"R4 initial below min", wrap(`{"x":{"initial":-20,"max":10,"min":-10,"stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.initial"},
		{"R5 zoom min zero", wrap(`{"zoom":{"min":0,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom.min"},
		{"R5 zoom min negative", wrap(`{"zoom":{"min":-0.5,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom.min"},
		{"R5 zoom max nonpositive", wrap(`{"zoom":{"max":0,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom.max"},
		{"R5 zoom effective inverted max", wrap(`{"zoom":{"max":0.1,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom"},
		{"R5 zoom effective inverted min", wrap(`{"zoom":{"min":5,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom"},
		{"R5 zoom initial outside effective bounds", wrap(`{"zoom":{"initial":5,"stateKey":"canvas.zoom"}}`), CodeWrongType, "$.kind.manipulation.zoom.initial"},
		{"R6 zero sensitivity", wrap(`{"x":{"sensitivity":0,"stateKey":"canvas.x"}}`), CodeWrongType, "$.kind.manipulation.x.sensitivity"},
		{"R6 zero step", wrap(`{"x":{"stateKey":"canvas.x","step":0}}`), CodeWrongType, "$.kind.manipulation.x.step"},
		{"R6 negative step", wrap(`{"x":{"stateKey":"canvas.x","step":-1}}`), CodeWrongType, "$.kind.manipulation.x.step"},
		{"R10 duplicate stateKey x/y", wrap(`{"x":{"stateKey":"canvas.shared"},"y":{"stateKey":"canvas.shared"}}`), CodeWrongType, "$.kind.manipulation.y.stateKey"},
		{"R10 duplicate stateKey panX/zoom", wrap(`{"panX":{"stateKey":"canvas.dup"},"zoom":{"stateKey":"canvas.dup"}}`), CodeWrongType, "$.kind.manipulation.zoom.stateKey"},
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
