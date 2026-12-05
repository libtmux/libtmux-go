package workspace_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

const workspaceArenaArtifact = "go-workspace"

type workspaceArena struct {
	server   tmux.Server
	identity arenaIdentity
	release  func() error
}

type arenaIdentity struct {
	pid       int
	start     string
	challenge string
	socket    string
}

type arenaPinner interface {
	PinDaemon(context.Context) (tmux.Server, func() error, error)
}

// Keep the loan check with the workspace tests so its released core
// dependency can still resolve every test import.
func openWorkspaceArena(ctx context.Context) (workspaceArena, error) {
	path := os.Getenv("LIBTMUX_ARENA_DESCRIPTOR")
	if path == "" {
		return workspaceArena{}, nil
	}
	artifact := os.Getenv("LIBTMUX_ARENA_ARTIFACT")
	socket := os.Getenv("LIBTMUX_SOCKET_PATH")
	binary := os.Getenv("LIBTMUX_TMUX_BIN")
	if artifact == "" || socket == "" || binary == "" {
		return workspaceArena{}, errors.New("arena contract is incomplete")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return workspaceArena{}, fmt.Errorf("read arena descriptor: %w", err)
	}
	var descriptor struct {
		Schema   int
		Artifact struct{ Name string }
		Tmux     struct {
			Executable  string
			Socket      string
			PID         int
			HoldSession string `json:"hold_session"`
		}
	}
	if err := json.Unmarshal(data, &descriptor); err != nil {
		return workspaceArena{}, fmt.Errorf("decode arena descriptor: %w", err)
	}
	if descriptor.Schema != 1 || artifact != workspaceArenaArtifact || descriptor.Artifact.Name != artifact ||
		descriptor.Tmux.PID <= 0 || descriptor.Tmux.HoldSession == "" {
		return workspaceArena{}, errors.New("arena descriptor has an invalid schema, artifact or daemon")
	}
	if !filepath.IsAbs(socket) || !filepath.IsAbs(binary) ||
		descriptor.Tmux.Socket != socket || descriptor.Tmux.Executable != binary {
		return workspaceArena{}, errors.New("arena socket or executable does not match descriptor")
	}
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=")
	})
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: binary, SocketPath: socket, ConfigFile: os.DevNull, ProcessEnvironment: environment,
	})
	if err != nil {
		return workspaceArena{}, fmt.Errorf("configure arena tmux server: %w", err)
	}
	// The ordinary workspace tests also build against released core versions.
	pinner, ok := any(server).(arenaPinner)
	if !ok {
		return workspaceArena{}, errors.New("arena loan requires tmux.Server.PinDaemon")
	}
	server, release, err := pinner.PinDaemon(ctx)
	if err != nil {
		return workspaceArena{}, fmt.Errorf("pin arena daemon: %w", err)
	}
	fail := func(err error) (workspaceArena, error) { return workspaceArena{}, errors.Join(err, release()) }

	first, err := readWorkspaceIdentity(ctx, server)
	if err != nil {
		return fail(err)
	}
	if first.pid != descriptor.Tmux.PID || first.socket != socket {
		return fail(fmt.Errorf("arena daemon does not match descriptor: got PID %d at %q", first.pid, first.socket))
	}
	if first.challenge == "" {
		return fail(errors.New("arena challenge is empty"))
	}

	if _, err := server.SessionByName(ctx, descriptor.Tmux.HoldSession); err != nil {
		return fail(fmt.Errorf("find arena hold session: %w", err))
	}
	loan := workspaceArena{server: server, identity: first, release: release}
	if err := loan.verify(ctx); err != nil {
		return fail(err)
	}
	return loan, nil
}

