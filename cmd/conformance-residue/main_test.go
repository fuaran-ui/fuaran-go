package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestReadEventsKeepsAFailingTestsOwnOutput(t *testing.T) {
	stream := strings.Join([]string{
		`{"Action":"start","Package":"ex/a"}`,
		`{"Action":"output","Package":"ex/a","Test":"TestSame","Output":"a_test.go:7: got 1, "}`,
		`{"Action":"output","Package":"ex/b","Test":"TestSame","Output":"from the passing package\n"}`,
		`{"Action":"output","Package":"ex/a","Test":"TestSame","Output":"want 2\n"}`,
		`{"Action":"output","Package":"ex/a","Test":"TestQuiet","Output":"noise\n"}`,
		`{"Action":"pass","Package":"ex/a","Test":"TestQuiet"}`,
		`{"Action":"pass","Package":"ex/b","Test":"TestSame"}`,
		`{"Action":"fail","Package":"ex/a","Test":"TestSame"}`,
		`{"Action":"fail","Package":"ex/a"}`,
	}, "\n")
	res, err := readEvents(strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.failed) != 1 || !res.failed["TestSame"] {
		t.Fatalf("failed = %v, want only TestSame", res.failed)
	}

	var report strings.Builder
	writeRegression(&report, "TestSame", res.output["TestSame"])
	want := "  TestSame\n    --- output (ex/a):\n    | a_test.go:7: got 1, want 2\n"
	if report.String() != want {
		t.Fatalf("report =\n%s\nwant\n%s", report.String(), want)
	}
}

func TestBoundOutputKeepsBothEnds(t *testing.T) {
	var sb strings.Builder
	for i := range 500 {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	sb.WriteString(strings.Repeat("x", outputLineBytes+5))
	lines := boundOutput(sb.String())
	if len(lines) != outputHeadLines+outputTailLines+1 {
		t.Fatalf("got %d lines", len(lines))
	}
	if lines[0] != "line 0" || lines[outputHeadLines] != "... (401 line(s) omitted) ..." || lines[len(lines)-2] != "line 499" {
		t.Fatalf("wrong lines kept: %q", lines)
	}
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, "x... (5 byte(s) omitted)") {
		t.Fatalf("overlong line not shortened: ends %q", last[len(last)-40:])
	}
}
