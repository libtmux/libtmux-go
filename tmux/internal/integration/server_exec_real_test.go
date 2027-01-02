//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestRunShellAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	version35, err := tmux.ParseVersion("3.5")
	if err != nil {
		t.Fatal(err)
	}
	version36, err := tmux.ParseVersion("3.6")
	if err != nil {
		t.Fatal(err)
	}
	version37, err := tmux.ParseVersion("3.7")
	if err != nil {
		t.Fatal(err)
	}

	if version.AtLeast(version35) {
		directory, evalErr := filepath.EvalSymlinks(t.TempDir())
		if evalErr != nil {
			t.Fatal(evalErr)
		}
		request := tmux.RunShellRequest{
			Command:        "printf '%s\\n' \"$PWD\"",
			StartDirectory: &directory,
		}
		want := directory
		if version.AtLeast(version37) {
			request.Command = "printf '%s:%s:%s\\n' '#{1}' '#{2}' \"$PWD\""
			request.Args = []string{"alpha", "beta"}
			want = "alpha:beta:" + directory
		}
		output, runErr := server.RunShell(ctx, request)
		if runErr != nil {
			t.Fatalf("RunShell() error = %v", runErr)
		}
		if !slices.Contains(output, want) {
			t.Fatalf("RunShell() = %#v, want line %q", output, want)
		}
	}

	if version.AtLeast(version36) {
		output, runErr := server.RunShell(ctx, tmux.RunShellRequest{
			Command:    "printf 'stdout\\n'; printf 'stderr\\n' >&2",
			ShowStderr: true,
		})
		if runErr != nil {
			t.Fatalf("RunShell(ShowStderr) error = %v", runErr)
		}
		if !slices.Contains(output, "stdout") || !slices.Contains(output, "stderr") {
			t.Fatalf("RunShell(ShowStderr) = %#v, want stdout and stderr", output)
		}
	}

	background, err := server.RunShell(ctx, tmux.RunShellRequest{
		Command:    "true",
		Background: true,
	})
	if err != nil {
		t.Fatalf("RunShell(background) error = %v", err)
	}
	if background != nil {
		t.Fatalf("RunShell(background) = %#v, want nil", background)
	}
}

