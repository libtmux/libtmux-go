//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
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
	var launches atomic.Int32
	var badTrace atomic.Bool
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(), ProcessEnvironment: base.ProcessEnvironment(),
		CommandObserver: func(trace tmux.CommandTrace) {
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
	capability, err := server.Capability(ctx, "program-argv")
	if err != nil || !capability.Supported || capability.Since.String() != tmux.MinimumSupportedVersion {
		t.Fatalf("program capability = %#v, %v", capability, err)
	}
	lifetime, err := server.Capability(ctx, "program-lifetime")
	if err != nil {
		t.Fatal(err)
	}
	before, err := server.Windows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []struct {
		executable string
		arguments  []string
	}{{"", nil}, {"sh", []string{"nul\x00argument"}}} {
		if _, err := session.StartProgram(ctx, invalid.executable, invalid.arguments, tmux.RunOptions{}); err == nil {
			t.Fatal("StartProgram accepted invalid argv")
		}
	}
	if !lifetime.Supported {
		if _, err := session.StartProgram(ctx, "cat", nil, tmux.RunOptions{}); !errors.Is(err, tmux.ErrVersionTooLow) {
			t.Fatalf("StartProgram below lifetime floor = %v", err)
		}
	}
	after, err := server.Windows(ctx)
	if err != nil || len(after) != len(before) {
		t.Fatalf("refused requests changed windows: %v, %v", after, err)
	}
	if !lifetime.Supported {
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
	arguments := append([]string{"-c", `printf '%s\0' "$@" > "$ARGV_FILE"; pwd > "$CWD_FILE"; printf 'last-line'; exit 7`, "argv"}, values...)
	result, err := session.RunProgram(ctx, "sh", arguments, tmux.RunOptions{
		StartDirectory: directory, Environment: map[string]string{"ARGV_FILE": output, "CWD_FILE": cwdOutput},
	})
	if err != nil {
		t.Fatal(err)
	}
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
		if err := os.WriteFile(filepath.Join(directory, executable.name), []byte("#!/bin/sh\nprintf "+executable.output+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{directory, ""} {
			singleton, err := session.RunProgram(ctx, executable.name, nil, tmux.RunOptions{
				StartDirectory: directory, Environment: map[string]string{"PATH": path},
			})
			if err != nil || singleton.Status != 0 || !slices.Equal(singleton.Lines, []string{executable.output}) {
				t.Fatalf("singleton executable %q with PATH %q = %#v, %v", executable.name, path, singleton, err)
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
func TestManagedProgramKillSparesASiblingOnceItsPaneIsGone(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	gone, err := sessions[0].StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := sessions[0].StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Once the owned pane is removed, tmux resolves it to the active pane of
	// the attached client's current window: this sibling, in the owned window.
	sibling, err := gone.Pane().Split(ctx, tmux.SplitPaneRequest{Command: "sleep 300"})
	if err != nil {
		t.Fatal(err)
	}
	if err := sibling.EditOptions().SetRemainOnExit(ctx, tmux.RemainOnExitOn); err != nil {
		t.Fatal(err)
	}
	window, err := server.Window(ctx, sibling.WindowID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := window.Select(ctx); err != nil {
		t.Fatal(err)
	}
	if err := gone.Pane().Kill(ctx); err != nil {
		t.Fatal(err)
	}
	attachControlClient(ctx, t, server, sessions[0])
	requireActiveInCurrentWindow(ctx, t, sibling)

	if err := gone.Kill(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
		t.Errorf("Kill() with its pane gone = %v, want ErrProgramReplaced", err)
	}
	// tmux starts the signal jobs in order, so one sent above has run by the
	// time Wait reports this one.
	if err := live.Kill(ctx); err != nil {
		t.Fatalf("Kill() of a running program = %v", err)
	}
	if result, err := live.Wait(ctx); err != nil || result.Signal != os.Kill {
		t.Fatalf("Wait() after Kill() = (%+v, %v), want a killed program", result, err)
	}
	requireRunningPane(ctx, t, sibling)
}

// From tmux 3.8 the pane of a program that closed its terminal prints no
// process ID. The program here closes it before the start reads anything back,
// so only an ID printed with the launch is left to signal.
//
//libtmux:real-tmux
func TestKillEndsAProcessThatClosedItsTerminal(t *testing.T) {
	// The program ignores the hangup and runs on until its server is gone.
	const script = `trap "" HUP; exec 0<&- 1>&- 2>&-; while kill -0 $PPID; do sleep 1; done`
	for _, form := range []struct {
		name    string
		minimum string
		start   func(context.Context, tmux.Session) (*tmux.Running, error)
	}{
		{"Start", "", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.Start(ctx, "exec /bin/sh -c '"+script+"'", tmux.RunOptions{})
		}},
		{"StartProgram", "3.8", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.StartProgram(ctx, "/bin/sh", []string{"-c", script}, tmux.RunOptions{})
		}},
	} {
		for _, transport := range []string{"subprocess", "connection"} {
			t.Run(form.name+"/"+transport, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
				defer cancel()
				base := tmuxtest.NewServer(ctx, t)
				if form.minimum != "" {
					tmuxtest.RequireVersion(ctx, t, base, form.minimum)
				}
				launched := false
				server, err := tmux.NewServer(tmux.ServerOptions{
					SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(), ProcessEnvironment: base.ProcessEnvironment(),
					CommandObserver: func(trace tmux.CommandTrace) {
						if launched || trace.Err != nil || (trace.Subcommand != "respawn-pane" && trace.Subcommand != "if-shell") {
							return
						}
						panes, err := base.Panes(ctx)
						if err != nil || len(panes) != 2 {
							return
						}
						if cmd, ok := panes[1].StartCommand(); ok && strings.Contains(cmd, "libtmux-go-start-") {
							return
						}
						requireClosedTerminal(ctx, t, panes[1])
						launched = true
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				session := mustRealSnapshot(t, server).Sessions()[0]
				if transport == "connection" {
					session = connectedSession(ctx, t, session)
				}
				running, err := form.start(ctx, session)
				if err != nil {
					t.Fatal(err)
				}
				if !launched {
					t.Fatal("the start returned before the program closed its terminal")
				}
				if err := running.Kill(ctx); err != nil {
					t.Fatalf("Kill() = %v", err)
				}
				if result, err := running.Wait(ctx); err != nil || result.Signal != os.Kill {
					t.Fatalf("Wait() after Kill() = (%+v, %v), want a killed process", result, err)
				}
			})
		}
	}
}

// A user's hook can put a pane in front of the command's own in its window, so
// the process ID a start records has to come from the right one.
//
//libtmux:real-tmux
func TestKillEndsItsOwnProcessBesideAPaneFromAHook(t *testing.T) {
	for _, form := range []struct {
		name    string
		minimum string
		start   func(context.Context, tmux.Session) (*tmux.Running, error)
	}{
		{"Start", "", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.Start(ctx, "exec sleep 300", tmux.RunOptions{})
		}},
		{"StartProgram", "3.8", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
		}},
	} {
		t.Run(form.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
			defer cancel()
			server := tmuxtest.NewServer(ctx, t)
			if form.minimum != "" {
				tmuxtest.RequireVersion(ctx, t, server, form.minimum)
			}
			session := mustRealSnapshot(t, server).Sessions()[0]
			mustRealCommand(t, server, "set-hook", "-g", "after-new-window", "split-window -d -b 'sleep 300'")
			running, err := form.start(ctx, session)
			if err != nil {
				t.Fatal(err)
			}
			if err := running.Kill(ctx); err != nil {
				t.Fatalf("Kill() = %v", err)
			}
			if result, err := running.Wait(ctx); err != nil || result.Signal != os.Kill {
				t.Errorf("Wait() after Kill() = (%+v, %v), want a killed process", result, err)
			}
		})
	}
}

// Another client can empty a command's pane. From tmux 3.8a such a pane has no
// terminal name, and tmux reports no end for the command it held.
//
//libtmux:real-tmux
func TestCommandWaitEndsOnceItsPaneIsEmptied(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	running, err := mustRealSnapshot(t, server).Sessions()[0].Start(ctx, "exec sleep 300", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pane := running.Pane().ID().String()
	mustRealCommand(t, server, "respawn-pane", "-k", "-E", "-t", pane)
	tty := mustRealCommand(t, server, "display-message", "-p", "-t", pane, "[#{pane_tty}]").Stdout
	result, err := running.Wait(ctx)
	if slices.Equal(tty, []string{"[]"}) {
		if !errors.Is(err, tmux.ErrProgramReplaced) {
			t.Fatalf("Wait() on an emptied pane = (%+v, %v), want ErrProgramReplaced", result, err)
		}
		return
	}
	// tmux 3.8 keeps the name, and reports how the hangup ended the command.
	if err != nil {
		t.Fatalf("Wait() on an emptied pane = (%+v, %v), want the command's own end", result, err)
	}
}

// connectedSession returns session bound to a connection the test closes.
func connectedSession(ctx context.Context, t *testing.T, session tmux.Session) tmux.Session {
	t.Helper()
	tmuxtest.RequireVersion(ctx, t, session.Server(), tmux.MinimumConnectionVersion)
	connection, err := session.OpenControl(ctx, tmux.ConnectionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Error(err)
		}
	})
	return connection.Session()
}

// The command shares a tmux command list, where a bare semicolon separates
// commands, so one that belongs to the shell must reach the shell.
//
//libtmux:real-tmux
func TestStartKeepsTheCommandsLastSemicolon(t *testing.T) {
	for _, transport := range []string{"subprocess", "connection"} {
		t.Run(transport, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
			defer cancel()
			session := mustRealSnapshot(t, tmuxtest.NewServer(ctx, t)).Sessions()[0]
			if transport == "connection" {
				session = connectedSession(ctx, t, session)
			}
			result, err := session.Run(ctx, `printf %s \;`, tmux.RunOptions{})
			if err != nil || !slices.Equal(result.Lines, []string{";"}) {
				t.Errorf("Run() of a command that prints its last semicolon = (%+v, %v), want it printed", result, err)
			}
			// Shells disagree on the status. Without the operand tmux would
			// start the placeholder again, which never ends.
			if _, err := session.Run(ctx, ";", tmux.RunOptions{}); err != nil {
				t.Errorf("Run() of a lone semicolon = %v, want the shell to end it", err)
			}
		})
	}
}

// requireClosedTerminal returns once tmux has seen the process in pane close
// its terminal, and fails if the process has ended. tmux 3.7 to 3.7c print the
// same for the pane before and after, so there it returns at once.
func requireClosedTerminal(ctx context.Context, t *testing.T, pane tmux.Pane) {
	t.Helper()
	version, err := pane.Server().Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := tmux.ParseVersion("3.8")
	if err != nil {
		t.Fatal(err)
	}
	shown, err := tmux.ParseVersion("3.7")
	if err != nil {
		t.Fatal(err)
	}
	for {
		current, err := pane.Refresh(ctx)
		if err != nil {
			t.Fatalf("pane %s never showed a closed terminal: %v", pane.ID(), err)
		}
		dead, _ := current.Dead()
		_, exited := current.DeadStatus()
		_, printed := current.ProcessPID()
		switch {
		case exited:
			t.Fatalf("the process in pane %s ended by itself", pane.ID())
		case version.AtLeast(hidden) && !printed && !dead,
			!version.AtLeast(hidden) && version.AtLeast(shown),
			!version.AtLeast(shown) && dead:
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A start prints the process ID it records. A hook a user set for the command
// that printed it must not end a start that worked without the record.
//
//libtmux:real-tmux
func TestStartsIgnoreAnAfterDisplayMessageHook(t *testing.T) {
	for _, form := range []struct {
		name    string
		minimum string
		start   func(context.Context, tmux.Session) (*tmux.Running, error)
	}{
		{"Start", "", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.Start(ctx, "exit 7", tmux.RunOptions{})
		}},
		{"StartProgram", "3.8", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.StartProgram(ctx, "/bin/sh", []string{"-c", "exit 7"}, tmux.RunOptions{})
		}},
	} {
		for _, hook := range []struct{ name, command string }{
			{"prints", `run-shell "echo from a hook"`},
			{"fails", `run-shell "exit 1"`},
		} {
			for _, transport := range []string{"subprocess", "connection"} {
				t.Run(form.name+"/"+hook.name+"/"+transport, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
					defer cancel()
					server := tmuxtest.NewServer(ctx, t)
					if form.minimum != "" {
						tmuxtest.RequireVersion(ctx, t, server, form.minimum)
					}
					session := mustRealSnapshot(t, server).Sessions()[0]
					if transport == "connection" {
						session = connectedSession(ctx, t, session)
					}
					mustRealCommand(t, server, "set-hook", "-g", "after-display-message", hook.command)
					// The harness stops its server with the hooked command.
					defer mustRealCommand(t, server, "set-hook", "-gu", "after-display-message")
					running, err := form.start(ctx, session)
					if err != nil {
						t.Fatalf("start with a hook that %s = %v", hook.name, err)
					}
					if transport == "connection" {
						// Waiting reads the server's identity with the hooked
						// command, and a connection cannot read what it prints.
						return
					}
					if result, err := running.Wait(ctx); err != nil || result.Status != 7 {
						t.Errorf("Wait() = (%+v, %v), want status 7", result, err)
					}
				})
			}
		}
	}
}

// StartProgram prints the process ID between the launch and the waiter that
// notices a respawn, and with the one command that could run a user's hook
// there. The hook here respawns the pane the first time it runs.
//
//libtmux:real-tmux
func TestManagedProgramNoticesARespawnByAnAfterListPanesHook(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-list-panes",
		`if-shell -F "#{@respawned}" "" "set-option -g @respawned 1 ; respawn-pane -k 'sleep 300'"`)
	running, err := session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Kill(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
		t.Errorf("Kill() after a hook respawned the pane = %v, want ErrProgramReplaced", err)
	}
	requireRunningPane(ctx, t, running.Pane())
}

//libtmux:real-tmux
func TestManagedProgramIsKilledDespiteAnAfterListPanesHook(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-list-panes", "run-shell true")
	running, err := session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := running.Kill(ctx); err != nil {
		t.Fatalf("Kill() = %v", err)
	}
	if result, err := running.Wait(ctx); err != nil || result.Signal != os.Kill {
		t.Errorf("Wait() after Kill() = (%+v, %v), want a killed program", result, err)
	}
}

// holdingServer returns a server on base's socket whose tmux runs the commands
// that contain held, creates the file answered, and goes on with the shell
// script answer. The script finds what tmux printed and its exit status in
// $output and $status.
func holdingServer(t *testing.T, base tmux.Server, held, answer string) (server tmux.Server, answered string) {
	t.Helper()
	directory := t.TempDir()
	slow, answered := filepath.Join(directory, "tmux"), filepath.Join(directory, "answered")
	script := "#!/bin/sh\ncase \"$*\" in\n*" + strings.ReplaceAll(held, " ", "\\ ") + "*)\n" +
		"\toutput=$(" + strconv.Quote(testTmuxBinary(t)) + " \"$@\")\n\tstatus=$?\n" +
		"\t: >" + strconv.Quote(answered) + "\n\t" + answer + "\n\t;;\n" +
		"esac\nexec " + strconv.Quote(testTmuxBinary(t)) + " \"$@\"\n"
	if err := os.WriteFile(slow, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: slow, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
		ProcessEnvironment: base.ProcessEnvironment(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return server, answered
}

// cancelOnceAnswered returns a context that ends once the file answered exists.
func cancelOnceAnswered(parent context.Context, t *testing.T, answered string) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	t.Cleanup(cancel)
	go func() {
		defer cancel()
		for parent.Err() == nil {
			if _, err := os.Stat(answered); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return ctx
}

// A start reads which pane it made from the line new-window prints. A user's
// hook can print that line for another pane, here the one of a program that
// runs. tmux may have made no window then, or the start's own line may be lost.
//
//libtmux:real-tmux
func TestStartTakesNoPaneAHookNames(t *testing.T) {
	for _, form := range []struct {
		name    string
		minimum string
		start   func(context.Context, tmux.Session) (*tmux.Running, error)
	}{
		{"Start", "", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.Start(ctx, "exec sleep 300", tmux.RunOptions{})
		}},
		{"StartProgram", "3.8", func(ctx context.Context, session tmux.Session) (*tmux.Running, error) {
			return session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
		}},
	} {
		for _, test := range []struct {
			name    string
			refused bool   // the start's session is gone
			bound   bool   // the start uses a connection
			then    string // what the hook does after it printed
			lost    bool   // only the hook's line arrives
			want    error
		}{
			{name: "tmux refuses the window", refused: true, want: tmux.ErrCommand},
			{name: "the refusal exits 0", refused: true, then: "run-shell true", want: tmux.ErrCommand},
			{name: "tmux refuses the window over a connection", refused: true, bound: true, want: tmux.ErrCommand},
			{name: "the context ends in the hook of a refusal", refused: true, then: "sleep", want: context.Canceled},
			{name: "the hook fails after the window was made", then: "kill-window -t nosuch", want: tmux.ErrCommand},
			{name: "the start's own line is lost", lost: true, want: tmux.ErrProgramReplaced},
			{name: "the window was made"},
		} {
			t.Run(form.name+"/"+test.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
				defer cancel()
				base := tmuxtest.NewServer(ctx, t)
				if form.minimum != "" {
					tmuxtest.RequireVersion(ctx, t, base, form.minimum)
				}
				first := mustRealSnapshot(t, base).Sessions()[0]
				other, err := form.start(ctx, first)
				if err != nil {
					t.Fatal(err)
				}
				server := base
				if test.lost {
					server, _ = holdingServer(t, base, "new-window", `printf '%s\n' "$output" | tail -n 1; exit $status`)
				}
				created, err := base.NewSession(ctx, tmux.NewSessionRequest{Name: "ends"})
				if err != nil {
					t.Fatal(err)
				}
				if test.bound {
					server = connectedSession(ctx, t, first).Server()
				}
				session, err := server.SessionByName(ctx, "ends")
				if err != nil {
					t.Fatal(err)
				}
				event := "after-new-window"
				if test.refused {
					tmuxtest.RequireVersion(ctx, t, base, "3.5") // command-error
					event = "command-error"
					if err := created.Kill(ctx); err != nil {
						t.Fatal(err)
					}
				}
				plain, ok := first.ActivePane()
				if !ok {
					t.Fatal("the session has no active pane")
				}
				for _, named := range []tmux.Pane{plain, other.Pane()} {
					hook, startCtx := "display-message -p -t "+named.ID().String()+" '#{E:hook_flag_F}'", ctx
					switch test.then {
					case "":
					case "sleep":
						printed := filepath.Join(t.TempDir(), "printed")
						hook += " ; run-shell 'touch " + printed + "; sleep 4'"
						startCtx = cancelOnceAnswered(ctx, t, printed)
					default:
						hook += " ; " + test.then
					}
					mustRealCommand(t, base, "set-hook", "-g", event, hook)
					before, clients := paneProcesses(t, base), len(mustRealCommand(t, base, "list-clients").Stdout)
					running, err := form.start(startCtx, session)
					mustRealCommand(t, base, "set-hook", "-gu", event)
					after := paneProcesses(t, base)
					if !errors.Is(err, test.want) {
						t.Errorf("start error = %v, want %v", err, test.want)
					}
					for id, process := range before {
						if after[id] != process {
							t.Errorf("process of pane %s = %q after the start, want %q", id, after[id], process)
						}
						if running != nil && running.Pane().ID() == id || err != nil && strings.Contains(err.Error(), id.String()) {
							t.Errorf("the start names pane %s, which it did not make: %v", id, err)
						}
					}
					// Nothing tells a start whose line is lost which window is its own.
					switch made := len(after) - len(before); {
					case err == nil && (running == nil || after[running.Pane().ID()] == "" || made != 1):
						t.Errorf("the start made %d panes and returned %v, want one and its handle", made, running)
					case err != nil && !test.lost && made != 0:
						t.Errorf("the failed start left %d panes", made)
					}
					if left := len(mustRealCommand(t, base, "list-clients").Stdout) - clients; err != nil && left != 0 {
						t.Errorf("the failed start left %d clients", left)
					}
				}
			})
		}
	}
}

// The status and the screen of an ended command are read one after the other.
// Another client can respawn the pane in between, here from a hook. The result
// would then pair one program's status with the other's screen.
//
//libtmux:real-tmux
func TestWaitRefusesAPaneRespawnedWhileItIsRead(t *testing.T) {
	options := tmux.RunOptions{WindowName: "gap"}
	for _, form := range []struct {
		name    string
		minimum string
		run     func(context.Context, tmux.Session, string) (tmux.RunResult, error)
	}{
		{"Run", "", func(ctx context.Context, session tmux.Session, command string) (tmux.RunResult, error) {
			return session.Run(ctx, command, options)
		}},
		{"Start", "", func(ctx context.Context, session tmux.Session, command string) (tmux.RunResult, error) {
			running, err := session.Start(ctx, command, options)
			if err != nil {
				t.Fatal(err)
			}
			return running.Wait(ctx)
		}},
		{"StartProgram", "3.8", func(ctx context.Context, session tmux.Session, command string) (tmux.RunResult, error) {
			running, err := session.StartProgram(ctx, "sh", []string{"-c", command}, options)
			if err != nil {
				t.Fatal(err)
			}
			return running.Wait(ctx)
		}},
	} {
		for _, event := range []string{"after-list-panes", "after-capture-pane"} {
			for _, respawn := range []struct {
				name    string
				command string
				hook    string
				live    int
			}{
				{
					name:    "live replacement",
					command: "echo mine; sleep 0.5; exit 7",
					hook:    `if-shell -F -t ":gap" "#{pane_dead}" "respawn-pane -k -t :gap 'echo other; exec sleep 300'"`,
					live:    2,
				},
				{
					name:    "dead replacement in same second",
					command: "echo mine; exit 7",
					hook:    `if-shell -F -t ":gap" "#{pane_dead}" "respawn-pane -k -t :gap 'echo other; exit 42' ; run-shell 'sleep 0.15'"`,
					live:    1,
				},
			} {
				t.Run(form.name+"/"+event+"/"+respawn.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
					defer cancel()
					server := tmuxtest.NewServer(ctx, t)
					if form.minimum != "" {
						tmuxtest.RequireVersion(ctx, t, server, form.minimum)
					}
					if respawn.live == 1 {
						// Align just after a second boundary so both exits share pane_dead_time.
						now := time.Now()
						time.Sleep(time.Until(now.Truncate(time.Second).Add(1020 * time.Millisecond)))
					}
					mustRealCommand(t, server, "set-hook", "-g", event, respawn.hook)
					result, err := form.run(ctx, mustRealSnapshot(t, server).Sessions()[0], respawn.command)
					mustRealCommand(t, server, "set-hook", "-gu", event)
					if !errors.Is(err, tmux.ErrProgramReplaced) || len(result.Lines) != 0 {
						t.Errorf("result = (%+v, %v), want ErrProgramReplaced and no screen", result, err)
					}
					if live := len(paneProcesses(t, server)); live != respawn.live {
						t.Errorf("%d panes run, want %d", live, respawn.live)
					}
				})
			}
		}
	}
}

// TestRunScreenContractAndCommandPunctuation checks that checkStillEnded
// handles punctuation tmux's format parser interprets, and that RunResult.Lines
// matches the documented plain-screen rendering contract.
//
//libtmux:real-tmux
func TestRunScreenContractAndCommandPunctuation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	session := mustRealSnapshot(t, server).Sessions()[0]

	punctuated, err := session.Run(ctx, "printf 'ok'; : 'a:b{c},d#e' '#{==:1,1}'; sleep 0.2; exit 7", tmux.RunOptions{})
	if err != nil {
		t.Fatalf("punctuated Run error = %v", err)
	}
	if punctuated.Status != 7 || !slices.Equal(punctuated.Lines, []string{"ok"}) {
		t.Fatalf("punctuated Run = %+v, want status 7 and [ok]", punctuated)
	}

	rendered, err := session.Run(ctx, "printf '\\033[31mred\\033[0m 雪 e\\xcc\\x81   \\n'; sleep 0.2", tmux.RunOptions{})
	if err != nil {
		t.Fatalf("rendered Run error = %v", err)
	}
	if rendered.Status != 0 || !slices.Equal(rendered.Lines, []string{"red 雪 e\u0301"}) {
		t.Fatalf("rendered Run = %+v, want status 0 and [red 雪 e\\u0301]", rendered)
	}
}

