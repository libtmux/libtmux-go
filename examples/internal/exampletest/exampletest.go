// Package exampletest captures output from executable examples.
package exampletest

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

const (
	arenaDescriptorVariable = "LIBTMUX_ARENA_DESCRIPTOR"
	arenaArtifactVariable   = "LIBTMUX_ARENA_ARTIFACT"
	arenaSocketVariable     = "LIBTMUX_SOCKET_PATH"
	arenaBinaryVariable     = "LIBTMUX_TMUX_BIN"
)

type arenaServer struct {
	Server   tmux.Server
	artifact string
	active   bool
}

func resolveArenaServer(artifact string, lookup func(string) (string, bool)) (arenaServer, error) {
	descriptor, _ := lookup(arenaDescriptorVariable)
	if descriptor == "" {
		return arenaServer{}, nil
	}
	reportedArtifact, _ := lookup(arenaArtifactVariable)
	socketPath, _ := lookup(arenaSocketVariable)
	binary, _ := lookup(arenaBinaryVariable)
	if reportedArtifact == "" || socketPath == "" || binary == "" {
		return arenaServer{}, errors.New("arena contract is incomplete")
	}
	if reportedArtifact != artifact {
		return arenaServer{}, fmt.Errorf("arena artifact %q does not match %q", reportedArtifact, artifact)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{Binary: binary, SocketPath: socketPath})
	if err != nil {
		return arenaServer{}, fmt.Errorf("configure arena tmux server: %w", err)
	}
	return arenaServer{Server: server, artifact: artifact, active: true}, nil
}

func (a arenaServer) emitEvidence(ctx context.Context) error {
	evidence, err := a.evidence(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Printf("LIBTMUX_ARENA_EVIDENCE=%s\n", evidence)
	return err
}

func (a arenaServer) evidence(ctx context.Context) ([]byte, error) {
	serverPID, err := arenaServerPID(ctx, a.Server)
	if err != nil {
		return nil, err
	}
	actualSocketPath, err := arenaServerSocketPath(ctx, a.Server)
	if err != nil {
		return nil, err
	}
	if wantSocketPath := a.Server.SocketPath(); actualSocketPath != wantSocketPath {
		return nil, fmt.Errorf("arena socket path %q does not match requested %q", actualSocketPath, wantSocketPath)
	}
	challenge, present, err := a.Server.GlobalSessionScope().RawOption(ctx, "@libtmux_arena_challenge")
	if err != nil {
		return nil, fmt.Errorf("read arena challenge: %w", err)
	}
	if !present || challenge == "" {
		return nil, errors.New("arena challenge is empty")
	}
	return json.Marshal(struct {
		Artifact   string `json:"artifact"`
		Challenge  string `json:"challenge"`
		Schema     int    `json:"schema"`
		ServerPID  int    `json:"server_pid"`
		SocketPath string `json:"socket_path"`
	}{
		Artifact:   a.artifact,
		Challenge:  challenge,
		Schema:     1,
		ServerPID:  serverPID,
		SocketPath: actualSocketPath,
	})
}

func arenaServerPID(ctx context.Context, server tmux.Server) (int, error) {
	value, err := arenaDisplayMessage(ctx, server, "#{pid}")
	if err != nil {
		return 0, fmt.Errorf("read arena server pid: %w", err)
	}
	serverPID, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse arena server pid %q: %w", value, err)
	}
	return serverPID, nil
}

func arenaServerSocketPath(ctx context.Context, server tmux.Server) (string, error) {
	value, err := arenaDisplayMessage(ctx, server, "#{socket_path}")
	if err != nil {
		return "", fmt.Errorf("read arena server socket path: %w", err)
	}
	return value, nil
}

func arenaDisplayMessage(ctx context.Context, server tmux.Server, format string) (string, error) {
	result, err := server.Cmd(ctx, "display-message", "-p", format)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 || len(result.Stdout) != 1 {
		return "", fmt.Errorf("exit %d, stdout %q", result.ExitCode, result.Stdout)
	}
	return result.Stdout[0], nil
}

var lent arenaServer

// Main resolves the explicit arena loan before tmuxtest clears socket selectors.
func Main(m *testing.M, artifact string) int {
	var err error
	lent, err = resolveArenaServer(artifact, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return tmuxtest.Main(m)
}

// Borrow runs against the lent server when present and reports its evidence.
// Want holds the stable output fragments for examples whose output depends on
// the server's existing sessions and IDs.
func Borrow(t *testing.T, run func(context.Context, tmux.Server) error, want ...string) bool {
	t.Helper()
	if !lent.active {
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
	if err := lent.emitEvidence(ctx); err != nil {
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
	for _, variable := range []string{"LIBTMUX_TEST_TMUX", "LIBTMUX_TMUX"} {
		if value := os.Getenv(variable); strings.TrimSpace(value) != "" {
			resolved, err := exec.LookPath(value)
			if err != nil {
				t.Fatalf("exampletest: resolve %s: %v", variable, err)
			}
			abs, err := filepath.Abs(resolved)
			if err != nil {
				t.Fatalf("exampletest: resolve %s path: %v", variable, err)
			}
			binDir := filepath.Join(t.TempDir(), "bin")
			if err := os.Mkdir(binDir, 0o700); err != nil {
				t.Fatalf("exampletest: create bin directory: %v", err)
			}
			if err := os.Symlink(abs, filepath.Join(binDir, "tmux")); err != nil {
				t.Fatalf("exampletest: stage tmux: %v", err)
			}
			currentPath := os.Getenv("PATH")
			if currentPath != "" {
				t.Setenv("PATH", binDir+string(os.PathListSeparator)+currentPath)
			} else {
				t.Setenv("PATH", binDir)
			}
			tmuxBinary = abs
			break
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
