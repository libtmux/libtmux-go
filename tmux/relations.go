package tmux

import (
	"context"
	"strconv"
)

// ActiveWindow returns this session's sole active winlink from the materialized
// snapshot. It never queries tmux; use [Session.ResolveActiveWindow] for live
// state.
func (s Session) ActiveWindow() (Window, bool) {
	var active Window
	found := false
	windows, ok := s.Windows()
	if !ok {
		return Window{}, false
	}
	for _, window := range windows {
		value, queried := window.Active()
		if !queried || !value {
			continue
		}
		if found {
			return Window{}, false
		}
		active = window
		found = true
	}
	return active, found
}

// ActivePane returns the active pane in this session's materialized active
// window. It never queries tmux; use [Session.ResolveActivePane] for live state.
func (s Session) ActivePane() (Pane, bool) {
	window, ok := s.ActiveWindow()
	if !ok {
		return Pane{}, false
	}
	return window.ActivePane()
}

// ActivePane returns the first active pane in this materialized winlink view.
// It never queries tmux; use [Window.ResolveActivePane] for live state.
func (w Window) ActivePane() (Pane, bool) {
	panes, ok := w.Panes()
	if !ok {
		return Pane{}, false
	}
	for _, pane := range panes {
		value, queried := pane.Active()
		if queried && value {
			return pane, true
		}
	}
	return Pane{}, false
}

// LinkedSessions returns newly allocated shallow copies of materialized
// sessions containing this window, and reports whether every session linking it
// was materialized. It never queries tmux.
func (w Window) LinkedSessions() ([]Session, bool) {
	if w.snapshot == nil || !w.snapshot.listed.holds(listedWindowLinkedSessions) {
		return nil, false
	}
	result := make([]Session, 0)
	seen := make(map[SessionID]struct{})
	for _, index := range w.snapshot.windowsByID[w.windowID] {
		sessionID := w.snapshot.windows[index].sessionID
		if _, exists := seen[sessionID]; exists {
			continue
		}
		seen[sessionID] = struct{}{}
		session, ok := oneAt(w.snapshot.sessions, w.snapshot.sessionsByID[sessionID])
		if ok {
			result = append(result, session.withServer(w.server))
		}
	}
	return result, true
}

// ResolveActiveWindow returns this session's sole exact active winlink, read
// live. It lists that session's panes rather than taking a whole-server
// snapshot, because each pane row already carries every session- and
// window-scope field, keeping the active window's child panes materialized as
// well. It returns [SnapshotLookupError] cardinality errors, which match
// [ErrNotFound] or [ErrSnapshotAmbiguous].
func (s Session) ResolveActiveWindow(ctx context.Context) (Window, error) {
	identifier := s.sessionID.String()
	if err := validateTypedTarget(
		"list-panes", "SessionID", "session", identifier,
	); err != nil {
		return Window{}, err
	}
	snapshot, err := s.server.hierarchyFromPanes(
		ctx,
		[]string{"-s", "-t", identifier},
		listedSessionWindows|listedSessionPanes|listedWindowPanes,
		searchRowMatch{field: "session_id", value: identifier},
	)
	if err != nil {
		return Window{}, err
	}
	live, err := snapshot.SessionByID(s.sessionID)
	if err != nil {
		return Window{}, err
	}
	return requiredActiveWindow(live)
}

// ResolveActivePane returns the active pane in this session's active window,
// read live. It lists that session's panes rather than taking a whole-server
// snapshot, because a pane row already carries which window is active. It
// returns [SnapshotLookupError] cardinality errors, which match [ErrNotFound]
// when nothing was found.
func (s Session) ResolveActivePane(ctx context.Context) (Pane, error) {
	identifier := s.sessionID.String()
	if err := validateTypedTarget(
		"list-panes", "SessionID", "session", identifier,
	); err != nil {
		return Pane{}, err
	}
	snapshot, err := s.server.hierarchyFromPanes(
		ctx,
		[]string{"-s", "-t", identifier},
		listedSessionWindows|listedSessionPanes|listedWindowPanes,
		searchRowMatch{field: "session_id", value: identifier},
	)
	if err != nil {
		return Pane{}, err
	}
	return activePaneOf(snapshot.Panes(), "session", identifier, true)
}

