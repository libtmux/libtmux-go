package mcp_test

import (
	"os"
	"slices"
	"testing"

	tmuxmcp "github.com/libtmux/libtmux-go/mcp"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	runExecutableFixture()
	if os.Getenv("LIBTMUX_MCP_ATTACH_HELPER") == "1" &&
		slices.Equal(os.Args[1:], []string{"-test.run=^TestPaneInputAttachHelper$"}) {
		os.Exit(m.Run())
	}
	if err := os.Setenv(tmuxmcp.ToolsetsEnvironmentVariable, "inspect,manage,execute,teardown"); err != nil {
		panic(err)
	}
	os.Exit(tmuxtest.Main(m))
}
