package tmux

import "context"

// Sessions materializes the server's sessions. Failures, including
// [ErrNoServer], remain errors rather than empty results.
//
// Each collection convenience method takes a full [Server.Snapshot] (six tmux
// commands on an unbound server, or four on a daemon-bound handle). Callers
// reading multiple collections should call [Server.Snapshot] once and read
// [Snapshot.Sessions], [Snapshot.Windows], [Snapshot.Panes], and
// [Snapshot.Clients] from it; callers needing only filtered session rows
// without cross-entity relations can use [Server.SearchSessions] (three
// commands, or one on a daemon-bound handle).
func (s Server) Sessions(ctx context.Context) ([]Session, error) {
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Sessions(), nil
}

// Windows materializes one record per winlink. Failures, including
// [ErrNoServer], remain errors rather than empty results.
//
// Each collection convenience method takes a full [Server.Snapshot] (six tmux
// commands on an unbound server, or four on a daemon-bound handle). Callers
// reading multiple collections should share one [Server.Snapshot] or use
// [Server.SearchWindows] (three commands, or one on a daemon-bound handle)
// when cross-entity relations are not needed.
func (s Server) Windows(ctx context.Context) ([]Window, error) {
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Windows(), nil
}

// Panes materializes pane records for every winlink. Failures, including
// [ErrNoServer], remain errors rather than empty results.
//
// Each collection convenience method takes a full [Server.Snapshot] (six tmux
// commands on an unbound server, or four on a daemon-bound handle). Callers
// reading multiple collections should share one [Server.Snapshot] or use
// [Server.SearchPanes] (three commands, or one on a daemon-bound handle) when
// cross-entity relations are not needed.
func (s Server) Panes(ctx context.Context) ([]Pane, error) {
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Panes(), nil
}

// Clients materializes attached clients. Failures, including [ErrNoServer],
// remain errors rather than empty results.
//
// Each collection convenience method takes a full [Server.Snapshot] (six tmux
// commands on an unbound server, or four on a daemon-bound handle). Callers
// reading multiple collections should share one [Server.Snapshot] or use
// [Server.SearchClients] (three commands, or one on a daemon-bound handle)
// when cross-entity relations are not needed.
func (s Server) Clients(ctx context.Context) ([]Client, error) {
	snapshot, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return snapshot.Clients(), nil
}
