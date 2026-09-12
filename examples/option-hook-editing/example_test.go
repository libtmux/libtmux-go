package main

import (
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-option-hook-editing"))
}

func TestOptionHookEditing(t *testing.T) {
	if !exampletest.Borrow(t, run) {
		exampletest.Server(t, run)
	}
}
