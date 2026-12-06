package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/libtmux/libtmux-go/mcp/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ConnectWaitTestClient connects a client whose wait_for_text calls report live pane text to observeOutput.
func ConnectWaitTestClient(
	ctx context.Context, t *testing.T, target tmux.Server, observeOutput func(string),
) *sdk.ClientSession {
	t.Helper()
	instance := mustInternalMCPServer(t, target)
	instance.runtime.deps.observeWaitOutput = observeOutput
	return connectInputTestClient(ctx, t, instance, nil)
}

func TestWaitForTextRejectsNegativeDurations(t *testing.T) {
	target, err := tmux.NewServer(tmux.ServerOptions{SocketName: "negative-wait-unused"})
	if err != nil {
		t.Fatal(err)
	}
	runtime := newRuntime(t.Context(), target)
	registry := &tools{runtime: runtime}
	for name, input := range map[string]waitForTextInput{
		"idle":    {IdleSeconds: -1},
		"timeout": {TimeoutSeconds: -1},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := registry.waitForText(t.Context(), nil, input)
			if err == nil || !strings.Contains(err.Error(), "must not be negative") {
				t.Fatalf("waitForText() error = %v, want negative-duration rejection", err)
			}
		})
	}
}

func TestWaitForTextSchemaRejectsNegativeDurations(t *testing.T) {
	schema, err := jsonschema.For[waitForTextCapabilityInput](nil)
	if err != nil {
		t.Fatal(err)
	}
	constrain("wait_for_text", schema)
	for _, name := range []string{"timeout"} {
		property := schema.Properties[name]
		if property == nil {
			t.Fatalf("wait_for_text schema has no %s property", name)
		}
		if property.Minimum == nil || *property.Minimum != 0 {
			t.Fatalf("wait_for_text %s minimum = %v, want 0", name, property.Minimum)
		}
	}
}

func TestWaitForTextReportsItsInternalMatchWindowLoss(t *testing.T) {
	source := &paneTexts{texts: []tmux.PaneText{{Text: "tail", DroppedBytes: 150}}}
	watched := watchPane(t.Context(), source, nil, nil, nil, time.Millisecond, nil)
	if watched.err != nil || watched.outcome != outcomeIdle || watched.matched != "" {
		t.Fatalf("watchPane() = (%q, %q, %q, %v)",
			watched.written, watched.outcome, watched.matched, watched.err)
	}
	output := waitForTextOutput{}
	_, finished, err := finishWait(
		&output,
		watched.outcome,
		watched.matched,
		false,
		false,
		splitWritten(watched.written),
		bounds{lines: ceilingMaxLines, bytes: ceilingMaxBytes},
		watched.truncation,
		time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !finished.Truncated || finished.TruncatedBytes < 100 {
		t.Fatalf("wait output truncation = %+v, want at least 100 internally dropped bytes", finished)
	}
}

func TestPaneWaitSurfacesAnIndependentDeadline(t *testing.T) {
	watched := watchPane(
		t.Context(), &paneTexts{err: context.DeadlineExceeded}, nil, nil, nil, time.Minute, nil,
	)
	if watched.outcome != "" || !errors.Is(watched.err, context.DeadlineExceeded) {
		t.Fatalf("watchPane() = (%q, %v), want independent deadline error",
			watched.outcome, watched.err)
	}
}

func TestWaitForTextTimeoutIncludesPaneSetup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{FixedShell: true})
	created, err := target.NewSession(ctx, tmux.NewSessionRequest{Name: "wait-text-setup-budget"})
	if err != nil {
		t.Fatal(err)
	}
	pane, err := created.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("resolve active pane error = %v", err)
	}
	tmuxtest.RequireVersion(ctx, t, target, tmux.MinimumConnectionVersion)
	instance := mustInternalMCPServer(t, target)
	command, err := instance.runtime.command(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const gate = "wait-text-setup-gate"
	held := make(chan error, 1)
	// A raw wait-for stays on the command lane, which is what holds it busy;
	// Server.WaitFor on a connection takes a client of its own.
	go func() {
		_, err := command.Cmd(ctx, "wait-for", gate)
		held <- err
	}()
	waitForWaitTextLaneBlock(ctx, t, command)
	release := func() {
		if err := target.WaitFor(ctx, tmux.WaitForRequest{
			Channel: gate, Mode: tmux.WaitForModeSignal,
		}); err != nil {
			t.Error(err)
			return
		}
		if err := <-held; err != nil {
			t.Error(err)
		}
	}
	defer release()

	started := time.Now()
	_, output, err := instance.tools.waitForText(ctx, nil, waitForTextInput{
		PaneID: pane.ID().String(), Patterns: []string{"NEVER"},
		SinceEntry: true, TimeoutSeconds: 1,
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if output.Outcome != outcomeTimeout || output.EffectiveTimeoutSeconds != 1 {
		t.Fatalf("waitForText() = %+v, want one-second timeout", output)
	}
	if elapsed < 750*time.Millisecond || elapsed > 1500*time.Millisecond ||
		output.ElapsedSeconds < 0.75 || output.ElapsedSeconds > 1.5 {
		t.Fatalf("wait elapsed = %v (reported %.3fs), want whole-operation one-second budget",
			elapsed, output.ElapsedSeconds)
	}
}

func TestInstanceCloseJoinsTimedOutPaneObservations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{FixedShell: true})
	created, err := target.NewSession(ctx, tmux.NewSessionRequest{Name: "wait-text-close-owner"})
	if err != nil {
		t.Fatal(err)
	}
	pane, err := created.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("resolve active pane error = %v", err)
	}
	tmuxtest.RequireVersion(ctx, t, target, tmux.MinimumConnectionVersion)
	instance := mustInternalMCPServer(t, target)
	for range 2 {
		_, output, err := instance.tools.waitForText(ctx, nil, waitForTextInput{
			PaneID: pane.ID().String(), SinceEntry: true, TimeoutSeconds: 1,
		})
		if err != nil || output.Outcome != outcomeTimeout {
			t.Fatalf("timed wait = (%+v, %v)", output, err)
		}
	}
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	clients, err := target.Clients(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(clients) != 0 {
		t.Fatalf("Instance.Close() left %d tmux client(s)", len(clients))
	}
}

func waitForWaitTextLaneBlock(ctx context.Context, t *testing.T, command tmux.Server) {
	t.Helper()
	deadline := time.NewTimer(hangguard.Wait)
	defer deadline.Stop()
	for {
		probeCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		_, err := command.Cmd(probeCtx, "display-message", "-p", "lane-free")
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return
		}
		if err != nil {
			t.Fatalf("probe command lane: %v", err)
		}
		select {
		case <-deadline.C:
			t.Fatal("command lane did not block")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
