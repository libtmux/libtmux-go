//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestSnapshotMatchesLinkedRealTmuxGraph(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	sharedName := "dev|equals=percent% slash\\ space␞-開発"
	paneTitle := "line1\nline2|equals=percent% slash\\ space␞-開発"
	mustRealCommand(t, server, "rename-window", "-t", "work:0", sharedName)
	mustRealCommand(t, server, "select-pane", "-t", "work:0.0", "-T", paneTitle)
	sharedName = strings.Join(mustRealCommand(
		t, server, "display-message", "-p", "-t", "work:0", "#{window_name}",
	).Stdout, "\n")
	paneTitle = strings.Join(mustRealCommand(
		t, server, "display-message", "-p", "-t", "work:0.0", "#{pane_title}",
	).Stdout, "\n")
	mustRealCommand(t, server, "new-session", "-d", "-s", "beta", "-n", "own")
	mustRealCommand(t, server, "link-window", "-s", "work:0", "-t", "beta:7")
	controlClient := startRealControlClient(t, server, "beta")

	snapshot := snapshotWithAttachedClient(t, server, controlClient)
	if got := len(snapshot.Sessions()); got != 2 {
		t.Fatalf("len(Sessions()) = %d, want 2", got)
	}
	if got := len(snapshot.Windows()); got != 3 {
		t.Fatalf("len(Windows()) = %d, want 3 winlinks", got)
	}
	if got := len(snapshot.Panes()); got != 3 {
		t.Fatalf("len(Panes()) = %d, want 3 pane views", got)
	}
	if got := len(snapshot.Clients()); got != 1 {
		t.Fatalf("len(Clients()) = %d, want 1 attached client", got)
	}
	client := snapshot.Clients()[0]
	attachedSession, ok := client.AttachedSession()
	if !ok {
		t.Fatal("AttachedSession() did not resolve the real client's session")
	}
	attachedWindow, ok := client.AttachedWindow()
	if !ok {
		t.Fatal("AttachedWindow() did not resolve the real client's winlink")
	}
	attachedPane, ok := client.AttachedPane()
	if !ok {
		t.Fatal("AttachedPane() did not resolve the real client's pane view")
	}
	if sessionID, ok := client.Formats().SessionID(); !ok || sessionID != attachedSession.ID() {
		t.Fatalf("Client.Formats().SessionID() = (%q, %t), attached session = %q", sessionID, ok, attachedSession.ID())
	}
	if windowID, ok := client.Formats().WindowID(); !ok || windowID != attachedWindow.ID() {
		t.Fatalf("Client.Formats().WindowID() = (%q, %t), attached window = %q", windowID, ok, attachedWindow.ID())
	}
	if paneID, ok := client.Formats().PaneID(); !ok || paneID != attachedPane.ID() {
		t.Fatalf("Client.Formats().PaneID() = (%q, %t), attached pane = %q", paneID, ok, attachedPane.ID())
	}

	var sharedWindows []tmux.Window
	var windowNames []string
	relatedWindows := snapshot.Windows()
	for _, window := range relatedWindows {
		name, ok := window.Name()
		if ok {
			windowNames = append(windowNames, name)
		}
		if ok && name == sharedName {
			sharedWindows = append(sharedWindows, window)
		}
	}
	if len(sharedWindows) != 2 {
		t.Fatalf("shared window views = %#v among names %#v, want 2", sharedWindows, windowNames)
	}
	if sharedWindows[0].ID() != sharedWindows[1].ID() {
		t.Fatalf("linked window IDs differ: %s and %s", sharedWindows[0].ID(), sharedWindows[1].ID())
	}
	if sharedWindows[0].SessionID() == sharedWindows[1].SessionID() {
		t.Fatalf("linked window session IDs are both %s", sharedWindows[0].SessionID())
	}
	firstPanes := relatedPanes(t, sharedWindows[0])
	secondPanes := relatedPanes(t, sharedWindows[1])
	if len(firstPanes) != 1 || len(secondPanes) != 1 || firstPanes[0].ID() != secondPanes[0].ID() {
		t.Fatalf("linked pane views = (%#v, %#v), want one shared pane ID", firstPanes, secondPanes)
	}
	if title, ok := firstPanes[0].Title(); !ok || title != paneTitle {
		t.Fatalf("Title() = (%q, %t), want (%q, true)", title, ok, paneTitle)
	}
	if alternate, ok := firstPanes[0].Formats().AlternateOn(); !ok {
		t.Fatalf("AlternateOn() = (%t, %t), want a present boolean", alternate, ok)
	}
	if mouseUTF8, ok := firstPanes[0].Formats().MouseUTF8Flag(); !ok {
		t.Fatalf("MouseUTF8Flag() = (%t, %t), want a present boolean", mouseUTF8, ok)
	}
}

