package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

// hostileConfig is a tmux configuration unlike the one the page was written
// against. The program runs with it as the user's own, so output that
// depends on what a reader has configured fails here rather than for them.
const hostileConfig = "set -g base-index 5\n" +
	"set -g pane-base-index 5\n" +
	"set-hook -g after-new-session 'new-window -d'\n"

// TestBuildWorkspacePrintsItsPublishedOutput runs the program against a real
// tmux and holds what it prints to output.txt, which its page and the package
// page publish.
func TestBuildWorkspacePrintsItsPublishedOutput(t *testing.T) {
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if name == "TMUX" || name == "TMUX_PANE" || strings.HasPrefix(name, "LIBTMUX_SOCKET") {
			t.Setenv(name, value)
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	tmuxBinary := "tmux"
	for _, variable := range []string{"LIBTMUX_TEST_TMUX", "LIBTMUX_TMUX"} {
		if value := os.Getenv(variable); strings.TrimSpace(value) != "" {
			tmuxBinary = value
			break
		}
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".tmux.conf"), []byte(hostileConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	// t.TempDir names the test, and a socket path may hold only 103 bytes.
	sockets, err := os.MkdirTemp("", "ws") //nolint:usetesting // see above
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", sockets)
	t.Cleanup(func() {
		left, _ := filepath.Glob(filepath.Join(sockets, "tmux-*", "*"))
		for _, socket := range left {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.CommandContext(ctx, tmuxBinary, "-S", socket, "kill-server").Run()
			cancel()
		}
		_ = os.RemoveAll(sockets)
	})

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	const formerSocket = "libtmux-build-workspace"
	native := func(args ...string) string {
		command := append([]string{"-L", formerSocket}, args...)
		output, err := exec.CommandContext(ctx, tmuxBinary, command...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v\n%s", args, err, output)
		}
		return string(output)
	}
	native("-f", os.DevNull, "new-session", "-ds", "sentinel", "cat")
	sessions := []string{"list-sessions", "-F", "#{pid}:#{session_id}:#{session_name}"}
	before := native(sessions...)

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = write
	t.Cleanup(func() { os.Stdout = stdout })

	runErr := run(ctx)
	os.Stdout = stdout
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	printed, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatalf("run() error = %v\nit printed:\n%s", runErr, printed)
	}

	want, err := os.ReadFile("output.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(printed) != string(want) {
		t.Errorf("the program printed:\n%s\noutput.txt says it prints:\n%s", printed, want)
	}
	if after := native(sessions...); after != before {
		t.Errorf("named server's sessions = %q, want %q", after, before)
	}
}
