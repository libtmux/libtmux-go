package tmux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

	// Verify fn failure and Close failure are both preserved via errors.Join,
	// and that Close receives a non-canceled cleanup context even when ctx is
	// already canceled.
	fnErr := errors.New("callback failed")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	var sawCleanupErr error
	var tempDir string
	joinedErr := withTempServer(
		canceled,
		ServerOptions{},
		func(options ServerOptions) (*TempServer, error) {
			temp, newErr := NewTempServer(options)
			if newErr != nil {
				return nil, newErr
			}
			tempDir = temp.Dir()
			temp.server = serverWithOptionsAndRunner(
				ServerOptions{SocketPath: temp.SocketPath()},
				tempContextCapturingRunner{onRun: func(runCtx context.Context) error {
					sawCleanupErr = runCtx.Err()
					return nil
				}, result: tmuxcmd.Result{Stderr: []string{"close refused"}, ExitCode: 1}},
			)
			return temp, nil
		},
		func(context.Context, Server) error {
			return fnErr
		},
	)
	if tempDir != "" {
		defer func() {
			if cleanupErr := os.RemoveAll(tempDir); cleanupErr != nil {
				t.Errorf("remove temp dir: %v", cleanupErr)
			}
		}()
	}
	if !errors.Is(joinedErr, fnErr) || !errors.Is(joinedErr, ErrCommand) {
		t.Fatalf("withTempServer() error = %v, want joined callback Err and close ErrCommand", joinedErr)
	}
	if sawCleanupErr != nil {
		t.Fatalf("cleanup context Err() = %v, want nil detached cleanup deadline", sawCleanupErr)
	}

	// Passing a nil context runs fn against context.Background() and cleans up
	// without panicking.
	var nilCtx context.Context
	if nilErr := withTempServer(
		nilCtx,
		ServerOptions{},
		func(options ServerOptions) (*TempServer, error) {
			temp, newErr := NewTempServer(options)
			if newErr != nil {
				return nil, newErr
			}
			temp.server = serverWithOptionsAndRunner(
				ServerOptions{SocketPath: temp.SocketPath()},
				&versionQueueRunner{responses: []versionResponse{{
					result: tmuxcmd.Result{Stderr: []string{"no server running on " + temp.SocketPath()}, ExitCode: 1},
				}}},
			)
			return temp, nil
		},
		func(runCtx context.Context, _ Server) error {
			if runCtx == nil {
				return errors.New("fn received nil context")
			}
			return nil
		},
	); nilErr != nil {
		t.Fatalf("withTempServer(nil ctx) error = %v", nilErr)
	}
}

func TestTempServerCloseConcurrentAndNilCtx(t *testing.T) {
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

	var nilCtx context.Context
	if closeErr := temp.Close(nilCtx); closeErr == nil {
		t.Fatal("Close(nil) unexpectedly succeeded")
	}
	if _, statErr := os.Stat(temp.Dir()); statErr != nil {
		t.Fatalf("Close(nil) removed directory unexpectedly: %v", statErr)
	}

	runner := &versionQueueRunner{responses: []versionResponse{
		{result: tmuxcmd.Result{Stderr: []string{"no server running on " + temp.SocketPath()}, ExitCode: 1}},
		{result: tmuxcmd.Result{Stderr: []string{"no server running on " + temp.SocketPath()}, ExitCode: 1}},
	}}
	temp.server = serverWithOptionsAndRunner(ServerOptions{SocketPath: temp.SocketPath()}, runner)

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			errs <- temp.Close(context.Background())
		})
	}
	wg.Wait()
	close(errs)
	for closeErr := range errs {
		if closeErr != nil {
			t.Fatalf("concurrent Close() error = %v", closeErr)
		}
	}
	killCalls := 0
	for _, req := range runner.recordedRequests() {
		if slices.Contains(req.Arguments, "kill-server") {
			killCalls++
		}
	}
	if killCalls != 1 {
		t.Fatalf("concurrent Close() ran kill-server %d times, want 1", killCalls)
	}
}

func TestNewTempServerFallsBackWhenTmpdirExceedsSocketLimit(t *testing.T) {
	longRoot := filepath.Join(t.TempDir(), strings.Repeat("d", 95))
	if err := os.MkdirAll(longRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", longRoot)

	temp, err := NewTempServer(ServerOptions{})
	if err != nil {
		t.Fatalf("NewTempServer() error = %v", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(temp.Dir()); cleanupErr != nil {
			t.Errorf("remove temp dir: %v", cleanupErr)
		}
	}()
	if len(temp.SocketPath()) > maxTempSocketPathBytes {
		t.Fatalf("SocketPath() length = %d, want <= %d (%q)", len(temp.SocketPath()), maxTempSocketPathBytes, temp.SocketPath())
	}
}

type tempContextCapturingRunner struct {
	onRun  func(context.Context) error
	result tmuxcmd.Result
}

func (r tempContextCapturingRunner) Run(ctx context.Context, _ tmuxcmd.Request) (tmuxcmd.Result, error) {
	if err := r.onRun(ctx); err != nil {
		return tmuxcmd.Result{}, err
	}
	return r.result, nil
}