// activePaneOf returns the first active pane among rows, as
// [Window.ActivePane] does for a materialized view. With activeWindow set it
// also requires the pane's window to be the active one, which is what picks a
// session's current pane out of every pane it holds.
func activePaneOf(panes []Pane, object, identifier string, activeWindow bool) (Pane, error) {
	for _, pane := range panes {
		if active, ok := pane.Active(); !ok || !active {
			continue
		}
		if activeWindow {
			if active, ok := pane.formats.getBool("window_active"); !ok || !active {
				continue
			}
		}
		return pane, nil
	}
	return Pane{}, &SnapshotLookupError{
		Object:     "active pane",
		Identifier: object + " " + identifier,
		Matches:    0,
	}
}

// ResolveSession returns this exact winlink's parent session, read live. It
// lists that session's windows rather than taking a whole-server snapshot,
// because a window row already carries every session-scope field. It returns
// [SnapshotLookupError] cardinality errors, which match [ErrNotFound] or
// [ErrSnapshotAmbiguous].
func (w Window) ResolveSession(ctx context.Context) (Session, error) {
	identifier, err := validateWindowView(w)
	if err != nil {
		return Session{}, err
	}
	sessionID := w.sessionID.String()
	snapshot, err := w.server.hierarchyFromWindows(
		ctx,
		[]string{"-t", sessionID},
		listedSessionWindows,
		searchRowMatch{field: "session_id", value: sessionID},
	)
	if err != nil {
		return Session{}, err
	}
	live, err := lookupSnapshotValue(
		snapshot.state.windows,
		snapshot.state.windowsByWinlink[winlinkKey{
			sessionID: w.sessionID,
			windowID:  w.windowID,
			index:     w.windowIndex,
		}],
		"window",
		identifier,
	)
	if err != nil {
		return Session{}, err
	}
	return lookupSnapshotValue(
		live.snapshot.sessions,
		live.snapshot.sessionsByID[live.sessionID],
		"session",
		live.sessionID.String(),
	)
}

// ResolveActivePane returns the active pane in this exact winlink view, read
// live. It lists that window's panes rather than taking a whole-server
// snapshot. It returns [SnapshotLookupError] cardinality errors, which match
// [ErrNotFound] when nothing was found.
func (w Window) ResolveActivePane(ctx context.Context) (Pane, error) {
	target, err := exactWindowTarget(w)
	if err != nil {
		return Pane{}, err
	}
	snapshot, err := w.server.hierarchyFromPanes(
		ctx,
		[]string{"-t", target},
		listedWindowPanes,
		searchRowMatch{field: "session_id", value: w.sessionID.String()},
		searchRowMatch{field: "window_id", value: w.windowID.String()},
	)
	if err != nil {
		return Pane{}, err
	}
	return activePaneOf(snapshot.Panes(), "window", w.windowID.String(), false)
}

// ResolveWindow returns the exact winlink containing this pane view, read live.
// It lists that window's panes rather than taking a whole-server snapshot,
// because a pane row already carries every session- and window-scope field. It
// returns [SnapshotLookupError] cardinality errors, which match [ErrNotFound]
// or [ErrSnapshotAmbiguous].
func (p Pane) ResolveWindow(ctx context.Context) (Window, error) {
	live, err := p.resolveLiveScoped(ctx)
	if err != nil {
		return Window{}, err
	}
	return live.resolveSnapshotWindow()
}

// ResolveSession returns the parent session of this pane's exact winlink, read
// live. It lists that window's panes rather than taking a whole-server snapshot,
// because a pane row already carries every session- and window-scope field. It
// returns [SnapshotLookupError] cardinality errors, which match [ErrNotFound]
// or [ErrSnapshotAmbiguous].
func (p Pane) ResolveSession(ctx context.Context) (Session, error) {
	live, err := p.resolveLiveScoped(ctx)
	if err != nil {
		return Session{}, err
	}
	window, err := live.resolveSnapshotWindow()
	if err != nil {
		return Session{}, err
	}
	return lookupSnapshotValue(
		live.snapshot.sessions,
		live.snapshot.sessionsByID[window.sessionID],
		"session",
		window.sessionID.String(),
	)
}

