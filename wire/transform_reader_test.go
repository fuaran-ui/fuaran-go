package wire

import (
	"errors"
	"strings"
	"testing"
)

const (
	xCol     = `{"$type":"col","name":"x"}`
	xInt     = `{"columns":{"x":{"validity":[true],"values":[1]}},"schema":[{"name":"x","type":"int"}]}`
	xDecimal = `{"columns":{"x":{"validity":[true,false],"values":["12.5","0"]}},"schema":[{"name":"x","type":"decimal"}]}`
	rounding = `{"mode":"half-even","scale":2}`
)

func metricOf(binding string) string {
	return `{"id":"m","kind":{"$type":"Metric","label":"L","value":` + binding + `}}`
}

func transformOf(pipeline, source string) string {
	return metricOf(`{"$type":"Transform","pipeline":[` + pipeline + `],"source":` + source + `}`)
}

func deriveOf(expr string) string { return `{"$type":"derive","expr":` + expr + `,"name":"z"}` }

func exprOf(expr string) string { return metricOf(`{"$type":"Expr","expr":` + expr + `}`) }

func checkWritten(t *testing.T, document, want string) {
	t.Helper()
	node, err := DecodeNode(document)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if got, err := EncodeNode(node); err != nil || got != want {
		t.Errorf("written as %s, %v; want %s", got, err, want)
	}
}

func checkRefused(t *testing.T, document string, code DecodeErrorCode, path string) {
	t.Helper()
	_, err := DecodeNode(document)
	var refused *DecodeError
	if !errors.As(err, &refused) || refused.Code != code || refused.Path != path {
		t.Errorf("answers %v; want %s at %s", err, code, path)
	}
}

