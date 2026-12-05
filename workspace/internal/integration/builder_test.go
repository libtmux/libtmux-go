package integration

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	"github.com/libtmux/libtmux-go/workspace"
)

func TestBuildRunsInheritedCommandsInInitialPane(t *testing.T) {
	const document = `session_name: inherited
shell_command_before: printf 'session\n' >> startup.log
windows:
  - shell_command_before: printf 'window\n' >> startup.log
`
	for _, test := range []struct {
		name  string
		panes string
	}{
		{name: "omitted"},
		{name: "null", panes: "    panes: null\n"},
		{name: "empty list", panes: "    panes: []\n"},
		{name: "null entry", panes: "    panes: [null]\n"},
		{name: "explicit empty pane", panes: "    panes: [{}]\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			described, err := workspace.Parse([]byte(document + test.panes))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			described.StartDirectory = t.TempDir()
			server := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{FixedShell: true})
			session, err := workspace.Build(ctx, server, described)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			panes, err := session.SearchPanes(ctx, nil)
			if err != nil {
				t.Fatalf("search panes: %v", err)
			}
			if len(panes) != 1 {
				t.Fatalf("built %d panes, want 1", len(panes))
			}

			pane := panes[0]
			tmuxtest.WaitForShellReady(ctx, t, pane)
			// Open the log after any queued startup commands have run.
			tmuxtest.TypeAndWait(ctx, t, pane, ": >> startup.log")
			data, err := os.ReadFile(filepath.Join(described.StartDirectory, "startup.log"))
			if err != nil {
				t.Fatalf("read startup log: %v", err)
			}
			if got, want := string(data), "session\nwindow\n"; got != want {
				t.Errorf("startup log = %q, want %q", got, want)
			}
		})
	}
}