// TestStartGuardsSetupAndLaunchReceipt verifies that Session.Start refuses a
// placeholder respawned during setup or a fast command respawned before
// startInPlaceholder's Refresh returns, leaving the replacement alive.
//
//libtmux:real-tmux
func TestStartGuardsSetupAndLaunchReceipt(t *testing.T) {
	t.Run("respawn during after-set-option", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
		defer cancel()
		base := tmuxtest.NewServer(ctx, t)
		proxy := filepath.Join(t.TempDir(), "tmux")
		// Respawn specifically right before SetRemainOnExitFormat runs (after
		// newPlaceholder's remain-on-exit and refreshExactPane already returned)
		// so removing own.run on SetRemainOnExitFormat overwrites SENTINEL.
		script := `#!/bin/sh
real="$LT_REAL_TMUX"
sock="$LT_SOCK"
flag="$LT_ONCE"
is_fmt=0
for a in "$@"; do
  case "$a" in
  *remain-on-exit-format*) is_fmt=1 ;;
  esac
done
if [ "$is_fmt" = 1 ] && [ ! -f "$flag" ]; then
  : > "$flag"
  "$real" -S "$sock" -f /dev/null respawn-pane -k -t :opt 'echo theirs; exec sleep 300'
  "$real" -S "$sock" -f /dev/null set-option -p -t :opt remain-on-exit-format SENTINEL
fi
exec "$real" "$@"
`
		if err := os.WriteFile(proxy, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		server, err := tmux.NewServer(tmux.ServerOptions{
			Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
			ProcessEnvironment: append(base.ProcessEnvironment(),
				"LT_REAL_TMUX="+base.Executable(),
				"LT_SOCK="+base.SocketPath(),
				"LT_ONCE="+filepath.Join(t.TempDir(), "once")),
		})
		if err != nil {
			t.Fatal(err)
		}
		session := mustRealSnapshot(t, server).Sessions()[0]
		running, err := session.Start(ctx, "echo mine; exec sleep 300", tmux.RunOptions{WindowName: "opt"})
		if !errors.Is(err, tmux.ErrProgramReplaced) || running != nil {
			t.Fatalf("Start() = (%v, %v), want (nil, ErrProgramReplaced)", running, err)
		}
		if live := len(paneProcesses(t, base)); live != 2 {
			t.Fatalf("%d panes run, want session pane and replacement", live)
		}
		got := mustRealCommand(t, base, "show-options", "-p", "-v", "-t", ":opt", "remain-on-exit-format").Stdout
		if len(got) != 1 || got[0] != "SENTINEL" {
			t.Fatalf("replacement remain-on-exit-format = %q, want [SENTINEL]", got)
		}
	})

	t.Run("after-list-panes respawn before Refresh", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
		defer cancel()
		base := tmuxtest.NewServer(ctx, t)
		proxy := filepath.Join(t.TempDir(), "tmux")
		// Wait for the launched fast command to exit right before Start's
		// pane.Refresh list-panes call, then respawn it to a dead replacement
		// with the same exit status 7 so only receivedLaunchCommand catches it.
		script := `#!/bin/sh
real="$LT_REAL_TMUX"
sock="$LT_SOCK"
flag="$LT_ONCE"
is_list=0
for a in "$@"; do
  [ "$a" = "list-panes" ] && is_list=1
done
if [ "$is_list" = 1 ] && [ ! -f "$flag" ]; then
  if "$real" -S "$sock" -f /dev/null display-message -p -t :fast '#{pane_start_command}' 2>/dev/null | grep -q 'echo mine'; then
    : > "$flag"
    for _ in $(seq 1 40); do
      d=$("$real" -S "$sock" -f /dev/null display-message -p -t :fast '#{pane_dead}' 2>/dev/null)
      [ "$d" = "1" ] && break
      sleep 0.02
    done
    "$real" -S "$sock" -f /dev/null respawn-pane -k -t :fast 'echo other; exit 7'
    for _ in $(seq 1 40); do
      d=$("$real" -S "$sock" -f /dev/null display-message -p -t :fast '#{pane_dead}' 2>/dev/null)
      [ "$d" = "1" ] && break
      sleep 0.02
    done
  fi
fi
exec "$real" "$@"
`
		if err := os.WriteFile(proxy, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		server, err := tmux.NewServer(tmux.ServerOptions{
			Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
			ProcessEnvironment: append(base.ProcessEnvironment(),
				"LT_REAL_TMUX="+base.Executable(),
				"LT_SOCK="+base.SocketPath(),
				"LT_ONCE="+filepath.Join(t.TempDir(), "once")),
		})
		if err != nil {
			t.Fatal(err)
		}
		session := mustRealSnapshot(t, server).Sessions()[0]
		running, err := session.Start(ctx, "echo mine; exit 7", tmux.RunOptions{WindowName: "fast"})
		if !errors.Is(err, tmux.ErrProgramReplaced) || running != nil {
			t.Fatalf("Start() = (%v, %v), want (nil, ErrProgramReplaced)", running, err)
		}
		if live := len(mustRealCommand(t, base, "list-panes", "-a", "-F", "#{pane_id}").Stdout); live != 2 {
			t.Fatalf("%d panes remain, want session pane and replacement", live)
		}
	})
}