func readWorkspaceIdentity(ctx context.Context, server tmux.Server) (arenaIdentity, error) {
	// A rejected run-shell -C probe returns expanded formats without running
	// display-message hooks or parsing a loan's option value as a command.
	marker := "libtmux-arena-" + rand.Text() + "-"
	result, err := server.Cmd(ctx, "run-shell", "-C", marker+
		`#{pid}|#{start_time}|'#{s/'/'\\''/:@libtmux_arena_challenge}'|'#{s/'/'\\''/:socket_path}'`)
	if err != nil {
		return arenaIdentity{}, fmt.Errorf("probe arena daemon: %w", err)
	}
	if result.ExitCode != 1 || len(result.Stderr) != 1 {
		return arenaIdentity{}, errors.New("arena daemon did not report its identity")
	}
	report, ok := strings.CutPrefix(result.Stderr[0], "unknown command: "+marker)
	fields := strings.SplitN(report, "|", 4)
	if !ok || len(fields) != 4 {
		return arenaIdentity{}, errors.New("arena daemon returned an invalid identity")
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 0 || fields[1] == "" {
		return arenaIdentity{}, errors.New("arena daemon returned an invalid PID or start time")
	}
	return arenaIdentity{pid: pid, start: fields[1], challenge: fields[2], socket: fields[3]}, nil
}

func (a workspaceArena) verify(ctx context.Context) error {
	original, err := os.Lstat(a.identity.socket)
	if err != nil {
		return fmt.Errorf("inspect arena socket: %w", err)
	}
	pinned, err := os.Lstat(a.server.SocketPath())
	if err != nil {
		return fmt.Errorf("inspect pinned socket: %w", err)
	}
	if !os.SameFile(original, pinned) {
		return errors.New("arena socket changed")
	}
	current, err := readWorkspaceIdentity(ctx, a.server)
	if err != nil {
		return err
	}
	if current != a.identity {
		return errors.New("arena daemon identity or challenge changed")
	}
	return nil
}

func workspaceArenaRun(run func() int) (code int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	loan, err := openWorkspaceArena(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "arena:", err)
		return 2
	}
	if loan.identity.pid != 0 {
		workspaceLoan.server = &loan.server
		defer func() {
			if err := loan.release(); err != nil {
				fmt.Fprintln(os.Stderr, "arena: release socket:", err)
				code = 1
			}
		}()
	}
	code = run()
	if code != 0 || loan.identity.pid == 0 {
		return code
	}
	if workspaceLoan.workloads != 2 {
		fmt.Fprintln(os.Stderr, "arena: run both workspace examples to report evidence")
		return 1
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := loan.emit(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "arena: emit evidence:", err)
		return 1
	}
	return 0
}

func (a workspaceArena) emit(ctx context.Context) error {
	if err := a.verify(ctx); err != nil {
		return err
	}

	record, err := json.Marshal(struct {
		Artifact  string `json:"artifact"`
		Challenge string `json:"challenge"`
		Schema    int    `json:"schema"`
		ServerPID int    `json:"server_pid"`
		Socket    string `json:"socket_path"`
	}{
		Artifact: workspaceArenaArtifact, Challenge: a.identity.challenge, Schema: 1,
		ServerPID: a.identity.pid, Socket: a.identity.socket,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Printf("LIBTMUX_ARENA_EVIDENCE=%s\n", record)
	return err
}

func TestWorkspaceArenaChecksPIDBeforeListing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	if _, ok := any(server).(arenaPinner); !ok {
		t.Skip("released core predates Server.PinDaemon")
	}
	hold, err := server.SessionByName(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := hold.Formats().PID()
	for _, command := range [][]string{
		{"set-option", "-g", "@libtmux_arena_challenge", "workspace-arena"},
		{"set-hook", "-g", "after-list-sessions[0]", "set-option -g @visited yes"},
	} {
		result, err := server.Cmd(ctx, command...)
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("configure wrong daemon: %+v, %v", result, err)
		}
	}

	path := filepath.Join(t.TempDir(), "descriptor.json")
	content := fmt.Sprintf(`{"schema":1,"artifact":{"name":%q},"tmux":{"executable":%q,"socket":%q,"pid":%d,"hold_session":"work"}}`,
		workspaceArenaArtifact, server.Executable(), server.SocketPath(), pid+1)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIBTMUX_ARENA_DESCRIPTOR", path)
	t.Setenv("LIBTMUX_ARENA_ARTIFACT", workspaceArenaArtifact)
	t.Setenv("LIBTMUX_SOCKET_PATH", server.SocketPath())
	t.Setenv("LIBTMUX_TMUX_BIN", server.Executable())
	if _, err := openWorkspaceArena(ctx); err == nil || !strings.Contains(err.Error(), "does not match descriptor") {
		t.Fatalf("openWorkspaceArena() error = %v, want PID mismatch", err)
	}
	value, present, err := server.GlobalSessionScope().RawOption(ctx, "@visited")
	if err != nil || present {
		t.Fatalf("hook marker = (%q, %t, %v), want absent", value, present, err)
	}
}
