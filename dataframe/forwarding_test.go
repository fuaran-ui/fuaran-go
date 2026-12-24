package dataframe_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// constBlocks is the names declared by each const block of a source file.
func constBlocks(t *testing.T, path string) [][]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var blocks [][]string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		var names []string
		for _, spec := range gen.Specs {
			for _, name := range spec.(*ast.ValueSpec).Names {
				names = append(names, name.Name)
			}
		}
		blocks = append(blocks, names)
	}
	return blocks
}

// blockWith is the const block that declares name.
func blockWith(t *testing.T, blocks [][]string, name string) []string {
	t.Helper()
	for _, block := range blocks {
		for _, declared := range block {
			if declared == name {
				return block
			}
		}
	}
	t.Fatalf("no const block declares %s", name)
	return nil
}

// Every ColumnError and EvalError code is forwarded: a code that is not cannot
// be named by a consumer that receives it.
func TestEveryErrorCodeIsForwarded(t *testing.T) {
	internal := constBlocks(t, filepath.Join("..", "internal", "core", "dataframe", "model.go"))
	forwarded := map[string]bool{}
	for _, name := range blockWith(t, constBlocks(t, "dataframe.go"), "UnknownColumn") {
		forwarded[name] = true
	}
	// Each block is found by one of its codes: the decode codes, then the
	// evaluation codes.
	for _, member := range []string{"NotJSON", "UnknownColumn"} {
		for _, code := range blockWith(t, internal, member) {
			if !forwarded[code] {
				t.Errorf("error code %s is not forwarded by the public dataframe package", code)
			}
		}
	}
}