// Phase 3293: a node document reads every form of the pipeline language. Each document
// is canonical, so it is written as it stands, in a node and in an op that carries one.
func TestANodeReadsEveryPipelineForm(t *testing.T) {
	decimalLit := `{"$type":"lit","cell":{"$type":"Decimal","value":"1.5"}}`
	intLit := `{"$type":"lit","cell":{"$type":"Int","value":3}}`
	quotient := func(dividend string) string {
		return `{"$type":"quotient","dividend":` + dividend + `,"divisor":` + intLit + `,"rounding":` + rounding + `}`
	}
	agg := `{"$type":"groupBy","aggs":[{"fn":"countDistinct","name":"n","of":"x"}],"keys":[]}`
	for name, document := range map[string]string{
		"decimal column":        transformOf("", xDecimal),
		"cast to decimal":       transformOf(deriveOf(`{"$type":"cast","expr":`+xCol+`,"type":"decimal"}`), xInt),
		"quotient":              transformOf(deriveOf(quotient(xCol)), xInt),
		"rounded":               transformOf(deriveOf(`{"$type":"rounded","expr":`+xCol+`,"rounding":`+rounding+`}`), xInt),
		"rounded, param scale":  transformOf(deriveOf(`{"$type":"rounded","expr":`+xCol+`,"rounding":{"mode":"up","scale":{"$param":"p"}}}`), xInt),
		"least":                 transformOf(deriveOf(`{"$type":"apply","args":[`+xCol+`,`+intLit+`],"fn":"least"}`), xInt),
		"greatest":              transformOf(deriveOf(`{"$type":"apply","args":[`+xCol+`,`+intLit+`],"fn":"greatest"}`), xInt),
		"Decimal literal":       transformOf(deriveOf(decimalLit), xInt),
		"convert":               transformOf(deriveOf(`{"$type":"convert","expr":`+xCol+`,"unit":"km"}`), xInt),
		"intersect":             transformOf(`{"$type":"intersect","source":`+xDecimal+`}`, xDecimal),
		"except":                transformOf(`{"$type":"except","source":`+xInt+`}`, xInt),
		"union over decimals":   transformOf(`{"$type":"union","source":`+xDecimal+`}`, xDecimal),
		"join over decimals":    transformOf(`{"$type":"join","how":"inner","on":[{"a":"x","b":"x"}],"source":`+xDecimal+`}`, xInt),
		"groupBy countDistinct": transformOf(agg, xInt),
		"pivot countDistinct":   transformOf(`{"$type":"pivot","agg":"countDistinct","index":["x"],"on":"x","values":"x"}`, xInt),
		"Expr quotient":         exprOf(quotient(intLit)),
		"Expr Decimal literal":  exprOf(decimalLit),
		"Expr convert":          exprOf(`{"$type":"convert","expr":` + intLit + `,"unit":"km"}`),
		"State default": metricOf(`{"$type":"Transform","pipeline":[],"source":{"$type":"State","defaultValue":` +
			xDecimal + `,"key":"k"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			checkWritten(t, document, document)
			carried := `{"$type":"InsertChild","child":` + document + `,"index":0,"parentId":"b"}`
			op, err := DecodeOp(carried)
			if err != nil {
				t.Fatalf("refused in an op: %v", err)
			}
			if got, err := EncodeOp(op); err != nil || got != carried {
				t.Errorf("an op is written as %s, %v; want %s", got, err, carried)
			}
		})
	}
}

// The lenient spellings of the newly read forms are written canonically.
func TestANodeWritesTheNewFormsCanonically(t *testing.T) {
	for name, c := range map[string]struct{ given, want string }{
		"decimal cells": {transformOf("", `{"columns":{"x":{"validity":[true,true,false],"values":["12.50",2.0,"junk"]}},"schema":[{"name":"x","type":"decimal"}]}`),
			transformOf("", `{"columns":{"x":{"validity":[true,true,false],"values":["12.5","2","0"]}},"schema":[{"name":"x","type":"decimal"}]}`)},
		"Decimal literal": {exprOf(`{"$type":"lit","cell":{"$type":"Decimal","value":3}}`),
			exprOf(`{"$type":"lit","cell":{"$type":"Decimal","value":"3"}}`)},
		"flat greatest": {transformOf(deriveOf(`{"$type":"greatest","expr":`+xCol+`}`), xInt),
			transformOf(deriveOf(`{"$type":"apply","args":[`+xCol+`],"fn":"greatest"}`), xInt)},
	} {
		t.Run(name, func(t *testing.T) { checkWritten(t, c.given, c.want) })
	}
}

func columnWith(member string) string {
	return `{"columns":{"x":{"validity":[true],"values":[1]}},"schema":[{` + member + `"name":"x","type":"int"}]}`
}

// Phase 3293: a column's metadata is kept, its unit in canonical text, and refused where
// it does not parse, in the source and in a source a step or a State default holds.
func TestANodeKeepsAndChecksColumnMetadata(t *testing.T) {
	kept := columnWith(`"description":"D","ext":{"a":"b"},"label":"L",`)
	checkWritten(t, transformOf(`{"$type":"union","source":`+kept+`}`, kept), transformOf(`{"$type":"union","source":`+kept+`}`, kept))
	checkWritten(t, transformOf("", columnWith(`"unit":"m.m",`)),
		transformOf("", strings.Replace(columnWith(""), `"type":"int"`, `"type":"int","unit":"m2"`, 1)))
	for _, member := range []string{`"unit":"zz",`, `"unit":1,`, `"label":3,`, `"description":[],`, `"ext":"e",`, `"ext":{"a":1},`} {
		bad := columnWith(member)
		checkRefused(t, transformOf("", bad), CodeWrongType, "$.kind.value.source")
		checkRefused(t, transformOf(`{"$type":"union","source":`+bad+`}`, xInt), CodeWrongType, "$.kind.value.pipeline")
		checkRefused(t, transformOf("", `{"$type":"State","defaultValue":`+bad+`,"key":"k"}`), CodeWrongType, "$.kind.value.source")
	}
}

// Phase 3293: a ref source writes the empty schema whatever schema it was given.
func TestARefSourceWritesTheEmptySchema(t *testing.T) {
	given, want := `{"ref":"r","schema":[{"name":"x","type":"int"}]}`, `{"ref":"r","schema":[]}`
	checkWritten(t, transformOf(`{"$type":"union","source":`+given+`}`, given), transformOf(`{"$type":"union","source":`+want+`}`, want))
}

// Phase 3293: the size limit, the `col` check and the unbound-param check see inside
// the forms a node newly reads.
func TestTheExpressionChecksSeeTheNewForms(t *testing.T) {
	const pipelineExpr, expr = "$.kind.value.pipeline[0].expr", "$.kind.value.expr"
	wide := func(n int) string { // n nodes, a lit each but the first
		return `{"$type":"coalesce","exprs":[` + strings.TrimSuffix(strings.Repeat(`{"$type":"lit","cell":{"$type":"Null"}},`, n-1), ",") + `]}`
	}
	forms := map[string]struct {
		of    func(string) string
		nodes int // beside the operand, a rounding's scale one of them
	}{
		"dividend": {func(e string) string {
			return `{"$type":"quotient","dividend":` + e + `,"divisor":{"$type":"lit","cell":{"$type":"Int","value":1}},"rounding":` + rounding + `}`
		}, 3},
		"divisor": {func(e string) string {
			return `{"$type":"quotient","dividend":{"$type":"lit","cell":{"$type":"Int","value":1}},"divisor":` + e + `,"rounding":` + rounding + `}`
		}, 3},
		"rounded": {func(e string) string {
			return `{"$type":"rounded","expr":` + e + `,"rounding":` + rounding + `}`
		}, 2},
		"convert": {func(e string) string { return `{"$type":"convert","expr":` + e + `,"unit":"km"}` }, 1},
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			fits, over := form.of(wide(MaxExprNodes-form.nodes)), form.of(wide(MaxExprNodes-form.nodes+1))
			checkWritten(t, exprOf(fits), exprOf(fits))
			checkRefused(t, exprOf(over), CodeLimitExceeded, expr)
			checkRefused(t, transformOf(deriveOf(over), xInt), CodeLimitExceeded, pipelineExpr)
			checkRefused(t, exprOf(form.of(xCol)), CodeWrongType, expr)
			checkRefused(t, exprOf(form.of(`{"$type":"param","name":"p"}`)), CodeWrongType, expr)
		})
	}
	scaled := func(params string) string {
		return metricOf(`{"$type":"Expr","expr":{"$type":"rounded","expr":{"$type":"lit","cell":{"$type":"Int","value":1}},"rounding":{"mode":"up","scale":{"$param":"p"}}}` + params + `}`)
	}
	checkRefused(t, scaled(""), CodeWrongType, expr)
	bound := scaled(`,"params":[{"from":{"$type":"Static","value":1},"name":"p"}]`)
	checkWritten(t, bound, bound)
}

// What must not move beside the one reader: a name slot that is no string is refused,
// an integer slot refuses 2.0, and a column named twice is written with its last cells.
func TestWhatTheOneReaderLeavesAlone(t *testing.T) {
	const path = "$.kind.value.pipeline"
	window := `{"$type":"window","as":"w","fn":"rank","of":"x","orderBy":[],"partitionBy":[]}`
	pivot := `{"$type":"pivot","agg":"sum","index":[],"on":"x","values":"x"}`
	for _, bad := range []string{"1", "null", "[]", "{}", "true"} {
		for _, step := range []string{
			strings.Replace(window, `"of":"x"`, `"of":`+bad, 1), strings.Replace(window, `"as":"w"`, `"as":`+bad, 1),
			strings.Replace(pivot, `"on":"x"`, `"on":`+bad, 1), strings.Replace(pivot, `"values":"x"`, `"values":`+bad, 1),
		} {
			checkRefused(t, transformOf(step, xInt), CodeWrongType, path)
		}
	}
	checkRefused(t, transformOf(`{"$type":"limit","n":2.0}`, xInt), CodeWrongType, path)
	checkRefused(t, transformOf(deriveOf(`{"$type":"rounded","expr":`+xCol+`,"rounding":{"mode":"up","scale":2.0}}`), xInt), CodeWrongType, path)

	twice := func(cell string) string {
		return `{"columns":{"x":{"validity":[true],"values":[` + cell + `]}},"schema":[{"name":"x","type":"int"},{"name":"x","type":"timestamp"}]}`
	}
	steps := func(source string) string {
		return `{"$type":"union","source":` + source + `},{"$type":"join","how":"left","on":[],"source":` + source + `}`
	}
	last := twice(`"1970-01-01T00:00:01Z"`)
	checkWritten(t, transformOf(steps(twice("1")), twice("1")), transformOf(steps(last), last))
}

// A malformed value under a node's source, pipeline or expression is refused, never a panic.
func TestAMalformedComputeValueIsRefused(t *testing.T) {
	for _, bad := range []string{"null", "1", `"s"`, "true", "[null]", "[1]", `{"$type":1}`, `[{"$type":null}]`, `{"$type":"lit","cell":null}`} {
		for path, document := range map[string]string{
			"$.kind.value.source":   transformOf("", bad),
			"$.kind.value.pipeline": metricOf(`{"$type":"Transform","pipeline":` + bad + `,"source":` + xInt + `}`),
			"$.kind.value.expr":     exprOf(bad),
		} {
			checkRefused(t, document, CodeWrongType, path)
		}
		checkRefused(t, transformOf(deriveOf(bad), xInt), CodeWrongType, "$.kind.value.pipeline")
		checkRefused(t, transformOf(`{"$type":"union","source":`+bad+`}`, xInt), CodeWrongType, "$.kind.value.pipeline")
	}
}
