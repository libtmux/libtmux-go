// Package exampletest captures output from executable examples.
package exampletest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/internal/arenatest"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

var lent arenatest.Loan

// Main resolves the explicit arena loan before tmuxtest clears socket selectors.
func Main(m *testing.M, artifact string) (code int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	loan, err := arenatest.Open(ctx, artifact, os.LookupEnv)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	lent = loan
	defer func() {
		if err := loan.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "arena: release socket:", err)
			code = 1
		}
	}()
	return tmuxtest.Main(m)
}

// Borrow runs against the lent server when present and reports its evidence.
// Want holds the stable output fragments for examples whose output depends on
// the server's existing sessions and IDs.
func Borrow(t *testing.T, run func(context.Context, tmux.Server) error, want ...string) bool {
	t.Helper()
	if !lent.Active() {
		return false
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	printed := Output(t, func() error { return run(ctx, lent.Server) })
	if len(want) == 0 {
		MatchesFile(t, printed, "output.txt")
	}
	for _, fragment := range want {
		if !strings.Contains(printed, fragment) {
			t.Fatalf("printed %q, want it to contain %q", printed, fragment)
		}
	}
	if t.Failed() {
		return true
	}
	if err := lent.Emit(ctx, os.Stdout, ""); err != nil {
		t.Fatalf("emit arena evidence: %v", err)
	}
	return true
}

// RequireTmux skips a real-tmux example below its stated feature floor.
func RequireTmux(
	ctx context.Context,
	t *testing.T,
	server tmux.Server,
	minimum string,
) {
	t.Helper()
	want, err := tmux.ParseVersion(minimum)
	if err != nil {
		t.Fatalf("parse required tmux version %q: %v", minimum, err)
	}
	got, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("query tmux version: %v", err)
	}
	if !got.AtLeast(want) {
		t.Skipf("example requires tmux %s or newer; installed %s", want, got)
	}
}

// Program runs a self-contained example the way its reader does and holds what
// it prints to output.txt, the file its page publishes as the program's
// output. The comparison is exact, so the page cannot say more or less than
// the program does.
func Program(t *testing.T, run func(context.Context) error) {
	t.Helper()
	privateSockets(t)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	printed := Output(t, func() error { return run(ctx) })
	MatchesFile(t, printed, "output.txt")
}

// ProgramPreservingNamedServer runs a standalone example with a server already
// listening on socketName and checks that its session and buffer survive.
func ProgramPreservingNamedServer(
	t *testing.T,
	socketName string,
	run func(context.Context) error,
) {
	t.Helper()
	Program(t, func(ctx context.Context) error {
		t.Setenv("TMPDIR", os.Getenv("TMUX_TMPDIR"))
		server, err := tmux.NewServer(tmux.ServerOptions{
			SocketName: socketName,
			ConfigFile: os.DevNull,
		})
		if err != nil {
			return err
		}
		sentinel, err := server.NewSession(ctx, tmux.NewSessionRequest{
			Name: "sentinel", Command: "cat",
		})
		if err != nil {
			return fmt.Errorf("create existing session: %w", err)
		}
		buffer := "payload"
		const original = "preexisting paste buffer"
		if err := server.SetBuffer(ctx, tmux.SetBufferRequest{
			Name: &buffer, Data: original,
		}); err != nil {
			return fmt.Errorf("create existing buffer: %w", err)
		}

		runErr := run(ctx)
		if _, err := sentinel.Refresh(ctx); err != nil {
			return errors.Join(runErr, fmt.Errorf("existing session was lost: %w", err))
		}
		contents, err := server.ShowBufferBytes(ctx, &buffer)
		if err != nil {
			return errors.Join(runErr, fmt.Errorf("existing buffer was lost: %w", err))
		}
		if string(contents) != original {
			return errors.Join(runErr, fmt.Errorf("existing buffer changed to %q", contents))
		}
		return runErr
	})
}

