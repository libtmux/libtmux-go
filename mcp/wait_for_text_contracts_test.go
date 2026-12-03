package mcp_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tmuxmcp "github.com/libtmux/libtmux-go/mcp"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// waitScenario runs a command beside a second pane that keeps the window
// alive when the first is killed. The selected daemon determines whether
// wait_for_text polls the pane or follows its control stream.
type waitScenario struct {
	target   tmux.Server
	client   *sdk.ClientSession
	pane     string
	control  bool
	binary   string
	observed <-chan struct{}
}

func newWaitScenario(ctx context.Context, t *testing.T, script string, args ...string) waitScenario {
	t.Helper()
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{FixedShell: true})
	command := []string{"new-session", "-d", "-s", "waits", "-x", "80", "-y", "24", "--", "sh", "-c", script, "sh"}
	result, err := target.Cmd(ctx, append(command, args...)...)
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("new-session = (%+v, %v)", result, err)
	}
	if result, err = target.Cmd(ctx, "split-window", "-d", "-t", "waits:0", "--", "sleep", "300"); err != nil || result.ExitCode != 0 {
		t.Fatalf("split-window = (%+v, %v)", result, err)
	}
	listed, err := target.Cmd(ctx, "list-panes", "-t", "waits:0", "-F", "#{pane_id}")
	if err != nil || len(listed.Stdout) != 2 {
		t.Fatalf("list-panes = (%+v, %v)", listed, err)
	}
	observed := make(chan struct{}, 1)
	client := tmuxmcp.ConnectWaitTestClient(ctx, t, target, func(output string) {
		if strings.Contains(output, "tick-output") {
			select {
			case observed <- struct{}{}:
			default:
			}
		}
	})
	version, err := target.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	minimum, err := tmux.ParseVersion(tmux.MinimumConnectionVersion)
	if err != nil {
		t.Fatal(err)
	}
	return waitScenario{
		target: target, client: client, pane: listed.Stdout[0],
		control: version.AtLeast(minimum), binary: target.Executable(), observed: observed,
	}
}

type waitReply struct {
	Outcome string   `json:"outcome"`
	Found   bool     `json:"found"`
	Lines   []string `json:"lines"`
	EndNote string   `json:"endNote"`
}

// start begins a wait in the background and returns what it will answer.
func (s waitScenario) start(ctx context.Context, t *testing.T, patterns ...string) <-chan waitReply {
	t.Helper()
	replies := make(chan waitReply, 1)
	go func() {
		arguments := map[string]any{"pane_id": s.pane, "timeout": 25}
		if len(patterns) > 0 {
			arguments["patterns"] = patterns
		}
		result, err := s.client.CallTool(ctx, &sdk.CallToolParams{Name: "wait_for_text", Arguments: arguments})
		var reply waitReply
		if err != nil {
			reply.Outcome = "call failed: " + err.Error()
		} else if err := decodeStructured(result, &reply); err != nil {
			reply.Outcome = "tool error: " + err.Error() + " " + surfaceResultText(result)
		}
		replies <- reply
	}()
	return replies
}

// attached returns once the wait is reading the pane. The control path owns a
// client of its own, which is listed; the polling path has nothing to list, so
// it is given the first reads.
func (s waitScenario) attached(ctx context.Context, t *testing.T) {
	t.Helper()
	if !s.control {
		time.Sleep(time.Second)
		return
	}
	if err := tmuxtest.WaitFor(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		listed, err := s.target.Cmd(ctx, "list-clients")
		if err != nil {
			return false, err
		}
		return len(listed.Stdout) >= 2, nil
	}); err != nil {
		t.Fatalf("the wait never attached: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
}

func (s waitScenario) answer(t *testing.T, replies <-chan waitReply, within time.Duration) waitReply {
	t.Helper()
	select {
	case reply := <-replies:
		return reply
	case <-time.After(within):
		t.Fatalf("wait_for_text did not answer within %s", within)
		return waitReply{}
	}
}

func hasLine(lines []string, text string) bool {
	return slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, text) })
}

