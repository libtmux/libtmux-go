package main

import (
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

func TestQueries(t *testing.T) {
	exampletest.ProgramPreservingNamedServer(t, "libtmux-queries", run)
}

// Each query prints a label with its filter. Compare the Go expressions
// so the label still describes the filter after formatting.
func TestEveryQueryIsLabeledWithItsOwnSource(t *testing.T) {
	source, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "main.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	canonical := func(source string) string {
		t.Helper()
		expr, err := parser.ParseExpr(source)
		if err != nil {
			t.Fatalf("parse %q: %v", source, err)
		}
		var out strings.Builder
		// An empty file set makes the printer ignore input line breaks.
		if err := format.Node(&out, token.NewFileSet(), expr); err != nil {
			t.Fatalf("format %q: %v", source, err)
		}
		return out.String()
	}

	checked := 0
	ast.Inspect(file, func(node ast.Node) bool {
		entry, ok := node.(*ast.CompositeLit)
		if !ok || entry.Type != nil || len(entry.Elts) != 2 {
			return true
		}
		label, ok := entry.Elts[0].(*ast.BasicLit)
		if !ok || label.Kind != token.STRING {
			return true
		}
		named, err := strconv.Unquote(label.Value)
		if err != nil {
			t.Fatalf("unquote %s: %v", label.Value, err)
		}
		expression := entry.Elts[1]
		start := fileSet.Position(expression.Pos()).Offset
		end := fileSet.Position(expression.End()).Offset
		written := string(source[start:end])
		checked++
		if canonical(named) != canonical(written) {
			t.Errorf("a query is labeled\n\t%s\nbut its filter is\n\t%s", named, written)
		}
		return true
	})
	if checked < 5 {
		t.Fatalf("checked %d labeled queries, want at least 5; the scan is broken", checked)
	}
}
