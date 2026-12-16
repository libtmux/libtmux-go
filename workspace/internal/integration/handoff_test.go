//go:build linux

package integration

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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	"github.com/libtmux/libtmux-go/workspace/internal/cli"
	"github.com/libtmux/libtmux-go/workspace/internal/hangguard"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type handoffProcessConfig struct {
	Args                []string
	Result, Cancel, Raw string
	Observe, Later      string
}

type handoffProcessResult struct {
	Code                    int
	Restored                bool
	Diagnostic              string
	BeforeFlags, AfterFlags [3]int
	Writes                  []handoffDiagnosticWrite
	CancelToReturnNS        int64
}

type handoffDiagnosticWrite struct {
	Text              string
	Written           int
	Error, FlagsError string
	Flags             [3]int
}

type handoffDiagnosticWriter struct{ writes []handoffDiagnosticWrite }

func handoffFlags() ([3]int, error) {
	var flags [3]int
	for fd := range flags {
		var err error
		flags[fd], err = unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		if err != nil {
			return flags, err
		}
	}
	return flags, nil
}

func (w *handoffDiagnosticWriter) Write(data []byte) (int, error) {
	flags, flagErr := handoffFlags()
	n, err := os.Stderr.Write(data)
	entry := handoffDiagnosticWrite{Text: string(data), Written: n, Flags: flags}
	if err != nil {
		entry.Error = err.Error()
	}
	if flagErr != nil {
		entry.FlagsError = flagErr.Error()
	}
	w.writes = append(w.writes, entry)
	return n, err
}

func TestHumanLoadTerminal(t *testing.T) {
	for _, mode := range []string{"no-controlling-terminal", "detach", "cancel", "paused-daemon"} {
		t.Run(mode, func(t *testing.T) {
			cancelMode := mode == "cancel" || mode == "paused-daemon"
			var paused *os.Process
			ctx, server, _ := handoffServer(t)
			dir := t.TempDir()
			marker := filepath.Join(dir, "script-ran")
			script := write(t, dir, "before.sh", "printf ran > '"+marker+"'\n")
			path := handoffDocument(t, "/bin/sh "+script)
			config := handoffProcessConfig{
				Args:   []string{"load", path, "-y", "--no-progress", "-S", server.SocketPath()},
				Result: filepath.Join(dir, "result"), Cancel: filepath.Join(dir, "cancel"), Raw: filepath.Join(dir, "raw"),
			}
			if mode == "paused-daemon" {
				config.Observe = filepath.Join(dir, "observe-later")
				config.Later = filepath.Join(dir, "later")
			}
			encoded, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			environment := []string{}
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				if key != "TMUX" && key != "TMUX_PANE" && key != "TERM" {
					environment = append(environment, entry)
				}
			}
			environment = append(environment, "TMUX=", "TERM=xterm-256color", "GO_HANDOFF_CONFIG="+string(encoded), "GO_HANDOFF_MODE="+mode)
			process := tmuxtest.StartPTYProcess(ctx, t, os.Args[0], []string{"-test.run=^TestHumanLoadProcess$"}, environment)
			handled := false
			var data []byte
			handoffWait(ctx, t, func() bool {
				data, err = os.ReadFile(config.Result)
				if err == nil {
					return true
				}
				select {
				case <-process.Done():
					t.Fatalf("terminal helper exited without result: %v %q", process.Wait(ctx), process.Output())
				default:
				}
				if handled {
					return false
				}
				clients, err := server.Clients(ctx)
				if err != nil || len(clients) != 1 {
					return false
				}
				if cancelMode {
					if _, err := os.Stat(config.Raw); err != nil {
						return false
					}
					if mode == "paused-daemon" {
						pidText := daemonPID(t, server)
						pid, err := strconv.Atoi(pidText)
						if err != nil {
							t.Fatal(err)
						}
						daemon, err := os.FindProcess(pid)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() {
							if paused != nil {
								if err := paused.Signal(syscall.SIGCONT); err != nil {
									t.Errorf("resume owned daemon: %v", err)
								}
							}
							_ = daemon.Release()
						})
						if daemonPID(t, server) != pidText {
							t.Fatal("owned daemon changed before stop")
						}
						paused = daemon
						if err := daemon.Signal(syscall.SIGSTOP); err != nil {
							t.Fatal(err)
						}
						handoffWait(ctx, t, func() bool {
							state, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
							if err != nil {
								return false
							}
							fields := strings.Fields(string(state)[strings.LastIndex(string(state), ")")+1:])
							return len(fields) > 0 && fields[0] == "T"
						})
						t.Logf("paused authenticated owned daemon PID %d", pid)
					}
					if err := os.WriteFile(config.Cancel, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				} else {
					result, err := server.Cmd(ctx, "detach-client", "-t", clients[0].Name().String())
					if err != nil || result.ExitCode != 0 {
						t.Fatalf("detach terminal helper: %+v %v", result, err)
					}
				}
				handled = true
				return false
			})
			if paused != nil {
				if err := paused.Signal(syscall.SIGCONT); err != nil {
					t.Fatal(err)
				}
				paused = nil
				handoffWait(ctx, t, func() bool { clients, err := server.Clients(ctx); return err == nil && len(clients) == 0 })
				if err := os.WriteFile(config.Observe, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := process.Wait(ctx); err != nil {
				t.Fatalf("terminal helper: %v %q", err, process.Output())
			}
			var result handoffProcessResult
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatalf("terminal result: %s %v", data, err)
			}
			t.Logf("handoff observations: %s", data)
			if cancelMode && (result.CancelToReturnNS <= 0 || result.CancelToReturnNS > int64(time.Second)) {
				t.Errorf("unbounded cancellation interval: %s", time.Duration(result.CancelToReturnNS))
			}
			if mode == "paused-daemon" {
				later, err := os.ReadFile(config.Later)
				if err != nil {
					t.Fatal(err)
				}
				var state struct {
					Restored bool
					Flags    [3]int
				}
				if err := json.Unmarshal(later, &state); err != nil {
					t.Fatal(err)
				}
				t.Logf("state after daemon cleanup: %s", later)
				if !state.Restored || state.Flags != result.BeforeFlags {
					t.Errorf("late terminal state: %+v", state)
				}
			}
			for _, write := range result.Writes {
				if write.Error != "" || write.FlagsError != "" || write.Written != len(write.Text) {
					t.Errorf("terminal delivery failed: %+v", write)
				}
			}
			snapshot, err := server.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, markerErr := os.Stat(marker)
			if mode == "no-controlling-terminal" {
				if result.Code == 0 || handled || !os.IsNotExist(markerErr) || len(snapshot.Sessions()) != 1 {
					t.Fatalf("missing controlling tty reached effects: %+v attached=%v marker=%v sessions=%d", result, handled, markerErr, len(snapshot.Sessions()))
				}
				return
			}
			wantCode := 0
			if cancelMode {
				wantCode = 130
			}
			if result.Code != wantCode || !handled || !result.Restored || result.BeforeFlags != result.AfterFlags || len(snapshot.Clients()) != 0 || len(snapshot.Sessions()) != 2 || markerErr != nil || (cancelMode && (!strings.Contains(result.Diagnostic, "handoff-loaded") || !strings.Contains(string(process.Output()), "workspace handoff-loaded"))) {
				t.Fatalf("terminal handoff: %+v attached=%v clients=%d sessions=%d marker=%v", result, handled, len(snapshot.Clients()), len(snapshot.Sessions()), markerErr)
			}
		})
	}
}

