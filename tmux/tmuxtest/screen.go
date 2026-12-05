package tmuxtest

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
)

const (
	waitBudget             = 30 * time.Second
	screenDiagnosticBudget = 2 * time.Second
)

// Screen returns the pane's visible lines, top to bottom, with tmux's trailing
// blank lines removed.
//
// Scrolled-out output is excluded. Use [tmux.Pane.Capture] with
// [tmux.CaptureBoundary] to read scrollback.
//
// Read failures call [testing.TB.Fatal].
func Screen(ctx context.Context, t testing.TB, pane tmux.Pane) []string {
	t.Helper()
	lines, err := readScreen(ctx, pane)
	if err != nil {
		t.Fatal(harnessFailure("read pane screen", err))
	}
	return lines
}

// WaitForText blocks until some line of the pane's screen contains text.
//
// The screen includes the command [Type] or [RunInPane] typed, as the
// terminal echoed it. Wait for text the command prints and the typed line
// does not contain, or the wait holds before the command has run: after
// typing "sleep 2; echo READY", wait for a line that is exactly READY with
// [WaitForLine], not for text containing READY.
//
// A pane that never shows text fails the test with its last available screen.
// If the wait ends before the first successful capture, the failure
// diagnostic spends up to two seconds reading the screen.
func WaitForText(ctx context.Context, t testing.TB, pane tmux.Pane, text string) {
	t.Helper()
	WaitForScreen(ctx, t, pane, fmt.Sprintf("a line containing %q", text),
		func(screen []string) bool {
			for _, line := range screen {
				if strings.Contains(line, text) {
					return true
				}
			}
			return false
		})
}

// WaitForLine blocks until some line of the pane's screen is exactly line.
// The echo of a typed command is a line too; see [WaitForText].
//
// A pane that never shows line fails the test with the screen it last read.
func WaitForLine(ctx context.Context, t testing.TB, pane tmux.Pane, line string) {
	t.Helper()
	WaitForScreen(ctx, t, pane, fmt.Sprintf("the line %q", line),
		func(screen []string) bool {
			return slices.Contains(screen, line)
		})
}

// WaitForScreen blocks until the pane's screen satisfies match.
//
// want is the noun phrase used in the failure message.
//
// match receives a newly read screen and must not retain it.
func WaitForScreen(
	ctx context.Context,
	t testing.TB,
	pane tmux.Pane,
	want string,
	match func(screen []string) bool,
) {
	t.Helper()
	if match == nil {
		t.Fatal(harnessFailure("wait for pane screen", errNilScreenMatch))
	}
	ctx, cancel := waitContext(ctx)
	defer cancel()

	var last []string
	var captured bool
	err := waitForScreen(ctx, pane, func(screen []string) bool {
		last = screen
		captured = true
		return match(screen)
	})
	if err == nil {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if !captured {
			diagnostic, stop := context.WithTimeout(context.WithoutCancel(ctx), screenDiagnosticBudget)
			screen, readErr := readScreen(diagnostic, pane)
			stop()
			if readErr != nil {
				t.Fatalf("tmuxtest: pane %s never showed %s\npane screen unavailable (%v)",
					pane.ID(), want, harnessFailure("read pane screen", readErr))
			}
			last = screen
		}
		t.Fatalf("tmuxtest: pane %s never showed %s\n%s", pane.ID(), want, formatScreen(last))
	}
	t.Fatal(harnessFailure("wait for pane screen", err))
}

// WaitForShellReady blocks until the pane first shows output. With
// [ServerOptions.FixedShell], that expected first output is the harness prompt
// and serves as readiness evidence; custom shell startup output may not.
//
// [RunInPane] calls it, and a test building its own pane should too.
func WaitForShellReady(ctx context.Context, t testing.TB, pane tmux.Pane) {
	t.Helper()
	WaitForScreen(ctx, t, pane, "shell output", func(screen []string) bool {
		return len(screen) > 0
	})
}

