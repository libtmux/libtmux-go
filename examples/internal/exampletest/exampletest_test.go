package exampletest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/internal/arenatest"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

func TestArenaServerWrapperBinary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const artifact = "go-example"
	external := tmuxtest.NewServer(ctx, t)
	binary, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatalf("resolve tmux binary: %v", err)
	}
	probeDirectory := t.TempDir()
	markerPath := filepath.Join(probeDirectory, "invocations")
	wrapperPath := filepath.Join(probeDirectory, "tmux-arena-wrapper")
	const wrapper = `#!/bin/sh
printf '%s\n' "$0" >> "$LIBTMUX_ARENA_BINARY_MARKER"
exec "$LIBTMUX_ARENA_REAL_TMUX" "$@"
`
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0o700); err != nil {
		t.Fatalf("write tmux executable wrapper: %v", err)
	}
	challenge := "exampletest-arena"
	if _, err := external.Cmd(ctx, "set-option", "-g", "@libtmux_arena_challenge", challenge); err != nil {
		t.Fatalf("set arena challenge: %v", err)
	}
	t.Setenv("LIBTMUX_ARENA_BINARY_MARKER", markerPath)
	t.Setenv("LIBTMUX_ARENA_REAL_TMUX", binary)

	hold, err := external.SessionByName(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := hold.Formats().PID()
	descriptor := filepath.Join(probeDirectory, "descriptor.json")
	data := fmt.Sprintf(`{"schema":1,"artifact":{"name":%q},"tmux":{"executable":%q,"socket":%q,"pid":%d,"hold_session":"work"}}`,
		artifact, wrapperPath, external.SocketPath(), pid)
	if err := os.WriteFile(descriptor, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIBTMUX_ARENA_DESCRIPTOR", descriptor)
	t.Setenv("LIBTMUX_ARENA_ARTIFACT", artifact)
	t.Setenv("LIBTMUX_SOCKET_PATH", external.SocketPath())
	t.Setenv("LIBTMUX_TMUX_BIN", wrapperPath)

	resolved, err := arenatest.Open(ctx, artifact, os.LookupEnv)
	if err != nil || !resolved.Active() {
		t.Fatalf("Open() active = %t, error = %v", resolved.Active(), err)
	}
	t.Cleanup(func() {
		if err := resolved.Close(); err != nil {
			t.Errorf("release loan: %v", err)
		}
	})

	if _, err := resolved.Server.Cmd(ctx, "display-message", "-p", "ok"); err != nil {
		t.Fatalf("dispatch through resolved server: %v", err)
	}
	invocations, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read tmux executable invocations: %v", err)
	}
	for invocation := range strings.SplitSeq(strings.TrimSpace(string(invocations)), "\n") {
		if invocation != wrapperPath {
			t.Fatalf("tmux executable invocation = %q, want %q", invocation, wrapperPath)
		}
	}

	printedEvidence := Output(t, func() error { return resolved.Emit(ctx, os.Stdout, "") })
	const evidencePrefix = "LIBTMUX_ARENA_EVIDENCE="
	if !strings.HasPrefix(printedEvidence, evidencePrefix) {
		t.Fatalf("printed evidence %q, want prefix %q", printedEvidence, evidencePrefix)
	}
	var got struct {
		Artifact   string `json:"artifact"`
		Challenge  string `json:"challenge"`
		Schema     int    `json:"schema"`
		ServerPID  int    `json:"server_pid"`
		SocketPath string `json:"socket_path"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(
		strings.TrimPrefix(printedEvidence, evidencePrefix),
	)), &got); err != nil {
		t.Fatalf("decode arena evidence: %v", err)
	}
	if got.Artifact != artifact || got.Challenge != challenge || got.Schema != 1 ||
		got.ServerPID <= 0 || got.SocketPath != external.SocketPath() {
		t.Fatalf("arena evidence = %#v", got)
	}
	if _, err := external.Cmd(ctx, "set-option", "-gu", "@libtmux_arena_challenge"); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Emit(ctx, os.Stdout, ""); err == nil {
		t.Fatal("Emit accepted a changed challenge")
	}
	if _, err := arenatest.Open(ctx, artifact, os.LookupEnv); err == nil {
		t.Fatal("Open accepted a missing challenge")
	}
	if alive, err := external.IsAlive(ctx); err != nil || !alive {
		t.Fatalf("external server alive = %v, error = %v", alive, err)
	}
}