func TestHumanLoadProcess(t *testing.T) {
	mode := os.Getenv("GO_HANDOFF_MODE")
	if mode == "" {
		return
	}
	if mode == "no-controlling-terminal" {
		command := exec.Command(os.Args[0], "-test.run=^TestHumanLoadProcess$")
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "GO_HANDOFF_MODE=") {
				command.Env = append(command.Env, entry)
			}
		}
		command.Env = append(command.Env, "GO_HANDOFF_MODE=run")
		command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := command.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	var config handoffProcessConfig
	if err := json.Unmarshal([]byte(os.Getenv("GO_HANDOFF_CONFIG")), &config); err != nil {
		t.Fatal(err)
	}
	beforeFlags, err := handoffFlags()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for fd, flags := range beforeFlags {
			_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags)
		}
	}()
	before, err := term.GetState(0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore(0, before) }()
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	joined := make(chan struct{})
	var cancelAt time.Time
	go func() {
		defer close(joined)
		for {
			current, err := term.GetState(0)
			if err == nil && !reflect.DeepEqual(current, before) {
				_ = os.WriteFile(config.Raw, nil, 0o600)
			}
			if _, err := os.Stat(config.Cancel); err == nil {
				cancelAt = time.Now()
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	var diagnostic bytes.Buffer
	var terminalWrites handoffDiagnosticWriter
	code := cli.Run(ctx, config.Args, os.Stdin, os.Stdout, io.MultiWriter(&terminalWrites, &diagnostic))
	returnedAt := time.Now()
	cancel()
	<-joined
	after, err := term.GetState(0)
	if err != nil {
		t.Fatal(err)
	}
	afterFlags, flagErr := handoffFlags()
	if flagErr != nil {
		t.Fatal(flagErr)
	}
	var elapsed int64
	if !cancelAt.IsZero() {
		elapsed = returnedAt.Sub(cancelAt).Nanoseconds()
	}
	data, err := json.Marshal(handoffProcessResult{Code: code, Restored: reflect.DeepEqual(before, after), Diagnostic: diagnostic.String(), BeforeFlags: beforeFlags, AfterFlags: afterFlags, Writes: terminalWrites.writes, CancelToReturnNS: elapsed})
	if err != nil {
		t.Fatal(err)
	}
	// A visible result must already contain the complete JSON document.
	resultPath := config.Result + ".tmp"
	if err := os.WriteFile(resultPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(resultPath, config.Result); err != nil {
		t.Fatal(err)
	}
	if config.Observe != "" {
		observeCtx, stopObserve := context.WithTimeout(t.Context(), hangguard.Wait)
		defer stopObserve()
		handoffWait(observeCtx, t, func() bool { _, err := os.Stat(config.Observe); return err == nil })
		state, err := term.GetState(0)
		if err != nil {
			t.Fatal(err)
		}
		flags, err := handoffFlags()
		if err != nil {
			t.Fatal(err)
		}
		later, err := json.Marshal(map[string]any{"restored": reflect.DeepEqual(before, state), "flags": flags})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config.Later, later, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func handoffServer(t *testing.T) (context.Context, tmux.Server, tmux.Pane) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	t.Cleanup(cancel)
	server := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &tmux.NewSessionRequest{Name: "original"},
	})
	snapshot, err := server.Snapshot(ctx)
	if err != nil || len(snapshot.Panes()) != 1 {
		t.Fatalf("initial snapshot: %v %v", snapshot.Panes(), err)
	}
	return ctx, server, snapshot.Panes()[0]
}

func handoffClient(ctx context.Context, t *testing.T, server tmux.Server, repeat bool) tmux.Client {
	t.Helper()
	before, err := server.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	environment := []string{}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key != "TMUX" && key != "TMUX_PANE" && key != "TERM" {
			environment = append(environment, entry)
		}
	}
	environment = append(environment, "TERM=xterm-256color")
	binary := server.Executable()
	args := []string{"-S", server.SocketPath(), "attach-session", "-t", "original"}
	if repeat {
		args = append([]string{"-c", `"$@"; exec "$@"`, "repeat-client", binary}, args...)
		binary = "/bin/sh"
	}
	process := tmuxtest.StartPTYProcess(ctx, t, binary, args, environment)
	var selected tmux.Client
	handoffWait(ctx, t, func() bool {
		select {
		case <-process.Done():
			t.Fatalf("fixture client exited: %v %q", process.Wait(ctx), process.Output())
		default:
		}
		clients, err := server.Clients(ctx)
		if err != nil || len(clients) != len(before)+1 {
			return false
		}
		for _, client := range clients {
			found := false
			for _, old := range before {
				found = found || old.Name() == client.Name()
			}
			if !found {
				selected = client
				return true
			}
		}
		return false
	})
	return selected
}

func handoffInput(t *testing.T, pane tmux.Pane) *os.File {
	t.Helper()
	tty, ok := pane.TTY()
	if !ok {
		t.Fatal("fixture pane has no tty")
	}
	input, err := os.OpenFile(tty, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close() })
	return input
}

