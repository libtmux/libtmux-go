package tmux_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	for _, argument := range os.Args[1:] {
		if argument == "-test.run=^TestServerCommandHelperProcess$" {
			os.Args = slices.DeleteFunc(os.Args, func(value string) bool { return strings.HasPrefix(value, "-S") })
			os.Exit(m.Run())
		}
	}
	os.Exit(tmuxtest.Main(m))
}

// libtmux:parity libtmux.server.Server.is_alive
// libtmux:parity libtmux.server.Server.raise_if_dead
//
//libtmux:real-tmux
func TestServerLivenessDistinguishesDeadFromTransportFailure(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)

	alive, err := server.IsAlive(context.Background())
	if err != nil || !alive {
		t.Fatalf("IsAlive() = (%v, %v), want (true, nil)", alive, err)
	}
	if err := server.CheckAlive(context.Background()); err != nil {
		t.Fatalf("CheckAlive() error = %v, want nil", err)
	}
	result, err := server.Cmd(context.Background(), "kill-server")
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("kill-server = (%#v, %v), want exit 0", result, err)
	}

	alive, err = server.IsAlive(context.Background())
	if err != nil || alive {
		t.Fatalf("IsAlive() = (%v, %v), want (false, nil)", alive, err)
	}
	err = server.CheckAlive(context.Background())
	if !errors.Is(err, tmux.ErrNoServer) || !errors.Is(err, tmux.ErrCommand) {
		t.Fatalf("CheckAlive() error = %v, want ErrNoServer and ErrCommand", err)
	}
	var commandError *tmux.CommandError
	if !errors.As(err, &commandError) || commandError.Result.ExitCode == 0 {
		t.Fatalf("CheckAlive() error = %#v, want CommandError with failed result", err)
	}
}

func TestServerIsAliveRejectsInaccessibleSocket(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	path := server.SocketPath()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, info.Mode().Perm()); err != nil {
			t.Errorf("restore socket access: %v", err)
		}
	})
	probe, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
	if err == nil {
		_ = probe.Close()
		t.Skip("effective user can connect to a socket without permissions")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("connect to inaccessible socket: %v, want permission error", err)
	}

	alive, err := server.IsAlive(ctx)
	var commandErr *tmux.CommandError
	if alive || !errors.As(err, &commandErr) || !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("IsAlive() = (%t, %v), want an access error", alive, err)
	}
	if err := server.CheckAlive(ctx); !errors.Is(err, tmux.ErrNoServer) {
		t.Errorf("CheckAlive() = %v, want ErrNoServer", err)
	}
	if err := os.Chmod(path, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if alive, err := server.IsAlive(ctx); err != nil || !alive {
		t.Fatalf("IsAlive() after restoring access = (%t, %v), want (true, nil)", alive, err)
	}
}

func TestServerIsAliveReturnsContextError(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	alive, err := server.IsAlive(ctx)
	if !errors.Is(err, context.Canceled) || alive {
		t.Fatalf("IsAlive() = (%v, %v), want (false, context.Canceled)", alive, err)
	}
	if err := server.CheckAlive(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckAlive() error = %v, want context.Canceled", err)
	}
}

// libtmux:parity libtmux.exc.TmuxCommandNotFound
func TestNewServerRejectsMissingExecutableBeforeLiveness(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-tmux")
	_, err := tmux.NewServer(tmux.ServerOptions{Binary: missing})
	var executableError *exec.Error
	if !errors.As(err, &executableError) || executableError.Name != missing {
		t.Fatalf("NewServer() error = %#v, want *exec.Error for %q", err, missing)
	}
}

// TestNewServerReportsEveryUnresolvableExecutableSpelling covers both an
// explicit missing path and a name absent from the frozen PATH. Both are
// constructor failures that retain the requested spelling in an *exec.Error.
func TestNewServerReportsEveryUnresolvableExecutableSpelling(t *testing.T) {
	for _, binary := range []string{
		filepath.Join(t.TempDir(), "missing-tmux"),
		"libtmux-go-definitely-not-on-path",
	} {
		_, err := tmux.NewServer(tmux.ServerOptions{Binary: binary})
		var executableError *exec.Error
		if !errors.As(err, &executableError) || executableError.Name != binary {
			t.Errorf("NewServer(%q) error = %#v, want *exec.Error for requested spelling", binary, err)
		}
	}
}

