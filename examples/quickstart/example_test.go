package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-quickstart"))
}

func TestQuickstart(t *testing.T) {
	if !exampletest.Borrow(t, runOnLoan) {
		exampletest.Program(t, run)
	}
}

func TestQuickstartKeepsItsSocketOnKillFailure(t *testing.T) {
	native, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "q-") //nolint:usetesting // t.TempDir includes the test name in the socket path.
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(root, "socket")
	// A second link lets the test stop its daemon even if run removes the first.
	recovery := receipt + ".link"
	t.Cleanup(func() {
		if _, err := os.Lstat(recovery); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if output, err := exec.CommandContext(ctx, native, "-S", recovery, "kill-server").CombinedOutput(); err != nil {
				t.Errorf("stop test server: %v: %s", err, output)
			}
		}
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	const proxy = `#!/bin/sh
for arg do
    case "$arg" in
    -S?*) socket=${arg#-S} ;;
    kill-server)
        ln "$socket" "$QUICKSTART_RECEIPT.link" || exit 70
        printf '%s' "$socket" > "$QUICKSTART_RECEIPT"
        echo 'refused kill-server' >&2
        exit 71 ;;
    esac
done
exec "$QUICKSTART_NATIVE" "$@"
`
	if err := os.WriteFile(filepath.Join(root, "tmux"), []byte(proxy), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUICKSTART_NATIVE", native)
	t.Setenv("QUICKSTART_RECEIPT", receipt)
	t.Setenv("TMPDIR", root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	printed, runErr := exampletest.OutputAndError(t, func() error { return run(ctx) })
	exampletest.MatchesFile(t, printed, "output.txt")
	socket, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if runErr == nil || !strings.Contains(runErr.Error(), strconv.Quote(string(socket))) {
		t.Errorf("shutdown error = %v, want recoverable socket %q", runErr, socket)
	}
	if output, err := exec.CommandContext(ctx, native, "-S", string(socket), "has-session", "-t", "=demo").CombinedOutput(); err != nil {
		t.Fatalf("owned session unreachable after shutdown refusal: %v: %s", err, output)
	}
}

func runOnLoan(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "libtmux-arena-quickstart"})
	defer func() {
		if session.ID() == "" {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()
	if err != nil {
		return err
	}
	return showGreeting(ctx, session)
}
