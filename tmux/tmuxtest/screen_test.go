package tmuxtest_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

// The program's answer differs from what is typed, so the terminal's echo of
// the typing cannot satisfy the wait.
func TestRunInPaneReachesAnAssertionInFourLines(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "printf 'ready %s\\n' now; tr a-z A-Z")

	tmuxtest.WaitForText(ctx, t, pane, "ready now")
	tmuxtest.Type(ctx, t, pane, "a line for the program")
	tmuxtest.WaitForLine(ctx, t, pane, "A LINE FOR THE PROGRAM")
}

// tmux pads captures to pane height; Screen removes that padding.
func TestScreenDropsTmuxPadding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "printf 'first\\nsecond\\n'")
	tmuxtest.WaitForLine(ctx, t, pane, "second")

	screen := tmuxtest.Screen(ctx, t, pane)
	if len(screen) == 0 {
		t.Fatal("Screen() = no lines, want the pane's output")
	}
	if last := screen[len(screen)-1]; strings.TrimSpace(last) == "" {
		t.Fatalf("Screen() ends with a blank line: %#v", screen)
	}
	height, _ := pane.Height()
	if len(screen) >= height && height > 0 {
		t.Fatalf("Screen() = %d lines on a pane %d high, want only what was drawn",
			len(screen), height)
	}
}

// Type must send tmux syntax literally.
func TestTypeSendsCharactersTmuxWouldOtherwiseRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "true")
	tmuxtest.Type(ctx, t, pane, `printf 'semi ; dollar $HOME done\n'`)
	tmuxtest.WaitForText(ctx, t, pane, "semi ; dollar")
}

// TestWaitForScreenTakesAConditionOfItsOwn covers the general form, and that a
// caller's want string is what a failure would report.
func TestWaitForScreenTakesAConditionOfItsOwn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "printf 'one\\ntwo\\nthree\\n'")
	tmuxtest.WaitForScreen(ctx, t, pane, "three counted lines", func(screen []string) bool {
		counted := 0
		for _, line := range screen {
			if line == "one" || line == "two" || line == "three" {
				counted++
			}
		}
		return counted == 3
	})
}

// The failure a reader sees is the one the READMEs publish: the pane, what was
// wanted, and the screen the pane last held.
func TestWaitFailureReportsTheScreen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "printf 'loading widgets\\nconnecting\\n'; cat")
	tmuxtest.WaitForLine(ctx, t, pane, "connecting")

	want, err := os.ReadFile(filepath.Join("testdata", "wait-failure.txt"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, wait context.Context) {
		t.Helper()
		message, failed := captureFatal(t, func(stand testing.TB) {
			tmuxtest.WaitForText(wait, stand, pane, "ready")
		})
		if !failed {
			t.Fatal("WaitForText() on absent text did not fail the test")
		}
		if message+"\n" != string(want) {
			t.Errorf("failure message:\n%s\nwant the contents of testdata/wait-failure.txt:\n%s", message, want)
		}
	}
	t.Run("deadline", func(t *testing.T) {
		wait, cancelWait := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancelWait()
		check(t, wait)
	})
	t.Run("already canceled", func(t *testing.T) {
		wait, cancelWait := context.WithCancel(ctx)
		cancelWait()
		check(t, wait)
	})
	t.Run("pane gone", func(t *testing.T) {
		if err := pane.Kill(ctx); err != nil {
			t.Fatal(err)
		}
		wait, cancelWait := context.WithCancel(ctx)
		cancelWait()
		message, failed := captureFatal(t, func(stand testing.TB) {
			tmuxtest.WaitForText(wait, stand, pane, "ready")
		})
		if !failed || !strings.Contains(message, "pane screen unavailable") {
			t.Fatalf("capture failure = (%v, %q), want an unavailable screen", failed, message)
		}
	})
}

// TestWaitForScreenRejectsANilCondition keeps a caller's mistake a reported one
// rather than a wait that can never hold.
func TestWaitForScreenRejectsANilCondition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "true")
	if _, failed := captureFatal(t, func(stand testing.TB) {
		tmuxtest.WaitForScreen(ctx, stand, pane, "anything", nil)
	}); !failed {
		t.Fatal("WaitForScreen(nil) did not fail the test")
	}
}