// An unusable socket must return an error, not an empty collection. tmux cannot
// distinguish these cases from an absent daemon, so [tmux.ErrNoServer] covers
// all of them; creation must still fail rather than use another socket.
func TestServerSessionsReportsEveryUnusableSocket(t *testing.T) {
	directory := t.TempDir()

	regular := filepath.Join(directory, "regular-file")
	if err := os.WriteFile(regular, []byte("not a socket"), 0o600); err != nil {
		t.Fatalf("write regular file: %v", err)
	}
	unreadable := filepath.Join(directory, "unreadable")
	if err := os.WriteFile(unreadable, []byte("not a socket"), 0o000); err != nil {
		t.Fatalf("write unreadable file: %v", err)
	}
	stale := filepath.Join(directory, "stale.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	subdirectory := filepath.Join(directory, "directory")
	if err := os.Mkdir(subdirectory, 0o755); err != nil {
		t.Fatalf("make directory: %v", err)
	}

	for _, test := range []struct {
		name       string
		socketPath string
	}{
		{name: "absent socket", socketPath: filepath.Join(directory, "absent.sock")},
		{name: "stale socket", socketPath: stale},
		{name: "regular file", socketPath: regular},
		{name: "unreadable file", socketPath: unreadable},
		{name: "directory", socketPath: subdirectory},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := mustNewServer(t, tmux.ServerOptions{SocketPath: test.socketPath})

			sessions, err := server.Sessions(context.Background())
			if err == nil {
				t.Fatalf("Sessions() = (%#v, nil), want a reported failure", sessions)
			}
			if sessions != nil {
				t.Fatalf("Sessions() = %#v, want no sessions beside an error", sessions)
			}
			if !errors.Is(err, tmux.ErrNoServer) {
				t.Fatalf("Sessions() error = %v, want ErrNoServer", err)
			}
			if alive, err := server.IsAlive(context.Background()); alive || err != nil {
				t.Fatalf("IsAlive() = (%t, %v), want (false, nil)", alive, err)
			}
		})
	}

	// Acting on ErrNoServer is only safe if creating what was not found still
	// fails on a socket that exists and cannot be used.
	unusable := mustNewServer(t, tmux.ServerOptions{SocketPath: unreadable})
	session, err := unusable.NewSession(context.Background(), tmux.NewSessionRequest{Name: "probe"})
	if err == nil {
		_ = unusable.Kill(context.Background())
		t.Fatalf("NewSession() on an unreadable socket = (%#v, nil), want tmux's refusal", session)
	}
}

func TestServerVersionMatchesConfiguredTmuxBinary(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	result, err := server.Cmd(ctx, "-V")
	if err != nil || result.ExitCode != 0 || len(result.Stdout) != 1 {
		t.Fatalf("tmux -V = (%#v, %v), want one successful line", result, err)
	}
	want := strings.TrimPrefix(result.Stdout[0], "tmux ")
	if version.String() != want {
		t.Fatalf("Version().String() = %q, want %q", version, want)
	}
}

func TestServerVersionRedactsMalformedProxyOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the malformed-version proxy is a POSIX shell script")
	}
	const secret = "private-proxy-version"
	proxy := filepath.Join(t.TempDir(), "tmux-version-proxy")
	if err := os.WriteFile(proxy, []byte("#!/bin/sh\nprintf '%s\\n' 'tmux "+secret+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	server := mustNewServer(t, tmux.ServerOptions{Binary: proxy})
	_, err := server.Version(context.Background())
	if !errors.Is(err, tmux.ErrVersionQuery) || errors.Is(err, tmux.ErrInvalidVersion) {
		t.Fatalf("Server.Version() error = %v, want only ErrVersionQuery", err)
	}
	var queryError *tmux.VersionQueryError
	if !errors.As(err, &queryError) {
		t.Fatalf("Server.Version() error = %#v, want *VersionQueryError", err)
	}
	encoded, marshalErr := json.Marshal(queryError)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	for _, representation := range []string{err.Error(), fmt.Sprintf("%#v", err), string(encoded)} {
		if strings.Contains(representation, secret) {
			t.Fatalf("Server.Version() error retained proxy output: %s", representation)
		}
	}
}

func mustNewServer(t testing.TB, options tmux.ServerOptions) tmux.Server {
	t.Helper()
	server, err := tmux.NewServer(options)
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	return server
}