const (
	// Keep the baseline on screen until watchMarkedPane sends Enter.
	waitForStart = "printf 'baseline-output\\n'; IFS= read -r start || exit 1; "
	tickLoop     = "while :; do echo tick-output; sleep 0.1; done"
)

func (s waitScenario) watchMarkedPane(ctx context.Context, t *testing.T) <-chan waitReply {
	t.Helper()
	pane, err := s.target.Pane(ctx, tmux.PaneID(s.pane))
	if err != nil {
		t.Fatal(err)
	}
	tmuxtest.WaitForScreen(ctx, t, pane, "the baseline marker", func(screen []string) bool {
		if slices.Contains(screen, "tick-output") {
			t.Fatalf("pane %s emitted live output before baseline capture: %q", s.pane, screen)
		}
		if !slices.Contains(screen, "baseline-output") {
			return false
		}
		t.Logf("pre-watch screen for pane %s (control %t) = %q", s.pane, s.control, screen)
		return true
	})
	replies := s.start(ctx, t, "NEVER-WRITTEN")
	if err := pane.Enter(ctx); err != nil {
		t.Fatalf("release fixture output: %v", err)
	}
	select {
	case <-s.observed:
	case reply := <-replies:
		t.Fatalf("wait ended before observing live output: %+v", reply)
	case <-ctx.Done():
		t.Fatalf("wait did not observe live output: %v", ctx.Err())
	}
	return replies
}

// A match split across a wrapped row is found. The line is longer than the
// pane is wide, and the command that prints it is built so that its own echo
// does not contain the pattern.
func TestWaitForTextMatchesAcrossAWrappedRow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	loop := `while :; do printf '%s\n' "$(head -c 120 /dev/zero | tr '\0' A)ZZEND"; sleep 0.2; done`
	s := newWaitScenario(ctx, t, loop)
	pattern := strings.Repeat("A", 120) + "ZZEND"
	replies := s.start(ctx, t, pattern)
	reply := s.answer(t, replies, 20*time.Second)
	if reply.Outcome != "matched" || !reply.Found {
		t.Fatalf("wait_for_text = %+v, want matched across the wrap (control path %t)", reply, s.control)
	}
	if !hasLine(reply.Lines, pattern) {
		t.Fatalf("lines = %q, want one joined line holding the pattern", reply.Lines)
	}
}

// A pane killed mid-wait ends the wait as paneDied with what it wrote first.
func TestWaitForTextReportsAKilledPaneAsDied(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s := newWaitScenario(ctx, t, waitForStart+tickLoop)
	replies := s.watchMarkedPane(ctx, t)
	if result, err := s.target.Cmd(ctx, "kill-pane", "-t", s.pane); err != nil || result.ExitCode != 0 {
		t.Fatalf("kill-pane = (%+v, %v)", result, err)
	}
	reply := s.answer(t, replies, 15*time.Second)
	if reply.Outcome != "paneDied" || reply.Found {
		t.Fatalf("wait_for_text = %+v, want paneDied (control path %t)", reply, s.control)
	}
	if !hasLine(reply.Lines, "tick-output") || reply.EndNote == "" {
		t.Fatalf("paneDied carries lines %q and note %q, want the output so far and a note", reply.Lines, reply.EndNote)
	}
}