// TestWaitPersistsReplacedAndGuardsBothStages checks sticky ErrProgramReplaced
// across repeated Wait/Kill calls and verifies both startChanged guards.
//
//libtmux:real-tmux
func TestWaitPersistsReplacedAndGuardsBothStages(t *testing.T) {
	t.Run("sticky after bare respawn exits", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
		defer cancel()
		server := tmuxtest.NewServer(ctx, t)
		session := mustRealSnapshot(t, server).Sessions()[0]
		flag := filepath.Join(t.TempDir(), "second")
		running, err := session.Start(ctx, "sh -c 'if [ -f "+flag+" ]; then echo other; sleep 0.4; exit 42; else sleep 300; fi'", tmux.RunOptions{WindowName: "sticky"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flag, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Bare respawn keeps pane_start_command identical, so once the
		// replacement exits on 3.8+, only the persisted replaced flag stops a
		// second Wait from returning exit 42 and removing the pane.
		mustRealCommand(t, server, "respawn-pane", "-k", "-t", running.Pane().ID().String())
		if _, err := running.Wait(ctx); !errors.Is(err, tmux.ErrProgramReplaced) {
			t.Fatalf("first Wait() = %v, want ErrProgramReplaced", err)
		}
		time.Sleep(700 * time.Millisecond)
		if res, err := running.Wait(ctx); !errors.Is(err, tmux.ErrProgramReplaced) || res.Status == 42 {
			t.Fatalf("second Wait() = (%+v, %v), want ErrProgramReplaced", res, err)
		}
		if err := running.Kill(ctx); err != nil {
			t.Fatalf("Kill() after replaced = %v, want nil", err)
		}
		if got := mustRealCommand(t, server, "list-panes", "-a", "-F", "#{pane_id}").Stdout; !slices.Contains(got, running.Pane().ID().String()) {
			t.Fatalf("replacement pane %s was removed; panes = %q", running.Pane().ID(), got)
		}
	})

	t.Run("waitForExit detects live respawn before pane-died", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		server := tmuxtest.NewServer(ctx, t)
		session := mustRealSnapshot(t, server).Sessions()[0]
		running, err := session.Start(ctx, "exec sleep 300", tmux.RunOptions{WindowName: "poll"})
		if err != nil {
			t.Fatal(err)
		}
		mustRealCommand(t, server, "respawn-pane", "-k", "-t", running.Pane().ID().String(), "echo other; exec sleep 300")
		if res, err := running.Wait(ctx); !errors.Is(err, tmux.ErrProgramReplaced) || len(res.Lines) != 0 {
			t.Fatalf("Wait() = (%+v, %v), want ErrProgramReplaced and no screen", res, err)
		}
		if live := len(paneProcesses(t, server)); live != 2 {
			t.Fatalf("%d panes run, want session pane and replacement", live)
		}
	})

	t.Run("finish startChanged catches dead replacement before Refresh", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
		defer cancel()
		base := tmuxtest.NewServer(ctx, t)
		armed := filepath.Join(t.TempDir(), "armed")
		once := filepath.Join(t.TempDir(), "once")
		proxy := filepath.Join(t.TempDir(), "tmux")
		script := `#!/bin/sh
real="$LT_REAL_TMUX"
sock="$LT_SOCK"
armed="$LT_ARMED"
once="$LT_ONCE"
is_list=0
for a in "$@"; do
  [ "$a" = "list-panes" ] && is_list=1
done
if [ "$is_list" = 1 ] && [ -f "$armed" ] && [ ! -f "$once" ]; then
  st=$("$real" -S "$sock" -f /dev/null display-message -p -t :fchg '#{pane_dead_status}' 2>/dev/null)
  if [ -n "$st" ]; then
    : > "$once"
    "$real" -S "$sock" -f /dev/null respawn-pane -k -t :fchg 'echo other; exit 42'
    for _ in $(seq 1 100); do
      d=$("$real" -S "$sock" -f /dev/null display-message -p -t :fchg '#{pane_dead}' 2>/dev/null)
      [ "$d" = "1" ] && break
      sleep 0.02
    done
  fi
fi
exec "$real" "$@"
`
		if err := os.WriteFile(proxy, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		server, err := tmux.NewServer(tmux.ServerOptions{
			Binary: proxy, SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
			ProcessEnvironment: append(base.ProcessEnvironment(),
				"LT_REAL_TMUX="+base.Executable(),
				"LT_SOCK="+base.SocketPath(),
				"LT_ARMED="+armed,
				"LT_ONCE="+once),
		})
		if err != nil {
			t.Fatal(err)
		}
		session := mustRealSnapshot(t, server).Sessions()[0]
		// Sleep 0.15s so Start's Refresh finishes before the pane dies; arm
		// the proxy right after Start returns, then let pane-died wake Wait
		// and trigger finish()'s Refresh.
		running, err := session.Start(ctx, "echo mine; sleep 0.15; exit 7", tmux.RunOptions{WindowName: "fchg"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(armed, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := running.Wait(ctx)
		if !errors.Is(err, tmux.ErrProgramReplaced) || len(res.Lines) != 0 {
			t.Fatalf("Wait() = (%+v, %v), want ErrProgramReplaced and no screen", res, err)
		}
		if live := len(mustRealCommand(t, base, "list-panes", "-a", "-F", "#{pane_id}").Stdout); live != 2 {
			t.Fatalf("%d panes remain, want session pane and replacement", live)
		}
	})
}

// TestRunReturnsKnownExitBesideNonstopWriter verifies that a recorded exit
// status returns promptly while a background child keeps writing, and waits
// for a user's pipe-pane to drain when pane_pipe=1 and pane_dead=0.
//
//libtmux:real-tmux
func TestRunReturnsKnownExitBesideNonstopWriter(t *testing.T) {
	t.Run("nonstop writer", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		server := tmuxtest.NewServer(ctx, t)
		session := mustRealSnapshot(t, server).Sessions()[0]
		started := time.Now()
		res, err := session.Run(ctx, "timeout -s KILL 8 yes bg >/dev/tty 2>&1 & sleep 0.3; exit 7", tmux.RunOptions{})
		if err != nil || res.Status != 7 {
			t.Fatalf("Run() after %v = (%+v, %v), want status 7", time.Since(started), res, err)
		}
		if elapsed := time.Since(started); elapsed > 3*time.Second {
			t.Fatalf("Run() took %v, expected prompt return once exit status was recorded", elapsed)
		}
	})

	t.Run("user pipe-pane drains", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		server := tmuxtest.NewServer(ctx, t)
		// Before 3.7, Start installs its own compatibility pipe.
		tmuxtest.RequireVersion(ctx, t, server, "3.7")
		session := mustRealSnapshot(t, server).Sessions()[0]
		logFile := filepath.Join(t.TempDir(), "pipe.log")
		running, err := session.Start(ctx, "sleep 0.3; seq 1 20000; exit 7", tmux.RunOptions{})
		if err != nil {
			t.Fatal(err)
		}
		mustRealCommand(t, server, "pipe-pane", "-t", running.Pane().ID().String(),
			"perl -ne 'BEGIN{$|=1} print; select(undef,undef,undef,0.00005)' >> "+logFile)
		res, err := running.Wait(ctx)
		if err != nil || res.Status != 7 {
			t.Fatalf("Wait() = (%+v, %v), want status 7", res, err)
		}
		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		// Wait for pane_dead=0 && pane_pipe=1 to drain before kill-pane runs.
		// Once tmux finishes writing into the pipe's kernel buffer, it sets
		// pane_dead=1 (even before the reader drains the final buffered rows),
		// so assert substantially more than an immediate return (~1600 rows).
		if lines := strings.Count(string(data), "\n"); lines < 8000 {
			t.Fatalf("user pipe-pane captured %d lines, want >= 8000", lines)
		}
	})
}

// TestRunCleanupPreservesJoinedUserPane verifies that Session.Run cleanup
// removes only its own pane and keeps user panes joined into its window.
//
//libtmux:real-tmux
func TestRunCleanupPreservesJoinedUserPane(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	keep, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "keep", Command: "exec sleep 300"})
	if err != nil {
		t.Fatal(err)
	}
	userPane := mustRealCommand(t, server, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", keep.ID().String(), "exec sleep 300").Stdout[0]
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-new-window",
		"join-pane -d -s "+userPane)
	res, err := session.Run(ctx, "echo done; exit 7", tmux.RunOptions{})
	mustRealCommand(t, server, "set-hook", "-gu", "after-new-window")
	if err != nil || res.Status != 7 {
		t.Fatalf("Run() = (%+v, %v), want status 7", res, err)
	}
	panes := mustRealCommand(t, server, "list-panes", "-a", "-F", "#{pane_id}").Stdout
	if !slices.Contains(panes, userPane) {
		t.Fatalf("joined user pane %s was destroyed; panes = %q", userPane, panes)
	}
}