// TestSnapshotOnZeroSessionServerIsEmptyNotAnError pins that an alive server
// with zero sessions still answers every listing. Raw tmux 3.7c refuses
// list-windows -a, list-panes -a, and list-clients with "no current target"
// once no session exists to resolve implicitly, even though list-sessions
// itself succeeds empty and the server is not otherwise broken.
func TestSnapshotOnZeroSessionServerIsEmptyNotAnError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	configuration := filepath.Join(t.TempDir(), "tmux.conf")
	if err := os.WriteFile(
		configuration, []byte("set -s exit-empty off\n"), 0o600,
	); err != nil {
		t.Fatalf("write config: %v", err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(t.TempDir(), "tmux.sock"),
		ConfigFile: configuration,
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	t.Cleanup(func() {
		killCtx, killCancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer killCancel()
		_ = server.Kill(killCtx)
	})
	if err := server.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}

	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() on a zero-session server error = %v, want a working empty snapshot", err)
	}
	if got := len(snapshot.Sessions()); got != 0 {
		t.Fatalf("len(Sessions()) = %d, want 0", got)
	}
	if got := len(snapshot.Windows()); got != 0 {
		t.Fatalf("len(Windows()) = %d, want 0", got)
	}
	if got := len(snapshot.Panes()); got != 0 {
		t.Fatalf("len(Panes()) = %d, want 0", got)
	}
	if got := len(snapshot.Clients()); got != 0 {
		t.Fatalf("len(Clients()) = %d, want 0", got)
	}

	sessions, err := server.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions() on a zero-session server error = %v, want an empty slice", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("Sessions() = %#v, want empty", sessions)
	}
}

func mustRealCommand(t *testing.T, server tmux.Server, arguments ...string) tmux.CommandResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	result, err := server.Cmd(ctx, arguments...)
	if err != nil {
		t.Fatalf("tmux %v: %v", arguments, err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("tmux %v exited %d: %s", arguments, result.ExitCode, fmt.Sprint(result.Stderr))
	}
	return result
}

func startRealControlClient(t *testing.T, server tmux.Server, target string) *tmuxtest.ControlMode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	sessions, err := server.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions() error = %v", err)
	}
	for _, session := range sessions {
		name, ok := session.Name()
		if ok && name == target {
			return tmuxtest.NewControlMode(context.Background(), t, server, session)
		}
	}
	t.Fatalf("session %q not found in %#v", target, sessions)
	return nil
}

func snapshotWithAttachedClient(
	t *testing.T,
	server tmux.Server,
	client *tmuxtest.ControlMode,
) tmux.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	for {
		snapshot, err := server.Snapshot(ctx)
		if err != nil {
			t.Fatalf("Snapshot() error = %v", err)
		}
		if len(snapshot.Clients()) != 0 {
			return snapshot
		}
		select {
		case <-ctx.Done():
			t.Fatalf("wait for attached control client %q: %v", client.ClientName(), ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestListingPreservesMultilinePaneCommand(t *testing.T) {
	for _, lanes := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("lanes=%d", lanes), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			server := tmuxtest.NewServer(ctx, t)
			session, err := server.SessionByName(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			if lanes != 0 {
				tmuxtest.RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
				conn, err := session.OpenControl(ctx, tmux.ConnectionOptions{Lanes: lanes})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := conn.Close(); err != nil {
						t.Errorf("close control connection: %v", err)
					}
				})
				server, session = conn.Server(), conn.Session()
			}
			path := filepath.Join(t.TempDir(), "line one\n;line|two=\tbackslash\\")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
				Name: new("multiline"), StartDirectory: path, Command: "printf 'first\tsecond\n'; exec cat",
			})
			if err != nil {
				t.Fatalf("new window %q: %v", window.ID(), err)
			}
			snapshot, err := server.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshot.Windows()) != 2 {
				t.Fatalf("snapshot has %d windows, want 2", len(snapshot.Windows()))
			}
			pane, err := window.ResolveActivePane(ctx)
			if err != nil {
				t.Fatal(err)
			}
			refreshed, err := pane.Refresh(ctx)
			if err != nil || refreshed.ID() != pane.ID() {
				t.Fatalf("refresh returned pane %q, error %v", refreshed.ID(), err)
			}
			if actual, ok := refreshed.StartPath(); !ok || actual != path {
				t.Errorf("pane_start_path = %q, present %t, want %q", actual, ok, path)
			}
			since, err := tmux.ParseVersion("3.8")
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Version().AtLeast(since) {
				actual, ok := refreshed.Formats().PaneStartCommandList()
				if !ok || !strings.Contains(actual, "first\tsecond\n") {
					t.Errorf("pane_start_command_list = %q, present %t, want the multiline operand", actual, ok)
				}
			}
		})
	}
}

func TestPaneFormatsReportLastOutputTime(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	created := mustRealCommand(t, server, "new-session", "-d", "-P", "-F", "#{pane_id}",
		"--", "sh", "-c", "printf 'pane-ready\\n'; exec sleep 60")
	if len(created.Stdout) != 1 {
		t.Fatalf("new-session returned %q, want one pane ID", created.Stdout)
	}
	id := created.Stdout[0]
	pane, err := server.Pane(ctx, tmux.PaneID(id))
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitForScreen(ctx, t, pane, "pane output", func(rows []string) bool {
		return slices.Contains(rows, "pane-ready")
	})
	pane, err = pane.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	native := mustRealCommand(t, server, "display-message", "-p", "-t", id, "#{pane_last_output_time}")
	want := strings.Join(native.Stdout, "")
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	threshold, err := tmux.ParseVersion("3.8")
	if err != nil {
		t.Fatal(err)
	}
	if have := want != ""; have != version.AtLeast(threshold) {
		t.Fatalf("tmux %s reported last output %q after the pane wrote", version, want)
	}
	got, ok := pane.Formats().Raw("pane_last_output_time")
	if got != want || ok != (want != "") {
		t.Fatalf("pane_last_output_time = (%q, %t), native tmux returned %q", got, ok, want)
	}
	stamp, present := pane.Formats().PaneLastOutputTime()
	if present != ok || (present && strconv.FormatInt(stamp.Unix(), 10) != want) {
		t.Fatalf("LastOutputTime() = (%v, %t), native tmux returned %q", stamp, present, want)
	}
}
