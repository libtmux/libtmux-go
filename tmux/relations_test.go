package tmux

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
	"weak"
)

func TestSnapshotActiveRelationsAndLinkedSessions(t *testing.T) {
	t.Parallel()

	snapshot := linkedSnapshot(t)
	beta, err := snapshot.SessionByID(SessionID("$1"))
	if err != nil {
		t.Fatal(err)
	}
	activeWindow, ok := beta.ActiveWindow()
	if !ok || activeWindow.windowID != WindowID("@0") || activeWindow.windowIndex != 7 {
		t.Fatalf("ActiveWindow() = (%#v, %t), want @0 at index 7", activeWindow, ok)
	}
	activePane, ok := beta.ActivePane()
	if !ok || activePane.paneID != PaneID("%0") || activePane.windowIndex != 7 {
		t.Fatalf("ActivePane() = (%#v, %t), want %%0 at index 7", activePane, ok)
	}
	windowPane, ok := activeWindow.ActivePane()
	if !ok || windowPane.paneID != activePane.paneID {
		t.Fatalf("Window.ActivePane() = (%#v, %t), want %%0", windowPane, ok)
	}

	linked, ok := snapshot.WindowsByID(WindowID("@0"))[0].LinkedSessions()
	if !ok {
		t.Fatal("snapshot window carries no linked sessions")
	}
	linkedIDs := make([]SessionID, len(linked))
	for index, session := range linked {
		linkedIDs[index] = session.sessionID
	}
	if want := []SessionID{"$0", "$1"}; !slices.Equal(linkedIDs, want) {
		t.Fatalf("LinkedSessions() = %v, want %v", linkedIDs, want)
	}
}