// TestRunCaptureSurvivesSlowPrintingHookOn37c verifies that finish() does not
// kill capture-pane at a library-chosen 10s limit when the caller allows 30s.
//
//libtmux:real-tmux
func TestRunCaptureSurvivesSlowPrintingHookOn37c(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	ver, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v35, err := tmux.ParseVersion("3.5")
	if err != nil {
		t.Fatal(err)
	}
	v38, err := tmux.ParseVersion("3.8")
	if err != nil {
		t.Fatal(err)
	}
	if !ver.AtLeast(v35) || ver.AtLeast(v38) {
		t.Skipf("client-kill hook crash affects tmux 3.5..3.7c, got %s", ver)
	}
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-capture-pane", "run-shell 'sleep 11; echo saved'")
	res, err := session.Run(ctx, "echo ok; exit 7", tmux.RunOptions{})
	mustRealCommand(t, server, "set-hook", "-gu", "after-capture-pane")
	if err != nil || res.Status != 7 {
		t.Fatalf("Run() = (%+v, %v), want status 7", res, err)
	}
	time.Sleep(time.Second)
	if alive, err := server.IsAlive(ctx); err != nil || !alive {
		t.Fatalf("server died after slow printing hook: alive=%v err=%v", alive, err)
	}
}

// TestFailedStartCleanupSurvivesSlowPrintingHookOn37c verifies that
// newPlaceholder does not kill its kill-pane client after 2s on Start/Run when
// a failed start runs beside a slow printing or failing after-kill-pane hook.
//
//libtmux:real-tmux
func TestFailedStartCleanupSurvivesSlowPrintingHookOn37c(t *testing.T) {
	for _, job := range []string{"sleep 3; echo saved", "sleep 3; exit 1"} {
		t.Run(job, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			server := tmuxtest.NewServer(ctx, t)
			ver, err := server.Version(ctx)
			if err != nil {
				t.Fatal(err)
			}
			v35, err := tmux.ParseVersion("3.5")
			if err != nil {
				t.Fatal(err)
			}
			v38, err := tmux.ParseVersion("3.8")
			if err != nil {
				t.Fatal(err)
			}
			if !ver.AtLeast(v35) || ver.AtLeast(v38) {
				t.Skipf("client-kill hook crash affects tmux 3.5..3.7c, got %s", ver)
			}
			session := mustRealSnapshot(t, server).Sessions()[0]
			mustRealCommand(t, server, "set-hook", "-g", "after-new-window", "run-shell 'exit 1'")
			mustRealCommand(t, server, "set-hook", "-g", "after-kill-pane", "run-shell '"+job+"'")
			running, err := session.Start(ctx, "echo ok; exit 7", tmux.RunOptions{})
			mustRealCommand(t, server, "set-hook", "-gu", "after-new-window")
			mustRealCommand(t, server, "set-hook", "-gu", "after-kill-pane")
			if err == nil || running != nil {
				t.Fatalf("Start() = (%v, %v), want (nil, error)", running, err)
			}
			time.Sleep(time.Second)
			if alive, err := server.IsAlive(ctx); err != nil || !alive {
				t.Fatalf("server died after failed-start cleanup hook: alive=%v err=%v", alive, err)
			}
		})
	}
}

