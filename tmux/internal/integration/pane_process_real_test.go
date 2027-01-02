//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestPaneRespawnPasteAndPipeAgainstRealTmux(t *testing.T) {
	baseServer := tmuxtest.NewServer(context.Background(), t)
	warnings := make([]tmux.Warning, 0, 1)
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath:         baseServer.SocketPath(),
		ConfigFile:         baseServer.ConfigFile(),
		ProcessEnvironment: baseServer.ProcessEnvironment(),
		Unsupported:        tmux.DegradeUnsupported,
		WarningHandler: func(warning tmux.Warning) {
			warnings = append(warnings, warning)
		},
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, beta, _, betaWindow := newLinkedProcessWindow(ctx, t, server, "pane-process")
	if err := beta.SetEnvironment(ctx, "RESPAWN_CONTEXT", "beta", tmux.SetEnvironmentOptions{}); err != nil {
		t.Fatalf("SetEnvironment() error = %v", err)
	}
	pane := relatedPanes(t, betaWindow)[0]
	workDirectory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	respawnOutput := filepath.Join(workDirectory, "pane-respawn-context")
	respawnCommand := "printf '%s|%s' \"$RESPAWN_CONTEXT\" \"$REQUEST_VALUE\" > " +
		strconv.Quote(respawnOutput) + "; sleep 30"
	respawned, err := pane.Respawn(ctx, tmux.RespawnRequest{
		Command:     &respawnCommand,
		Environment: map[string]string{"REQUEST_VALUE": "request"},
		Kill:        true,
	})
	if err != nil {
		t.Fatalf("Respawn() error = %v", err)
	}
	if respawned.ID() != pane.ID() {
		t.Fatalf("Respawn() PaneID = %s, want stable %s", respawned.ID(), pane.ID())
	}
	if got := waitForProcessFile(ctx, t, respawnOutput); got != "beta|request" {
		t.Fatalf("pane respawn context = %q, want beta|request", got)
	}

	betaWindow = processWindowView(ctx, t, server, beta.ID(), betaWindow.ID())
	pane = relatedPanes(t, betaWindow)[0]
	readyPath := filepath.Join(workDirectory, "paste-ready")
	pasteOutput := filepath.Join(workDirectory, "paste-byte")
	readerCommand := "printf ready > " + strconv.Quote(readyPath) +
		"; stty raw; od -An -tx1 -N1 > " + strconv.Quote(pasteOutput) + "; sleep 30"
	if _, err := pane.Respawn(ctx, tmux.RespawnRequest{
		Command: &readerCommand,
		Kill:    true,
	}); err != nil {
		t.Fatalf("Respawn(reader) error = %v", err)
	}
	if got := waitForProcessFile(ctx, t, readyPath); got != "ready" {
		t.Fatalf("reader ready marker = %q", got)
	}
	nulPath := filepath.Join(workDirectory, "nul-buffer")
	if err := os.WriteFile(nulPath, []byte{0}, 0o600); err != nil {
		t.Fatal(err)
	}
	bufferName := "raw-nul"
	if err := server.LoadBuffer(ctx, tmux.LoadBufferRequest{
		Path: nulPath,
		Name: &bufferName,
	}); err != nil {
		t.Fatalf("LoadBuffer() error = %v", err)
	}
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	version37, err := tmux.ParseVersion("3.7")
	if err != nil {
		t.Fatal(err)
	}

	// NoVis needs tmux 3.7. This server omits what it cannot carry, so below
	// the floor the paste runs without the flag and says so.
	warnings = nil
	if err := pane.PasteBuffer(ctx, tmux.PasteBufferRequest{
		BufferName:  &bufferName,
		DeleteAfter: true,
		NoVis:       true,
	}); err != nil {
		t.Fatalf("PasteBuffer() error = %v", err)
	}
	wantWarning := !version.AtLeast(version37)
	if (len(warnings) == 1) != wantWarning {
		t.Fatalf("PasteBuffer() warnings = %#v, want warning %t on %s", warnings, wantWarning, version)
	}
	if wantWarning && (warnings[0].Kind != tmux.WarningUnsupportedFeature ||
		warnings[0].Subcommand != "paste-buffer" || warnings[0].Feature != "no_vis") {
		t.Fatalf("PasteBuffer() warning = %#v", warnings[0])
	}
	if got := strings.TrimSpace(waitForProcessFile(ctx, t, pasteOutput)); got != "00" {
		t.Fatalf("raw pasted byte = %q, want 00", got)
	}
	if _, err := server.ShowBuffer(ctx, &bufferName); !errors.Is(err, tmux.ErrCommand) {
		t.Fatalf("ShowBuffer(deleted) error = %v, want ErrCommand", err)
	}

	betaWindow = processWindowView(ctx, t, server, beta.ID(), betaWindow.ID())
	pane = relatedPanes(t, betaWindow)[0]
	pipeOutput := filepath.Join(workDirectory, "pipe-context")
	pipeCommand := "echo \"#{session_name}\" > " + strconv.Quote(pipeOutput) + "; sleep 30"
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: &pipeCommand}); err != nil {
		t.Fatalf("Pipe() error = %v", err)
	}
	if got := strings.TrimSpace(waitForProcessFile(ctx, t, pipeOutput)); got != "pane-process-beta" {
		t.Fatalf("pipe format context = %q, want pane-process-beta", got)
	}
	waitForPanePipeState(ctx, t, server, pane, "1")
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{
		Command: &pipeCommand,
		Toggle:  true,
	}); err != nil {
		t.Fatalf("Pipe(toggle) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "0")

	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: &pipeCommand}); err != nil {
		t.Fatalf("Pipe(reopen) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "1")
	emptyCommand := ""
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: &emptyCommand}); err != nil {
		t.Fatalf("Pipe(empty) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "0")

	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: &pipeCommand}); err != nil {
		t.Fatalf("Pipe(second reopen) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "1")
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{}); err != nil {
		t.Fatalf("Pipe(nil) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "0")

	failingCommand := "exit 42"
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: &failingCommand}); err != nil {
		t.Fatalf("Pipe(failing child) error = %v, want installation success", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "1")
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{}); err != nil {
		t.Fatalf("Pipe(clean up failed child) error = %v", err)
	}
	waitForPanePipeState(ctx, t, server, pane, "0")
}

func waitForPanePipeState(
	ctx context.Context,
	t *testing.T,
	server tmux.Server,
	pane tmux.Pane,
	want string,
) {
	t.Helper()
	target := pane.SessionID().String() + ":" + pane.WindowID().String() + "." + pane.ID().String()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		result, err := server.Cmd(ctx, "display-message", "-p", "-t", target, "#{pane_pipe}")
		if err == nil && result.ExitCode == 0 && len(result.Stderr) == 0 &&
			len(result.Stdout) == 1 && result.Stdout[0] == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("pane_pipe did not become %s before deadline: %v", want, ctx.Err())
		case <-ticker.C:
		}
	}
}