func TestZeroModelRelationsReturnCommaOKFalseAndFreshEmpty(t *testing.T) {
	t.Parallel()

	if _, ok := (Session{}).ActiveWindow(); ok {
		t.Fatal("zero Session has an active window")
	}
	if _, ok := (Session{}).ActivePane(); ok {
		t.Fatal("zero Session has an active pane")
	}
	if _, ok := (Window{}).ActivePane(); ok {
		t.Fatal("zero Window has an active pane")
	}
	if sessions, ok := (Window{}).LinkedSessions(); ok || sessions != nil {
		t.Fatalf("zero Window.LinkedSessions() = (%#v, %t), want (nil, false)", sessions, ok)
	}
	if windows, ok := (Session{}).Windows(); ok || windows != nil {
		t.Fatalf("zero Session.Windows() = (%#v, %t), want (nil, false)", windows, ok)
	}
	if panes, ok := (Session{}).Panes(); ok || panes != nil {
		t.Fatalf("zero Session.Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}
	if panes, ok := (Window{}).Panes(); ok || panes != nil {
		t.Fatalf("zero Window.Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}
}

func TestLiveRelationshipResolversHydrateExactGraph(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	records := liveRelationshipRecords(t, version)
	newSubjects := func(t *testing.T) (Session, Window, Pane, *versionQueueRunner) {
		t.Helper()
		runner := attachmentSnapshotRunner(t, version, records)
		server := serverWithRunner(runner)
		return Session{server: server, sessionID: SessionID("$2")},
			Window{
				server: server, sessionID: SessionID("$2"),
				windowID: WindowID("@8"), windowIndex: 7,
			},
			Pane{
				server: server, sessionID: SessionID("$2"),
				windowID: WindowID("@8"), windowIndex: 7,
				paneID: PaneID("%2"), paneIndex: 0,
			}, runner
	}

	t.Run("session active window", func(t *testing.T) {
		session, _, _, _ := newSubjects(t)
		runner := paneListingRunner(t, version, records.panes)
		session.server = serverWithRunner(runner)
		window, err := session.ResolveActiveWindow(context.Background())
		if err != nil {
			t.Fatalf("ResolveActiveWindow() error = %v", err)
		}
		if window.sessionID != SessionID("$2") || window.windowID != WindowID("@8") || window.windowIndex != 7 {
			t.Fatalf("ResolveActiveWindow() = %#v, want exact $2:7:@8 winlink", window)
		}
		if panes, ok := window.Panes(); !ok || len(panes) == 0 {
			t.Fatalf("ResolveActiveWindow().Panes() = (%d, %t), want materialized child panes", len(panes), ok)
		}
		if got := len(runner.recordedRequests()); got != 3 {
			t.Fatalf("ResolveActiveWindow() command count = %d, want one three-command listing", got)
		}
	})

	t.Run("session active pane", func(t *testing.T) {
		session, _, _, _ := newSubjects(t)
		// A scoped resolver reads one pane listing, and each row carries the
		// session and window fields too, so the graph comes from that alone.
		runner := paneListingRunner(t, version, records.panes)
		session.server = serverWithRunner(runner)
		pane, err := session.ResolveActivePane(context.Background())
		if err != nil {
			t.Fatalf("ResolveActivePane() error = %v", err)
		}
		if pane.sessionID != SessionID("$2") || pane.windowIndex != 7 || pane.paneID != PaneID("%2") {
			t.Fatalf("ResolveActivePane() = %#v, want exact $2:7:%%2 view", pane)
		}
		if got := len(runner.recordedRequests()); got != 3 {
			t.Fatalf("ResolveActivePane() command count = %d, want one three-command listing", got)
		}
	})

	t.Run("window session", func(t *testing.T) {
		_, window, _, _ := newSubjects(t)
		runner := windowListingRunner(t, version, records.windows)
		window.server = serverWithRunner(runner)
		session, err := window.ResolveSession(context.Background())
		if err != nil {
			t.Fatalf("ResolveSession() error = %v", err)
		}
		if session.sessionID != SessionID("$2") {
			t.Fatalf("ResolveSession() = %#v, want $2", session)
		}
		if got := len(runner.recordedRequests()); got != 3 {
			t.Fatalf("ResolveSession() command count = %d, want one three-command listing", got)
		}
	})

	t.Run("window active pane", func(t *testing.T) {
		_, window, _, _ := newSubjects(t)
		// A scoped resolver reads one pane listing, and each row carries the
		// session and window fields too, so the graph comes from that alone.
		runner := paneListingRunner(t, version, records.panes)
		window.server = serverWithRunner(runner)
		pane, err := window.ResolveActivePane(context.Background())
		if err != nil {
			t.Fatalf("ResolveActivePane() error = %v", err)
		}
		if pane.sessionID != SessionID("$2") || pane.windowIndex != 7 || pane.paneID != PaneID("%2") {
			t.Fatalf("ResolveActivePane() = %#v, want exact $2:7:%%2 view", pane)
		}
		if got := len(runner.recordedRequests()); got != 3 {
			t.Fatalf("ResolveActivePane() command count = %d, want one three-command listing", got)
		}
	})

	t.Run("pane window", func(t *testing.T) {
		_, _, pane, _ := newSubjects(t)
		runner := paneListingRunner(t, version, records.panes)
		pane.server = serverWithRunner(runner)
		window, err := pane.ResolveWindow(context.Background())
		if err != nil {
			t.Fatalf("ResolveWindow() error = %v", err)
		}
		if window.sessionID != SessionID("$2") || window.windowID != WindowID("@8") || window.windowIndex != 7 {
			t.Fatalf("ResolveWindow() = %#v, want exact $2:7:@8 winlink", window)
		}
		requests := runner.recordedRequests()
		if got := len(requests); got != 3 {
			t.Fatalf("ResolveWindow() command count = %d, want one three-command listing", got)
		}
		if len(requests[1].Arguments) < 3 || requests[1].Arguments[0] != "list-panes" || requests[1].Arguments[1] != "-t" || requests[1].Arguments[2] != "$2:7" {
			t.Fatalf("ResolveWindow() listing args = %q, want list-panes -t $2:7 ...", requests[1].Arguments)
		}
	})

	t.Run("pane session", func(t *testing.T) {
		_, _, pane, _ := newSubjects(t)
		runner := paneListingRunner(t, version, records.panes)
		pane.server = serverWithRunner(runner)
		session, err := pane.ResolveSession(context.Background())
		if err != nil {
			t.Fatalf("ResolveSession() error = %v", err)
		}
		if session.sessionID != SessionID("$2") {
			t.Fatalf("ResolveSession() = %#v, want $2", session)
		}
		if got := len(runner.recordedRequests()); got != 3 {
			t.Fatalf("ResolveSession() command count = %d, want one three-command listing", got)
		}
	})
}

func TestLiveRelationshipResolversPreserveCardinalityAndOptionalPanes(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	activeWindow := snapshotValues(t, version,
		"session_id", "$2", "window_id", "@8", "window_index", "7",
		"window_active", "1",
	)
	activeWindowPane := snapshotValues(t, version,
		"session_id", "$2", "window_id", "@8", "window_index", "7",
		"window_active", "1", "pane_id", "%2", "pane_index", "0", "pane_active", "1",
	)
	inactiveWindowPane := snapshotValues(t, version,
		"session_id", "$2", "window_id", "@8", "window_index", "7",
		"window_active", "0", "pane_id", "%2", "pane_index", "0", "pane_active", "1",
	)

	t.Run("active window missing", func(t *testing.T) {
		runner := paneListingRunner(t, version, []formatValues{inactiveWindowPane})
		session := Session{server: serverWithRunner(runner), sessionID: SessionID("$2")}
		_, err := session.ResolveActiveWindow(context.Background())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("ResolveActiveWindow() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("active window ambiguous", func(t *testing.T) {
		otherActiveWindowPane := snapshotValues(t, version,
			"session_id", "$2", "window_id", "@9", "window_index", "8",
			"window_active", "1", "pane_id", "%4", "pane_index", "0", "pane_active", "1",
		)
		runner := paneListingRunner(t, version, []formatValues{activeWindowPane, otherActiveWindowPane})
		session := Session{server: serverWithRunner(runner), sessionID: SessionID("$2")}
		_, err := session.ResolveActiveWindow(context.Background())
		if !errors.Is(err, ErrSnapshotAmbiguous) {
			t.Fatalf("ResolveActiveWindow() error = %v, want ErrSnapshotAmbiguous", err)
		}
	})

	t.Run("window receiver missing", func(t *testing.T) {
		runner := windowListingRunner(t, version, nil)
		window := Window{
			server: serverWithRunner(runner), sessionID: SessionID("$2"),
			windowID: WindowID("@8"), windowIndex: 7,
		}
		_, err := window.ResolveSession(context.Background())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("ResolveSession() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("window receiver ambiguous", func(t *testing.T) {
		runner := windowListingRunner(t, version, []formatValues{activeWindow, activeWindow})
		window := Window{
			server: serverWithRunner(runner), sessionID: SessionID("$2"),
			windowID: WindowID("@8"), windowIndex: 7,
		}
		_, err := window.ResolveSession(context.Background())
		if !errors.Is(err, ErrSnapshotAmbiguous) {
			t.Fatalf("ResolveSession() error = %v, want ErrSnapshotAmbiguous", err)
		}
	})

	t.Run("active pane is optional and ordered", func(t *testing.T) {
		firstActivePane := snapshotValues(t, version,
			"session_id", "$2", "window_id", "@8", "window_index", "7",
			"pane_id", "%2", "pane_index", "0", "pane_active", "1",
		)
		secondActivePane := snapshotValues(t, version,
			"session_id", "$2", "window_id", "@8", "window_index", "7",
			"pane_id", "%3", "pane_index", "1", "pane_active", "1",
		)
		runner := paneListingRunner(t, version, []formatValues{firstActivePane, secondActivePane})
		window := Window{
			server: serverWithRunner(runner), sessionID: SessionID("$2"),
			windowID: WindowID("@8"), windowIndex: 7,
		}
		pane, err := window.ResolveActivePane(context.Background())
		if err != nil || pane.paneID != PaneID("%2") {
			t.Fatalf("ResolveActivePane() = (%#v, %v), want first active %%2", pane, err)
		}

		window.server = serverWithRunner(paneListingRunner(t, version, nil))
		pane, err = window.ResolveActivePane(context.Background())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("ResolveActivePane() = (%#v, %v), want ErrNotFound", pane, err)
		}
	})

	paneRow := snapshotValues(t, version,
		"session_id", "$2", "window_id", "@8", "window_index", "7",
		"pane_id", "%2", "pane_index", "0", "pane_active", "1",
	)
	tests := []struct {
		name    string
		runner  func(*testing.T) *versionQueueRunner
		resolve func(Server) error
		want    error
	}{
		{
			name: "session receiver missing for active window",
			runner: func(t *testing.T) *versionQueueRunner {
				return paneListingRunner(t, version, nil)
			},
			resolve: func(server Server) error {
				_, err := (Session{
					server:    server,
					sessionID: SessionID("$2"),
				}).ResolveActiveWindow(context.Background())
				return err
			},
			want: ErrNotFound,
		},
		{
			name: "session receiver missing for active pane",
			runner: func(t *testing.T) *versionQueueRunner {
				return paneListingRunner(t, version, nil)
			},
			resolve: func(server Server) error {
				// A session that has gone lists no panes, which is the only
				// way a scoped listing reports it: tmux answers the command
				// with an error this package classifies as ErrNotFound, and a
				// listing that simply comes back empty says the same thing.
				_, err := (Session{
					server:    server,
					sessionID: SessionID("$2"),
				}).ResolveActivePane(context.Background())
				return err
			},
			want: ErrNotFound,
		},
		{
			name: "pane receiver missing",
			runner: func(t *testing.T) *versionQueueRunner {
				return paneListingRunner(t, version, nil)
			},
			resolve: func(server Server) error {
				_, err := relationshipPane(server).ResolveWindow(context.Background())
				return err
			},
			want: ErrNotFound,
		},
		{
			name: "pane receiver ambiguous",
			runner: func(t *testing.T) *versionQueueRunner {
				return paneListingRunner(t, version, []formatValues{paneRow, paneRow})
			},
			resolve: func(server Server) error {
				_, err := relationshipPane(server).ResolveSession(context.Background())
				return err
			},
			want: ErrSnapshotAmbiguous,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.resolve(serverWithRunner(test.runner(t)))
			if !errors.Is(err, test.want) {
				t.Fatalf("resolver error = %v, want %v", err, test.want)
			}
		})
	}
}

func relationshipPane(server Server) Pane {
	return Pane{
		server: server, sessionID: SessionID("$2"),
		windowID: WindowID("@8"), windowIndex: 7,
		paneID: PaneID("%2"), paneIndex: 0,
	}
}

func liveRelationshipRecords(t *testing.T, version Version) snapshotRecords {
	t.Helper()
	return snapshotRecords{
		sessions: []formatValues{
			snapshotValues(t, version, "session_id", "$1"),
			snapshotValues(t, version, "session_id", "$2"),
		},
		windows: []formatValues{
			snapshotValues(t, version,
				"session_id", "$1", "window_id", "@8", "window_index", "1",
				"window_active", "1",
			),
			snapshotValues(t, version,
				"session_id", "$2", "window_id", "@9", "window_index", "0",
				"window_active", "0",
			),
			snapshotValues(t, version,
				"session_id", "$2", "window_id", "@8", "window_index", "7",
				"window_active", "1",
			),
		},
		panes: []formatValues{
			// A pane row carries its window's fields too, window_active
			// among them, which is how one listing answers for the session.
			snapshotValues(t, version,
				"session_id", "$1", "window_id", "@8", "window_index", "1",
				"window_active", "1",
				"pane_id", "%1", "pane_index", "0", "pane_active", "1",
			),
			snapshotValues(t, version,
				"session_id", "$2", "window_id", "@8", "window_index", "7",
				"window_active", "1",
				"pane_id", "%2", "pane_index", "0", "pane_active", "1",
			),
		},
	}
}

// tmux cannot have a window without panes or a session without windows.
// Therefore an empty relation means it was not materialized, not that it has
// no children.
func TestRelationsDistinguishUnknownFromEmpty(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	rows := snapshotRecords{
		sessions: []formatValues{
			snapshotValues(t, version, "session_id", "$0", "session_name", "alpha"),
		},
		windows: []formatValues{
			snapshotValues(t, version,
				"session_id", "$0", "window_id", "@0", "window_index", "0",
				"window_name", "shell", "window_active", "1",
			),
		},
		panes: []formatValues{
			snapshotValues(t, version,
				"session_id", "$0", "window_id", "@0", "window_index", "0",
				"pane_id", "%0", "pane_index", "0", "pane_active", "1",
			),
		},
	}

	full, err := newSnapshot(Server{}, version, rows)
	if err != nil {
		t.Fatalf("newSnapshot() error = %v", err)
	}
	// The same rows, listed the way a targeted window lookup lists them.
	partial, err := newSnapshotWithIdentity(
		Server{}, version, snapshotRecords{windows: rows.windows}, listedWindows, nil,
	)
	if err != nil {
		t.Fatalf("newSnapshotWithIdentity() error = %v", err)
	}

	fullWindow, err := full.WindowByID(WindowID("@0"))
	if err != nil {
		t.Fatal(err)
	}
	partialWindow, err := partial.WindowByID(WindowID("@0"))
	if err != nil {
		t.Fatal(err)
	}

	if panes, ok := fullWindow.Panes(); !ok || len(panes) != 1 {
		t.Fatalf("listed window Panes() = (%d, %t), want (1, true)", len(panes), ok)
	}
	if panes, ok := partialWindow.Panes(); ok || panes != nil {
		t.Fatalf("unlisted window Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}
	if sessions, ok := partialWindow.LinkedSessions(); ok || sessions != nil {
		t.Fatalf("unlisted window LinkedSessions() = (%#v, %t), want (nil, false)", sessions, ok)
	}
	// ActivePane reads Panes, so it reports absence rather than picking one out
	// of a relation it does not hold.
	if pane, ok := partialWindow.ActivePane(); ok {
		t.Fatalf("unlisted window ActivePane() = (%#v, true), want false", pane)
	}

	// A filter naming a relation cannot match a record that does not carry it,
	// which is what the to-one branch has always done with its found result.
	predicate, err := (WindowFilter{
		Panes: &PaneRel{Some: &PaneFilter{}},
	}).Predicate()
	if err != nil {
		t.Fatalf("Predicate() error = %v", err)
	}
	if !predicate(&fullWindow) {
		t.Fatal("listed window did not match a relation filter")
	}
	if predicate(&partialWindow) {
		t.Fatal("unlisted window matched a relation filter it cannot answer")
	}
}

func TestScopedResolversDoNotReportIncompleteRelationsAsComplete(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	win0Pane := snapshotValues(t, version,
		"session_id", "$2", "session_windows", "2",
		"window_id", "@8", "window_index", "0", "window_active", "0",
		"pane_id", "%2", "pane_index", "0", "pane_active", "1",
	)
	win1Pane := snapshotValues(t, version,
		"session_id", "$2", "session_windows", "2",
		"window_id", "@9", "window_index", "1", "window_active", "1",
		"pane_id", "%3", "pane_index", "0", "pane_active", "1",
	)

	// Window.ResolveActivePane lists only one window's panes even when the
	// enclosing session owns two windows.
	window := Window{
		server:      serverWithRunner(paneListingRunner(t, version, []formatValues{win0Pane})),
		sessionID:   SessionID("$2"),
		windowID:    WindowID("@8"),
		windowIndex: 0,
	}
	pane, err := window.ResolveActivePane(context.Background())
	if err != nil {
		t.Fatalf("Window.ResolveActivePane() error = %v", err)
	}
	resolvedWindow, ok := pane.Window()
	if !ok {
		t.Fatal("pane.Window() = false, want true")
	}
	if panes, ok := resolvedWindow.Panes(); !ok || len(panes) != 1 {
		t.Fatalf("resolvedWindow.Panes() = (%d, %t), want (1, true)", len(panes), ok)
	}
	if linked, ok := resolvedWindow.LinkedSessions(); ok || linked != nil {
		t.Fatalf("resolvedWindow.LinkedSessions() = (%#v, %t), want (nil, false)", linked, ok)
	}
	resolvedSession, ok := pane.Session()
	if !ok {
		t.Fatal("pane.Session() = false, want true")
	}
	if count, ok := resolvedSession.WindowCount(); !ok || count != 2 {
		t.Fatalf("resolvedSession.WindowCount() = (%d, %t), want (2, true)", count, ok)
	}
	if windows, ok := resolvedSession.Windows(); ok || windows != nil {
		t.Fatalf("window-scoped resolvedSession.Windows() = (%#v, %t), want (nil, false)", windows, ok)
	}
	if panes, ok := resolvedSession.Panes(); ok || panes != nil {
		t.Fatalf("window-scoped resolvedSession.Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}

	// Session.ResolveActivePane lists every pane and window of that one
	// session, so session child collections are complete, while
	// Window.LinkedSessions remains incomplete because other sessions were not listed.
	session := Session{
		server:    serverWithRunner(paneListingRunner(t, version, []formatValues{win0Pane, win1Pane})),
		sessionID: SessionID("$2"),
	}
	sessionPane, err := session.ResolveActivePane(context.Background())
	if err != nil {
		t.Fatalf("Session.ResolveActivePane() error = %v", err)
	}
	fullSession, ok := sessionPane.Session()
	if !ok {
		t.Fatal("sessionPane.Session() = false, want true")
	}
	if windows, ok := fullSession.Windows(); !ok || len(windows) != 2 {
		t.Fatalf("session-scoped fullSession.Windows() = (%d, %t), want (2, true)", len(windows), ok)
	}
	if panes, ok := fullSession.Panes(); !ok || len(panes) != 2 {
		t.Fatalf("session-scoped fullSession.Panes() = (%d, %t), want (2, true)", len(panes), ok)
	}
	activeWin, ok := sessionPane.Window()
	if !ok {
		t.Fatal("sessionPane.Window() = false, want true")
	}
	if panes, ok := activeWin.Panes(); !ok || len(panes) != 1 {
		t.Fatalf("session-scoped activeWin.Panes() = (%d, %t), want (1, true)", len(panes), ok)
	}
	if linked, ok := activeWin.LinkedSessions(); ok || linked != nil {
		t.Fatalf("session-scoped activeWin.LinkedSessions() = (%#v, %t), want (nil, false)", linked, ok)
	}

	// Session.ResolveActiveWindow lists every pane and window of that one
	// session: Windows(), Panes(), and the active window's Panes() are
	// complete, while LinkedSessions() remains incomplete because other sessions
	// were not listed.
	win0Row := snapshotValues(t, version,
		"session_id", "$2", "session_windows", "2",
		"window_id", "@8", "window_index", "0", "window_active", "0",
	)
	win1Row := snapshotValues(t, version,
		"session_id", "$2", "session_windows", "2",
		"window_id", "@9", "window_index", "1", "window_active", "1",
	)
	winSession := Session{
		server:    serverWithRunner(paneListingRunner(t, version, []formatValues{win0Pane, win1Pane})),
		sessionID: SessionID("$2"),
	}
	resolvedActiveWin, err := winSession.ResolveActiveWindow(context.Background())
	if err != nil {
		t.Fatalf("Session.ResolveActiveWindow() error = %v", err)
	}
	if panes, ok := resolvedActiveWin.Panes(); !ok || len(panes) != 1 {
		t.Fatalf("ResolveActiveWindow().Panes() = (%d, %t), want (1, true)", len(panes), ok)
	}
	if linked, ok := resolvedActiveWin.LinkedSessions(); ok || linked != nil {
		t.Fatalf("ResolveActiveWindow().LinkedSessions() = (%#v, %t), want (nil, false)", linked, ok)
	}
	parentFromWin, ok := resolvedActiveWin.Session()
	if !ok {
		t.Fatal("ResolveActiveWindow().Session() = false, want true")
	}
	if windows, ok := parentFromWin.Windows(); !ok || len(windows) != 2 {
		t.Fatalf("ResolveActiveWindow().Session().Windows() = (%d, %t), want (2, true)", len(windows), ok)
	}
	if panes, ok := parentFromWin.Panes(); !ok || len(panes) != 2 {
		t.Fatalf("ResolveActiveWindow().Session().Panes() = (%d, %t), want (2, true)", len(panes), ok)
	}

	// Window.ResolveSession lists that session's windows as well.
	targetWin := Window{
		server:      serverWithRunner(windowListingRunner(t, version, []formatValues{win0Row, win1Row})),
		sessionID:   SessionID("$2"),
		windowID:    WindowID("@8"),
		windowIndex: 0,
	}
	winParentSession, err := targetWin.ResolveSession(context.Background())
	if err != nil {
		t.Fatalf("Window.ResolveSession() error = %v", err)
	}
	if windows, ok := winParentSession.Windows(); !ok || len(windows) != 2 {
		t.Fatalf("ResolveSession().Windows() = (%d, %t), want (2, true)", len(windows), ok)
	}
	if panes, ok := winParentSession.Panes(); ok || panes != nil {
		t.Fatalf("ResolveSession().Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}

	// Pane.ResolveWindow and Pane.ResolveSession list only that pane's window,
	// so window.Panes() is complete while session.Windows(), session.Panes(),
	// and window.LinkedSessions() stay incomplete.
	targetPane := Pane{
		server:      serverWithRunner(paneListingRunner(t, version, []formatValues{win0Pane})),
		sessionID:   SessionID("$2"),
		windowID:    WindowID("@8"),
		windowIndex: 0,
		paneID:      PaneID("%2"),
		paneIndex:   0,
	}
	paneWin, err := targetPane.ResolveWindow(context.Background())
	if err != nil {
		t.Fatalf("Pane.ResolveWindow() error = %v", err)
	}
	if panes, ok := paneWin.Panes(); !ok || len(panes) != 1 {
		t.Fatalf("Pane.ResolveWindow().Panes() = (%d, %t), want (1, true)", len(panes), ok)
	}
	if linked, ok := paneWin.LinkedSessions(); ok || linked != nil {
		t.Fatalf("Pane.ResolveWindow().LinkedSessions() = (%#v, %t), want (nil, false)", linked, ok)
	}
	paneParentSession, ok := paneWin.Session()
	if !ok {
		t.Fatal("Pane.ResolveWindow().Session() = false, want true")
	}
	if windows, ok := paneParentSession.Windows(); ok || windows != nil {
		t.Fatalf("Pane.ResolveWindow().Session().Windows() = (%#v, %t), want (nil, false)", windows, ok)
	}

	targetPane.server = serverWithRunner(paneListingRunner(t, version, []formatValues{win0Pane}))
	directPaneSession, err := targetPane.ResolveSession(context.Background())
	if err != nil {
		t.Fatalf("Pane.ResolveSession() error = %v", err)
	}
	if count, ok := directPaneSession.WindowCount(); !ok || count != 2 {
		t.Fatalf("Pane.ResolveSession().WindowCount() = (%d, %t), want (2, true)", count, ok)
	}
	if windows, ok := directPaneSession.Windows(); ok || windows != nil {
		t.Fatalf("Pane.ResolveSession().Windows() = (%#v, %t), want (nil, false)", windows, ok)
	}
	if panes, ok := directPaneSession.Panes(); ok || panes != nil {
		t.Fatalf("Pane.ResolveSession().Panes() = (%#v, %t), want (nil, false)", panes, ok)
	}
}

func buildWithoutSnapshotRecords(t *testing.T) (Session, Window, Pane, Client, weak.Pointer[snapshotState]) {
	t.Helper()

	version := mustParseVersion(t, "3.7")
	sessionRow := snapshotValues(t, version, "session_id", "$1", "session_name", "work")
	windowRow := snapshotValues(t, version,
		"session_id", "$1", "session_name", "work",
		"window_id", "@2", "window_index", "1", "window_name", "editor",
	)
	paneRow := snapshotValues(t, version,
		"session_id", "$1", "window_id", "@2", "window_index", "1",
		"pane_id", "%3", "pane_index", "0", "pane_title", "shell",
	)
	clientRow := snapshotValues(t, version,
		"client_name", "/dev/pts/9", "client_session", "work",
		"session_id", "$1", "window_id", "@2", "window_index", "1", "pane_id", "%3",
	)

	snapshot, err := newSnapshot(Server{}, version, snapshotRecords{
		sessions: []formatValues{sessionRow},
		windows:  []formatValues{windowRow},
		panes:    []formatValues{paneRow},
		clients:  []formatValues{clientRow},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := snapshot.SessionByID(SessionID("$1"))
	if err != nil {
		t.Fatal(err)
	}
	window, err := snapshot.WindowByID(WindowID("@2"))
	if err != nil {
		t.Fatal(err)
	}
	pane, err := snapshot.PaneByID(PaneID("%3"))
	if err != nil {
		t.Fatal(err)
	}
	client, err := snapshot.ClientByName(ClientName("/dev/pts/9"))
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := session.Windows(); !ok {
		t.Fatal("original session.Windows() = false, want true before WithoutSnapshot")
	}
	if _, ok := window.Panes(); !ok {
		t.Fatal("original window.Panes() = false, want true before WithoutSnapshot")
	}
	if _, ok := pane.Window(); !ok {
		t.Fatal("original pane.Window() = false, want true before WithoutSnapshot")
	}
	if _, ok := client.AttachedPane(); !ok {
		t.Fatal("original client.AttachedPane() = false, want true before WithoutSnapshot")
	}

	ptr := weak.Make(snapshot.state)
	detachedSession := session.WithoutSnapshot()
	detachedWindow := window.WithoutSnapshot()
	detachedPane := pane.WithoutSnapshot()
	detachedClient := client.WithoutSnapshot()

	// Original handles must stay unchanged when creating detached copies.
	if _, ok := session.Windows(); !ok {
		t.Fatal("session.WithoutSnapshot() mutated receiver")
	}
	return detachedSession, detachedWindow, detachedPane, detachedClient, ptr
}

func TestRecordWithoutSnapshotDropsSnapshotAndPreservesValue(t *testing.T) {
	t.Parallel()

	detachedSession, detachedWindow, detachedPane, detachedClient, ptr := buildWithoutSnapshotRecords(t)

	for range 4 {
		runtime.GC()
		if ptr.Value() == nil {
			break
		}
	}
	if ptr.Value() != nil {
		t.Fatal("detached records retained parent snapshotState across GC")
	}

	if detachedSession.ID() != "$1" {
		t.Fatalf("detachedSession.ID() = %q, want $1", detachedSession.ID())
	}
	if name, ok := detachedSession.Name(); !ok || name != "work" {
		t.Fatalf("detachedSession.Name() = (%q, %t), want (work, true)", name, ok)
	}
	if _, ok := detachedSession.Windows(); ok {
		t.Fatal("detachedSession.Windows() = true, want false")
	}
	if _, ok := detachedSession.Panes(); ok {
		t.Fatal("detachedSession.Panes() = true, want false")
	}

	if detachedWindow.ID() != "@2" || detachedWindow.SessionID() != "$1" || detachedWindow.Index() != 1 {
		t.Fatalf("detachedWindow identity = (%q, %q, %d), want (@2, $1, 1)",
			detachedWindow.ID(), detachedWindow.SessionID(), detachedWindow.Index())
	}
	if name, ok := detachedWindow.Name(); !ok || name != "editor" {
		t.Fatalf("detachedWindow.Name() = (%q, %t), want (editor, true)", name, ok)
	}
	if _, ok := detachedWindow.Session(); ok {
		t.Fatal("detachedWindow.Session() = true, want false")
	}
	if _, ok := detachedWindow.Panes(); ok {
		t.Fatal("detachedWindow.Panes() = true, want false")
	}
	if _, ok := detachedWindow.LinkedSessions(); ok {
		t.Fatal("detachedWindow.LinkedSessions() = true, want false")
	}

	if detachedPane.ID() != "%3" || detachedPane.WindowID() != "@2" || detachedPane.SessionID() != "$1" {
		t.Fatalf("detachedPane identity = (%q, %q, %q)", detachedPane.ID(), detachedPane.WindowID(), detachedPane.SessionID())
	}
	if title, ok := detachedPane.Title(); !ok || title != "shell" {
		t.Fatalf("detachedPane.Title() = (%q, %t), want (shell, true)", title, ok)
	}
	if _, ok := detachedPane.Session(); ok {
		t.Fatal("detachedPane.Session() = true, want false")
	}
	if _, ok := detachedPane.Window(); ok {
		t.Fatal("detachedPane.Window() = true, want false")
	}

	if detachedClient.Name() != "/dev/pts/9" {
		t.Fatalf("detachedClient.Name() = %q, want /dev/pts/9", detachedClient.Name())
	}
	if _, ok := detachedClient.AttachedSession(); ok {
		t.Fatal("detachedClient.AttachedSession() = true, want false")
	}
	if _, ok := detachedClient.AttachedWindow(); ok {
		t.Fatal("detachedClient.AttachedWindow() = true, want false")
	}
	if _, ok := detachedClient.AttachedPane(); ok {
		t.Fatal("detachedClient.AttachedPane() = true, want false")
	}
}
