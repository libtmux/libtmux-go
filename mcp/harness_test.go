package mcp_test

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	tmuxmcp "github.com/libtmux/libtmux-go/mcp"
	"github.com/libtmux/libtmux-go/tmux"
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

func TestExampleNewServerPreservesExistingDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const legacyExampleSocket = "libtmux-go-example-which-pane"
	sentinel, err := tmux.NewServer(tmux.ServerOptions{SocketName: legacyExampleSocket})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := sentinel.Kill(ctx); err != nil {
			t.Errorf("stop sentinel: %v", err)
		}
	})
	if _, err := sentinel.NewSession(ctx, tmux.NewSessionRequest{
		Name: "sentinel", Command: "sleep 60",
	}); err != nil {
		t.Fatal(err)
	}

	if err := whichPaneAmIIn(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sentinel.SessionByName(ctx, "sentinel"); err != nil {
		t.Fatalf("example removed the sentinel: %v", err)
	}
}