// TestRunHandlesPaneDeadFlipAfterDrain verifies that checkStillEnded accepts
// pane_dead flipping 0 -> 1 (and pane_pid clearing on 3.8+) after Refresh saw
// a recorded exit while a short-lived writing child drained.
//
//libtmux:real-tmux
func TestRunHandlesPaneDeadFlipAfterDrain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-capture-pane", "run-shell 'sleep 1.2'")
	defer mustRealCommand(t, server, "set-hook", "-gu", "after-capture-pane")
	res, err := session.Run(ctx, "sh -c '(timeout -s KILL 0.6 yes bg >/dev/tty 2>&1) & sleep 0.2; exit 7'", tmux.RunOptions{})
	if err != nil || res.Status != 7 {
		t.Fatalf("Run() = (%+v, %v), want status 7", res, err)
	}
	if panes := mustRealCommand(t, server, "list-panes", "-a", "-F", "#{pane_id}").Stdout; len(panes) != 1 {
		t.Fatalf("panes remaining = %q, want only session pane", panes)
	}
}

// TestCheckStillEndedCatchesBackslashDrainRespawn verifies that on tmux 3.5+,
// checkStillEnded still compares pane_start_command for a draining command
// (pane_dead=0, non-empty pane_pid) containing a literal backslash.
//
//libtmux:real-tmux
func TestCheckStillEndedCatchesBackslashDrainRespawn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.5")
	session := mustRealSnapshot(t, server).Sessions()[0]
	mustRealCommand(t, server, "set-hook", "-g", "after-capture-pane",
		`if-shell -F -t ":bslash" "#{==:#{pane_dead_status},7}" "respawn-pane -k -t :bslash 'echo other; exit 7' ; run-shell 'sleep 0.2'"`)
	defer mustRealCommand(t, server, "set-hook", "-gu", "after-capture-pane")
	res, err := session.Run(ctx, `sh -c '(timeout -s KILL 4 yes bg >/dev/tty 2>&1) & printf "a\\b\n"; sleep 0.2; exit 7'`, tmux.RunOptions{WindowName: "bslash"})
	if !errors.Is(err, tmux.ErrProgramReplaced) || len(res.Lines) != 0 {
		t.Fatalf("Run() = (%+v, %v), want ErrProgramReplaced and no screen", res, err)
	}
	if panes := mustRealCommand(t, server, "list-panes", "-a", "-F", "#{pane_id}").Stdout; len(panes) != 2 {
		t.Fatalf("panes remaining = %q, want session pane and replacement", panes)
	}
}

