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

// Every ColumnError and EvalError code and every SchemaError kind is forwarded:
// one that is not cannot be named by a consumer that receives it.
func TestEveryErrorCodeIsForwarded(t *testing.T) {
	forwarded := map[string]bool{}
	for _, block := range constBlocks(t, "dataframe.go") {
		for _, name := range block {
			forwarded[name] = true
		}
	}
	core := filepath.Join("..", "internal", "core", "dataframe")
	// Each block is found by one of its codes.
	for _, block := range []struct{ file, member string }{
		{"model.go", "NotJSON"},                // the decode codes
		{"model.go", "UnknownColumn"},          // the evaluation codes
		{"schema.go", "SchemaDuplicateColumn"}, // the schema patch refusal kinds
	} {
		for _, code := range blockWith(t, constBlocks(t, filepath.Join(core, block.file)), block.member) {
			if !forwarded[code] {
				t.Errorf("error code %s is not forwarded by the public dataframe package", code)
			}
		}
	}
}
