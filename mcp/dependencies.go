package mcp

import (
	"context"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
)

type mcpDependencies struct {
	probeSessions            func(context.Context, tmux.Server) ([]tmux.Session, error)
	newSessionConnection     func(context.Context, tmux.Server, tmux.NewSessionRequest) (tmux.Session, *tmux.Connection, error)
	resolveSessionActivePane func(context.Context, tmux.Session) (tmux.Pane, error)
	waitForChannel           func(context.Context, tmux.Server, tmux.WaitForRequest) error
	newWindow                func(context.Context, tmux.Session, tmux.NewWindowRequest) (tmux.Window, error)
	refreshWindow            func(context.Context, tmux.Server, tmux.WindowID) (tmux.Window, error)
	probeSibling             func(context.Context, tmux.Server) (bool, int)
	snapshot                 func(context.Context, tmux.Server) (tmux.Snapshot, error)
	sendKeySequence          func(context.Context, tmux.Pane, tmux.SendKeySequenceRequest) error
	setBuffer                func(context.Context, tmux.Server, tmux.SetBufferRequest) error
	pasteBuffer              func(context.Context, tmux.Pane, tmux.PasteBufferRequest) error
	beforeRunDispatch        func(context.Context) error
	observeWaitOutput        func(string)
	// inputSettleGrace is how long input waits for a starting pane's
	// foreground command to stop moving.
	inputSettleGrace time.Duration
}

func defaultMCPDependencies() mcpDependencies {
	return mcpDependencies{
		probeSessions: func(ctx context.Context, server tmux.Server) ([]tmux.Session, error) {
			alive, err := server.IsAlive(ctx)
			if err != nil {
				return nil, err
			}
			if !alive {
				return nil, tmux.ErrNoServer
			}
			return server.SearchSessions(ctx, nil)
		},
		newSessionConnection: func(
			ctx context.Context,
			server tmux.Server,
			request tmux.NewSessionRequest,
		) (tmux.Session, *tmux.Connection, error) {
			return server.NewSessionConnection(ctx, request, tmux.ConnectionOptions{})
		},
		resolveSessionActivePane: func(
			ctx context.Context,
			session tmux.Session,
		) (tmux.Pane, error) {
			return session.ResolveActivePane(ctx)
		},
		waitForChannel: func(
			ctx context.Context,
			server tmux.Server,
			request tmux.WaitForRequest,
		) error {
			return server.WaitFor(ctx, request)
		},
		newWindow: func(
			ctx context.Context,
			session tmux.Session,
			request tmux.NewWindowRequest,
		) (tmux.Window, error) {
			return session.NewWindow(ctx, request)
		},
		refreshWindow: func(
			ctx context.Context,
			server tmux.Server,
			id tmux.WindowID,
		) (tmux.Window, error) {
			return server.Window(ctx, id)
		},
		probeSibling: probeSiblingServer,
		snapshot: func(ctx context.Context, server tmux.Server) (tmux.Snapshot, error) {
			return server.Snapshot(ctx)
		},
		sendKeySequence: func(
			ctx context.Context,
			pane tmux.Pane,
			request tmux.SendKeySequenceRequest,
		) error {
			return pane.SendKeySequence(ctx, request)
		},
		setBuffer: func(
			ctx context.Context,
			server tmux.Server,
			request tmux.SetBufferRequest,
		) error {
			return server.SetBuffer(ctx, request)
		},
		pasteBuffer: func(
			ctx context.Context,
			pane tmux.Pane,
			request tmux.PasteBufferRequest,
		) error {
			return pane.PasteBuffer(ctx, request)
		},
		beforeRunDispatch: func(context.Context) error { return nil },
		inputSettleGrace:  paneInputSettleGrace,
	}
}

func probeSiblingServer(ctx context.Context, server tmux.Server) (bool, int) {
	alive, err := server.IsAlive(ctx)
	if err != nil || !alive {
		return false, 0
	}
	sessions, err := server.SearchSessions(ctx, nil)
	if err != nil {
		return true, 0
	}
	return true, len(sessions)
}
