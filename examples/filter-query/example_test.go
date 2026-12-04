package main

import (
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-filter-query"))
}

func TestFilterQuery(t *testing.T) {
	if !exampletest.Borrow(t, run, "live matches: 1", "active panes:") {
		exampletest.Server(t, run)
	}
}