func (p Pane) resolveLiveScoped(ctx context.Context) (Pane, error) {
	identifier, err := validatePaneView(p)
	if err != nil {
		return Pane{}, err
	}
	// Target session:window_index explicitly so zero or stale p.formats cannot
	// redirect list-panes to another link of the same window in the session.
	target := p.sessionID.String() + ":" + strconv.Itoa(p.windowIndex)
	snapshot, err := p.server.hierarchyFromPanes(
		ctx,
		[]string{"-t", target},
		listedWindowPanes,
		searchRowMatch{field: "session_id", value: p.sessionID.String()},
		searchRowMatch{field: "window_id", value: p.windowID.String()},
		searchRowMatch{field: "window_index", value: strconv.Itoa(p.windowIndex)},
	)
	if err != nil {
		return Pane{}, err
	}
	return lookupSnapshotValue(
		snapshot.state.panes,
		snapshot.state.panesByView[paneViewKey{
			winlinkKey: winlinkKey{
				sessionID: p.sessionID,
				windowID:  p.windowID,
				index:     p.windowIndex,
			},
			paneID: p.paneID,
		}],
		"pane",
		identifier,
	)
}

func (p Pane) resolveSnapshotWindow() (Window, error) {
	identifier := windowViewIdentifier(p.sessionID, p.windowID, p.windowIndex)
	key := winlinkKey{
		sessionID: p.sessionID,
		windowID:  p.windowID,
		index:     p.windowIndex,
	}
	return lookupSnapshotValue(
		p.snapshot.windows,
		p.snapshot.windowsByWinlink[key],
		"window",
		identifier,
	)
}

func requiredActiveWindow(session Session) (Window, error) {
	window, ok, err := attachmentActiveWindow(session)
	if err != nil {
		return Window{}, err
	}
	if !ok {
		return Window{}, &SnapshotLookupError{
			Object:     "active window",
			Identifier: session.sessionID.String(),
			Matches:    0,
		}
	}
	return window, nil
}

func validateWindowView(window Window) (string, error) {
	// A Window's own identity is its window id: check it first so an
	// all-zero value (a relation accessor's discarded ok, or a created value
	// with no relations) is reported as a missing window, not a missing
	// session - the wrong kind sends a caller to a resolver that needs the
	// very window id this handle also lacks.
	if err := validateTypedTarget(
		"resolve-window", "WindowID", "window", window.windowID.String(),
	); err != nil {
		return "", err
	}
	if err := validateTypedTarget(
		"resolve-window", "SessionID", "session", window.sessionID.String(),
	); err != nil {
		return "", err
	}
	if window.windowIndex < 0 {
		return "", invalidServerCommandRequest(
			"resolve-window",
			"WindowIndex",
			strconv.Itoa(window.windowIndex),
			"must be nonnegative",
		)
	}
	return windowViewIdentifier(window.sessionID, window.windowID, window.windowIndex), nil
}

func validatePaneView(pane Pane) (string, error) {
	if _, err := validateWindowView(Window{
		sessionID: pane.sessionID, windowID: pane.windowID, windowIndex: pane.windowIndex,
	}); err != nil {
		return "", err
	}
	if err := validateTypedTarget(
		"resolve-pane", "PaneID", "pane", pane.paneID.String(),
	); err != nil {
		return "", err
	}
	return paneViewIdentifier(pane), nil
}

func windowViewIdentifier(sessionID SessionID, windowID WindowID, index int) string {
	return sessionID.String() + ":" + strconv.Itoa(index) + ":" + windowID.String()
}

func paneViewIdentifier(pane Pane) string {
	return windowViewIdentifier(pane.sessionID, pane.windowID, pane.windowIndex) + "." + pane.paneID.String()
}
