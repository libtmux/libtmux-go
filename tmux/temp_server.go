package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	tempServerCleanupBudget = 30 * time.Second
	maxTempSocketPathBytes  = 103
)

// TempServer owns a [Server] bound to a private temporary Unix socket and an
// isolated socket directory. It never selects or stops the caller's own tmux
// server. Close stops the server it started and removes the socket directory.
type TempServer struct {
	mu     sync.Mutex
	server Server
	dir    string
	socket string
	closed bool
}

// NewTempServer allocates a private temporary directory and returns a
// [TempServer] configured with a private socket path inside it. When
// [ServerOptions.ConfigFile] is empty, it defaults to [os.DevNull] so personal
// configuration stays out. Nonempty SocketPath or SocketName is rejected with
// [ErrInvalidRequest]. It does not start tmux until the returned Server runs a
// command, and it never touches the caller's own tmux server.
func NewTempServer(options ServerOptions) (*TempServer, error) {
	if options.SocketPath != "" || options.SocketName != "" {
		return nil, invalidLifecycleRequest(
			"TempServer selects its own SocketPath; leave SocketPath and SocketName empty",
		)
	}
	directory, socket, err := createTempSocketDir()
	if err != nil {
		return nil, err
	}
	options.SocketPath = socket
	if options.ConfigFile == "" {
		options.ConfigFile = os.DevNull
	}
	server, err := NewServer(options)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(directory))
	}
	return &TempServer{
		server: server,
		dir:    directory,
		socket: socket,
	}, nil
}

func createTempSocketDir() (string, string, error) {
	directory, err := os.MkdirTemp("", "lt-")
	if err != nil {
		return "", "", fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	if len(socket) <= maxTempSocketPathBytes {
		return directory, socket, nil
	}
	if cleanupErr := os.RemoveAll(directory); cleanupErr != nil {
		return "", "", fmt.Errorf("remove oversized socket directory: %w", cleanupErr)
	}
	if os.TempDir() != "/tmp" {
		directory, err = os.MkdirTemp("/tmp", "lt-")
		if err != nil {
			return "", "", fmt.Errorf("create fallback socket directory: %w", err)
		}
		socket = filepath.Join(directory, "s")
		if len(socket) <= maxTempSocketPathBytes {
			return directory, socket, nil
		}
		if cleanupErr := os.RemoveAll(directory); cleanupErr != nil {
			return "", "", fmt.Errorf("remove oversized fallback socket directory: %w", cleanupErr)
		}
	}
	return "", "", invalidLifecycleRequest("temporary socket path exceeds Unix socket limit")
}

// Server returns the isolated [Server] handle owned by this TempServer. For a
// nil receiver it returns the zero Server.
func (t *TempServer) Server() Server {
	if t == nil {
		return Server{}
	}
	return t.server
}

// Dir returns the path of the temporary directory holding this TempServer's
// socket. For a nil receiver it returns the empty string.
func (t *TempServer) Dir() string {
	if t == nil {
		return ""
	}
	return t.dir
}

// SocketPath returns the private socket path configured on the owned [Server].
// For a nil receiver it returns the empty string.
func (t *TempServer) SocketPath() string {
	if t == nil {
		return ""
	}
	return t.socket
}

// Close stops the isolated tmux daemon and removes the temporary socket
// directory. It treats [ErrNoServer] from [Server.Kill] as already stopped. If
// killing the daemon fails with any other error, Close preserves the directory
// so the caller can inspect or stop the daemon at SocketPath and wraps the
// failure with the socket path. Close is nil-safe and idempotent once cleanup
// succeeds.
func (t *TempServer) Close(ctx context.Context) error {
	if t == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("tmux: cannot call TempServer.Close with nil Context")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	stopErr := t.server.Kill(ctx)
	if stopErr != nil && !errors.Is(stopErr, ErrNoServer) {
		return fmt.Errorf("stop tmux on %q: %w", t.socket, stopErr)
	}
	if removeErr := os.RemoveAll(t.dir); removeErr != nil {
		return fmt.Errorf("remove socket directory: %w", removeErr)
	}
	t.closed = true
	return nil
}

// WithTempServer runs fn against an isolated [TempServer] and closes it when fn
// returns using a bounded detached cleanup context, joining any close error into
// the returned error. A nil ctx runs against [context.Background]. It never
// touches the caller's own tmux server.
func WithTempServer(
	ctx context.Context,
	options ServerOptions,
	fn func(context.Context, Server) error,
) (err error) {
	return withTempServer(ctx, options, NewTempServer, fn)
}

func withTempServer(
	ctx context.Context,
	options ServerOptions,
	newTemp func(ServerOptions) (*TempServer, error),
	fn func(context.Context, Server) error,
) (err error) {
	if fn == nil {
		return invalidLifecycleRequest("WithTempServer requires a nonnil function")
	}
	temp, err := newTemp(options)
	if err != nil {
		return err
	}
	base := ctx
	if base == nil {
		base = context.Background()
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.WithoutCancel(base),
			tempServerCleanupBudget,
		)
		defer cancel()
		err = errors.Join(err, temp.Close(cleanupCtx))
	}()
	return fn(base, temp.Server())
}