func handoffDocument(t *testing.T, script string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"session_name": "handoff-loaded", "before_script": script,
		"windows": []any{map[string]any{"panes": []any{nil}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return write(t, t.TempDir(), "workspace.json", string(data))
}

func TestHumanLoadPreflight(t *testing.T) {
	for _, mode := range []string{"endpoint", "stale-pid", "wrong-terminal", "no-client", "ambiguous", "detached", "append", "choice-detached", "choice-append", "choice-append-comma-socket"} {
		t.Run(mode, func(t *testing.T) {
			ctx, server, pane := handoffServer(t)
			if mode == "choice-detached" || mode == "choice-append" || mode == "choice-append-comma-socket" {
				// Replace the pane's interactive shell with a command that
				// never reads its own stdin, so the keystroke below has
				// exactly one reader: the load process waiting on the
				// prompt. respawn-pane allocates a new tty, so the pane is
				// refreshed before anything opens it.
				if result, err := server.Cmd(ctx, "respawn-pane", "-k", "-t", pane.ID().String(), "sleep", "300"); err != nil || result.ExitCode != 0 {
					t.Fatalf("silence pane shell: %+v %v", result, err)
				}
				var err error
				pane, err = pane.Refresh(ctx)
				if err != nil {
					t.Fatal(err)
				}
			}
			input := handoffInput(t, pane)
			t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
			t.Setenv("TMUX_PANE", pane.ID().String())
			// Naming no socket leaves the first answer to tmux, which reads TMUX up
			// to its first comma. Choosing to append at the prompt has to build the
			// server again from the whole TMUX, or a socket path holding a comma
			// names another server and the append is refused.
			namesSocket := mode != "choice-append-comma-socket"
			if !namesSocket {
				alias := filepath.Join(t.TempDir(), "with,comma")
				if err := os.Symlink(server.SocketPath(), alias); err != nil {
					t.Fatal(err)
				}
				t.Setenv("TMUX", alias+","+daemonPID(t, server)+",0")
			}
			if mode != "no-client" {
				handoffClient(ctx, t, server, false)
			}
			selected := server
			flags := []string{"-y"}
			var reader io.Reader = input
			control := false
			answer := ""
			switch mode {
			case "endpoint":
				_, selected, _ = handoffServer(t)
			case "stale-pid":
				t.Setenv("TMUX", server.SocketPath()+",1,0")
			case "wrong-terminal":
				_, _, other := handoffServer(t)
				reader = handoffInput(t, other)
			case "ambiguous":
				handoffClient(ctx, t, server, false)
			case "detached", "append":
				control = true
				reader = strings.NewReader("n\n")
				flags = []string{"-d"}
				if mode == "append" {
					flags = []string{"-d", "--append"}
				}
			case "choice-detached", "choice-append", "choice-append-comma-socket":
				control = true
				flags = nil
				answer = "n"
				if mode != "choice-detached" {
					answer = "a"
				}
			}
			marker := filepath.Join(t.TempDir(), "script")
			script := write(t, t.TempDir(), "before.sh", "printf ran > '"+marker+"'\n")
			path := handoffDocument(t, "/bin/sh "+script)
			args := []string{"load", path, "--no-progress"}
			if namesSocket {
				args = append(args, "-S", selected.SocketPath())
			}
			args = append(args, flags...)
			var out, diagnostic bytes.Buffer
			var code int
			if answer != "" {
				done := make(chan int, 1)
				go func() {
					done <- cli.Run(ctx, args, reader, &out, &diagnostic)
				}()
				if result, err := server.Cmd(ctx, "send-keys", "-t", pane.ID().String(), answer, "Enter"); err != nil || result.ExitCode != 0 {
					t.Fatalf("answer prompt: %+v %v", result, err)
				}
				select {
				case code = <-done:
				case <-ctx.Done():
					t.Fatal("load did not return after the prompt was answered")
				}
			} else {
				code = cli.Run(ctx, args, reader, &out, &diagnostic)
			}
			snapshot, err := selected.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, markerErr := os.Stat(marker)
			if control {
				if code != 0 || markerErr != nil || len(snapshot.Windows()) != 2 {
					t.Fatalf("mode precedence: code=%d marker=%v windows=%d stderr=%q", code, markerErr, len(snapshot.Windows()), diagnostic.String())
				}
			} else if code == 0 || !os.IsNotExist(markerErr) || len(snapshot.Sessions()) != 1 {
				t.Fatalf("invalid handoff reached effects: code=%d marker=%v sessions=%d stdout=%q stderr=%q", code, markerErr, len(snapshot.Sessions()), out.String(), diagnostic.String())
			}
		})
	}
}

// TestRunShellLoadSwitchesWithoutAPane: a run-shell key binding sets TMUX
// but not TMUX_PANE and has no controlling terminal (`bind-key W run-shell
// "tmux-workspace load -y w.yaml"`). An attached load must still switch
// tmux's most recently active client instead of refusing for lack of a
// terminal, which switch-client needs none of.
func TestRunShellLoadSwitchesWithoutAPane(t *testing.T) {
	ctx, server, _ := handoffServer(t)
	client := handoffClient(ctx, t, server, false)
	t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
	t.Setenv("TMUX_PANE", "")
	path := write(t, t.TempDir(), "runshell.yaml", "session_name: runshell\nwindows:\n- panes: [blank]\n")
	code, out, diagnostic := run(t, "load", path, "-y", "-S", server.SocketPath())
	if code != 0 || diagnostic != "" {
		t.Fatalf("run-shell load: %d %q %q", code, out, diagnostic)
	}
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live, err := snapshot.ClientByName(client.Name())
	if err != nil {
		t.Fatal(err)
	}
	attached, ok := live.AttachedSession()
	name, _ := attached.Name()
	if !ok || name != "runshell" {
		t.Fatalf("client did not switch to the loaded session: ok=%v name=%q", ok, name)
	}
}

func TestHumanLoadRetainsClientGeneration(t *testing.T) {
	ctx, server, pane := handoffServer(t)
	selected := handoffClient(ctx, t, server, true)
	pid, _ := selected.Formats().ClientPID()
	input := handoffInput(t, pane)
	t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
	t.Setenv("TMUX_PANE", pane.ID().String())
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	script := write(t, dir, "before.sh", "printf ready > '"+started+"'\nwhile [ ! -f '"+release+"' ]; do sleep .01; done\n")
	path := handoffDocument(t, "/bin/sh "+script)
	var out, diagnostic bytes.Buffer
	done := make(chan int, 1)
	runCtx, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	defer func() { cancel(); <-joined }()
	go func() {
		defer close(joined)
		done <- cli.Run(runCtx, []string{"load", path, "-y", "--no-progress", "-S", server.SocketPath()}, input, &out, &diagnostic)
	}()
	handoffWait(ctx, t, func() bool { _, err := os.Stat(started); return err == nil })
	result, err := server.Cmd(ctx, "detach-client", "-t", selected.Name().String())
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("detach original: %+v %v", result, err)
	}
	handoffWait(ctx, t, func() bool {
		live, err := server.Client(ctx, selected.Name())
		currentPID, ok := live.Formats().ClientPID()
		return err == nil && ok && currentPID != pid
	})
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var code int
	select {
	case code = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live, err := snapshot.ClientByName(selected.Name())
	if err != nil {
		t.Fatal(err)
	}
	attached, ok := live.AttachedSession()
	name, _ := attached.Name()
	if code == 0 || !ok || name != "original" || len(snapshot.Sessions()) != 2 || !strings.Contains(diagnostic.String(), "handoff-loaded") {
		t.Fatalf("replaced client handoff: code=%d attached=%q sessions=%d stdout=%q stderr=%q", code, name, len(snapshot.Sessions()), out.String(), diagnostic.String())
	}
}

type handoffFlushFailure struct{ bytes.Buffer }

func (*handoffFlushFailure) Flush() error { return errors.New("handoff flush rejected") }

func TestHumanLoadFlushBeforeHandoff(t *testing.T) {
	for _, prompt := range []bool{false, true} {
		t.Run(fmt.Sprint("prompt-", prompt), func(t *testing.T) {
			ctx, server, pane := handoffServer(t)
			selected := handoffClient(ctx, t, server, false)
			t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
			t.Setenv("TMUX_PANE", pane.ID().String())
			path := handoffDocument(t, "/bin/true")
			var rejected handoffFlushFailure
			var other bytes.Buffer
			var out, diagnostic io.Writer = &rejected, &other
			var input io.Reader = handoffInput(t, pane)
			args := []string{"load", path, "--no-progress", "-S", server.SocketPath()}
			if prompt {
				// The prompt's own flush fails before it ever reads an
				// answer, so a real terminal is enough: the fixture only
				// needs the prompt to fire, never to be answered.
				out, diagnostic = &other, &rejected
			} else {
				args = append(args, "-y")
			}
			code := cli.Run(ctx, args, input, out, diagnostic)
			snapshot, err := server.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			live, err := snapshot.ClientByName(selected.Name())
			if err != nil {
				t.Fatal(err)
			}
			attached, ok := live.AttachedSession()
			name, _ := attached.Name()
			wantSessions := 2
			if prompt {
				wantSessions = 1
			}
			if code == 0 || !ok || name != "original" || len(snapshot.Sessions()) != wantSessions || !strings.Contains(rejected.String()+other.String(), "handoff flush rejected") {
				t.Fatalf("flush boundary: code=%d attached=%q sessions=%d output=%q %q", code, name, len(snapshot.Sessions()), rejected.String(), other.String())
			}
		})
	}
}

func TestHumanLoadClientProjection(t *testing.T) {
	removed, err := tmux.ParseVersion("3.8")
	if err != nil {
		t.Fatal(err)
	}
	for _, requestIndependent := range []bool{false, true} {
		name := "ordinary"
		if requestIndependent {
			name = "independent-pane"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			server := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
				FixedShell:     true,
				InitialSession: &tmux.NewSessionRequest{Name: "original"},
			})
			before, err := server.Snapshot(ctx)
			if err != nil || len(before.Panes()) != 1 {
				t.Fatalf("initial snapshot: %v %v", before.Panes(), err)
			}
			// tmux 3.8 ignores the removed active-pane client flag.
			independent := requestIndependent && !before.Version().AtLeast(removed)
			first := before.Panes()[0]
			result, err := server.Cmd(ctx, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", first.ID().String())
			if err != nil || result.ExitCode != 0 || len(result.Stdout) != 1 {
				t.Fatalf("split fixture: %+v %v", result, err)
			}
			second, err := server.Pane(ctx, tmux.PaneID(result.Stdout[0]))
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-S", server.SocketPath(), "-f", server.ConfigFile(), "attach-session", "-t", "original"}
			if requestIndependent {
				args = append(args, "-f", "active-pane")
			}
			environment := []string{}
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				if key != "TMUX" && key != "TMUX_PANE" && key != "TERM" {
					environment = append(environment, entry)
				}
			}
			environment = append(environment, "TERM=xterm-256color")
			client := tmuxtest.StartPTYProcess(ctx, t, server.Executable(), args, environment)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("terminal transcript: %q", client.Output())
				}
			})
			handoffWait(ctx, t, func() bool {
				select {
				case <-client.Done():
					t.Fatalf("client exited before registration: %v; %q", client.Wait(ctx), client.Output())
				default:
				}
				clients, err := server.Clients(ctx)
				return err == nil && len(clients) == 1
			})
			dir := t.TempDir()
			focusPath := filepath.Join(dir, "focus")
			input := "\x02oprintf '%s' \"$TMUX_PANE\" > '" + focusPath + "'\n"
			if _, err := client.Write(ctx, []byte(input)); err != nil {
				t.Fatal(err)
			}
			handoffWait(ctx, t, func() bool {
				data, err := os.ReadFile(focusPath)
				return err == nil && string(data) == second.ID().String()
			})
			snapshot, err := server.Snapshot(ctx)
			if err != nil || len(snapshot.Clients()) != 1 {
				t.Fatalf("attached snapshot: %v %v", snapshot.Clients(), err)
			}
			selected := snapshot.Clients()[0]
			flags, hasFlags := selected.Formats().ClientFlags()
			if !hasFlags || slices.Contains(strings.Split(flags, ","), "active-pane") != independent {
				t.Fatalf("client flags = %q, want independent focus %v", flags, independent)
			}
			projected, ok := selected.Formats().PaneID()
			wantProjection := second.ID()
			if independent {
				wantProjection = first.ID()
			}
			if !ok || projected != wantProjection {
				t.Fatalf("client projection = %s, actual input pane = %s, want projection %s", projected, second.ID(), wantProjection)
			}
			t.Logf("input pane=%s list-clients pane=%s independent=%v", second.ID(), projected, independent)
			invoking := second
			if independent {
				invoking = first
			}
			tty, ok := invoking.TTY()
			if !ok {
				t.Fatal("fixture pane has no tty")
			}
			inputTTY, err := os.OpenFile(tty, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = inputTTY.Close() }()
			t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
			t.Setenv("TMUX_PANE", invoking.ID().String())
			marker := filepath.Join(dir, "script-ran")
			script := write(t, dir, "before.sh", "#!/bin/sh\nprintf ran > '"+marker+"'\n")
			document, err := json.Marshal(map[string]any{
				"session_name": "handoff-loaded", "before_script": "/bin/sh " + script,
				"windows": []any{map[string]any{"panes": []any{nil}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			path := write(t, dir, "workspace.json", string(document))
			var out, diagnostic bytes.Buffer
			code := cli.Run(ctx, []string{"load", path, "-y", "--no-progress", "-S", server.SocketPath()}, inputTTY, &out, &diagnostic)
			after, err := server.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, markerErr := os.Stat(marker)
			if independent {
				if code == 0 || !strings.Contains(diagnostic.String(), "active-pane") || !strings.Contains(diagnostic.String(), "-d") || !os.IsNotExist(markerErr) || len(after.Sessions()) != 1 {
					t.Fatalf("independent focus was not refused before effects: code=%d sessions=%d marker=%v stdout=%q stderr=%q", code, len(after.Sessions()), markerErr, out.String(), diagnostic.String())
				}
				return
			}
			if code != 0 || markerErr != nil || len(after.Sessions()) != 2 {
				t.Fatalf("ordinary handoff: code=%d sessions=%d marker=%v stdout=%q stderr=%q", code, len(after.Sessions()), markerErr, out.String(), diagnostic.String())
			}
			live, err := after.ClientByName(selected.Name())
			if err != nil {
				t.Fatal(err)
			}
			attached, ok := live.AttachedSession()
			attachedName, _ := attached.Name()
			if !ok || attachedName != "handoff-loaded" {
				t.Fatalf("selected client attached to %q, want handoff-loaded", attachedName)
			}
		})
	}
}