// TestPipeTreatsLeadingDashCommandAsPositionalAgainstRealTmux proves the
// pipe-pane "--" guard against a live tmux: without it, tmux's own parser
// reads a Command beginning with "-" as pipe-pane's own flags and refuses it
// before opening a pipe, which is what the raw control below reproduces.
// pipe-pane exposes no readback of the exact command text, so this checks
// that the guarded call actually opens a pipe (#{pane_pipe} becomes "1")
// rather than being refused at the same parse step.
func TestPipeTreatsLeadingDashCommandAsPositionalAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	panes, err := session.SearchPanes(ctx, nil)
	if err != nil || len(panes) != 1 {
		t.Fatalf("SearchPanes() = (%#v, %v), want one pane", panes, err)
	}
	pane := panes[0]
	target := pane.SessionID().String() + ":" + pane.WindowID().String() + "." + pane.ID().String()

	const command = "-not-a-flag ; cat"
	raw, err := server.Cmd(ctx, "pipe-pane", "-t", target, command)
	if err != nil || raw.ExitCode == 0 {
		t.Fatalf("unguarded pipe-pane = (%#v, %v), want a parse failure", raw, err)
	}
	waitForPanePipeState(ctx, t, server, pane, "0")

	if err := pane.Pipe(ctx, tmux.PipePaneRequest{Command: new(command)}); err != nil {
		t.Fatalf("Pipe() error = %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = pane.Pipe(stopCtx, tmux.PipePaneRequest{})
	})
	waitForPanePipeState(ctx, t, server, pane, "1")
}

