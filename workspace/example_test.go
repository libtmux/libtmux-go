package workspace_test

import (
	"context"
	"fmt"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/workspace"
	"github.com/libtmux/libtmux-go/workspace/internal/hangguard"
)

// Load a tmuxp-style document and build the session it describes.
func Example() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	server, err := workspaceExampleServer("libtmux-go-example-workspace")
	if err != nil {
		fmt.Println("server:", err)
		return
	}
	defer closeWorkspaceServer(server)

	document := []byte(`
session_name: review
windows:
  - window_name: editor
    panes:
      - shell_command: printf 'ready\n'
  - window_name: tests
    panes:
      - shell_command: printf 'ready\n'
      - shell_command: printf 'ready\n'
`)
	// docs:workspace-parse given:document []byte
	parsed, err := workspace.Parse(document)
	if err != nil {
		fmt.Println("parse:", err)
		return
	}
	// docs:end

	// docs:workspace-build given:ctx context.Context; server tmux.Server; parsed workspace.Workspace
	session, err := workspace.Build(ctx, server, parsed)
	if session.ID() != "" {
		defer func() {
			cleanup, cancel := context.WithTimeout(
				context.WithoutCancel(ctx),
				5*time.Second,
			)
			defer cancel()
			if err := session.Kill(cleanup); err != nil {
				fmt.Println("clean up session:", err)
			}
		}()
	}
	if err != nil {
		fmt.Println("build:", err)
		return
	}

	name, _ := session.Name()
	windows, err := session.SearchWindows(ctx, nil)
	if err != nil {
		fmt.Println("search windows:", err)
		return
	}
	fmt.Println(name, len(windows))
	// docs:end

	// Output: review 2
}

// Create the initial session with a retained connection, then populate the
// workspace through it. This example requires tmux 3.7 or newer.
func ExampleBuildInto() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	server, err := workspaceExampleServer(
		"libtmux-go-example-workspace-continue",
	)
	if err != nil {
		fmt.Println("server:", err)
		return
	}
	defer closeWorkspaceServer(server)

	described := workspace.Workspace{
		SessionName: "review",
		Windows: []workspace.Window{
			{Name: "editor", Panes: []workspace.Pane{{Shell: "sleep 60"}}},
			{Name: "tests", Panes: []workspace.Pane{{Shell: "sleep 60"}}},
		},
	}
	// docs:workspace-build-into given:ctx context.Context; server tmux.Server; described workspace.Workspace
	request, err := described.InitialSessionRequest()
	if err != nil {
		fmt.Println("request:", err)
		return
	}
	created, connection, err := server.NewSessionConnection(
		ctx,
		request,
		tmux.ConnectionOptions{},
	)
	if created.ID() != "" {
		defer func() {
			cleanup, cancel := context.WithTimeout(
				context.WithoutCancel(ctx),
				5*time.Second,
			)
			defer cancel()
			if err := created.Kill(cleanup); err != nil {
				fmt.Println("clean up session:", err)
			}
		}()
	}
	if err != nil {
		fmt.Println("create:", err)
		return
	}
	defer func() { _ = connection.Close() }()
	session := connection.Session()
	if err := workspace.BuildInto(ctx, session, described); err != nil {
		fmt.Println("build:", err)
		return
	}
	// docs:end
	windows, err := session.SearchWindows(ctx, nil)
	if err != nil {
		fmt.Println("search windows:", err)
		return
	}
	fmt.Println(len(windows))
	// Output: 2
}

// A misspelled key fails the parse rather than being dropped, so a workspace
// that does not do what its author meant says so before anything is built.
func ExampleParse_unknownField() {
	// docs:parse-unknown
	// The key is windows, so window fails the parse.
	_, err := workspace.Parse([]byte("session_name: review\nwindow:\n  - {}\n"))
	fmt.Println(err != nil)
	// docs:end

	// Output: true
}

var workspaceLoan struct {
	server    *tmux.Server
	workloads int
}

func workspaceExampleServer(socketName string) (tmux.Server, error) {
	if workspaceLoan.server != nil {
		workspaceLoan.workloads++
		return *workspaceLoan.server, nil
	}
	return tmux.NewServer(tmux.ServerOptions{SocketName: socketName})
}

func closeWorkspaceServer(server tmux.Server) {
	if workspaceLoan.server == nil {
		ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer cancel()
		_ = server.Kill(ctx)
	}
}