func handoffWait(ctx context.Context, t *testing.T, ready func() bool) {
	t.Helper()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestHumanInsideTmuxChoice answers the new-session choice by keystroke in a
// real pane: the prompt only fires for a terminal, so a piped answer no
// longer reaches it.
func TestHumanInsideTmuxChoice(t *testing.T) {
	for _, choice := range []string{"n", "a"} {
		t.Run(choice, func(t *testing.T) {
			server := tmuxtest.NewServerWithOptions(t.Context(), t, tmuxtest.ServerOptions{FixedShell: true})
			// A command that never reads its own stdin leaves this test's
			// separately opened tty fd as the only reader: a live interactive
			// shell would otherwise win the race for the keystroke below.
			if _, err := server.NewSession(t.Context(), tmux.NewSessionRequest{Name: "original", Command: "sleep 300"}); err != nil {
				t.Fatal(err)
			}
			snapshot, err := server.Snapshot(t.Context())
			if err != nil || len(snapshot.Panes()) != 1 {
				t.Fatalf("initial snapshot: %v %v", snapshot.Panes(), err)
			}
			pane := snapshot.Panes()[0]
			t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
			t.Setenv("TMUX_PANE", pane.ID().String())
			input := handoffInput(t, pane)
			path := write(t, t.TempDir(), "choice.yaml", "session_name: choice\nwindows:\n- panes: [blank]\n")
			var out, diagnostic bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			done := make(chan int, 1)
			go func() {
				done <- cli.Run(ctx, []string{"load", "-S", server.SocketPath(), path}, input, &out, &diagnostic)
			}()
			if result, err := server.Cmd(ctx, "send-keys", "-t", pane.ID().String(), choice, "Enter"); err != nil || result.ExitCode != 0 {
				t.Fatalf("answer prompt: %+v %v", result, err)
			}
			var code int
			select {
			case code = <-done:
			case <-ctx.Done():
				t.Fatal("load did not return after the prompt was answered")
			}
			if code != 0 || !strings.Contains(diagnostic.String(), "append") {
				t.Fatalf("interactive choice: %d %q %q", code, out.String(), diagnostic.String())
			}
			snapshot, err = server.Snapshot(t.Context())
			want := 2
			if choice == "a" {
				want = 1
			}
			if err != nil || len(snapshot.Sessions()) != want || len(snapshot.Windows()) != 2 {
				t.Fatalf("choice effects: %v sessions=%d windows=%d", err, len(snapshot.Sessions()), len(snapshot.Windows()))
			}
		})
	}
}

// TestHumanExistingSessionPromptAsksOnce answers the existing-session
// question by keystroke and checks that it is the only question asked: an
// invalid answer is rejected as such rather than accepted as if it were the
// new-session choice, and "n" leaves the session count unchanged.
func TestHumanExistingSessionPromptAsksOnce(t *testing.T) {
	for _, test := range []struct {
		answer string
		code   int
	}{{"y", 0}, {"n", 0}, {"a", 2}} {
		t.Run(test.answer, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			server := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{FixedShell: true})
			// A command that never reads its own stdin leaves this test's
			// separately opened tty fd as the only reader: a live interactive
			// shell would otherwise win the race for the keystroke below.
			// handoffClient requires a session named "original" to attach to.
			if _, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "original", Command: "sleep 300"}); err != nil {
				t.Fatal(err)
			}
			if _, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "choice"}); err != nil {
				t.Fatal(err)
			}
			handoffClient(ctx, t, server, false)
			before, err := server.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var pane tmux.Pane
			for _, p := range before.Panes() {
				session, _ := p.Session()
				if name, _ := session.Name(); name == "original" {
					pane = p
				}
			}
			if pane.ID() == "" {
				t.Fatal("missing original pane")
			}
			t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
			t.Setenv("TMUX_PANE", pane.ID().String())
			input := handoffInput(t, pane)
			path := write(t, t.TempDir(), "choice.yaml", "session_name: choice\nwindows:\n- panes: [blank]\n")
			var out, diagnostic bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- cli.Run(ctx, []string{"load", "-S", server.SocketPath(), path}, input, &out, &diagnostic)
			}()
			if result, err := server.Cmd(ctx, "send-keys", "-t", pane.ID().String(), test.answer, "Enter"); err != nil || result.ExitCode != 0 {
				t.Fatalf("answer prompt: %+v %v", result, err)
			}
			var code int
			select {
			case code = <-done:
			case <-ctx.Done():
				t.Fatal("load did not return after the prompt was answered")
			}
			if code != test.code {
				t.Fatalf("existing-session prompt %q: code=%d want=%d out=%q err=%q", test.answer, code, test.code, out.String(), diagnostic.String())
			}
			if strings.Contains(diagnostic.String(), "switch (y), load detached") {
				t.Fatalf("new-session question asked for a session that exists: %q", diagnostic.String())
			}
			after, err := server.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(after.Sessions()) != len(before.Sessions()) {
				t.Fatalf("existing-session prompt %q created or removed a session: before=%d after=%d", test.answer, len(before.Sessions()), len(after.Sessions()))
			}
		})
	}
}