// ProgramKeepsSocket checks that a refused shutdown reports the private
// socket and leaves the example's session reachable there.
func ProgramKeepsSocket(
	t *testing.T, session string, run func(context.Context) error,
) {
	t.Helper()
	privateSockets(t)
	native, err := resolveExampleTmuxExecutable()
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv("TMUX_TMPDIR")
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
	})
	const proxy = `#!/bin/sh
for arg do
    case "$arg" in
    -S?*) socket=${arg#-S} ;;
    kill-session) exit 71 ;;
    kill-server)
        ln "$socket" "$EXAMPLE_TEST_RECEIPT.link" || exit 70
        printf '%s' "$socket" > "$EXAMPLE_TEST_RECEIPT"
        echo 'refused kill-server' >&2
        exit 71 ;;
    esac
done
exec "$EXAMPLE_TEST_NATIVE" "$@"
`
	if err := os.WriteFile(filepath.Join(root, "tmux"), []byte(proxy), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXAMPLE_TEST_NATIVE", native)
	t.Setenv("EXAMPLE_TEST_RECEIPT", receipt)
	t.Setenv("TMPDIR", root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	printed, runErr := OutputAndError(t, func() error { return run(ctx) })
	MatchesFile(t, printed, "output.txt")
	socket, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if runErr == nil || !strings.Contains(runErr.Error(), strconv.Quote(string(socket))) {
		t.Errorf("shutdown error = %v, want recoverable socket %q", runErr, socket)
	}
	if output, err := exec.CommandContext(ctx, native, "-S", string(socket), "has-session", "-t", "="+session).CombinedOutput(); err != nil {
		t.Fatalf("owned session unreachable after shutdown refusal: %v: %s", err, output)
	}
}

// Server runs an example that takes its tmux server from its caller, on a
// harness-owned server holding nothing else, and holds what it prints to
// output.txt. A reader running the program reaches their own server, which
// may hold more, so the page publishes what a server with nothing else on it
// prints.
func Server(t *testing.T, run func(context.Context, tmux.Server) error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	server := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{})
	printed := Output(t, func() error { return run(ctx, server) })
	MatchesFile(t, printed, "output.txt")
}

// privateSockets gives named sockets a directory of their own. It leaves the
// directory to tmuxtest.Main, which can find nested sockets and keep them if
// a daemon refuses to stop.
func privateSockets(t *testing.T) {
	t.Helper()

	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if name == "TMUX" || name == "TMUX_PANE" || strings.HasPrefix(name, "LIBTMUX_SOCKET") {
			t.Setenv(name, value)
			if err := os.Unsetenv(name); err != nil {
				t.Fatalf("exampletest: clear %s: %v", name, err)
			}
		}
	}
	tmuxBinary := "tmux"
	if configured, err := resolveExampleTmuxExecutable(); err == nil {
		tmuxBinary = configured
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.Mkdir(binDir, 0o700); err != nil {
			t.Fatalf("exampletest: create bin directory: %v", err)
		}
		if err := os.Symlink(configured, filepath.Join(binDir, "tmux")); err != nil {
			t.Fatalf("exampletest: stage tmux: %v", err)
		}
		currentPath := os.Getenv("PATH")
		if currentPath != "" {
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+currentPath)
		} else {
			t.Setenv("PATH", binDir)
		}
	}

	// t.TempDir names the test, and a socket path may hold only 103 bytes.
	directory, err := os.MkdirTemp("", "ex") //nolint:usetesting // see above
	if err != nil {
		t.Fatalf("exampletest: create socket directory: %v", err)
	}
	t.Setenv("TMUX_TMPDIR", directory)
	t.Cleanup(func() {
		sockets, _ := filepath.Glob(filepath.Join(directory, "tmux-*", "*"))
		for _, socket := range sockets {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.CommandContext(ctx, tmuxBinary, "-S", socket, "kill-server").Run()
			cancel()
		}
	})
}