// Type sends command to the pane and submits it, as a person at the keyboard
// would.
//
// command is sent literally. Type returns when tmux accepts the keys, before the
// shell finishes; follow it with a wait when completion matters.
func Type(ctx context.Context, t testing.TB, pane tmux.Pane, command string) {
	t.Helper()
	if err := pane.SendKeys(ctx, tmux.SendKeysRequest{
		Command: &command,
		Literal: true,
	}); err != nil {
		t.Fatal(harnessFailure("send pane command", err))
	}
}

// TypeAndWait runs command in the pane's POSIX shell and waits for the shell
// to print a completion marker. Both successful and failed commands complete
// the wait when control returns to the shell.
//
// For a command that keeps control of the terminal or replaces the shell,
// use [Type] and [WaitForLine] with the program's own output.
func TypeAndWait(ctx context.Context, t testing.TB, pane tmux.Pane, command string) {
	t.Helper()
	marker, err := finishedMarker()
	if err != nil {
		t.Fatal(harnessFailure("generate command marker", err))
	}
	// A leading space keeps a command beginning with a hyphen out of eval's option parser.
	Type(ctx, t, pane, "eval "+shellQuote(" "+command)+"; printf '\\n"+marker+"\\n'")
	// Matched whole: the shell echoes the line above, and that echo contains
	// the marker as a substring of a longer line.
	WaitForLine(ctx, t, pane, marker)
}

func finishedMarker() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "tmuxtest-finished-" + hex.EncodeToString(raw), nil
}

// RunInPane creates an isolated pane, waits for its startup-file-free POSIX
// shell, and submits command with [Type]. It does not wait for command to start
// or finish. Resources belong to t; setup failures call [testing.TB.Fatal]. Use
// [NewServerWithOptions] for custom topology or configuration.
func RunInPane(ctx context.Context, t testing.TB, command string) tmux.Pane {
	t.Helper()
	initialSession := tmux.NewSessionRequest{}
	server := NewServerWithOptions(ctx, t, ServerOptions{
		FixedShell:     true,
		InitialSession: &initialSession,
	})
	session := NewSession(ctx, t, server, tmux.NewSessionRequest{})
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		t.Fatal(harnessFailure("resolve pane for command", err))
	}
	WaitForShellReady(ctx, t, pane)
	Type(ctx, t, pane, command)
	return pane
}

var errNilScreenMatch = errors.New("screen condition is nil")

// waitForScreen prefers a qualified observation, opened before the first
// read. Older supported daemons use bounded polling of the same screen
// condition; transport and daemon-replacement errors remain failures.
func waitForScreen(ctx context.Context, pane tmux.Pane, match func([]string) bool) error {
	observation, err := pane.OpenObservation(ctx)
	if errors.Is(err, tmux.ErrVersionTooLow) {
		return tmux.Poll(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
			screen, err := readScreen(ctx, pane)
			return err == nil && match(screen), err
		})
	}
	if err != nil {
		return err
	}
	defer func() { _ = observation.Close() }()
	screen, err := readScreen(ctx, pane)
	if err != nil || match(screen) {
		return err
	}
	var readErr error
	_, err = observation.WaitFor(ctx, func(string) bool {
		screen, readErr = readScreen(ctx, pane)
		return readErr != nil || match(screen)
	})
	return cmp.Or(readErr, err)
}

func waitContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, waitBudget)
}

// readScreen removes the blank lines tmux pads to the pane height.
func readScreen(ctx context.Context, pane tmux.Pane) ([]string, error) {
	lines, err := pane.Capture(ctx, tmux.CapturePaneRequest{})
	if err != nil {
		return nil, err
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines, nil
}

// formatScreen renders a screen for a failure message, indented and bounded so
// that the pane's content cannot be mistaken for the test's own output.
func formatScreen(screen []string) string {
	if len(screen) == 0 {
		return "the pane was empty"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "the pane showed %d line(s):", len(screen))
	for _, line := range screen {
		builder.WriteString("\n    | ")
		builder.WriteString(line)
	}
	return builder.String()
}