// TestHumanLoadSwitchesTheSessionsOtherClientWhenThePaneHasNone: the client
// requirement is read against the invoking pane's session, not the pane
// itself. switch-client needs a client to move, not a witness to the exact
// pane a script or send-keys targeted while the user looks at another
// window of the same session -- that is a fallback target, not a refusal.
func TestHumanLoadSwitchesTheSessionsOtherClientWhenThePaneHasNone(t *testing.T) {
	ctx, server, pane := handoffServer(t)
	if result, err := server.Cmd(ctx, "new-window", "-t", "original"); err != nil || result.ExitCode != 0 {
		t.Fatalf("open a second window: %+v %v", result, err)
	}
	// attach-session lands on the session's current window, which new-window
	// just made the second one -- so this client's active pane differs from
	// the pane the load below targets.
	client := handoffClient(ctx, t, server, false)
	input := handoffInput(t, pane)
	t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
	t.Setenv("TMUX_PANE", pane.ID().String())
	path := write(t, t.TempDir(), "fallback.yaml", "session_name: fallback-target\nwindows:\n- panes: [blank]\n")
	var out, diagnostic bytes.Buffer
	args := []string{"load", path, "-y", "--no-progress", "-S", server.SocketPath()}
	code := cli.Run(ctx, args, input, &out, &diagnostic)
	if code != 0 || diagnostic.String() != "" {
		t.Fatalf("load from a background pane: %d %q %q", code, out.String(), diagnostic.String())
	}
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live, err := snapshot.ClientByName(client.Name())
	if err != nil {
		t.Fatal(err)
	}
	attached, ok := live.AttachedSession()
	name, _ := attached.Name()
	if !ok || name != "fallback-target" {
		t.Fatalf("the session's other client did not switch: ok=%v name=%q", ok, name)
	}
}