// paneProcesses returns the process ID of each live pane on server.
func paneProcesses(t *testing.T, server tmux.Server) map[tmux.PaneID]string {
	t.Helper()
	processes := map[tmux.PaneID]string{}
	for _, line := range mustRealCommand(t, server, "list-panes", "-a", "-F", "#{pane_id} #{pane_pid} #{pane_dead}").Stdout {
		if fields := strings.Fields(line); len(fields) == 3 && fields[2] == "0" {
			processes[tmux.PaneID(fields[0])] = fields[1]
		}
	}
	return processes
}

// A context can end after tmux made the pane, or started the program in it, and
// before the start has heard so. The tmux here holds that answer back.
//
//libtmux:real-tmux
func TestManagedProgramCanceledStartRemovesThePaneItHasYetToHearOf(t *testing.T) {
	for _, test := range []struct{ name, held string }{
		{"the window was created", "new-window"},
		{"the program was launched", "wait-for -E -l pane-created"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, stop := context.WithTimeout(t.Context(), hangguard.Wait)
			defer stop()
			base := tmuxtest.NewServer(parent, t)
			tmuxtest.RequireVersion(parent, t, base, "3.8")
			server, answered := holdingServer(t, base, test.held, `sleep 0.5; printf '%s\n' "$output"; exit $status`)
			session := mustRealSnapshot(t, server).Sessions()[0]
			ctx := cancelOnceAnswered(parent, t, answered)
			running, err := session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
			if running == nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("StartProgram() = (%v, %v), want a handle and context.Canceled", running, err)
			}
			if panes := mustRealSnapshot(t, base).Panes(); len(panes) != 1 || panes[0].ID() == running.Pane().ID() {
				t.Errorf("panes after the canceled start of pane %s = %v, want the session's own", running.Pane().ID(), panes)
			}
		})
	}
}