//libtmux:real-tmux
func TestManagedProgramPreservesArguments(t *testing.T) {
	ctx := t.Context()
	base := tmuxtest.NewServer(ctx, t)
	var creations, launches atomic.Int32
	var badTrace atomic.Bool
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(), ProcessEnvironment: base.ProcessEnvironment(),
		CommandObserver: func(trace tmux.CommandTrace) {
			if trace.Subcommand == "new-window" {
				creations.Add(1)
			}
			if trace.Subcommand == "respawn-pane" {
				launches.Add(1)
				if trace.ExitCode != 0 || trace.Err != nil {
					badTrace.Store(true)
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	session := sessions[0]
	owned, err := server.Capability(ctx, "program-owned")
	if err != nil {
		t.Fatal(err)
	}
	// program-argv lists the two APIs program-owned gates, so it reads
	// supported only where they take an argv.
	capability, err := server.Capability(ctx, "program-argv")
	if err != nil || capability.Since.String() != "3.8" || capability.Supported != owned.Supported {
		t.Fatalf("program-argv = %#v, %v; program-owned supported = %t", capability, err, owned.Supported)
	}
	before := serverPaneIDs(ctx, t, server)
	for _, invalid := range []struct {
		executable string
		arguments  []string
	}{{"", nil}, {"sh", []string{"nul\x00argument"}}} {
		if _, err := session.StartProgram(ctx, invalid.executable, invalid.arguments, tmux.RunOptions{}); err == nil {
			t.Fatal("StartProgram accepted invalid argv")
		}
	}
	if !owned.Supported {
		_, err := session.StartProgram(ctx, "cat", nil, tmux.RunOptions{})
		if refused, ok := errors.AsType[*tmux.VersionTooLowError](err); !ok || refused.Feature != "program-owned" {
			t.Fatalf("StartProgram below the program-owned release = %v, want a refusal that names program-owned", err)
		}
		_, err = session.RunProgram(ctx, "cat", nil, tmux.RunOptions{})
		if refused, ok := errors.AsType[*tmux.VersionTooLowError](err); !ok || refused.Feature != "program-owned" {
			t.Fatalf("RunProgram below the program-owned release = %v, want a refusal that names program-owned", err)
		}
		connFloor, parseErr := tmux.ParseVersion(tmux.MinimumConnectionVersion)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if owned.Current.AtLeast(connFloor) {
			connection, connErr := session.OpenControl(ctx, tmux.ConnectionOptions{Lanes: 1})
			if connErr != nil {
				t.Fatal(connErr)
			}
			defer func() { _ = connection.Close() }()
			_, err = connection.Session().StartProgram(ctx, "cat", nil, tmux.RunOptions{})
			if refused, ok := errors.AsType[*tmux.VersionTooLowError](err); !ok || refused.Feature != "program-owned" {
				t.Fatalf("Connection.StartProgram below the program-owned release = %v, want a refusal that names program-owned", err)
			}
		}
	}
	// A window made and then removed would leave the same panes.
	if after := serverPaneIDs(ctx, t, server); !slices.Equal(after, before) || creations.Load() != 0 {
		t.Fatalf("refused requests made %d windows; panes %v, want %v", creations.Load(), after, before)
	}
	if !owned.Supported {
		legacy, err := session.Run(ctx, "printf legacy", tmux.RunOptions{})
		if err != nil || !slices.Equal(legacy.Lines, []string{"legacy"}) {
			t.Fatalf("legacy Run at core floor = %#v, %v", legacy, err)
		}
		return
	}
	directory := t.TempDir()
	output := filepath.Join(directory, "argv")
	cwdOutput := filepath.Join(directory, "cwd")
	values := []string{"a b", "", "$HOME", "$(exit 99)", "-n", ";", "tail;", "\\;", "line\nbreak", "雪"}
	arguments := append([]string{"-c", `printf '%s\0' "$@" > "$ARGV_FILE"; pwd > "$CWD_FILE"; printf 'last-line'; IFS= read -r _; exit 7`, "argv"}, values...)
	result := runProgramOnceShown(ctx, t, session, "sh", arguments, tmux.RunOptions{
		StartDirectory: directory, Environment: map[string]string{"ARGV_FILE": output, "CWD_FILE": cwdOutput},
	}, "last-line")
	if result.Status != 7 || strings.Join(result.Lines, "\n") != "last-line" {
		t.Fatalf("result = %#v", result)
	}
	bytes, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Split(strings.TrimSuffix(string(bytes), "\x00"), "\x00"); !slices.Equal(got, values) {
		t.Fatalf("argv = %q, want %q", got, values)
	}
	cwd, err := os.ReadFile(cwdOutput)
	if err != nil || strings.TrimSpace(string(cwd)) != directory {
		t.Fatalf("program cwd = %q, %v; want %s", cwd, err, directory)
	}
	for _, executable := range []struct{ name, output string }{
		{"-literal;$HOME", "singleton"}, {"-literal;$HOME\n", "newline"},
	} {
		if err := os.WriteFile(filepath.Join(directory, executable.name), []byte("#!/bin/sh\nprintf "+executable.output+"\nIFS= read -r _\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{directory, ""} {
			singleton := runProgramOnceShown(ctx, t, session, executable.name, nil, tmux.RunOptions{
				StartDirectory: directory, Environment: map[string]string{"PATH": path},
			}, executable.output)
			if singleton.Status != 0 || !slices.Equal(singleton.Lines, []string{executable.output}) {
				t.Fatalf("singleton executable %q with PATH %q = %#v", executable.name, path, singleton)
			}
		}
	}
	reader := filepath.Join(directory, "echo-until-done")
	if err := os.WriteFile(reader, []byte("#!/bin/sh\nwhile IFS= read -r line; do\n\t[ \"$line\" = STOP ] && break\n\tprintf '%s\\n' \"$line\"\ndone\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	running, err := session.StartProgram(ctx, reader, nil, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := running.SendKeys(ctx, tmux.SendKeysRequest{Command: new("literal-input"), Literal: true}); err != nil {
		t.Fatal(err)
	}
	literal := "quote'\\$HOME;#{pane_id}雪;"
	if err := running.SendKeys(ctx, tmux.SendKeysRequest{Command: &literal, Literal: true}); err != nil {
		t.Fatal(err)
	}
	if err := running.SendKeySequence(ctx, tmux.SendKeySequenceRequest{Keys: []string{";"}, Literal: true}); err != nil {
		t.Fatal(err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := running.Writer(ctx).Write([]byte("writer-input\nSTOP\n")); err != nil {
		t.Fatal(err)
	}
	if err := running.SendKeys(ctx, tmux.SendKeysRequest{KeyName: true, Command: new("x")}); err == nil {
		t.Fatal("owned input accepted client key routing")
	}
	finished, err := running.Wait(ctx)
	if err != nil || finished.Status != 0 {
		t.Fatalf("singleton Wait() = %#v, %v", finished, err)
	}
	for _, line := range []string{"literal-input", literal, ";", "writer-input"} {
		if !slices.Contains(finished.Lines, line) {
			t.Fatalf("singleton output = %q; missing %q", finished.Lines, line)
		}
	}
	if got := launches.Load(); got != 6 || badTrace.Load() {
		t.Fatalf("program launch traces = %d, invalid outcome %v", got, badTrace.Load())
	}
}

// runProgramOnceShown starts a program that prints shown and then reads a
// line, sends that line once the screen holds shown, and waits for the exit.
// tmux can lose what a program writes right before it exits, so an output
// case keeps its program there until the output has arrived.
func runProgramOnceShown(
	ctx context.Context, t *testing.T, session tmux.Session,
	executable string, arguments []string, options tmux.RunOptions, shown string,
) tmux.RunResult {
	t.Helper()
	running, err := session.StartProgram(ctx, executable, arguments, options)
	if err != nil {
		t.Fatal(err)
	}
	if seen, err := running.Pane().WaitForText(ctx, tmux.WaitForTextRequest{Text: shown}); err != nil {
		t.Fatalf("screen %q never showed %q: %v", seen.Text, shown, err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := running.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func serverPaneIDs(ctx context.Context, t *testing.T, server tmux.Server) []tmux.PaneID {
	t.Helper()
	panes, err := server.Panes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]tmux.PaneID, 0, len(panes))
	for _, pane := range panes {
		ids = append(ids, pane.ID())
	}
	slices.Sort(ids)
	return ids
}

// outlivedEnds are programs that exit 7 while something they started holds the
// terminal and tmux has output left to read, so tmux records the status and
// neither calls the pane dead nor signals it. What they started outlives them in
// a process group of its own or by ignoring the hangup, and ends by itself or
// with the pane.
var outlivedEnds = []struct{ name, script string }{
	{"a writer, exit at once", `set -m; (ulimit -t 20; exec yes bg) & exit 7`},
	{"a writer, exit later", `set -m; (ulimit -t 20; exec yes bg) & sleep 0.3; exit 7`},
	{"silent, output unread", `trap "" HUP; sleep 20 & seq 5000; exit 7`},
}

//libtmux:real-tmux
func TestManagedProgramEndsWhileItsTerminalIsHeld(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	_, connection, err := server.NewSessionConnection(ctx,
		tmux.NewSessionRequest{Name: "held-bound"}, tmux.ConnectionOptions{Lanes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	for _, transport := range []struct {
		name    string
		session tmux.Session
	}{{"process", sessions[0]}, {"connection", connection.Session()}} {
		for _, program := range outlivedEnds {
			t.Run(transport.name+"/"+program.name, func(t *testing.T) {
				before := serverPaneIDs(ctx, t, server)
				running, err := transport.session.StartProgram(ctx, "sh", []string{"-c", program.script}, tmux.RunOptions{})
				if err != nil {
					t.Fatal(err)
				}
				// The terminal stays held for longer than this.
				waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				result, err := running.Wait(waitCtx)
				if err != nil || result.Status != 7 || result.Signal != nil {
					t.Errorf("Wait = status %d, signal %v, %v; want status 7", result.Status, result.Signal, err)
				}
				if after := serverPaneIDs(ctx, t, server); !slices.Equal(after, before) {
					t.Errorf("panes after Wait = %v, want %v", after, before)
				}
			})
		}
	}
}

//libtmux:real-tmux
func TestManagedProgramReportsItsEndAndRemovesOnlyItsPane(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	argvFile := filepath.Join(t.TempDir(), "argv")
	argv := []string{"a b", "", "$HOME", "tail;", ";", "line\nbreak", "雪", "a\xffb", "a\x1bb", "a\rb", "tab\there"}
	// Every program exits at once, the case a late first read could miss.
	programs := []struct {
		name       string
		executable string
		arguments  []string
		status     int
		signal     os.Signal
	}{
		{"exit status", "sh", []string{"-c", "exit 7"}, 7, nil},
		{"signal", "sh", []string{"-c", "kill -TERM $$"}, -1, syscall.SIGTERM},
		{"singleton", "true", nil, 0, nil},
		{"argv", "sh", append([]string{"-c", `printf '%s\0' "$@" > "$ARGV_FILE"; exit 9`, "argv"}, argv...), 9, nil},
	}
	// A session bound to a Connection starts and reads its programs through
	// control clients, so each case runs on both.
	for _, transport := range []string{"process", "connection"} {
		t.Run(transport, func(t *testing.T) {
			session := sessions[0]
			if transport == "connection" {
				_, connection, err := server.NewSessionConnection(ctx,
					tmux.NewSessionRequest{Name: "end-bound"}, tmux.ConnectionOptions{Lanes: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = connection.Close() }()
				session = connection.Session()
			}
			before := serverPaneIDs(ctx, t, server)
			sessionsBefore, err := server.Sessions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, program := range programs {
				t.Run(program.name, func(t *testing.T) {
					result, err := session.RunProgram(ctx, program.executable, program.arguments, tmux.RunOptions{
						Environment: map[string]string{"ARGV_FILE": argvFile},
					})
					if err != nil || result.Status != program.status || result.Signal != program.signal {
						t.Fatalf("RunProgram = %#v, %v; want status %d and signal %v",
							result, err, program.status, program.signal)
					}
					if program.name == "argv" {
						written, err := os.ReadFile(argvFile)
						if got := strings.Split(strings.TrimSuffix(string(written), "\x00"), "\x00"); err != nil || !slices.Equal(got, argv) {
							t.Fatalf("argv = %q, %v; want %q", got, err, argv)
						}
						if err := os.Remove(argvFile); err != nil {
							t.Fatal(err)
						}
					}
					if result.Pane == "" || slices.Contains(before, result.Pane) {
						t.Fatalf("program pane = %q; panes before the call = %v", result.Pane, before)
					}
					if after := serverPaneIDs(ctx, t, server); !slices.Equal(after, before) {
						t.Fatalf("panes after cleanup = %v, want %v", after, before)
					}
					remaining, err := server.Sessions(ctx)
					if err != nil || !slices.EqualFunc(remaining, sessionsBefore, func(left, right tmux.Session) bool {
						return left.ID() == right.ID()
					}) {
						t.Fatalf("sessions after cleanup = %v, %v; want %v", remaining, err, sessionsBefore)
					}
				})
			}
		})
	}
}

//libtmux:real-tmux
func TestManagedProgramResolvesItsExecutableOnThePanePath(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	session := sessions[0]
	directory := t.TempDir()
	marker := filepath.Join(directory, "ran")
	const name = "libtmux-go-path-probe"
	script := "#!/bin/sh\nprintf '%s' \"$#\" > \"$MARKER\"\nexit 5\n"
	if err := os.WriteFile(filepath.Join(directory, name), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// Two elements make tmux resolve the name itself; one goes through sh.
	for _, arguments := range [][]string{{"argument"}, nil} {
		found, err := session.RunProgram(ctx, name, arguments, tmux.RunOptions{
			Environment: map[string]string{"PATH": directory, "MARKER": marker},
		})
		if err != nil || found.Status != 5 {
			t.Fatalf("%s %q on the pane's PATH = %#v, %v; want status 5", name, arguments, found, err)
		}
		if count, err := os.ReadFile(marker); err != nil || string(count) != strconv.Itoa(len(arguments)) {
			t.Fatalf("%s %q wrote %q, %v; want its argument count", name, arguments, count, err)
		}
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
		// Without that PATH nothing tmux or sh searches holds the name. The
		// pane's process then ends with a status and no error says why.
		missing, err := session.RunProgram(ctx, name, arguments, tmux.RunOptions{
			Environment: map[string]string{"MARKER": marker},
		})
		want := 127
		if len(arguments) != 0 {
			want = 1
		}
		if err != nil || missing.Status != want {
			t.Fatalf("%s %q off the pane's PATH = %#v, %v; want status %d", name, arguments, missing, err, want)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s %q ran off the pane's PATH: %v", name, arguments, err)
		}
	}
}

//libtmux:real-tmux
func TestRunResultLinesHoldRenderedText(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	session := sessions[0]
	owned, err := server.Capability(ctx, "program-owned")
	if err != nil {
		t.Fatal(err)
	}
	// Red text, a carriage return over the start of a line, a byte that is
	// not UTF-8, a wide CJK glyph, a combining acute accent, and a tab. The
	// program stays until the test has seen its output: tmux can lose what a
	// program writes right before it exits.
	script := filepath.Join(t.TempDir(), "render")
	body := "#!/bin/sh\nprintf '\\033[31mred\\033[0m\\n'\nprintf 'abc\\rX\\n'\n" +
		"printf 'a\\377b\\n'\nprintf 'wide:雪:\\n'\nprintf 'comb:e\\314\\201:\\n'\n" +
		"printf 'tab:a\\tb:\\n'\nprintf shown\nIFS= read -r _\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	version36, err := tmux.ParseVersion("3.6")
	if err != nil {
		t.Fatal(err)
	}
	// tmux drops the invalid byte and expands tabs to spaces before 3.6;
	// from 3.6 it emits U+FFFD and preserves literal tabs.
	want := []string{"red", "Xbc", "ab", "wide:雪:", "comb:e\u0301:", "tab:a   b:", "shown"}
	if version.AtLeast(version36) {
		want[2] = "a\uFFFDb"
		want[5] = "tab:a\tb:"
	}
	starts := map[string]func() (*tmux.Running, error){
		"Start": func() (*tmux.Running, error) {
			return session.Start(ctx, script, tmux.RunOptions{})
		},
	}
	if owned.Supported {
		_, connection, err := server.NewSessionConnection(ctx,
			tmux.NewSessionRequest{Name: "render-bound"}, tmux.ConnectionOptions{Lanes: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = connection.Close() }()
		starts["StartProgram"] = func() (*tmux.Running, error) {
			return session.StartProgram(ctx, script, nil, tmux.RunOptions{})
		}
		starts["StartProgram/connection"] = func() (*tmux.Running, error) {
			return connection.Session().StartProgram(ctx, script, nil, tmux.RunOptions{})
		}
	}
	for name, start := range starts {
		t.Run(name, func(t *testing.T) {
			running, err := start()
			if err != nil {
				t.Fatal(err)
			}
			// WaitForText uses the subprocess transport even when the program
			// itself is started and waited on through a Connection.
			waitPane, err := server.Pane(ctx, running.Pane().ID())
			if err != nil {
				t.Fatal(err)
			}
			if seen, err := waitPane.WaitForText(ctx, tmux.WaitForTextRequest{Text: "shown"}); err != nil {
				t.Fatalf("screen %q never showed the output: %v", seen.Text, err)
			}
			if err := running.Enter(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := running.Wait(ctx)
			if err != nil || result.Status != 0 || !slices.Equal(result.Lines, want) {
				t.Fatalf("Wait = %#v, %v; want lines %q", result, err, want)
			}
		})
	}
}

//libtmux:real-tmux
func TestManagedProgramRefusesRespawnedProcess(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	running, err := sessions[0].StartProgram(ctx, "cat", nil, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := running.Pane().Respawn(ctx, tmux.RespawnRequest{Command: new("cat"), Kill: true}); err != nil {
		t.Fatal(err)
	}
	if err := running.Kill(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
		t.Fatalf("Kill after replacement = %v", err)
	}
	if _, err := running.Wait(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
		t.Fatalf("Wait after replacement = %v", err)
	}
	replacement, err := running.Pane().Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dead, _ := replacement.Dead(); dead {
		t.Fatal("replacement was killed")
	}
}

//libtmux:real-tmux
func TestManagedProgramKeepReleasesWitnessAfterConcurrentWaits(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	before, err := server.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	running, err := sessions[0].StartProgram(ctx, "sh", []string{"-c", "IFS= read -r line && printf '%s\\n' \"$line\""}, tmux.RunOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := running.Wait(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Wait = %v", err)
	}
	if err := running.SendKeys(ctx, tmux.SendKeysRequest{Command: new("retained-input"), Literal: true}); err != nil {
		t.Fatal(err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	type completion struct {
		result tmux.RunResult
		err    error
	}
	completed := make(chan completion, 2)
	for range 2 {
		go func() {
			result, waitErr := running.Wait(ctx)
			completed <- completion{result, waitErr}
		}()
	}
	for range 2 {
		got := <-completed
		if got.err != nil || got.result.Status != 0 || !slices.Contains(got.result.Lines, "retained-input") {
			t.Fatalf("Wait = %#v, %v", got.result, got.err)
		}
	}
	after, err := server.Clients(ctx)
	if err != nil || len(after) != len(before) {
		t.Fatalf("clients after Keep = %v, %v; before %d", after, err, len(before))
	}
	pane, err := running.Pane().Refresh(ctx)
	if dead, _ := pane.Dead(); err != nil || !dead {
		t.Fatalf("kept pane = %#v, %v", pane, err)
	}
}

//libtmux:real-tmux
func TestManagedProgramCleanupPreservesAddedPane(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	running, err := sessions[0].StartProgram(ctx, "sh", []string{"-c", "IFS= read -r _ || true"}, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	added, err := running.Pane().Split(ctx, tmux.SplitPaneRequest{Command: "cat"})
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	if result, err := running.Wait(ctx); err != nil || result.Status != 0 {
		t.Fatalf("Wait = %#v, %v", result, err)
	}
	if _, err := added.Refresh(ctx); err != nil {
		t.Fatalf("cleanup removed added pane: %v", err)
	}
}

//libtmux:real-tmux
func TestManagedProgramRefusesRespawnAtDispatch(t *testing.T) {
	ctx := t.Context()
	base := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, base, "3.8")
	realBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	proxy := filepath.Join(directory, "tmux")
	targetFile := filepath.Join(directory, "target")
	doneFile := filepath.Join(directory, "respawned")
	if err := os.WriteFile(proxy, []byte(`#!/bin/sh
for argument do
    case "$argument" in __libtmux_program_moved_*|send-keys) protected=1;; esac
done
if [ "$protected" = 1 ] && [ -e "$RACE_TARGET" ] && [ ! -e "$RACE_DONE" ]; then
    IFS= read -r target < "$RACE_TARGET" || exit
    : > "$RACE_DONE"
    "$RACE_REAL" -S "$RACE_SOCKET" respawn-pane -k -t "$target" cat || exit
fi
exec "$RACE_REAL" "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
		ProcessEnvironment: append(base.ProcessEnvironment(), "RACE_REAL="+realBinary,
			"RACE_SOCKET="+base.SocketPath(), "RACE_TARGET="+targetFile, "RACE_DONE="+doneFile),
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v", sessions, err)
	}
	for _, operation := range []struct {
		name string
		send func(*tmux.Running) error
	}{
		{"kill", func(r *tmux.Running) error { return r.Kill(ctx) }},
		{"text", func(r *tmux.Running) error {
			return r.SendKeys(ctx, tmux.SendKeysRequest{Command: new("stale-owner-input"), Literal: true})
		}},
		{"sequence", func(r *tmux.Running) error {
			return r.SendKeySequence(ctx, tmux.SendKeySequenceRequest{Keys: []string{"stale-owner-input"}, Literal: true})
		}},
		{"enter", func(r *tmux.Running) error { return r.Enter(ctx) }},
		{"writer", func(r *tmux.Running) error {
			_, err := r.Writer(ctx).Write([]byte("stale-owner-input\n"))
			return err
		}},
	} {
		t.Run(operation.name, func(t *testing.T) {
			for _, file := range []string{targetFile, doneFile} {
				if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			running, err := sessions[0].StartProgram(ctx, "cat", nil, tmux.RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(targetFile, []byte(running.Pane().ID().String()+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := operation.send(running); !errors.Is(err, tmux.ErrProgramReplaced) {
				t.Errorf("input across dispatch-boundary respawn = %v", err)
			}
			if _, err := os.Stat(doneFile); err != nil {
				t.Fatal("dispatch-boundary respawn did not execute:", err)
			}
			replacement, err := running.Pane().Refresh(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if dead, _ := replacement.Dead(); dead {
				t.Fatal("dispatch killed the replacement")
			}
			lines, err := replacement.Capture(ctx, tmux.CapturePaneRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(strings.Join(lines, "\n"), "stale-owner-input") {
				t.Error("stale owner typed into the replacement")
			}
		})
	}
}

func TestManagedProgramCaptureExcludesHookOutput(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	borrowed := "managed-capture-borrowed"
	if err := server.SetBuffer(ctx, tmux.SetBufferRequest{Name: &borrowed, Data: "untouched"}); err != nil {
		t.Fatal(err)
	}
	for _, bound := range []bool{false, true} {
		t.Run(strconv.FormatBool(bound), func(t *testing.T) {
			var session tmux.Session
			if bound {
				_, connection, err := server.NewSessionConnection(ctx,
					tmux.NewSessionRequest{Name: "capture-bound"}, tmux.ConnectionOptions{Lanes: 1})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = connection.Close() }()
				session = connection.Session()
			} else {
				var err error
				session, err = server.NewSession(ctx, tmux.NewSessionRequest{Name: "capture-process"})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := session.SetHook(ctx, "after-capture-pane",
				"display-message -p hook-capture-only ; set-option -g @managed_capture_hook yes"); err != nil {
				t.Fatal(err)
			}
			before, err := filepath.Glob(filepath.Join(os.TempDir(), "libtmux-go-run-*"))
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"application", "%begin 1 2 3", "%end 1 2 3", "quote'\\雪"}
			// The program stays a second after printing: tmux can lose what
			// a program writes right before it exits, and a bound session
			// has no WaitForText to hold it until the screen shows it.
			arguments := append([]string{"-c", `printf '%s\n' "$@"; sleep 1`, "sh"}, want...)
			result, err := session.RunProgram(ctx, "sh", arguments, tmux.RunOptions{Keep: true})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(result.Lines, want) {
				t.Fatalf("captured screen = %q, want %q", result.Lines, want)
			}
			if value, present, err := server.GlobalSessionScope().RawOption(ctx, "@managed_capture_hook"); err != nil || !present || value != "yes" {
				t.Fatalf("capture hook execution = %q, %t, %v", value, present, err)
			}
			if content, err := server.ShowBuffer(ctx, &borrowed); err != nil || content != "untouched" {
				t.Fatalf("borrowed buffer = %q, %v", content, err)
			}
			buffers, err := server.ListBuffers(ctx, tmux.ListBuffersRequest{Format: new("#{buffer_name}")})
			if err != nil || len(buffers) != 1 {
				t.Fatalf("buffers after capture = %v, %v", buffers, err)
			}
			after, err := filepath.Glob(filepath.Join(os.TempDir(), "libtmux-go-run-*"))
			if err != nil || !slices.Equal(before, after) {
				t.Fatalf("capture files changed: %v -> %v, %v", before, after, err)
			}
		})
	}
}

func TestManagedProgramBirthPreservesHookPanes(t *testing.T) {
	ctx := t.Context()
	base := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, base, "3.8")
	for _, mode := range []string{"active", "respawn", "late-respawn", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			session, err := base.NewSession(ctx, tmux.NewSessionRequest{Name: "birth-" + mode})
			if err != nil {
				t.Fatal(err)
			}
			foreign := "foreign-birth-" + mode
			hook := "split-window -h 'printf " + foreign + "; exec cat'"
			if mode == "respawn" {
				hook = "respawn-pane -k 'printf " + foreign + "; exec cat'"
			}
			hookName := "after-new-window"
			if mode == "late-respawn" {
				hookName = "after-set-hook"
				hook = `if-shell -F '#{==:#{window_name},birth-program-late-respawn}' "respawn-pane -k 'printf ` + foreign + `; exec cat'"`
			}
			if err := session.SetHook(ctx, hookName, hook); err != nil {
				t.Fatal(err)
			}
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			var interrupted atomic.Bool
			server, err := tmux.NewServer(tmux.ServerOptions{
				SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(), ProcessEnvironment: base.ProcessEnvironment(),
				CommandObserver: func(trace tmux.CommandTrace) {
					if mode == "cancel" && (trace.Subcommand == "set-option" || trace.Subcommand == "if-shell") && interrupted.CompareAndSwap(false, true) {
						cancel()
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := server.Sessions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, candidate := range sessions {
				if candidate.ID() == session.ID() {
					session = candidate
					break
				}
			}
			launched := filepath.Join(t.TempDir(), "application-launched")
			script := `printf executed > "$1"; printf owned`
			if mode == "active" {
				// Wait for "owned" on tmux's screen before exiting so SIGCHLD cannot outrace kernel PTY draining.
				script = `printf executed > "$1"; printf owned; IFS= read -r _ || true`
			}
			running, startErr := session.StartProgram(callCtx, "sh", []string{
				"-c", script, "birth-test", launched,
			}, tmux.RunOptions{WindowName: "birth-program-" + mode})
			if mode == "active" {
				if startErr != nil {
					t.Fatal(startErr)
				}
				if _, err := running.Pane().WaitForText(ctx, tmux.WaitForTextRequest{Text: "owned"}); err != nil {
					t.Fatal(err)
				}
				if err := running.Enter(ctx); err != nil {
					t.Fatal(err)
				}
				result, err := running.Wait(ctx)
				if err != nil || result.Status != 0 || !slices.Equal(result.Lines, []string{"owned"}) {
					t.Fatalf("owned outcome = %#v, %v", result, err)
				}
			} else if mode == "respawn" || mode == "late-respawn" {
				if startErr == nil && running != nil {
					_, _ = running.Wait(ctx)
				}
				if !errors.Is(startErr, tmux.ErrProgramReplaced) {
					_, effect := os.Stat(launched)
					t.Errorf("respawned placeholder start = %v; application effect = %v", startErr, effect == nil)
				}
			} else if !interrupted.Load() || !errors.Is(startErr, context.Canceled) {
				t.Fatalf("setup interruption = %t, %v", interrupted.Load(), startErr)
			}
			panes, err := server.Panes(ctx)
			if err != nil {
				t.Fatal(err)
			}
			preserved := false
			for _, pane := range panes {
				command, _ := pane.StartCommand()
				dead, _ := pane.Dead()
				if strings.Contains(command, foreign) && !dead {
					preserved = true
				}
			}
			if !preserved {
				t.Error("startup or cleanup replaced an externally created pane")
			}
		})
	}
}

// A shell between tmux and the program could print on its screen and drop an
// environment name that is not an identifier.
//
//libtmux:real-tmux
func TestManagedProgramWithoutArgumentsHasNoShell(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	running, err := sessions[0].StartProgram(ctx, "cat", nil, tmux.RunOptions{Environment: map[string]string{
		"my.key": "kept", "LC_ALL": "xx_XX.UTF-8", "SHELLOPTS": "xtrace",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := running.SendKeys(ctx, tmux.SendKeysRequest{Command: new("typed"), Literal: true}); err != nil {
		t.Fatal(err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	// The terminal echoes the line and cat prints it.
	if seen, err := running.Pane().WaitForText(ctx, tmux.WaitForTextRequest{Text: "typed\ntyped"}); err != nil {
		t.Fatalf("screen %q: %v", seen.Text, err)
	}
	if runtime.GOOS == "linux" {
		shown, err := server.Cmd(ctx, "display-message", "-p", "-t", running.Pane().ID().String(), "#{pane_pid}")
		if err != nil || len(shown.Stdout) != 1 {
			t.Fatalf("pane process = %#v, %v", shown, err)
		}
		process := filepath.Join("/proc", shown.Stdout[0])
		argv, err := os.ReadFile(filepath.Join(process, "cmdline"))
		if err != nil || string(argv) != "cat\x00" {
			t.Errorf("pane process argv = %q, %v; want the program itself", argv, err)
		}
		environment, err := os.ReadFile(filepath.Join(process, "environ"))
		if err != nil || !slices.Contains(strings.Split(string(environment), "\x00"), "my.key=kept") {
			// The environment can hold secrets, so it is not printed.
			t.Errorf("program environment lacks my.key=kept, %v", err)
		}
	}
	// After C-d a hangup can end cat before it exits, so the test ends it.
	if err := running.Kill(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := running.Wait(ctx)
	if err != nil || result.Signal != syscall.SIGKILL || !slices.Equal(result.Lines, []string{"typed", "typed"}) {
		t.Fatalf("result = %#v, %v; want only what cat showed", result, err)
	}

	// env reads these names as an option and as an assignment.
	directory := t.TempDir()
	for _, name := range []string{"-dash", "a=b"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\nexit 9\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		result, err := sessions[0].RunProgram(ctx, name, nil, tmux.RunOptions{
			Environment: map[string]string{"PATH": directory + string(os.PathListSeparator) + os.Getenv("PATH")},
		})
		if err != nil || result.Status != 9 {
			t.Fatalf("RunProgram(%q) = status %d, %v; want 9", name, result.Status, err)
		}
	}
	if result, err := sessions[0].RunProgram(ctx, "libtmux-no-such-program", nil, tmux.RunOptions{}); err != nil || result.Status != 127 {
		t.Fatalf("missing program = %#v, %v; want status 127", result, err)
	}
}

//libtmux:real-tmux
func TestStartProgramNamesAFailedHook(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	for _, subcommand := range []string{"new-window", "set-option", "set-hook"} {
		for _, trial := range []struct {
			name, hook string
			fails      bool
		}{
			{"prints", `run-shell "echo printed"`, false},
			{"fails", `run-shell "echo printed; exit 1"`, true},
			{"is refused", "select-pane -t %999", true},
		} {
			t.Run(subcommand+" "+trial.name, func(t *testing.T) {
				session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "hook-" + subcommand + "-" + trial.name})
				if err != nil {
					t.Fatal(err)
				}
				// after-set-hook runs for this command too, so its own exit
				// status says nothing about whether the hook was set.
				hook := "after-" + subcommand
				if _, err := server.Cmd(ctx, "set-hook", "-t", session.ID().String(), hook, trial.hook); err != nil {
					t.Fatal(err)
				}
				if set, err := server.Cmd(ctx, "show-hooks", "-t", session.ID().String(), hook); err != nil ||
					!strings.Contains(strings.Join(set.Stdout, "\n"), strings.Fields(trial.hook)[0]) {
					t.Fatalf("hook = %q, %v", set.Stdout, err)
				}
				before := serverPaneIDs(ctx, t, server)
				result, err := session.RunProgram(ctx, "sh", []string{"-c", "exit 7"}, tmux.RunOptions{})
				if trial.fails {
					want := subcommand + " or a hook that ran after it failed"
					if subcommand == "new-window" {
						want = "a hook that ran after new-window failed"
					}
					if !errors.Is(err, tmux.ErrCommand) || !strings.Contains(err.Error(), want) {
						t.Errorf("error = %v, want one that says %q", err, want)
					}
				} else if err != nil || result.Status != 7 || len(result.Lines) != 0 {
					t.Errorf("result = %#v, %v; want status 7 and no lines", result, err)
				}
				if after := serverPaneIDs(ctx, t, server); !slices.Equal(after, before) {
					t.Errorf("panes = %v, want %v", after, before)
				}
			})
		}
	}
}

// A tmux client that dies says nothing about a hook.
//
//libtmux:real-tmux
func TestStartProgramBlamesNoHookForALostClient(t *testing.T) {
	ctx := t.Context()
	base := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, base, "3.8")
	for _, subcommand := range []string{"new-window", "set-option"} {
		t.Run(subcommand, func(t *testing.T) {
			dying := filepath.Join(t.TempDir(), "tmux")
			binary := strconv.Quote(testTmuxBinary(t))
			script := "#!/bin/sh\ncase \"$*\" in *" + subcommand + "*) " + binary + " \"$@\"; kill -KILL $$ ;; esac\nexec " + binary + " \"$@\"\n"
			if err := os.WriteFile(dying, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			server, err := tmux.NewServer(tmux.ServerOptions{
				Binary: dying, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
				ProcessEnvironment: base.ProcessEnvironment(),
			})
			if err != nil {
				t.Fatal(err)
			}
			before := serverPaneIDs(ctx, t, base)
			_, err = mustRealSnapshot(t, server).Sessions()[0].StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
			if err == nil || strings.Contains(err.Error(), "hook") {
				t.Errorf("error = %v, want one that names no hook", err)
			}
			if after := serverPaneIDs(ctx, t, base); !slices.Equal(after, before) {
				t.Errorf("panes = %v, want %v", after, before)
			}
		})
	}
}

// tmux logs each command it runs, so its log says what the entry must list.
//
//libtmux:real-tmux
func TestProgramOwnedListsTheCommandsAProgramUses(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	_, connection, err := server.NewSessionConnection(ctx,
		tmux.NewSessionRequest{Name: "log-bound"}, tmux.ConnectionOptions{Lanes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	log := func() []string {
		t.Helper()
		shown, err := server.Cmd(ctx, "show-messages")
		if err != nil || shown.ExitCode != 0 {
			t.Fatalf("show-messages = %#v, %v", shown, err)
		}
		return shown.Stdout
	}
	before := len(log())
	for _, session := range []tmux.Session{sessions[0], connection.Session()} {
		running, err := session.StartProgram(ctx, "cat", nil, tmux.RunOptions{
			WindowName: "named", StartDirectory: t.TempDir(), Environment: map[string]string{"KEY": "value"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := running.Kill(ctx); err != nil {
			t.Fatal(err)
		}
		if result, err := running.Wait(ctx); err != nil || result.Signal != syscall.SIGKILL {
			t.Fatalf("Wait() = %#v, %v", result, err)
		}
	}
	entries := log()
	// The newest entry is first.
	entries = entries[:len(entries)-before]
	logged := regexp.MustCompile(`^\S+ (?:\S+ )?command: (\S.*)`)
	quoted := regexp.MustCompile(`"(\\.|[^"\\])*"|'[^']*'`)
	flags := regexp.MustCompile(`^-[A-Za-z]+$`)
	sent := map[string]bool{}
	for _, entry := range entries {
		// A client's command names the client; a hook's does not.
		command := logged.FindStringSubmatch(entry)
		if command == nil {
			continue
		}
		words := strings.Fields(quoted.ReplaceAllString(command[1], "quoted"))
		// Every gated call sends the version probe, run-shell -C, and this
		// test reads the log.
		if words[0] == "show-messages" || words[0] == "run-shell" && slices.Contains(words, "-C") {
			continue
		}
		sent[words[0]] = true
		for _, word := range words[1:] {
			if flags.MatchString(word) && word != "-t" {
				for _, letter := range word[1:] {
					sent[words[0]+" -"+string(letter)] = true
				}
			}
		}
	}
	owned, err := server.Capability(ctx, "program-owned")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, command := range owned.Commands {
		listed[command.Command] = true
		for _, name := range command.Flags {
			listed[command.Command+" "+name] = true
		}
	}
	if !maps.Equal(listed, sent) {
		t.Fatalf("program-owned lists %q; the programs used %q",
			slices.Sorted(maps.Keys(listed)), slices.Sorted(maps.Keys(sent)))
	}
}

func TestManagedProgramCaptureFailureKeepsItsCause(t *testing.T) {
	for _, trial := range []struct {
		name string
		keep bool
		kill bool
	}{
		{name: "remove"},
		{name: "keep", keep: true},
		{name: "kill-after-wait", keep: true, kill: true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			testManagedProgramCaptureFailure(t, trial.keep, trial.kill)
		})
	}
}

func testManagedProgramCaptureFailure(t *testing.T, keep, kill bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	base := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, base, "3.8")
	missing := filepath.Join(t.TempDir(), "missing")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
		ProcessEnvironment: base.ProcessEnvironment(),
		CommandObserver: func(trace tmux.CommandTrace) {
			if trace.Subcommand == "respawn-pane" && trace.Err == nil {
				t.Setenv("TMPDIR", missing)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v", sessions, err)
	}
	before, err := server.Windows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	options := tmux.RunOptions{Keep: keep}
	var result tmux.RunResult
	var runErr error
	if kill {
		running, err := sessions[0].StartProgram(ctx, "sh", []string{"-c", "exit 7"}, options)
		if err != nil {
			t.Fatal(err)
		}
		result, runErr = running.Wait(ctx)
		if err := running.Kill(ctx); err != nil {
			t.Errorf("Kill after completed capture failure = %v, want nil", err)
		}
	} else {
		result, runErr = sessions[0].RunProgram(ctx, "sh", []string{"-c", "exit 7"}, options)
	}
	if result.Pane == "" || result.Status != 7 || !errors.Is(runErr, os.ErrNotExist) {
		t.Fatalf("result after failed capture = %#v, %v", result, runErr)
	}
	after, err := server.Windows(ctx)
	wantWindows := len(before)
	if keep {
		wantWindows++
	}
	if err != nil || len(after) != wantWindows {
		t.Fatalf("windows after failed capture = %v, %v; before = %v", after, err, before)
	}
	if errors.Is(runErr, tmux.ErrProgramReplaced) {
		t.Fatalf("successful owned cleanup added a generation-loss error: %v", runErr)
	}
}

//libtmux:real-tmux
func TestManagedProgramReleasesWitnessAfterCaptureTimeout(t *testing.T) {
	for _, keep := range []bool{true, false} {
		t.Run("keep="+strconv.FormatBool(keep), func(t *testing.T) {
			testManagedProgramCaptureTimeout(t, keep)
		})
	}
}

func testManagedProgramCaptureTimeout(t *testing.T, keep bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	base := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, base, "3.8")
	realBinary, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	proxy := filepath.Join(directory, "tmux")
	started := filepath.Join(directory, "capture-started")
	inputStarted := filepath.Join(directory, "input-started")
	if err := os.WriteFile(proxy, []byte(`#!/bin/sh
for argument do
    case "$argument" in
        capture-pane)
            printf started > "$LT_CAPTURE_STARTED"
            exec sleep 30
            ;;
        __libtmux_program_moved_*)
            [ -f "$LT_CAPTURE_STARTED" ] || continue
            printf started > "$LT_INPUT_STARTED"
            exec sleep 30
            ;;
    esac
done
exec "$LT_REAL_TMUX" "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
		ProcessEnvironment: append(base.ProcessEnvironment(), "LT_REAL_TMUX="+realBinary,
			"LT_CAPTURE_STARTED="+started, "LT_INPUT_STARTED="+inputStarted),
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v", sessions, err)
	}
	before, err := base.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	running, err := sessions[0].StartProgram(ctx, "sh", []string{"-c", "exit 7"}, tmux.RunOptions{Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() {
		_, err := running.Wait(ctx)
		waited <- err
	}()
	waitForProcessFile(ctx, t, started)
	inputCtx, stopInput := context.WithCancel(ctx)
	defer stopInput()
	sent := make(chan error, 1)
	go func() { sent <- running.Enter(inputCtx) }()
	waitForProcessFile(ctx, t, inputStarted)
	waitErr := <-waited
	if !errors.Is(waitErr, context.DeadlineExceeded) || !errors.Is(waitErr, tmux.ErrOutcomeUnknown) ||
		errors.Is(waitErr, tmux.ErrProgramReplaced) {
		t.Fatalf("Wait after capture timeout = %v", waitErr)
	}
	paneID := running.Pane().ID().String()
	if !keep && !strings.Contains(waitErr.Error(), "remove pane "+paneID+": context deadline exceeded") {
		t.Errorf("cleanup error did not name the owned pane: %v", waitErr)
	}
	select {
	case err := <-sent:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("pending input during retirement = %v, want cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("completion did not cancel in-flight input")
		stopInput()
		<-sent
	}
	after, err := base.Clients(ctx)
	if err != nil || len(after) != len(before) {
		t.Errorf("clients after capture timeout = %v, %v; before = %v", after, err, before)
	}
	pane, err := running.Pane().Refresh(ctx)
	if status, ok := pane.DeadStatus(); err != nil || !ok || status != 7 {
		t.Errorf("remaining pane's exit status = %d, %t, %v; want 7", status, ok, err)
	}
	if err := running.Enter(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
		t.Errorf("Enter after timed-out completion = %v, want ErrProgramReplaced", err)
	}
}

//libtmux:real-tmux
func TestManagedProgramDiscardsUnconfirmedInputWitness(t *testing.T) {
	for _, trial := range []struct {
		mode string
		want error
	}{
		{mode: "canceled", want: context.Canceled},
		{mode: "failed", want: tmux.ErrCommand},
		{mode: "unconfirmed", want: tmux.ErrProgramReplaced},
		{mode: "failed-probe", want: tmux.ErrProgramReplaced},
	} {
		t.Run(trial.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			base := tmuxtest.NewServer(ctx, t)
			tmuxtest.RequireVersion(ctx, t, base, "3.8")
			realBinary, err := exec.LookPath("tmux")
			if err != nil {
				t.Fatal(err)
			}
			directory := t.TempDir()
			proxy := filepath.Join(directory, "tmux")
			mode := filepath.Join(directory, "mode")
			started := filepath.Join(directory, "started")
			if err := os.WriteFile(proxy, []byte(`#!/bin/sh
if [ -f "$LT_CALL_MODE" ]; then
    IFS= read -r mode < "$LT_CALL_MODE" || exit 2
    for argument do
        case "$argument" in
            __libtmux_program_moved_*)
                printf started > "$LT_CALL_STARTED"
                case "$mode" in
                    canceled) exec sleep 30 ;;
                    failed) exit 23 ;;
                    unconfirmed) exit 0 ;;
                esac
                ;;
            wait-for)
                if [ "$mode" = failed-probe ] && [ -f "$LT_CALL_STARTED" ]; then
                    exit 24
                fi
                ;;
        esac
    done
fi
exec "$LT_REAL_TMUX" "$@"
`), 0o700); err != nil {
				t.Fatal(err)
			}
			server, err := tmux.NewServer(tmux.ServerOptions{
				Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
				ProcessEnvironment: append(base.ProcessEnvironment(), "LT_REAL_TMUX="+realBinary,
					"LT_CALL_MODE="+mode, "LT_CALL_STARTED="+started),
			})
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := server.Sessions(ctx)
			if err != nil || len(sessions) != 1 {
				t.Fatalf("sessions = %v, %v", sessions, err)
			}
			before, err := base.Clients(ctx)
			if err != nil {
				t.Fatal(err)
			}
			running, err := sessions[0].StartProgram(ctx, "cat", nil, tmux.RunOptions{})
			if err != nil {
				t.Fatal(err)
			}
			canceled, cancelEarly := context.WithCancel(ctx)
			cancelEarly()
			if err := running.Enter(canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("Enter before dispatch = %v, want canceled", err)
			}
			if err := running.Enter(ctx); err != nil {
				t.Fatalf("early cancellation affected next input: %v", err)
			}
			if err := os.WriteFile(mode, []byte(trial.mode+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			inputCtx, stopInput := context.WithCancel(ctx)
			defer stopInput()
			sent := make(chan error, 1)
			go func() { sent <- running.Enter(inputCtx) }()
			waitForProcessFile(ctx, t, started)
			if trial.mode == "canceled" {
				stopInput()
			}
			if err := <-sent; !errors.Is(err, trial.want) {
				t.Errorf("Enter after dispatch = %v, want %v", err, trial.want)
			}
			if err := os.Remove(mode); err != nil {
				t.Fatal(err)
			}
			if err := running.Enter(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
				t.Errorf("Enter without confirmed ownership = %v, want ErrProgramReplaced", err)
			}
			after, err := base.Clients(ctx)
			if err != nil || len(after) != len(before) {
				t.Errorf("clients after uncertain input = %v, %v; before = %v", after, err, before)
			}
		})
	}
}
