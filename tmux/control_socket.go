package tmux

import (
	"context"
	"errors"

	"github.com/libtmux/libtmux-go/tmux/internal/tmuxcmd"
)

// ErrSocketPinUnsupported reports that neither the temporary root nor the
// socket directory permits creating a private socket alias on this host.
var ErrSocketPinUnsupported = tmuxcmd.ErrSocketPinUnsupported

// PinDaemon returns a server that addresses the current daemon through a
// private alias for its Unix socket. Call the release function after using the
// returned server and the sessions, windows, and panes it materializes.
// Release removes the alias and leaves the daemon running. Operations that
// need the daemon fail once it exits.
// PinDaemon returns [ErrNoServer] when no daemon answers and rejects a receiver
// that already uses a [Connection].
func (s Server) PinDaemon(ctx context.Context) (Server, func() error, error) {
	if err := ctx.Err(); err != nil {
		return Server{}, nil, err
	}
	if s.connection != nil {
		return Server{}, nil, s.connection.terminalError(commandProcess)
	}
	identity, err := s.probeSnapshotIdentity(ctx)
	if err != nil {
		return Server{}, nil, err
	}
	if err := s.requireDaemonVersion(identity.version); err != nil {
		return Server{}, nil, err
	}
	pinned, release, err := s.withDaemon(identity).pinSocket(ctx)
	if err != nil {
		return Server{}, nil, err
	}
	return pinned.withDaemon(identity), release, nil
}

// pinControlSocket prevents public-path replacement from redirecting control
// initialization before tmux can evaluate a command-level guard.
func (s Server) pinControlSocket(ctx context.Context) (Server, func() error, error) {
	if s.daemon == nil {
		return Server{}, nil, errors.New("tmux: control acquisition needs a live daemon")
	}
	if !s.daemon.version.meetsMinimum(controlMinimumVersion) {
		return Server{}, nil, &VersionTooLowError{
			Current: s.daemon.version, Minimum: controlMinimumVersion,
		}
	}
	return s.pinSocket(ctx)
}

func (s Server) pinSocket(ctx context.Context) (Server, func() error, error) {
	alias, cleanup, err := tmuxcmd.PinSocket(s.SocketPath())
	if err != nil {
		return Server{}, nil, err
	}
	fail := func(err error) (Server, func() error, error) {
		return Server{}, nil, errors.Join(err, cleanup())
	}
	launch, err := s.WithSocketPath(alias)
	if err != nil {
		return fail(err)
	}
	identity, err := launch.probeSnapshotIdentity(ctx)
	if err != nil {
		return fail(err)
	}
	if !sameSnapshotIdentity(*s.daemon, identity) {
		return fail(ErrDaemonReplaced)
	}
	return launch, cleanup, nil
}