// TestDeclinedAttachStillBuildsAnEarlierInput: "<name> is already running.
// Attach?" is asked about the load's last input only, so a decline must
// leave every earlier input alone -- a control-flow return out of the whole
// load, rather than a disposition scoped to that one input, would silently
// skip building "first" too. "second" mismatches the document so a mistaken
// comparison would report session_mismatch.
func TestDeclinedAttachStillBuildsAnEarlierInput(t *testing.T) {
	ctx, server, pane := handoffServer(t)
	if _, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "second"}); err != nil {
		t.Fatal(err)
	}
	// Replace the pane's interactive shell with a command that never reads
	// its own stdin, so the keystroke below has exactly one reader: the load
	// process waiting on the prompt. respawn-pane allocates a new tty, so
	// the pane is refreshed before anything opens it.
	if result, err := server.Cmd(ctx, "respawn-pane", "-k", "-t", pane.ID().String(), "sleep", "300"); err != nil || result.ExitCode != 0 {
		t.Fatalf("silence pane shell: %+v %v", result, err)
	}
	var err error
	pane, err = pane.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	handoffClient(ctx, t, server, false)
	input := handoffInput(t, pane)
	t.Setenv("TMUX", server.SocketPath()+","+daemonPID(t, server)+",0")
	t.Setenv("TMUX_PANE", pane.ID().String())
	dir := t.TempDir()
	first := write(t, dir, "first.yaml", "session_name: first\nwindows:\n- panes: [blank]\n")
	second := write(t, dir, "second.yaml", "session_name: second\nwindows:\n- window_name: extra\n  panes: [blank]\n")
	var out, diagnostic bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- cli.Run(ctx, []string{"load", first, second, "-S", server.SocketPath()}, input, &out, &diagnostic)
	}()
	if result, err := server.Cmd(ctx, "send-keys", "-t", pane.ID().String(), "n", "Enter"); err != nil || result.ExitCode != 0 {
		t.Fatalf("decline the prompt: %+v %v", result, err)
	}
	var code int
	select {
	case code = <-done:
	case <-ctx.Done():
		t.Fatal("load did not return after the prompt was answered")
	}
	if code != 0 || strings.Contains(diagnostic.String(), "session_mismatch") {
		t.Fatalf("declined attach = %d %q, want 0 and no session_mismatch", code, diagnostic.String())
	}
	if !strings.Contains(out.String(), "Loaded first") || !strings.Contains(out.String(), "Not attached to second.") {
		t.Fatalf("declined attach transcript = %q, want first loaded and second named as not attached", out.String())
	}
	exists, err := server.HasSession(ctx, tmux.HasSessionRequest{Target: "first"})
	if err != nil || !exists {
		t.Fatalf("first was not built: exists=%v err=%v out=%q", exists, err, out.String())
	}
	windows, err := server.Cmd(ctx, "list-windows", "-t", "second", "-F", "#{window_name}")
	if err != nil || strings.Contains(string(windows.RawStdout), "extra") {
		t.Fatalf("second was touched despite being declined: %+v %v", windows, err)
	}
}