func TestRunShellExitSevenRemainsCompletedOutput(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	version35, err := tmux.ParseVersion("3.5")
	if err != nil {
		t.Fatal(err)
	}
	output, err := server.RunShell(ctx, tmux.RunShellRequest{Command: "exit 7"})
	if !version.AtLeast(version35) {
		if !errors.Is(err, tmux.ErrVersionTooLow) {
			t.Fatalf("unsupported captured shell output: %q %v", output, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("RunShell(exit 7) error = %v", err)
	}
	if !slices.Equal(output, []string{"'exit 7' returned 7"}) {
		t.Fatalf("RunShell(exit 7) = %#v, want tmux completion output", output)
	}
}

func TestCommandKillDoesNotWaitForShellExit(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if version.String() != "3.5" {
		t.Skipf("the kill-job fixture needs tmux 3.5's default-shell behavior, found %s", version)
	}
	snapshot := mustRealSnapshot(t, server)
	session := snapshot.Sessions()[0]
	running, err := session.Start(ctx, "sleep 30", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}

	quote := func(value string) string {
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
	}
	shell := filepath.Join(t.TempDir(), "kill-shell")
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in *'kill -s KILL --'*) ;; *) exec /bin/sh "$@" ;; esac
/bin/sh "$@"
%s -S %s wait-for -S kill-dispatched
%s -S %s wait-for release-kill-job
`,
		quote(server.Executable()), quote(server.SocketPath()),
		quote(server.Executable()), quote(server.SocketPath()))
	if err := os.WriteFile(shell, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := session.EditOptions().SetDefaultShell(ctx, shell); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer cleanupCancel()
		_ = server.WaitFor(cleanupCtx, tmux.WaitForRequest{
			Channel: "release-kill-job", Mode: tmux.WaitForModeSignal,
		})
	})

	killCtx, cancelKill := context.WithTimeout(ctx, hangguard.Wait)
	defer cancelKill()
	killed := make(chan error, 1)
	go func() { killed <- running.Kill(killCtx) }()
	if err := server.WaitFor(ctx, tmux.WaitForRequest{Channel: "kill-dispatched"}); err != nil {
		t.Fatal(err)
	}
	if err := <-killed; err != nil {
		t.Fatalf("Kill() waited for the dispatch job: %v", err)
	}
	result, err := running.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Signal != os.Kill {
		t.Fatalf("Wait() signal = %v, want os.Kill; result = %+v", result.Signal, result)
	}
}

func TestCommandKillSparesOtherPanesOnceItsPaneIsGone(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*hangguard.Wait)
	defer cancel()
	session := mustRealSnapshot(t, server).Sessions()[0]

	// tmux resolves a run-shell target that no longer exists to the active
	// pane of the attached client's current window, which is this one.
	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{Command: "sleep 300", Attach: true})
	if err != nil {
		t.Fatal(err)
	}
	bystander, err := window.ResolveActivePane(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := bystander.EditOptions().SetRemainOnExit(ctx, tmux.RemainOnExitOn); err != nil {
		t.Fatal(err)
	}
	gone, err := session.Start(ctx, "sleep 300", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := session.Start(ctx, "sleep 300", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := gone.Pane().Kill(ctx); err != nil {
		t.Fatal(err)
	}
	attachControlClient(ctx, t, server, session)
	requireActiveInCurrentWindow(ctx, t, bystander)

	if err := gone.Kill(ctx); err != nil {
		t.Errorf("Kill() with its pane gone = %v, want nil", err)
	}
	// tmux starts the signal jobs in order, so the one above has run by the
	// time Wait reports this one.
	if err := live.Kill(ctx); err != nil {
		t.Fatalf("Kill() of a running command = %v", err)
	}
	if result, err := live.Wait(ctx); err != nil || result.Status != -1 {
		t.Fatalf("Wait() after Kill() = (%+v, %v), want a killed command", result, err)
	}
	requireRunningPane(ctx, t, bystander)
}

func TestCommandKillSparesAProcessThatReplacedItsCommand(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*hangguard.Wait)
	defer cancel()
	session := mustRealSnapshot(t, server).Sessions()[0]

	replaced, err := session.Start(ctx, "sleep 300", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := session.Start(ctx, "sleep 300", tmux.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := replaced.Pane().Respawn(ctx, tmux.RespawnRequest{Command: new("sleep 300"), Kill: true})
	if err != nil {
		t.Fatal(err)
	}

	if err := replaced.Kill(ctx); err != nil {
		t.Errorf("Kill() after a respawn of its pane = %v, want nil", err)
	}
	// tmux starts the signal jobs in order, so the one above has run by the
	// time Wait reports this one.
	if err := live.Kill(ctx); err != nil {
		t.Fatalf("Kill() of a running command = %v", err)
	}
	if result, err := live.Wait(ctx); err != nil || result.Status != -1 {
		t.Fatalf("Wait() after Kill() = (%+v, %v), want a killed command", result, err)
	}
	requireRunningPane(ctx, t, replacement)
}

// attachControlClient attaches a control-mode client to session and returns
// once the server lists it. It runs tmux itself because
// [tmuxtest.NewControlMode] skips the releases below 3.7.
func attachControlClient(ctx context.Context, t *testing.T, server tmux.Server, session tmux.Session) {
	t.Helper()
	before, err := server.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := exec.Command(testTmuxBinary(t),
		"-S", server.SocketPath(), "-f", server.ConfigFile(),
		"-C", "attach-session", "-t", session.ID().String())
	// The pipe holds the client's input open, and so the client attached,
	// until Wait closes it.
	if _, err := client.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("start the control client: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("stop the control client: %v", err)
		}
		// Wait reaps the client and reports the kill as its exit.
		if err := client.Wait(); err != nil {
			if _, exited := errors.AsType[*exec.ExitError](err); !exited {
				t.Errorf("reap the control client: %v", err)
			}
		}
	})
	if err := tmuxtest.WaitFor(ctx, 20*time.Millisecond, func(ctx context.Context) (bool, error) {
		clients, err := server.Clients(ctx)
		return len(clients) > len(before), err
	}); err != nil {
		t.Fatalf("the control client never attached: %v", err)
	}
}

// requireActiveInCurrentWindow fails unless pane is where tmux resolves a
// target that no longer exists: the active pane of its session's current
// window.
func requireActiveInCurrentWindow(ctx context.Context, t *testing.T, pane tmux.Pane) {
	t.Helper()
	current, err := pane.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	paneActive, _ := current.Active()
	windowActive, _ := current.Formats().WindowActive()
	if !paneActive || !windowActive {
		t.Fatalf("pane %s: active = %v, in the current window = %v; want both", pane.ID(), paneActive, windowActive)
	}
}

// requireRunningPane fails when the process in pane has ended.
func requireRunningPane(ctx context.Context, t *testing.T, pane tmux.Pane) {
	t.Helper()
	current, err := pane.Refresh(ctx)
	if err != nil {
		t.Fatalf("pane %s is gone: %v", pane.ID(), err)
	}
	if dead, _ := current.Dead(); dead {
		signal, _ := current.DeadSignal()
		t.Errorf("the process in pane %s was never the handle's, and it ended on signal %q", pane.ID(), signal)
	}
}

func TestWaitForSignalLockUnlockAndCancellation(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)

	t.Run("signal", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer cancel()
		waited := make(chan error, 1)
		go func() {
			waited <- server.WaitFor(ctx, tmux.WaitForRequest{Channel: "phase6-signal"})
		}()
		if err := server.WaitFor(ctx, tmux.WaitForRequest{
			Channel: "phase6-signal",
			Mode:    tmux.WaitForModeSignal,
		}); err != nil {
			t.Fatalf("WaitFor(signal) error = %v", err)
		}
		if err := <-waited; err != nil {
			t.Fatalf("WaitFor(wait) error = %v", err)
		}
	})

	t.Run("lock and unlock", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer cancel()
		request := tmux.WaitForRequest{Channel: "phase6-lock", Mode: tmux.WaitForModeLock}
		if err := server.WaitFor(ctx, request); err != nil {
			t.Fatalf("first WaitFor(lock) error = %v", err)
		}
		locked := make(chan error, 1)
		go func() { locked <- server.WaitFor(ctx, request) }()
		if err := server.WaitFor(ctx, tmux.WaitForRequest{
			Channel: "phase6-lock",
			Mode:    tmux.WaitForModeUnlock,
		}); err != nil {
			t.Fatalf("WaitFor(unlock) error = %v", err)
		}
		if err := <-locked; err != nil {
			t.Fatalf("second WaitFor(lock) error = %v", err)
		}
		if err := server.WaitFor(ctx, tmux.WaitForRequest{
			Channel: "phase6-lock",
			Mode:    tmux.WaitForModeUnlock,
		}); err != nil {
			t.Fatalf("final WaitFor(unlock) error = %v", err)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		err := server.WaitFor(ctx, tmux.WaitForRequest{Channel: "phase6-cancel"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WaitFor(cancel) error = %v, want context deadline", err)
		}
	})
}

func TestIfShellAndSourceFileAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	otherwise := "set-option -g @phase6_if no"
	if err := server.IfShell(ctx, tmux.IfShellRequest{
		ShellCommand: "false",
		ThenCommand:  "set-option -g @phase6_if yes",
		ElseCommand:  &otherwise,
	}); err != nil {
		t.Fatalf("IfShell() error = %v", err)
	}
	result, err := server.Cmd(ctx, "show-options", "-gv", "@phase6_if")
	if err != nil || !slices.Equal(result.Stdout, []string{"no"}) {
		t.Fatalf("show if-shell option = (%#v, %v), want no", result, err)
	}

	configuration := filepath.Join(t.TempDir(), "phase6.conf")
	if err := os.WriteFile(configuration, []byte("set-option -g @phase6_source yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := server.SourceFile(ctx, tmux.SourceFileRequest{Path: configuration}); err != nil {
		t.Fatalf("SourceFile() error = %v", err)
	}
	result, err = server.Cmd(ctx, "show-options", "-gv", "@phase6_source")
	if err != nil || !slices.Equal(result.Stdout, []string{"yes"}) {
		t.Fatalf("show sourced option = (%#v, %v), want yes", result, err)
	}

	missing := filepath.Join(t.TempDir(), "missing.conf")
	if err := server.SourceFile(ctx, tmux.SourceFileRequest{Path: missing, Quiet: true}); err != nil {
		t.Fatalf("SourceFile(quiet missing) error = %v", err)
	}

	invalid := filepath.Join(t.TempDir(), "invalid.conf")
	if err := os.WriteFile(
		invalid,
		[]byte("set-option -g @phase6_parse after\nwibble\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	result, err = server.Cmd(ctx, "set-option", "-g", "@phase6_parse", "before")
	if err != nil || result.ExitCode != 0 || len(result.Stderr) != 0 {
		t.Fatalf("set parse-only sentinel = (%#v, %v)", result, err)
	}
	raw, err := server.Cmd(ctx, "source-file", "-n", invalid)
	if err != nil || raw.ExitCode == 0 || len(raw.Stderr) != 0 ||
		!strings.Contains(strings.Join(raw.Stdout, "\n"), "unknown command: wibble") {
		t.Fatalf("raw parse-only syntax failure = (%#v, %v)", raw, err)
	}
	if err := server.SourceFile(ctx, tmux.SourceFileRequest{
		Path:      invalid,
		ParseOnly: true,
	}); err != nil {
		t.Fatalf("SourceFile(parse invalid) error = %v, want nil for stdout-only failure", err)
	}
	result, err = server.Cmd(ctx, "show-options", "-gv", "@phase6_parse")
	if err != nil || !slices.Equal(result.Stdout, []string{"before"}) {
		t.Fatalf("parse-only sentinel = (%#v, %v), want before", result, err)
	}
}

func TestSourceFilePreservesTerminalSemicolonPathAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	configuration := filepath.Join(t.TempDir(), "terminal.conf;")
	if err := os.WriteFile(configuration, []byte("set-option -g @phase6_semicolon yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := server.SourceFile(ctx, tmux.SourceFileRequest{Path: configuration}); err != nil {
		t.Fatalf("SourceFile() error = %v", err)
	}
	result, err := server.Cmd(ctx, "show-options", "-gv", "@phase6_semicolon")
	if err != nil || !slices.Equal(result.Stdout, []string{"yes"}) {
		t.Fatalf("show sourced option = (%#v, %v), want yes", result, err)
	}
}

// TestRunShellTreatsLeadingDashCommandAsPositionalAgainstRealTmux proves the
// run-shell "--" guard against a live tmux. Without it, tmux's own argument
// parser reads a Command beginning with "-" as run-shell's own flags and
// refuses it before any shell ever runs, which is what the raw control below
// reproduces: a synchronous parse failure from tmux's own arguments.c, the
// same on every supported version because it happens before a job exists.
//
// The command itself still can't run cleanly here: /bin/sh -c rejects a "-c"
// operand that itself starts with "-" as a shell invocation option, a
// limitation of the shell tmux execs and orthogonal to tmux's own argument
// parsing. tmux reports that job failure as `'<cmd>' returned <n>`
// (cmd-run-shell.c) - proof it reached a real job verbatim - but only when
// that message reaches the caller: tmux 3.3 through 3.4 send it to whatever
// pane cmd_find_from_nothing resolves instead (window_copy_add), a
// regression introduced between 3.2a and 3.3 and restored in 3.5 (fb37d52d,
// "Restore previous behaviour or writing to stdout if available"), so
// RunShell's own returned output is empty there even though the job ran and
// exited zero. What holds on every version, 3.2a through the latest, is
// that the guarded call completes with no error - the same signal a client
// gets whether the job's message came back or was captured by a pane - while
// the unguarded control above always fails before any job exists. The output
// text itself is checked only from tmux 3.5 onward, where it is delivered.
func TestRunShellTreatsLeadingDashCommandAsPositionalAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}

	const command = "-not-a-flag || true"

	// Control: the same command without the "--" guard is parsed as flags by
	// tmux itself, and fails before a shell ever runs.
	raw, err := server.Cmd(ctx, "run-shell", command)
	if err != nil || raw.ExitCode == 0 || slices.ContainsFunc(raw.Stdout, func(line string) bool {
		return strings.Contains(line, "returned")
	}) {
		t.Fatalf("unguarded run-shell = (%#v, %v), want a parse failure with no job output", raw, err)
	}

	output, err := server.RunShell(ctx, tmux.RunShellRequest{Command: command})
	if !version.AtLeast(mustPaneModeVersion(t, "3.5")) {
		if !errors.Is(err, tmux.ErrVersionTooLow) {
			t.Fatalf("uncaptured foreground job = %q %v, want version refusal", output, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("RunShell() error = %v, want nil (the guard let a real job run)", err)
	}
	if len(output) == 0 {
		t.Fatalf("RunShell() output = %#v, want a job completion line", output)
	}
	if want := "'" + command + "' returned "; !strings.HasPrefix(output[len(output)-1], want) {
		t.Fatalf("RunShell() output tail = %q, want prefix %q", output[len(output)-1], want)
	}
}

// TestIfShellTreatsLeadingDashShellCommandAsPositionalAgainstRealTmux proves
// the if-shell "--" guard: one guard precedes ShellCommand, ThenCommand, and
// ElseCommand together, so a dash-prefixed condition is enough to show all
// three still land as positional operands.
//
// As with run-shell, /bin/sh -c cannot execute a condition that itself starts
// with "-", so the condition job exits nonzero for reasons of its own; that
// is still proof the guarded value reached a real job (and picked the else
// branch) rather than being refused by tmux before ever running one.
//
// Confirming the unguarded control set nothing has to avoid show-options'
// own reply to an unset user option, which is not the same on every version:
// tmux 3.2a answers an unrecognised name with a clean, empty success, while
// 3.3 and later answer it with "invalid option: <name>" and a nonzero exit.
// Both leave Stdout empty, which is the one thing checked here.
func TestIfShellTreatsLeadingDashShellCommandAsPositionalAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const shellCommand = "-not-a-flag || true"
	thenCommand := "set-option -g @phase6_dash then"
	elseCommand := "set-option -g @phase6_dash else"

	// Control: refused by tmux's own parser before either branch runs.
	raw, err := server.Cmd(ctx, "if-shell", shellCommand, thenCommand, elseCommand)
	if err != nil || raw.ExitCode == 0 {
		t.Fatalf("unguarded if-shell = (%#v, %v), want a parse failure", raw, err)
	}
	result, err := server.Cmd(ctx, "show-options", "-gv", "@phase6_dash")
	if err != nil || len(result.Stdout) != 0 {
		t.Fatalf("show if-shell option after unguarded call = (%#v, %v), want no stored value", result, err)
	}

	if err := server.IfShell(ctx, tmux.IfShellRequest{
		ShellCommand: shellCommand,
		ThenCommand:  thenCommand,
		ElseCommand:  &elseCommand,
	}); err != nil {
		t.Fatalf("IfShell() error = %v", err)
	}
	result, err = server.Cmd(ctx, "show-options", "-gv", "@phase6_dash")
	if err != nil || !slices.Equal(result.Stdout, []string{"else"}) {
		t.Fatalf(
			"show if-shell option = (%#v, %v), want else (the guarded condition ran and failed)",
			result, err,
		)
	}
}

// TestWaitForTreatsLeadingDashChannelAsPositionalAgainstRealTmux proves the
// wait-for "--" guard: a channel name is a bare positional argument on every
// mode, so an unguarded "-S -chan" is parsed as two flag clusters rather than
// a signal and its channel.
func TestWaitForTreatsLeadingDashChannelAsPositionalAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	raw, err := server.Cmd(ctx, "wait-for", "-S", "-dash-channel")
	if err != nil || raw.ExitCode == 0 {
		t.Fatalf("unguarded wait-for -S = (%#v, %v), want a parse failure", raw, err)
	}

	if err := server.WaitFor(ctx, tmux.WaitForRequest{
		Channel: "-dash-channel",
		Mode:    tmux.WaitForModeSignal,
	}); err != nil {
		t.Fatalf("WaitFor(signal) error = %v", err)
	}
	// tmux remembers a signal that arrived with no waiter, so a later plain
	// wait on the same channel returns at once instead of blocking.
	waitCtx, waitCancel := context.WithTimeout(ctx, hangguard.Wait)
	defer waitCancel()
	if err := server.WaitFor(waitCtx, tmux.WaitForRequest{Channel: "-dash-channel"}); err != nil {
		t.Fatalf("WaitFor(wait) error = %v, want the remembered signal to return at once", err)
	}
}