// A pane whose program exited stays in its window under remain-on-exit, and
// reading it raises no error. The wait still ends as paneDied, with the output
// the program wrote first, instead of running to its timeout.
func TestWaitForTextReportsAnExitedRemainedPaneAsDied(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	exitFile := filepath.Join(t.TempDir(), "exit-$status")
	s := newWaitScenario(ctx, t, waitForStart+`while [ ! -e "$1" ]; do echo tick-output; sleep 0.1; done`, exitFile)
	if result, err := s.target.Cmd(ctx, "set-option", "-g", "remain-on-exit", "on"); err != nil || result.ExitCode != 0 {
		t.Fatalf("set-option = (%+v, %v)", result, err)
	}
	replies := s.watchMarkedPane(ctx, t)
	if err := os.WriteFile(exitFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reply := s.answer(t, replies, 3*time.Second)
	if reply.Outcome != "paneDied" || reply.Found {
		t.Fatalf("wait_for_text = %+v, want paneDied (control path %t)", reply, s.control)
	}
	if !hasLine(reply.Lines, "tick-output") || reply.EndNote == "" {
		t.Fatalf("paneDied carries lines %q and note %q, want the output so far and a note", reply.Lines, reply.EndNote)
	}
}

// A killed server answers like a dead pane, not with a transport error.
func TestWaitForTextReportsAKilledServerAsDied(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s := newWaitScenario(ctx, t, waitForStart+tickLoop)
	replies := s.watchMarkedPane(ctx, t)
	_, _ = s.target.Cmd(ctx, "kill-server")
	reply := s.answer(t, replies, 15*time.Second)
	if reply.Outcome != "paneDied" || reply.Found {
		t.Fatalf("wait_for_text = %+v, want paneDied (control path %t)", reply, s.control)
	}
	if !hasLine(reply.Lines, "tick-output") {
		t.Fatalf("paneDied carries lines %q, want the output so far", reply.Lines)
	}
}

// tmux stays up after kill-server until every client has left, so a second
// control client that is stopped keeps the server alive while the wait's own
// stream ends. The answer must come from asking about the pane, and arrive
// without waiting for the stopped client.
func TestWaitForTextReportsDiedWhileAStoppedClientHoldsTheServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s := newWaitScenario(ctx, t, "sleep 300")
	second := exec.CommandContext(ctx, s.binary, "-S", s.target.SocketPath(), "-C", "attach", "-f", "no-output", "-t", "waits")
	stdin, err := second.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	second.Stdout = io.Discard
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = second.Process.Signal(syscall.SIGCONT)
		_ = stdin.Close()
		_ = second.Process.Kill()
		_ = second.Wait()
	})
	if err := tmuxtest.WaitFor(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		listed, err := s.target.Cmd(ctx, "list-clients")
		if err != nil {
			return false, err
		}
		return len(listed.Stdout) >= 1, nil
	}); err != nil {
		t.Fatalf("the second client never attached: %v", err)
	}
	replies := s.start(ctx, t, "NEVER-WRITTEN")
	s.attached(ctx, t)
	if err := second.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	_, _ = s.target.Cmd(ctx, "kill-server")
	reply := s.answer(t, replies, 10*time.Second)
	if reply.Outcome != "paneDied" || reply.Found {
		t.Fatalf("wait_for_text = %+v, want paneDied (control path %t)", reply, s.control)
	}
}

// A control stream that ends while the pane lives is a lost stream, not a dead
// pane. Only the control path has a stream to lose.
func TestWaitForTextReportsADroppedStreamOnALivePane(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	probe := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, probe, tmux.MinimumConnectionVersion)
	s := newWaitScenario(ctx, t, tickLoop)
	replies := s.start(ctx, t, "NEVER-WRITTEN")
	s.attached(ctx, t)
	time.Sleep(time.Second)
	clients, err := s.target.Cmd(ctx, "list-clients", "-F", "#{client_name}")
	if err != nil || len(clients.Stdout) == 0 {
		t.Fatalf("list-clients = (%+v, %v)", clients, err)
	}
	for _, name := range clients.Stdout {
		if result, err := s.target.Cmd(ctx, "detach-client", "-t", name); err != nil || result.ExitCode != 0 {
			t.Fatalf("detach-client %s = (%+v, %v)", name, result, err)
		}
	}
	reply := s.answer(t, replies, 15*time.Second)
	if reply.Outcome != "streamLost" || reply.Found {
		t.Fatalf("wait_for_text = %+v, want streamLost", reply)
	}
	if !hasLine(reply.Lines, "tick-output") || reply.EndNote == "" {
		t.Fatalf("streamLost carries lines %q and note %q", reply.Lines, reply.EndNote)
	}
	alive, err := s.target.Cmd(ctx, "list-panes", "-a", "-F", "#{pane_id}")
	if err != nil || alive.ExitCode != 0 || !slices.Contains(alive.Stdout, s.pane) {
		t.Fatalf("the pane did not survive: (%+v, %v)", alive, err)
	}
}
