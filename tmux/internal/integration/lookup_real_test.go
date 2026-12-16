//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestLiveWindowAndPaneResolutionUsesTmuxCanonicalWinlink(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	initial := mustRealSnapshot(t, server)
	shared := initial.Windows()[0]
	sharedPane := relatedPanes(t, shared)[0]

	mustRealCommand(t, server, "new-session", "-d", "-s", "beta", "-n", "own")
	mustRealCommand(t, server, "link-window", "-s", shared.ID().String(), "-t", "beta:7")
	mustRealCommand(t, server, "link-window", "-s", shared.ID().String(), "-t", "beta:9")
	mustRealCommand(t, server, "select-window", "-t", "beta:9")

	snapshot := mustRealSnapshot(t, server)
	if _, err := snapshot.WindowByID(shared.ID()); !errors.Is(err, tmux.ErrSnapshotAmbiguous) {
		t.Fatalf("linked snapshot WindowByID() error = %v, want ErrSnapshotAmbiguous", err)
	}
	if _, err := snapshot.PaneByID(sharedPane.ID()); !errors.Is(err, tmux.ErrSnapshotAmbiguous) {
		t.Fatalf("linked snapshot PaneByID() error = %v, want ErrSnapshotAmbiguous", err)
	}

	wantSession, wantIndex := realCanonicalWinlink(t, server, shared.ID().String())
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	window, err := server.Window(ctx, shared.ID())
	if err != nil {
		t.Fatalf("Window() error = %v", err)
	}
	if window.SessionID() != wantSession || window.Index() != wantIndex {
		t.Fatalf("Window() winlink = %s:%d, want tmux canonical %s:%d", window.SessionID(), window.Index(), wantSession, wantIndex)
	}
	pane, err := server.Pane(ctx, sharedPane.ID())
	if err != nil {
		t.Fatalf("Pane() error = %v", err)
	}
	if pane.SessionID() != wantSession || pane.WindowIndex() != wantIndex {
		t.Fatalf("Pane() winlink = %s:%d, want tmux canonical %s:%d", pane.SessionID(), pane.WindowIndex(), wantSession, wantIndex)
	}

	var staleWindow tmux.Window
	var stalePane tmux.Pane
	for _, candidate := range snapshot.WindowsByID(shared.ID()) {
		if candidate.SessionID() != wantSession || candidate.Index() != wantIndex {
			staleWindow = candidate
			panes := relatedPanes(t, candidate)
			if len(panes) == 1 {
				stalePane = panes[0]
			}
			break
		}
	}
	refreshedWindow, err := staleWindow.Refresh(ctx)
	if err != nil {
		t.Fatalf("Window.Refresh() error = %v", err)
	}
	if refreshedWindow.SessionID() != wantSession || refreshedWindow.Index() != wantIndex {
		t.Fatalf("Window.Refresh() winlink = %s:%d, want %s:%d", refreshedWindow.SessionID(), refreshedWindow.Index(), wantSession, wantIndex)
	}
	refreshedPane, err := stalePane.Refresh(ctx)
	if err != nil {
		t.Fatalf("Pane.Refresh() error = %v", err)
	}
	if refreshedPane.SessionID() != wantSession || refreshedPane.WindowIndex() != wantIndex {
		t.Fatalf("Pane.Refresh() winlink = %s:%d, want %s:%d", refreshedPane.SessionID(), refreshedPane.WindowIndex(), wantSession, wantIndex)
	}
}

func TestLiveRelationshipResolversAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	initial := mustRealSnapshot(t, server)
	wantSession := initial.Sessions()[0]
	wantWindow, ok := wantSession.ActiveWindow()
	if !ok {
		t.Fatal("initial session has no active window")
	}
	wantPane, ok := wantWindow.ActivePane()
	if !ok {
		t.Fatal("initial window has no active pane")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pointSession, err := server.Session(ctx, wantSession.ID())
	if err != nil {
		t.Fatalf("Session() error = %v", err)
	}
	activeWindow, err := pointSession.ResolveActiveWindow(ctx)
	if err != nil {
		t.Fatalf("Session.ResolveActiveWindow() error = %v", err)
	}
	if activeWindow.SessionID() != wantWindow.SessionID() || activeWindow.ID() != wantWindow.ID() || activeWindow.Index() != wantWindow.Index() {
		t.Fatalf("Session.ResolveActiveWindow() = %#v, want %#v", activeWindow, wantWindow)
	}
	activePane, err := pointSession.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("Session.ResolveActivePane() error = %v", err)
	}
	if activePane.ID() != wantPane.ID() || activePane.WindowIndex() != wantPane.WindowIndex() {
		t.Fatalf("Session.ResolveActivePane() = %#v, want %#v", activePane, wantPane)
	}

	pointWindow, err := server.Window(ctx, wantWindow.ID())
	if err != nil {
		t.Fatalf("Window() error = %v", err)
	}
	parentSession, err := pointWindow.ResolveSession(ctx)
	if err != nil {
		t.Fatalf("Window.ResolveSession() error = %v", err)
	}
	if parentSession.ID() != pointWindow.SessionID() {
		t.Fatalf("Window.ResolveSession() = %#v, want %s", parentSession, pointWindow.SessionID())
	}
	windowPane, err := pointWindow.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("Window.ResolveActivePane() error = %v", err)
	}
	if windowPane.ID() != wantPane.ID() || windowPane.WindowIndex() != pointWindow.Index() {
		t.Fatalf("Window.ResolveActivePane() = %#v, want pane %s in index %d", windowPane, wantPane.ID(), pointWindow.Index())
	}

	pointPane, err := server.Pane(ctx, wantPane.ID())
	if err != nil {
		t.Fatalf("Pane() error = %v", err)
	}
	parentWindow, err := pointPane.ResolveWindow(ctx)
	if err != nil {
		t.Fatalf("Pane.ResolveWindow() error = %v", err)
	}
	if parentWindow.SessionID() != pointPane.SessionID() || parentWindow.ID() != pointPane.WindowID() || parentWindow.Index() != pointPane.WindowIndex() {
		t.Fatalf("Pane.ResolveWindow() = %#v, want exact point pane winlink %#v", parentWindow, pointPane)
	}
	paneSession, err := pointPane.ResolveSession(ctx)
	if err != nil {
		t.Fatalf("Pane.ResolveSession() error = %v", err)
	}
	if paneSession.ID() != pointPane.SessionID() {
		t.Fatalf("Pane.ResolveSession() = %#v, want %s", paneSession, pointPane.SessionID())
	}
}

func TestPaneResolveWindowSurvivesAdditionalSameSessionLink(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()

	server := tmuxtest.NewServer(ctx, t)
	session := mustRealSnapshot(t, server).Sessions()[0]
	initialWindow, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		t.Fatalf("ResolveActiveWindow() error = %v", err)
	}
	pane, err := initialWindow.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("ResolveActivePane() error = %v", err)
	}

	// Capture pane when the window has a single link in this session, then link
	// the same window at another index and activate the newer link.
	sourceTarget := session.ID().String() + ":" + strconv.Itoa(initialWindow.Index())
	secondTarget := session.ID().String() + ":7"
	mustRealCommand(t, server, "link-window", "-s", sourceTarget, "-t", secondTarget)
	mustRealCommand(t, server, "select-window", "-t", secondTarget)

	resolvedWindow, err := pane.ResolveWindow(ctx)
	if err != nil {
		t.Fatalf("Pane.ResolveWindow() after second link error = %v", err)
	}
	if resolvedWindow.SessionID() != session.ID() || resolvedWindow.ID() != initialWindow.ID() || resolvedWindow.Index() != initialWindow.Index() {
		t.Fatalf("Pane.ResolveWindow() = %#v, want original winlink %s:%d:%s",
			resolvedWindow, session.ID(), initialWindow.Index(), initialWindow.ID())
	}
	resolvedSession, err := pane.ResolveSession(ctx)
	if err != nil {
		t.Fatalf("Pane.ResolveSession() after second link error = %v", err)
	}
	if resolvedSession.ID() != session.ID() {
		t.Fatalf("Pane.ResolveSession() = %s, want %s", resolvedSession.ID(), session.ID())
	}
}

// relatedWindows and relatedPanes read a record's materialized relations and
// fail when it carries none.
//
// Every caller below holds a record from a snapshot or a resolver, so a false
// result means the record lost its relations on the way, which is the failure
// these accessors report and a test that discarded the flag would not notice.
func relatedWindows(t *testing.T, session tmux.Session) []tmux.Window {
	t.Helper()
	windows, ok := session.Windows()
	if !ok {
		t.Fatalf("session %s carries no windows", session.ID())
	}
	return windows
}

func relatedPanes(t *testing.T, window tmux.Window) []tmux.Pane {
	t.Helper()
	panes, ok := window.Panes()
	if !ok {
		t.Fatalf("window %s carries no panes", window.ID())
	}
	return panes
}

func relatedSessionPanes(t *testing.T, session tmux.Session) []tmux.Pane {
	t.Helper()
	panes, ok := session.Panes()
	if !ok {
		t.Fatalf("session %s carries no panes", session.ID())
	}
	return panes
}

