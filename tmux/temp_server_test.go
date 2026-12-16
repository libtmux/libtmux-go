package tmux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/libtmux/libtmux-go/tmux/internal/tmuxcmd"
)

func TestNewTempServerRejectsExplicitSocketSelectors(t *testing.T) {
	t.Parallel()

	for _, options := range []ServerOptions{
		{SocketPath: "/tmp/custom.sock"},
		{SocketName: "custom"},
	} {
		temp, err := NewTempServer(options)
		if temp != nil || !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("NewTempServer(%#v) = (%#v, %v), want nil and ErrInvalidRequest", options, temp, err)
		}
	}
}

func TestTempServerNilSafeAndConfigDefaults(t *testing.T) {
	t.Parallel()

	var nilTemp *TempServer
	if nilTemp.Server() != (Server{}) || nilTemp.Dir() != "" || nilTemp.SocketPath() != "" {
		t.Fatal("nil *TempServer accessors returned non-zero values")
	}
	if err := nilTemp.Close(context.Background()); err != nil {
		t.Fatalf("nil (*TempServer).Close() error = %v", err)
	}

	temp, err := NewTempServer(ServerOptions{})
	if err != nil {
		t.Fatalf("NewTempServer() error = %v", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(temp.Dir()); cleanupErr != nil {
			t.Errorf("remove temp dir: %v", cleanupErr)
		}
	}()

	info, err := os.Stat(temp.Dir())
	if err != nil {
		t.Fatalf("Stat(%q) error = %v", temp.Dir(), err)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		t.Fatalf("dir mode = %o, want 0700", mode)
	}
	if want := filepath.Join(temp.Dir(), "s"); temp.SocketPath() != want {
		t.Fatalf("SocketPath() = %q, want %q", temp.SocketPath(), want)
	}
	if temp.Server().ConfigFile() != os.DevNull {
		t.Fatalf("ConfigFile() = %q, want %q", temp.Server().ConfigFile(), os.DevNull)
	}

	// Substitute a runner whose kill-server behaves as already stopped so Close
	// removes the directory idempotently without starting tmux.
	temp.server = serverWithOptionsAndRunner(
		ServerOptions{SocketPath: temp.SocketPath()},
		&versionQueueRunner{responses: []versionResponse{{
			result: tmuxcmd.Result{Stderr: []string{"no server running on " + temp.SocketPath()}, ExitCode: 1},
		}}},
	)
	if err := temp.Close(context.Background()); err != nil {
		t.Fatalf("Close() on ErrNoServer error = %v", err)
	}
	if _, err := os.Stat(temp.Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dir still present after Close: %v", err)
	}
	if err := temp.Close(context.Background()); err != nil {
		t.Fatalf("second Close() error = %v, want idempotent nil", err)
	}
}

func TestTempServerCloseKeepsDirOnNonNoServerError(t *testing.T) {
	t.Parallel()

	temp, err := NewTempServer(ServerOptions{})
	if err != nil {
		t.Fatalf("NewTempServer() error = %v", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(temp.Dir()); cleanupErr != nil {
			t.Errorf("remove temp dir: %v", cleanupErr)
		}
	}()

	temp.server = serverWithOptionsAndRunner(
		ServerOptions{SocketPath: temp.SocketPath()},
		&versionQueueRunner{responses: []versionResponse{{
			result: tmuxcmd.Result{Stderr: []string{"permission denied"}, ExitCode: 1},
		}}},
	)
	closeErr := temp.Close(context.Background())
	if closeErr == nil {
		t.Fatal("Close() unexpectedly succeeded")
	}
	if !strings.Contains(closeErr.Error(), temp.SocketPath()) {
		t.Fatalf("Close() error = %q, want socket path %q", closeErr.Error(), temp.SocketPath())
	}
	if _, statErr := os.Stat(temp.Dir()); statErr != nil {
		t.Fatalf("Stat(%q) after failed Kill error = %v, want directory preserved", temp.Dir(), statErr)
	}
}

func TestWithTempServerRejectsNilCallbackAndJoinsErrors(t *testing.T) {
	t.Parallel()

	err := WithTempServer(context.Background(), ServerOptions{}, nil)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("WithTempServer(nil) error = %v, want ErrInvalidRequest", err)
	}
}
