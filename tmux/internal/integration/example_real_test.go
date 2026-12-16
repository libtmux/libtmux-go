package integration

import (
	"bytes"
	"context"
	"errors"
	"go/doc"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	"github.com/libtmux/libtmux-go/tmuxq"
)

func TestPublishedExamplesLeaveNamedServersAlone(t *testing.T) {
	root := repositoryRoot(t)
	files := token.NewFileSet()
	source := filepath.Join(root, "tmux", "example_test.go")
	parsed, err := parser.ParseFile(files, source, nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	examples := make(map[string]*doc.Example)
	for _, example := range doc.Examples(parsed) {
		examples["Example"+example.Name] = example
	}

	for _, test := range []struct {
		name, formerSocket string
	}{
		{"Example", "libtmux-go-example-workflow"},
		{"ExampleServer_CheckAlive", "libtmux-go-example-check-alive"},
	} {
		t.Run(test.name, func(t *testing.T) {
			example := examples[test.name]
			if example == nil || example.Play == nil {
				t.Fatal("pkgsite has no Play program")
			}
			var program bytes.Buffer
			if err := format.Node(&program, files, example.Play); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			source := filepath.Join(dir, "main.go")
			if err := os.WriteFile(source, program.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			binary := filepath.Join(dir, "play")
			build := exec.CommandContext(ctx, "go", "build", "-o", binary, source)
			build.Dir = root
			if output, err := build.CombinedOutput(); err != nil {
				t.Fatalf("build Play program: %v\n%s", err, output)
			}

			defaultSandboxSocketDirectory(t)
			sentinel, err := tmux.NewServer(tmux.ServerOptions{
				Binary:     testTmuxBinary(t),
				SocketName: test.formerSocket,
				ConfigFile: os.DevNull,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { killServer(t, sentinel) })
			session, err := sentinel.NewSession(ctx, tmux.NewSessionRequest{
				Name: "sentinel", Command: "cat",
			})
			if err != nil {
				t.Fatal(err)
			}

			run := exec.CommandContext(ctx, binary)
			output, err := run.CombinedOutput()
			if err != nil || string(output) != example.Output {
				t.Errorf("Play output = %q, %v, want %q", output, err, example.Output)
			}
			sessions, err := sentinel.Sessions(ctx)
			if err != nil || len(sessions) != 1 || sessions[0].ID() != session.ID() {
				t.Errorf("sessions after Play = %v, %v, want only %s", sessions, err, session.ID())
			}
		})
	}
}

func TestCreationMutationExampleAgainstRealTmux(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "project", WindowName: "editor",
	})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	windowName := "tests"
	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: &windowName, Attach: true,
	})
	if err != nil {
		t.Fatalf("NewWindow() error = %v", err)
	}
	pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{
		Direction: tmux.PaneDirectionRight,
	})
	if err != nil {
		t.Fatalf("SplitPane() error = %v", err)
	}
	selected, err := pane.Select(ctx, tmux.PaneSelectRequest{})
	if err != nil {
		t.Fatalf("Pane.Select() error = %v", err)
	}
	if selected.SessionID() != session.ID() || selected.WindowID() != window.ID() ||
		selected.ID() != pane.ID() {
		t.Fatalf("selected pane = %#v, want exact %s:%s:%s view", selected,
			session.ID(), window.ID(), pane.ID())
	}

	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	project, err := snapshot.SessionByID(session.ID())
	if err != nil {
		t.Fatalf("SessionByID() error = %v", err)
	}
	currentWindowID, ok := project.Formats().WindowID()
	if !ok || currentWindowID != window.ID() {
		t.Fatalf("current window = %q, want %s", currentWindowID, window.ID())
	}
	var exactWindow tmux.Window
	for _, candidate := range snapshot.WindowsByID(window.ID()) {
		if candidate.SessionID() == session.ID() {
			exactWindow = candidate
			break
		}
	}
	if exactWindow.ID() == "" {
		t.Fatalf("example window %s:%s is missing", session.ID(), window.ID())
	}
	activePaneID, ok := exactWindow.Formats().PaneID()
	if !ok || activePaneID != pane.ID() {
		t.Fatalf("active pane = %q, want %s", activePaneID, pane.ID())
	}
}

