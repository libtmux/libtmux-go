// Package arenatest verifies a tmux loan from the documentation supervisor.
package arenatest

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/libtmux/libtmux-go/tmux"
)

type descriptor struct {
	Schema   int
	Artifact struct{ Name string }
	Tmux     struct {
		Executable  string
		Socket      string
		PID         int
		HoldSession string `json:"hold_session"`
	}
}

type identity struct {
	pid       int
	start     string
	challenge string
	socket    string
}

// Loan holds a server bound to the daemon that answered the supervisor's challenge.
type Loan struct {
	Server   tmux.Server
	artifact string
	identity identity
	release  func() error
}

// Open returns an empty loan in an ordinary test run. An activated loan must
// match the descriptor and the live daemon before the caller can use its server.
func Open(ctx context.Context, artifact string, lookup func(string) (string, bool)) (Loan, error) {
	path, _ := lookup("LIBTMUX_ARENA_DESCRIPTOR")
	if path == "" {
		return Loan{}, nil
	}
	name, _ := lookup("LIBTMUX_ARENA_ARTIFACT")
	socket, _ := lookup("LIBTMUX_SOCKET_PATH")
	binary, _ := lookup("LIBTMUX_TMUX_BIN")
	if name == "" || socket == "" || binary == "" {
		return Loan{}, errors.New("arena contract is incomplete")
	}
	if name != artifact {
		return Loan{}, fmt.Errorf("arena artifact %q does not match %q", name, artifact)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Loan{}, fmt.Errorf("read arena descriptor: %w", err)
	}
	var want descriptor
	if err := json.Unmarshal(data, &want); err != nil {
		return Loan{}, fmt.Errorf("decode arena descriptor: %w", err)
	}
	if want.Schema != 1 || want.Artifact.Name != artifact || want.Tmux.PID <= 0 || want.Tmux.HoldSession == "" {
		return Loan{}, errors.New("arena descriptor has an invalid schema, artifact or daemon")
	}
	if !filepath.IsAbs(socket) || !filepath.IsAbs(binary) ||
		want.Tmux.Socket != socket || want.Tmux.Executable != binary {
		return Loan{}, errors.New("arena socket or executable does not match descriptor")
	}
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=")
	})
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: binary, SocketPath: socket, ConfigFile: os.DevNull, ProcessEnvironment: environment,
	})
	if err != nil {
		return Loan{}, fmt.Errorf("configure arena tmux server: %w", err)
	}
	server, release, err := server.PinDaemon(ctx)
	if err != nil {
		return Loan{}, fmt.Errorf("pin arena daemon: %w", err)
	}
	fail := func(err error) (Loan, error) { return Loan{}, errors.Join(err, release()) }
	first, err := readIdentity(ctx, server)
	if err != nil {
		return fail(err)
	}
	if first.pid != want.Tmux.PID || first.socket != socket {
		return fail(fmt.Errorf("arena daemon does not match descriptor: got PID %d at %q", first.pid, first.socket))
	}
	if first.challenge == "" {
		return fail(errors.New("arena challenge is empty"))
	}
	if _, err := server.SessionByName(ctx, want.Tmux.HoldSession); err != nil {
		return fail(fmt.Errorf("find arena hold session: %w", err))
	}
	loan := Loan{Server: server, artifact: artifact, identity: first, release: release}
	if err := loan.verify(ctx); err != nil {
		return fail(err)
	}
	return loan, nil
}

// Active reports whether the supervisor lent a verified server.
func (a Loan) Active() bool { return a.artifact != "" }

// Close releases the private socket alias.
func (a Loan) Close() error {
	if a.release == nil {
		return nil
	}
	return a.release()
}

func readIdentity(ctx context.Context, server tmux.Server) (identity, error) {
	// A rejected run-shell -C probe returns expanded formats without running
	// display-message hooks or parsing a loan's option value as a command.
	marker := "libtmux-arena-" + rand.Text() + "-"
	result, err := server.Cmd(ctx, "run-shell", "-C", marker+
		`#{pid}|#{start_time}|'#{s/'/'\\''/:@libtmux_arena_challenge}'|'#{s/'/'\\''/:socket_path}'`)
	if err != nil {
		return identity{}, fmt.Errorf("probe arena daemon: %w", err)
	}
	if result.ExitCode != 1 || len(result.Stderr) != 1 {
		return identity{}, errors.New("arena daemon did not report its identity")
	}
	report, ok := strings.CutPrefix(result.Stderr[0], "unknown command: "+marker)
	fields := strings.SplitN(report, "|", 4)
	if !ok || len(fields) != 4 {
		return identity{}, errors.New("arena daemon returned an invalid identity")
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 0 || fields[1] == "" {
		return identity{}, errors.New("arena daemon returned an invalid PID or start time")
	}
	return identity{pid: pid, start: fields[1], challenge: fields[2], socket: fields[3]}, nil
}

func (a Loan) verify(ctx context.Context) error {
	original, err := os.Lstat(a.identity.socket)
	if err != nil {
		return fmt.Errorf("inspect arena socket: %w", err)
	}
	pinned, err := os.Lstat(a.Server.SocketPath())
	if err != nil {
		return fmt.Errorf("inspect pinned socket: %w", err)
	}
	if !os.SameFile(original, pinned) {
		return errors.New("arena socket changed")
	}
	current, err := readIdentity(ctx, a.Server)
	if err != nil {
		return err
	}
	if current != a.identity {
		return errors.New("arena daemon identity or challenge changed")
	}
	return nil
}

// Emit verifies continuity and reports the workload to the supervisor.
func (a Loan) Emit(ctx context.Context, output io.Writer, source string) error {
	if err := a.verify(ctx); err != nil {
		return err
	}
	record, err := json.Marshal(struct {
		Artifact  string `json:"artifact"`
		Challenge string `json:"challenge"`
		Schema    int    `json:"schema"`
		ServerPID int    `json:"server_pid"`
		Socket    string `json:"socket_path"`
		Source    string `json:"source,omitempty"`
	}{
		Artifact: a.artifact, Challenge: a.identity.challenge, Schema: 1,
		ServerPID: a.identity.pid, Socket: a.identity.socket, Source: source,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "LIBTMUX_ARENA_EVIDENCE=%s\n", record)
	return err
}