// A command sent before the shell is ready may be dropped without an error.
func TestWaitForShellReadyPrecedesTheFirstCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	server := tmuxtest.NewServer(ctx, t)
	session := tmuxtest.NewSession(ctx, t, server, tmux.NewSessionRequest{})
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("ResolveActivePane() error = %v, want a pane", err)
	}

	tmuxtest.WaitForShellReady(ctx, t, pane)
	tmuxtest.Type(ctx, t, pane, "printf 'accepted\\n'")
	tmuxtest.WaitForLine(ctx, t, pane, "accepted")
}

// captureFatal runs body against a stand-in for t and returns the first fatal
// it reported, rather than letting that fatal end this test.
//
// It runs on a goroutine of its own because a real Fatal does not return: the
// stand-in ends its goroutine the way testing does, so a helper's code after
// its Fatal stays unreached here exactly as it would in a failing test.
func captureFatal(t *testing.T, body func(testing.TB)) (string, bool) {
	t.Helper()
	stand := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		body(stand)
	}()
	<-done
	return stand.message, stand.failed
}

// recordingTB records the first fatal reported to it instead of failing.
type recordingTB struct {
	testing.TB

	failed  bool
	message string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatal(args ...any) {
	r.record(fmt.Sprintln(args...))
}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.record(fmt.Sprintf(format, args...))
}

func (r *recordingTB) record(message string) {
	if !r.failed {
		r.failed = true
		r.message = message
	}
	runtime.Goexit()
}

// TypeAndWait returns after the command exits and its final output is visible.
func TestTypeAndWaitReturnsAfterTheCommandIsOver(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "true")
	tmuxtest.TypeAndWait(ctx, t, pane, "printf 'slow start\\n'; sleep 0.4; printf 'slow finish\\n'")

	screen := tmuxtest.Screen(ctx, t, pane)
	var finished bool
	for _, line := range screen {
		finished = finished || line == "slow finish"
	}
	if !finished {
		t.Fatalf("TypeAndWait() returned before the command's last line: %#v", screen)
	}
}

// TypeAndWait waits for completion, not success.
func TestTypeAndWaitReturnsForACommandThatFailed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pane := tmuxtest.RunInPane(ctx, t, "PS1=''")
	tmuxtest.TypeAndWait(ctx, t, pane, "printf 'before failing\\n'; false")
	tmuxtest.WaitForLine(ctx, t, pane, "before failing")
}

func TestTypeAndWaitAcceptsShellCommandEndings(t *testing.T) {
	for _, test := range []struct {
		name   string
		ending string
	}{
		{name: "plain"},
		{name: "semicolon", ending: ";"},
		{name: "inline comment", ending: " # operator note"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			pane := tmuxtest.RunInPane(ctx, t, "printf 'ready\\n'")
			tmuxtest.WaitForLine(ctx, t, pane, "ready")

			wait, cancelWait := context.WithTimeout(ctx, 3*time.Second)
			defer cancelWait()
			tmuxtest.TypeAndWait(wait, t, pane, "printf 'terminal outcome\\n'"+test.ending)
			tmuxtest.WaitForLine(ctx, t, pane, "terminal outcome")
		})
	}
}

func TestTypeAndWaitAcceptsDashLeadingCommand(t *testing.T) {
	dir := t.TempDir()
	script := []byte("#!/bin/sh\nprintf 'dash-leading command ran\\n'\n")
	if err := os.WriteFile(filepath.Join(dir, "-tmuxtest-command"), script, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ENV", os.DevNull)

	for _, shell := range []struct {
		name    string
		command string
	}{
		{name: "dash", command: "dash -i"},
		{name: "bash", command: "bash --posix --norc -i"},
	} {
		t.Run(shell.name, func(t *testing.T) {
			if _, err := exec.LookPath(shell.name); err != nil {
				t.Skipf("requires %s: %v", shell.name, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			pane := tmuxtest.RunInPane(ctx, t, "printf 'shell ready\\n'; exec "+shell.command)
			tmuxtest.WaitForLine(ctx, t, pane, "shell ready")
			tmuxtest.TypeAndWait(ctx, t, pane, "-tmuxtest-command")
			if screen := tmuxtest.Screen(ctx, t, pane); !slices.Contains(screen, "dash-leading command ran") {
				t.Fatalf("the command returned without printing its output: %q", screen)
			}
		})
	}
}
