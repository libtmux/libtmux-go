//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestPinDaemonKeepsOperationsOnItsDaemon(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	missing, err := server.WithSocketPath(filepath.Join(filepath.Dir(server.SocketPath()), "absent"))
	if err != nil {
		t.Fatal(err)
	}
	if _, release, err := missing.PinDaemon(ctx); !errors.Is(err, tmux.ErrNoServer) || release != nil {
		t.Fatalf("PinDaemon() on an absent socket = %v, want ErrNoServer", err)
	}

	pinned, release, err := server.PinDaemon(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Errorf("release pinned socket: %v", err)
		}
	})
	created, err := pinned.NewSession(ctx, tmux.NewSessionRequest{Name: "pinned"})
	if err != nil {
		t.Fatal(err)
	}
	if session, err := server.SessionByName(ctx, "pinned"); err != nil || !session.Equal(created) {
		t.Fatalf("public socket did not see the pinned session: %v", err)
	}

	if err := server.Kill(ctx); err != nil {
		t.Fatal(err)
	}
	replacement, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "replacement"})
	if err != nil {
		t.Fatal(err)
	}
	if session, err := pinned.NewSession(ctx, tmux.NewSessionRequest{Name: "unexpected"}); err == nil || session.ID() != "" {
		t.Fatalf("stale pin created a session %s, error %v", session.ID(), err)
	}
	if session, err := server.SessionByName(ctx, "replacement"); err != nil || !session.Equal(replacement) {
		t.Fatalf("replacement session lookup: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(pinned.SocketPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released alias remains: %v", err)
	}
	if alive, err := server.IsAlive(ctx); err != nil || !alive {
		t.Fatalf("releasing the pin affected the public daemon: %t, %v", alive, err)
	}
}

func TestPinDaemonLinuxFDRouteRunsRealTmuxCommands(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc/pid/fd fallback only runs on Linux")
	}
	ctx := t.Context()
	base := tmuxtest.NewServer(ctx, t)
	shortRoot := filepath.Dir(filepath.Dir(base.SocketPath()))
	t.Setenv("TMPDIR", shortRoot)
	root := t.TempDir()

	// Valid socket path (< 103 bytes) whose peer hardlink directory exceeds 103 bytes.
	padding := 96 - len(root) - 2
	if padding < 1 {
		t.Fatal("temp root leaves no room for socket path")
	}
	dir := filepath.Join(root, strings.Repeat("x", padding))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "s")
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary:     base.Executable(),
		SocketPath: sockPath,
		ConfigFile: base.ConfigFile(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Kill(context.Background()) })

	if _, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "fd-base"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(root, "missing"))
	pinned, release, err := server.PinDaemon(ctx)
	if err != nil {
		t.Fatalf("PinDaemon() via /proc fd error = %v", err)
	}
	t.Cleanup(func() { _ = release() })
	if !strings.HasPrefix(pinned.SocketPath(), "/proc/") {
		t.Fatalf("pinned socket = %q, want /proc/<pid>/fd/<fd>", pinned.SocketPath())
	}
	if _, err := pinned.NewSession(ctx, tmux.NewSessionRequest{Name: "fd-pinned"}); err != nil {
		t.Fatalf("pinned.NewSession() error = %v", err)
	}
	if _, err := server.SessionByName(ctx, "fd-pinned"); err != nil {
		t.Fatalf("server.SessionByName() error = %v", err)
	}
}

// list-keys and list-commands start a transient server on an empty socket, so
// their success cannot establish that a daemon was already alive.
func TestTheTwoListsThatAnswerWithoutAServer(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		name string
		list func(context.Context, tmux.Server) (int, error)
	}{
		{name: "ListKeys", list: func(ctx context.Context, server tmux.Server) (int, error) {
			rows, err := server.ListKeys(ctx, tmux.ListKeysRequest{})
			return len(rows), err
		}},
		{name: "ListCommands", list: func(ctx context.Context, server tmux.Server) (int, error) {
			rows, err := server.ListCommands(ctx, tmux.ListCommandsRequest{})
			return len(rows), err
		}},
	} {
		t.Run(one.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			//nolint:usetesting // t.TempDir can exceed the Unix socket path limit.
			root, err := os.MkdirTemp("", "ltg-cold-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			if err := os.Mkdir(filepath.Join(root, "tmux-"+strconv.Itoa(os.Getuid())), 0o700); err != nil {
				t.Fatalf("Mkdir() = %v", err)
			}
			server, err := tmux.NewServer(tmux.ServerOptions{
				SocketName:         "empty",
				ConfigFile:         os.DevNull,
				ProcessEnvironment: []string{"TMUX_TMPDIR=" + root, "PATH=" + os.Getenv("PATH")},
			})
			if err != nil {
				t.Fatalf("NewServer() error = %v", err)
			}
			t.Cleanup(func() {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cleanupCancel()
				_ = server.Kill(cleanupCtx)
			})

			if alive, err := server.IsAlive(ctx); err != nil || alive {
				t.Fatalf("IsAlive() = (%t, %v), want (false, nil) before anything runs", alive, err)
			}
			// Separate fresh endpoints keep the next list from racing the previous
			// daemon's shutdown. A stale socket file is allowed after it exits.
			if rows, err := one.list(ctx, server); err != nil || rows == 0 {
				t.Fatalf("%s() = %d rows, %v", one.name, rows, err)
			}
			if err := tmux.Poll(ctx, 5*time.Millisecond, func(ctx context.Context) (bool, error) {
				alive, err := server.IsAlive(ctx)
				return !alive, err
			}); err != nil {
				t.Fatalf("transient daemon did not exit: %v", err)
			}
			if _, err := server.Sessions(ctx); !errors.Is(err, tmux.ErrNoServer) {
				t.Fatalf("Sessions() = %v, want ErrNoServer", err)
			}
		})
	}
}

// kill-server is answered before the daemon exits, and the daemon drops every
// connection it accepts until then, so a replacement started at once read
// "server exited unexpectedly" instead of starting. Kill returns after that
// gap. The gap is milliseconds on an idle machine and fails a round rarely, so
// the loop runs on request; pin it to one core beside a busy loop to widen the
// gap:
//
//	LIBTMUX_TEST_SLOW=1 taskset -c 0 go test \
//	    -run TestKillThenNewSession ./tmux/internal/integration/
func TestKillThenNewSessionNeverMeetsTheDyingDaemon(t *testing.T) {
	if os.Getenv("LIBTMUX_TEST_SLOW") == "" {
		t.Skip("slow: set LIBTMUX_TEST_SLOW=1 to run the kill and replace loop")
	}
	rounds := 200
	if value, err := strconv.Atoi(os.Getenv("LIBTMUX_TEST_KILL_ROUNDS")); err == nil && value > 0 {
		rounds = value
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	//nolint:usetesting // t.TempDir can exceed the Unix socket path limit.
	root, err := os.MkdirTemp("", "ltg-kill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(root, "s"), ConfigFile: os.DevNull,
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = server.Kill(cleanupCtx)
	})
	for round := range rounds {
		// Cmd, not NewSession: it reuses the identity of the daemon the last
		// command found, so nothing slows it between Kill and the new-session
		// that replaces the daemon.
		result, err := server.Cmd(
			ctx, "new-session", "-d", "-s", "round-"+strconv.Itoa(round), "sleep 300",
		)
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("round %d: new-session = %+v, %v", round, result, err)
		}
		if err := server.Kill(ctx); err != nil {
			t.Fatalf("round %d: Kill() = %v", round, err)
		}
	}
}