// A tmux that does not answer must not hold a start long after its deadline,
// and the error names that deadline, not the wait that followed it.
//
//libtmux:real-tmux
func TestManagedProgramStartGivesUpOnAHeldAnswer(t *testing.T) {
	for _, test := range []struct {
		name, held string
		launched   bool
	}{
		{"the window is created", "new-window", false},
		{"the program is launched", "wait-for -E -l pane-created", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := tmuxtest.NewServer(t.Context(), t)
			tmuxtest.RequireVersion(t.Context(), t, base, "3.8")
			server, answered := holdingServer(t, base, test.held, "exec sleep 90")
			session := mustRealSnapshot(t, server).Sessions()[0]
			type started struct {
				running *tmux.Running
				err     error
			}
			// Long enough for a busy machine to reach the held command.
			const timeout = 5 * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			returned := make(chan started, 1)
			go func() {
				running, err := session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
				returned <- started{running, err}
			}()
			var start started
			select {
			case start = <-returned:
			case <-time.After(timeout + hangguard.Wait):
				t.Fatalf("StartProgram() still waits %v after its deadline", hangguard.Wait)
			}
			if _, err := os.Stat(answered); err != nil {
				t.Fatalf("StartProgram() ended before tmux ran %q: %v", test.held, start.err)
			}
			if !errors.Is(start.err, context.DeadlineExceeded) || errors.Is(start.err, context.Canceled) {
				t.Errorf("StartProgram() error = %v, want only %v", start.err, context.DeadlineExceeded)
			}
			if (start.running != nil) != test.launched {
				t.Errorf("StartProgram() handle = %v, want one: %t", start.running, test.launched)
			}
		})
	}
}