func mustRealSnapshot(t *testing.T, server tmux.Server) tmux.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	return snapshot
}

func realCanonicalWinlink(t *testing.T, server tmux.Server, target string) (tmux.SessionID, int) {
	t.Helper()
	result := mustRealCommand(t, server, "display-message", "-t", target, "-p", "#{session_id}:#{window_index}")
	if len(result.Stdout) != 1 {
		t.Fatalf("canonical winlink output = %#v, want one line", result.Stdout)
	}
	session, indexText, found := strings.Cut(result.Stdout[0], ":")
	if !found {
		t.Fatalf("canonical winlink output = %q, want session:index", result.Stdout[0])
	}
	index, err := strconv.Atoi(indexText)
	if err != nil {
		t.Fatalf("canonical winlink index %q: %v", indexText, err)
	}
	if session == "" {
		t.Fatal("canonical winlink has empty session")
	}
	return tmux.SessionID(session), index
}

// A resolver reads the session and window holding its pane out of the pane
// rows themselves. Every pane of a window names that window, so the records
// those rows project have to be kept once: a window that appeared twice is as
// ambiguous to a relation lookup as two different windows, and the pane comes
// back unable to name where it lives.
func TestResolvedPaneNavigatesFromAWindowOfSeveralPanes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	server := tmuxtest.NewServer(ctx, t)
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "several"})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("ResolveActivePane() error = %v", err)
	}
	window, err := pane.ResolveWindow(ctx)
	if err != nil {
		t.Fatalf("ResolveWindow() error = %v", err)
	}
	for range 2 {
		if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
			t.Fatalf("SplitPane() error = %v", err)
		}
	}
	// A second window, so the session's own listing spans more than one.
	if _, err := session.NewWindow(ctx, tmux.NewWindowRequest{}); err != nil {
		t.Fatalf("NewWindow() error = %v", err)
	}

	for _, resolve := range []struct {
		name string
		call func() (tmux.Pane, error)
	}{
		{name: "session", call: func() (tmux.Pane, error) { return session.ResolveActivePane(ctx) }},
		{name: "window", call: func() (tmux.Pane, error) { return window.ResolveActivePane(ctx) }},
	} {
		t.Run(resolve.name, func(t *testing.T) {
			resolved, err := resolve.call()
			if err != nil {
				t.Fatalf("ResolveActivePane() error = %v", err)
			}
			holder, ok := resolved.Window()
			if !ok || holder.ID() != resolved.WindowID() {
				t.Errorf("Window() = (%s, %t), want %s", holder.ID(), ok, resolved.WindowID())
			}
			owner, ok := resolved.Session()
			if !ok || owner.ID() != resolved.SessionID() {
				t.Errorf("Session() = (%s, %t), want %s", owner.ID(), ok, resolved.SessionID())
			}
		})
	}
}

// A person names a session; only this package's records carry its id.
func TestSessionByNameFindsAndReportsAbsence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	server := tmuxtest.NewServer(ctx, t)
	created, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "by-name"})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	found, err := server.SessionByName(ctx, "by-name")
	if err != nil {
		t.Fatalf("SessionByName() error = %v", err)
	}
	if found.ID() != created.ID() {
		t.Errorf("SessionByName() = %s, want %s", found.ID(), created.ID())
	}
	if name, ok := found.Name(); !ok || name != "by-name" {
		t.Errorf("Name() = (%q, %t), want the name it was looked up by", name, ok)
	}
	// A renamed session is no longer at its old name, where a held id would
	// still reach it: that difference is the reason both lookups exist.
	if _, err := created.Rename(ctx, "by_name"); err != nil {
		t.Fatalf("Rename() error = %v", err)
	}
	for _, name := range []string{"by-name", "by.name", "by:name", "by*", created.ID().String()} {
		if _, err := server.SessionByName(ctx, name); !errors.Is(err, tmux.ErrNotFound) {
			t.Errorf("SessionByName(%q) error = %v, want ErrNotFound", name, err)
		}
	}
	for _, name := range []string{"", "bad\x00name", "bad\nname", "bad\x7fname", "bad\xffname"} {
		if _, err := server.SessionByName(ctx, name); !errors.Is(err, tmux.ErrInvalidRequest) {
			t.Errorf("SessionByName(%q) error = %v, want ErrInvalidRequest", name, err)
		}
	}
	if _, err := server.Session(ctx, created.ID()); err != nil {
		t.Errorf("Session(id) error = %v, want the same session under its new name", err)
	}
}
