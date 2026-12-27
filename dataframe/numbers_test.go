package dataframe_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/dataframe"
)

func longNumber(head string, zeros int, tail string) string {
	return head + strings.Repeat("0", zeros) + tail
}

// Phase 3280: every reader of this package reads a number of any length to its value,
// and refuses one past the finite range.
func TestEveryReaderReadsALongNumberToItsValue(t *testing.T) {
	column := func(ty string) func(string) (string, *dataframe.ColumnError) {
		return func(n string) (string, *dataframe.ColumnError) {
			schema := ""
			if ty != "" {
				schema = `,"schema":[{"name":"x","type":"` + ty + `"}]`
			}
			src, err := dataframe.DecodeSource(`{"columns":{"x":{"validity":[true],"values":[` + n + `]}}` + schema + `}`)
			if err != nil {
				return "", err
			}
			c := src.(dataframe.Embedded).Table.Columns[0]
			return fmt.Sprint(c.Type, " ", c.Cells[0].Value), nil
		}
	}
	literal := func(step string) func(string) (string, *dataframe.ColumnError) {
		return func(n string) (string, *dataframe.ColumnError) {
			steps, err := dataframe.DecodePipeline(strings.Replace(step, "#", n, 1))
			if err != nil {
				return "", err
			}
			var e dataframe.ColExpr
			if f, ok := steps[0].(dataframe.Filter); ok {
				e = f.Pred.(dataframe.Binary).Right
			} else {
				e = steps[0].(dataframe.Derive).Expr
			}
			c := e.(dataframe.Lit).Cell
			return fmt.Sprint(c.Kind, " ", c.Value), nil
		}
	}
	edit := func(kind string) func(string) (string, *dataframe.ColumnError) {
		return func(n string) (string, *dataframe.ColumnError) {
			g, err := dataframe.DecodeGridEdit(`{"$type":"GridEdit","key":"k","op":{"$type":"setCell","col":"x","row":0,"value":{"$type":"` + kind + `","v":` + n + `}}}`)
			if err != nil {
				return "", err
			}
			c := g.Op.(dataframe.SetCell).Value
			return fmt.Sprint(c.Kind, " ", c.Value), nil
		}
	}
	one, ten, seven := longNumber("1", 5000, "e-5000"), longNumber("1", 900, "e-899"), longNumber("7", 900, ".0e-900")
	past := longNumber("1", 900, "e-500")
	for name, c := range map[string]struct {
		read            func(string) (string, *dataframe.ColumnError)
		one, ten, seven string
	}{
		"float column":        {column("float"), "float 1", "float 10", "float 7"},
		"int column":          {column("int"), "int 1", "int 10", "int 7"},
		"decimal column":      {column("decimal"), "decimal 1", "decimal 10", "decimal 7"},
		"timestamp column":    {column("timestamp"), "timestamp 1970-01-01T00:00:01Z", "timestamp 1970-01-01T00:00:10Z", "timestamp 1970-01-01T00:00:07Z"},
		"timestamp_ms column": {column("timestamp_ms"), "timestamp_ms 1970-01-01T00:00:00.001Z", "timestamp_ms 1970-01-01T00:00:00.01Z", "timestamp_ms 1970-01-01T00:00:00.007Z"},
		"inferred column":     {column(""), "int 1", "int 10", "int 7"},
		"float literal":       {literal(`[{"$type":"derive","name":"y","expr":{"$type":"lit","cell":{"$type":"Float","value":#}}}]`), "float 1", "float 10", "float 7"},
		"flat filter value":   {literal(`[{"$type":"filter","column":"x","op":"le","value":#}]`), "float 1", "float 10", "float 7"},
		"grid edit Float":     {edit("Float"), "float 1", "float 10", "float 7"},
		"grid edit Int":       {edit("Int"), "int 1", "int 10", "int 7"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, n := range [][2]string{{one, c.one}, {ten, c.ten}, {seven, c.seven}} {
				if got, err := c.read(n[0]); err != nil || got != n[1] {
					t.Errorf("%.3s…%s = %s, %v; want %s", n[0], n[0][len(n[0])-8:], got, err, n[1])
				}
			}
			if got, err := c.read(past); err == nil {
				t.Errorf("1e400, spelt long, reads as %s; want a refusal", got)
			}
		})
	}
}

// Phase 3280: columns inferred for a source with no schema stand in the order of their
// names' UTF-16 units, where a character above U+FFFF is below U+E000 to U+FFFF.
func TestInferredColumnsStandInUTF16Order(t *testing.T) {
	cell := `:{"validity":[true],"values":[1]}`
	src, err := dataframe.DecodeSource(`{"columns":{"\uff21"` + cell + `,"\ud83d\ude00"` + cell + `,"b"` + cell + `,"\u00e9"` + cell + `}}`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range src.(dataframe.Embedded).Table.Schema {
		names = append(names, e.Name)
	}
	if got, want := strings.Join(names, " "), "b \u00e9 \U0001f600 \uff21"; got != want {
		t.Errorf("columns stand %s, want %s", got, want)
	}
}