// A command that fails by itself after the context ended does not hide that.
//
//libtmux:real-tmux
func TestManagedProgramFailedStartNamesItsEndedContext(t *testing.T) {
	for _, held := range []string{"new-window", "wait-for -E -l pane-created"} {
		t.Run(held, func(t *testing.T) {
			parent, stop := context.WithTimeout(t.Context(), hangguard.Wait)
			defer stop()
			base := tmuxtest.NewServer(parent, t)
			tmuxtest.RequireVersion(parent, t, base, "3.8")
			server, answered := holdingServer(t, base, held, "sleep 0.5; exit 1")
			session := mustRealSnapshot(t, server).Sessions()[0]
			ctx := cancelOnceAnswered(parent, t, answered)
			_, err := session.StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
			if !errors.Is(err, context.Canceled) || !errors.Is(err, tmux.ErrCommand) {
				t.Errorf("StartProgram() error = %v, want %v and %v", err, context.Canceled, tmux.ErrCommand)
			}
		})
	}
}

//libtmux:real-tmux
func TestManagedProgramCanceledStartRemovesOnlyItsOwnPane(t *testing.T) {
	parent, stop := context.WithTimeout(t.Context(), time.Minute)
	defer stop()
	base := tmuxtest.NewServer(parent, t)
	tmuxtest.RequireVersion(parent, t, base, "3.8")
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// The first wait-for to succeed confirms the launch. Ending ctx there
	// fails the read of the pane that follows, and the start cleans up.
	var armed atomic.Bool
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: base.SocketPath(), ConfigFile: base.ConfigFile(),
		ProcessEnvironment: base.ProcessEnvironment(),
		CommandObserver: func(trace tmux.CommandTrace) {
			if armed.Load() && trace.Subcommand == "wait-for" && trace.Err == nil && trace.ExitCode == 0 {
				cancel()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := server.Sessions(parent)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %v %v", sessions, err)
	}
	paneIDs := func() []tmux.PaneID {
		var ids []tmux.PaneID
		for _, pane := range mustRealSnapshot(t, base).Panes() {
			ids = append(ids, pane.ID())
		}
		return ids
	}
	before := paneIDs()

	armed.Store(true)
	running, err := sessions[0].StartProgram(ctx, "sleep", []string{"300"}, tmux.RunOptions{})
	armed.Store(false)
	if running == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("StartProgram() = (%v, %v), want a handle and context.Canceled", running, err)
	}
	if running.Pane().ID() == "" {
		t.Error("the failed start names no pane to inspect")
	}
	if after := paneIDs(); !slices.Equal(after, before) {
		t.Errorf("panes after the canceled start = %v, want %v, the panes from before it", after, before)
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
			arguments := append([]string{"%s\n"}, want...)
			result, err := session.RunProgram(ctx, "printf", arguments, tmux.RunOptions{Keep: true})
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