// Output returns work's stdout and fails with partial output when work fails.
func Output(t *testing.T, work func() error) string {
	t.Helper()

	printed, err := OutputAndError(t, work)
	if err != nil {
		t.Fatalf("run() error = %v; printed so far:\n%s", err, printed)
	}
	return printed
}

// OutputAndError returns work's stdout together with its error, for a test
// whose subject is how an example fails.
func OutputAndError(t *testing.T, work func() error) (string, error) {
	t.Helper()

	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("exampletest: create pipe: %v", err)
	}
	os.Stdout = writer

	// Drain concurrently so output larger than the pipe buffer cannot block.
	var printed bytes.Buffer
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_, _ = io.Copy(&printed, reader)
	}()

	workErr := work()

	os.Stdout = original
	if err := writer.Close(); err != nil {
		t.Fatalf("exampletest: close writer: %v", err)
	}
	<-drained
	if err := reader.Close(); err != nil {
		t.Fatalf("exampletest: close reader: %v", err)
	}
	return printed.String(), workErr
}

// SlowShell returns tmux configuration under which every pane's shell takes a
// moment to start, as a login shell with a heavy profile does. The shell then
// prints its first prompt after an example has typed, so the reply shares the
// prompt's line. A machine whose shell starts at once never produces that
// order, and an example that only works in the other one passes there.
func SlowShell(t *testing.T) []byte {
	t.Helper()
	// The delay is the condition under test, not a wait for one.
	return shellConfig(t, "sleep 0.2\nexec /bin/sh \"$@\"\n")
}

// MuteShell returns tmux configuration under which a pane's shell reads what
// is typed and never answers. The terminal still echoes the typing, so an
// example that finishes here took its own echo for a reply.
func MuteShell(t *testing.T) []byte {
	t.Helper()
	return shellConfig(t, "exec cat >/dev/null\n")
}

func shellConfig(t *testing.T, body string) []byte {
	t.Helper()
	script := filepath.Join(t.TempDir(), "shell")
	//nolint:gosec // tmux runs the fixture, so it has to be executable.
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatalf("exampletest: write shell fixture: %v", err)
	}
	return []byte("set -g default-shell \"" + script + "\"\n")
}

// MatchesFile fails unless printed equals the file at path. The README quotes
// that file as what the program prints, so this comparison is what keeps the
// quoted output true.
func MatchesFile(t *testing.T, printed, path string) {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("exampletest: read expected output: %v", err)
	}
	if printed != string(want) {
		t.Errorf("printed:\n%s\nwant the contents of %s:\n%s", printed, path, want)
	}
}

func resolveExampleTmuxExecutable() (string, error) {
	candidate := "tmux"
	for _, variable := range []string{"LIBTMUX_TEST_TMUX", "LIBTMUX_TMUX"} {
		if value := os.Getenv(variable); strings.TrimSpace(value) != "" {
			candidate = value
			break
		}
	}
	resolved, err := exec.LookPath(candidate)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	return resolveNonShimExampleTmux(abs), nil
}

func resolveNonShimExampleTmux(abs string) string {
	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	base := filepath.Base(target)
	if base != "mise" && base != "asdf" {
		return abs
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, target, "which", "tmux").Output(); err == nil {
		if candidate := strings.TrimSpace(string(output)); candidate != "" {
			if absCandidate, err := filepath.Abs(candidate); err == nil {
				return absCandidate
			}
			return candidate
		}
	}
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		if directory == "" {
			continue
		}
		candidate := filepath.Join(directory, "tmux")
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		realCandidate, err := filepath.EvalSymlinks(candidate)
		if err == nil {
			candBase := filepath.Base(realCandidate)
			if candBase == "mise" || candBase == "asdf" {
				continue
			}
		}
		if absCandidate, err := filepath.Abs(candidate); err == nil {
			return absCandidate
		}
	}
	return abs
}