func TestPaneFilterPredicateExampleAgainstRealTmux(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)

	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("Sessions() = (%#v, %v), want one session", sessions, err)
	}
	windows := relatedWindows(t, sessions[0])
	if len(windows) != 1 {
		t.Fatalf("session windows = %d, want 1", len(windows))
	}
	initialPanes := relatedPanes(t, windows[0])
	if len(initialPanes) != 1 {
		t.Fatalf("window panes = %d, want 1", len(initialPanes))
	}
	created, err := windows[0].SplitPane(ctx, tmux.SplitPaneRequest{})
	if err != nil {
		t.Fatalf("SplitPane() error = %v", err)
	}

	panes, err := server.Panes(ctx)
	if err != nil || len(panes) != 2 {
		t.Fatalf("Panes() = (%#v, %v), want two panes", panes, err)
	}
	minimumIndex := initialPanes[0].Index()
	predicate, err := (tmux.PaneFilter{
		IDIn:    []tmux.PaneID{initialPanes[0].ID(), created.ID()},
		IndexGT: &minimumIndex,
	}).Predicate()
	if err != nil {
		t.Fatalf("Predicate() error = %v", err)
	}

	matches := tmuxq.Where(panes, predicate)
	if len(matches) != 1 {
		t.Fatalf("Where() = %#v, want pane %s", matches, created.ID())
	}
	got := matches[0]
	if got.ID() != created.ID() || got.Index() != created.Index() ||
		got.SessionID() != sessions[0].ID() || got.WindowID() != windows[0].ID() {
		t.Fatalf(
			"Where() pane = %s:%s.%s index %d, want %s:%s.%s index %d",
			got.SessionID(), got.WindowID(), got.ID(), got.Index(),
			sessions[0].ID(), windows[0].ID(), created.ID(), created.Index(),
		)
	}
}

func TestDocumentedBlockingWorkflowsAgainstRealTmux(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)

	result, err := server.Cmd(ctx, "display-message", "-p", "#{session_name}")
	if err != nil || result.ExitCode != 0 || len(result.Stdout) != 1 || result.Stdout[0] != "work" {
		t.Fatalf("Cmd() = (%#v, %v), want work", result, err)
	}
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("Sessions() = (%#v, %v), want one session", sessions, err)
	}
	windows := relatedWindows(t, sessions[0])
	if len(windows) != 1 {
		t.Fatalf("session windows = %d, want 1", len(windows))
	}
	for _, window := range windows {
		if panes := relatedPanes(t, window); len(panes) != 1 {
			t.Fatalf("window %s panes = %d, want 1", window.ID(), len(panes))
		}
	}

	snapshot, err := server.Snapshot(ctx)
	if err != nil || len(snapshot.Sessions()) != 1 || len(snapshot.Panes()) != 1 {
		t.Fatalf("Snapshot() = (%#v, %v), want one session and pane", snapshot, err)
	}
	for _, session := range snapshot.Sessions() {
		relatedPanes := relatedSessionPanes(t, session)
		for _, pane := range relatedPanes {
			command, present := pane.CurrentCommand()
			if !present || command == "" {
				t.Fatalf("CurrentCommand() = (%q, %t), want a present command", command, present)
			}
		}
	}
	name := "work"
	predicate, err := (tmux.SessionFilter{Name: &name}).Predicate()
	if err != nil {
		t.Fatal(err)
	}
	if matches := tmuxq.Where(snapshot.Sessions(), predicate); len(matches) != 1 {
		t.Fatalf("local filter matched %d sessions, want 1", len(matches))
	}

	options, err := sessions[0].Options(ctx)
	if err != nil {
		t.Fatalf("Options() error = %v", err)
	}
	mouse := options.Mouse()
	if _, present := mouse.Get(); !present {
		t.Fatal("Options().Mouse() is absent")
	}
	if origin, present := mouse.Origin(); !present || origin != tmux.OptionOriginInherited {
		t.Fatalf("Options().Mouse().Origin() = (%v, %t), want inherited", origin, present)
	}
	liveFilter := tmux.FormatFilter("#{==:#{session_name},work}")
	if matches, err := server.SearchSessions(ctx, &liveFilter); err != nil || len(matches) != 1 {
		t.Fatalf("SearchSessions() = (%#v, %v), want one match", matches, err)
	}

	ownedSession := tmuxtest.NewSession(ctx, t, server, tmux.NewSessionRequest{})
	ownedWindow := tmuxtest.NewWindow(ctx, t, ownedSession, tmux.NewWindowRequest{})
	if err := tmuxtest.WaitFor(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		panes, err := ownedWindow.SearchPanes(ctx, nil)
		return len(panes) == 1, err
	}); err != nil {
		t.Fatalf("WaitFor(window pane) error = %v", err)
	}

	lazy := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{})
	_, err = lazy.Sessions(ctx)
	var commandError *tmux.CommandError
	if !errors.As(err, &commandError) {
		t.Fatalf("strict Sessions() error = %v, want *CommandError", err)
	}
	if commandError.Subcommand != "run-shell" || commandError.Result.ExitCode == 0 {
		t.Fatalf("strict Sessions() CommandError = %#v, want run-shell with nonzero exit", commandError)
	}
}
