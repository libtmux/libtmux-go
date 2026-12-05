package tmux_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/libtmux/libtmux-go/internal/arenatest"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmuxq"
)

// exampleWaitBudget bounds an example waiting on a program in a pane. It is a
// ceiling rather than a delay -- each wait below ends as soon as its condition
// holds -- so it is generous: one tight enough to be exceeded on a busy machine
// fails an example with nothing wrong with it.
const exampleWaitBudget = 60 * time.Second

// killExampleServer uses a fresh context so cleanup can run after a timeout.
// A lent daemon survives cleanup, along with its original sessions.
func killExampleServer(server tmux.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()

	lent, active := arenaLentServer()
	if active && server.Equal(lent) {
		arenaRecordRefusal(
			"kill-server refused: the documentation arena lent this server",
		)
		exampleArena.cleanupErr = errors.Join(
			exampleArena.cleanupErr,
			killArenaSessionsSinceBaseline(ctx, server),
		)
		return
	}
	_ = server.Kill(ctx)
}

// exampleServer resolves the tmux server a documented snippet runs against:
// the documentation arena's lent server when it is active, or a server this
// example starts and owns otherwise. Behavior is tmux.NewServer's own when
// the arena is inactive.
func exampleServer(options tmux.ServerOptions) (tmux.Server, error) {
	if server, active := arenaLentServer(); active {
		caller := callerExampleName()
		if reason, needsOwn := examplesNeedingAFreshServer[caller]; needsOwn {
			arenaRecordRefusal(caller + ": " + reason)
			return tmux.NewServer(options)
		}
		arenaRecordSource(callerDocumentedSource())
		return server, nil
	}
	return tmux.NewServer(options)
}

// examplesNeedingAFreshServer names the documented Examples that cannot run
// against a lent server, with the reason each one cannot.
//
// Their printed output is the documentation, and it counts what the whole
// server holds -- "no sessions", "panes: 1". A lent server already holds the
// supervisor's own session, so the count a reader is shown would be wrong, or
// the example would have to stop saying the thing it exists to say. Each keeps
// a server of its own, and the refusal is reported rather than silent.
var examplesNeedingAFreshServer = map[string]string{
	"ExampleErrNoServer": "prints how many sessions the server has, " +
		"starting from none",
	"ExampleServer_SearchPanes": "prints a pane count for the whole server",
	"ExampleServer_Sessions":    "lists every session on the server",
	"ExampleServer_Snapshot": "prints session and pane counts " +
		"for the whole server",
	"ExampleWindow_Panes": "prints a pane count that assumes the window " +
		"it just made is the only one",
}

// callerExampleName names the Example function that asked for a server, which
// is how an entry in examplesNeedingAFreshServer is matched.
func callerExampleName() string {
	// Same depth as callerDocumentedSource: this frame, exampleServer, then
	// the Example that asked for a server.
	pc, _, _, ok := runtime.Caller(2)
	if !ok {
		return "unknown"
	}
	name := runtime.FuncForPC(pc).Name()
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// callerDocumentedSource names the file exampleServer's caller lives in,
// relative to the module, which is the unit the documentation site quotes and
// the supervisor keys coverage by.
func callerDocumentedSource() string {
	_, file, _, ok := runtime.Caller(2)
	if !ok {
		return "unknown"
	}
	if i := strings.LastIndex(file, "/tmux/"); i >= 0 {
		return file[i+1:]
	}
	return filepath.Base(file)
}

const (
	exampleArenaDescriptorVariable = "LIBTMUX_ARENA_DESCRIPTOR"
	exampleArenaArtifactVariable   = "LIBTMUX_ARENA_ARTIFACT"
	exampleArenaSocketVariable     = "LIBTMUX_SOCKET_PATH"
	exampleArenaBinaryVariable     = "LIBTMUX_TMUX_BIN"
	exampleArenaArtifact           = "go-tmux-examples"
)

// exampleArenaState holds the arena's lent server and what this run has done
// with it. Example functions run one after another rather than concurrently,
// so this is read and written without a lock.
type exampleArenaState struct {
	active     bool
	server     tmux.Server
	baseline   map[tmux.SessionID]bool
	sources    []string
	refusals   []string
	cleanupErr error
}

var exampleArena exampleArenaState

func arenaLentServer() (tmux.Server, bool) {
	return exampleArena.server, exampleArena.active
}

// arenaRecordSource records one entry per file for supervisor coverage.
func arenaRecordSource(name string) {
	if slices.Contains(exampleArena.sources, name) {
		return
	}
	exampleArena.sources = append(exampleArena.sources, name)
}

func arenaRecordRefusal(reason string) {
	exampleArena.refusals = append(exampleArena.refusals, reason)
}

// resolveExampleArena reads the arena's activation contract from the
// environment. An empty descriptor means the arena is inactive. Once active,
// an incomplete contract or an artifact mismatch is an error, and the caller
// must not fall back to any other server.
func resolveExampleArena(
	lookup func(string) (string, bool),
) (tmux.Server, bool, error) {
	descriptor, _ := lookup(exampleArenaDescriptorVariable)
	if descriptor == "" {
		return tmux.Server{}, false, nil
	}
	artifact, _ := lookup(exampleArenaArtifactVariable)
	socketPath, _ := lookup(exampleArenaSocketVariable)
	binary, _ := lookup(exampleArenaBinaryVariable)
	if artifact == "" || socketPath == "" || binary == "" {
		return tmux.Server{}, false, errors.New("arena contract is incomplete")
	}
	if artifact != exampleArenaArtifact {
		return tmux.Server{}, false, fmt.Errorf(
			"arena artifact %q does not match %q",
			artifact,
			exampleArenaArtifact,
		)
	}
	server, err := tmux.NewServer(
		tmux.ServerOptions{Binary: binary, SocketPath: socketPath},
	)
	if err != nil {
		return tmux.Server{}, false, fmt.Errorf(
			"configure arena tmux server: %w",
			err,
		)
	}
	return server, true, nil
}

// arenaSessionBaseline snapshots the sessions already on server before any
// example runs, so cleanup after each example can tell what it added.
func arenaSessionBaseline(
	ctx context.Context,
	server tmux.Server,
) (map[tmux.SessionID]bool, error) {
	sessions, err := server.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	baseline := make(map[tmux.SessionID]bool, len(sessions))
	for _, session := range sessions {
		baseline[session.ID()] = true
	}
	return baseline, nil
}

// killArenaSessionsSinceBaseline removes every session on server that was not
// present at exampleArena's baseline, returning the lent server to the state
// this run found it in without ever stopping it.
func killArenaSessionsSinceBaseline(
	ctx context.Context,
	server tmux.Server,
) error {
	sessions, err := server.Sessions(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, session := range sessions {
		if exampleArena.baseline[session.ID()] {
			continue
		}
		if err := server.KillSession(ctx, session.ID().String()); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// arenaTestMain runs the package's TestMain body, activating the
// documentation arena around it when the environment names it. An incomplete
// or mismatched contract fails before run so nothing touches any server;
// otherwise behavior is run's own.
func arenaTestMain(run func() int) int {
	server, active, err := resolveExampleArena(os.LookupEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "arena:", err)
		return 2
	}
	if active {
		baseline, err := arenaSessionBaseline(context.Background(), server)
		if err != nil {
			fmt.Fprintln(os.Stderr, "arena: snapshot sessions:", err)
			return 2
		}
		exampleArena.active = true
		exampleArena.server = server
		exampleArena.baseline = baseline
	}

	code := run()

	for _, reason := range exampleArena.refusals {
		fmt.Fprintln(os.Stderr, "arena: refused:", reason)
	}
	if exampleArena.cleanupErr != nil {
		fmt.Fprintln(
			os.Stderr,
			"arena: clean up lent example sessions:",
			exampleArena.cleanupErr,
		)
		if code == 0 {
			code = 1
		}
	}
	if !active || code != 0 {
		return code
	}
	if len(exampleArena.sources) == 0 {
		fmt.Fprintln(
			os.Stderr,
			"arena: active but no documented source ran "+
				"against the lent server",
		)
		return 1
	}
	if err := emitArenaEvidence(
		context.Background(),
		server,
		exampleArena.sources,
	); err != nil {
		fmt.Fprintln(os.Stderr, "arena: emit evidence:", err)
		return 1
	}
	return 0
}

// emitArenaEvidence reports the verified daemon once per documented source.
func emitArenaEvidence(
	ctx context.Context,
	server tmux.Server,
	sources []string,
) error {
	serverPID, actualSocketPath, err := arenatest.Identity(ctx, server)
	if err != nil {
		return err
	}
	challenge, present, err := server.GlobalSessionScope().
		RawOption(ctx, "@libtmux_arena_challenge")
	if err != nil {
		return fmt.Errorf("read arena challenge: %w", err)
	}
	if !present || challenge == "" {
		return errors.New("arena challenge is empty")
	}
	for _, source := range sources {
		evidence, err := json.Marshal(struct {
			Artifact   string `json:"artifact"`
			Challenge  string `json:"challenge"`
			Schema     int    `json:"schema"`
			ServerPID  int    `json:"server_pid"`
			SocketPath string `json:"socket_path"`
			Source     string `json:"source"`
		}{
			Artifact:   exampleArenaArtifact,
			Challenge:  challenge,
			Schema:     1,
			ServerPID:  serverPID,
			SocketPath: actualSocketPath,
			Source:     source,
		})
		if err != nil {
			return err
		}
		if _, err := fmt.Printf(
			"LIBTMUX_ARENA_EVIDENCE=%s\n",
			evidence,
		); err != nil {
			return err
		}
	}
	return nil
}

func Example() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-workflow",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "project", WindowName: "editor",
	})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	windowName := "tests"
	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: &windowName, Attach: true,
	})
	if err != nil {
		fmt.Println("create window:", err)
		return
	}
	pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{
		Direction: tmux.PaneDirectionRight,
	})
	if err != nil {
		fmt.Println("split pane:", err)
		return
	}
	selected, err := pane.Select(ctx, tmux.PaneSelectRequest{})
	if err != nil {
		fmt.Println("select pane:", err)
		return
	}

	// window is the record NewWindow returned, so the panes it carries are the
	// ones it was created with. SearchPanes asks tmux instead, which is what
	// sees the split.
	panes, err := window.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}
	name, _ := window.Name()
	fmt.Println(name, len(panes), selected.ID() == pane.ID())
	// Output: tests 2 true
}

func ExampleNewPlan() {
	plan := tmux.NewPlan()
	session := plan.NewSession(tmux.NewSessionRequest{Name: "project"})
	plan.RenameSession(session, "renamed")
	plan.SetEnvironment(session, "APP_MODE", "development")

	preview, err := plan.Preview(tmux.Version{})
	if err != nil {
		fmt.Println("preview:", err)
		return
	}
	fmt.Println(preview[0])
	fmt.Println(preview[1] == nil, preview[2] == nil)
	for _, dispatch := range plan.Explain() {
		fmt.Printf("steps %v: %s\n", dispatch.Ops, dispatch.Reason)
	}

	// Output:
	// [new-session -P -F#{session_id} -sproject -d]
	// true true
	// steps [0]: creates
	// steps [1 2]: chained
}

func ExampleServer_CheckAlive() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-check-alive",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)
	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}
	if err := server.CheckAlive(ctx); err != nil {
		fmt.Println("check server:", err)
		return
	}
	fmt.Println("alive")
	if err := server.Kill(ctx); err != nil {
		fmt.Println("kill server:", err)
		return
	}
	fmt.Println("absent:", errors.Is(server.CheckAlive(ctx), tmux.ErrNoServer))
	// Output:
	// alive
	// absent: true
}

func ExampleServer_PinDaemon() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-pin-daemon",
	})
	if err != nil {
		fmt.Println("server:", err)
		return
	}
	defer killExampleServer(server)
	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "review"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	pinned, release, err := server.PinDaemon(ctx)
	if err != nil {
		fmt.Println("pin daemon:", err)
		return
	}
	defer func() { _ = release() }()
	session, err := pinned.SessionByName(ctx, "review")
	if err != nil {
		fmt.Println("look up session:", err)
		return
	}
	name, _ := session.Name()
	fmt.Println(name)
	// Output: review
}

func ExampleDisplayMessageRequest() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-display-duration",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)
	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}
	lines, err := server.DisplayMessage(ctx, tmux.DisplayMessageRequest{
		Message: "build ready", Print: true, Delay: new(250 * time.Millisecond),
	})
	if err != nil {
		fmt.Println("display message:", err)
		return
	}
	fmt.Println(lines[0])
	_, err = server.DisplayMessage(ctx, tmux.DisplayMessageRequest{
		Delay: new(time.Microsecond),
	})
	fmt.Println(
		"fractional delay rejected:",
		errors.Is(err, tmux.ErrInvalidServerCommandRequest),
	)
	// Output:
	// build ready
	// fractional delay rejected: true
}

func ExamplePane_SendKeys() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-send-keys",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	command := "printf '\\nbuild ready\\n'"
	if err := pane.SendKeys(ctx, tmux.SendKeysRequest{
		Command: &command,
		Literal: true,
	}); err != nil {
		fmt.Println("send keys:", err)
		return
	}

	// Keys reach a shell, which runs them when it gets to them, so the pane is
	// read until the output appears rather than once afterwards.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		lines, err := pane.Capture(ctx, tmux.CapturePaneRequest{
			Start: tmux.CaptureBoundary,
			End:   tmux.CaptureBoundary,
		})
		if err != nil {
			fmt.Println("capture:", err)
			return
		}
		if slices.Contains(lines, "build ready") {
			break
		}
		select {
		case <-ctx.Done():
			fmt.Println("the pane never showed it")
			return
		case <-ticker.C:
		}
	}

	fmt.Println("the pane echoed the command's output")
	// Output: the pane echoed the command's output
}

func ExamplePane_CaptureBytes() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-capture-bytes",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	// CaptureBytes returns what the pane holds without decoding it, which is
	// what a pane drawing anything but text has to be read with.
	output, err := pane.CaptureBytes(ctx, tmux.CapturePaneRequest{
		Start: tmux.CaptureBoundary,
		End:   tmux.CaptureBoundary,
	})
	if err != nil {
		fmt.Println("capture:", err)
		return
	}
	fmt.Println(utf8.Valid(output))
	// Output: true
}

func ExampleServer_Sessions() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-sessions",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "build", WindowName: "editor",
	}); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// Sessions resolves the hierarchy, so each record carries its windows and
	// each window its panes. Reading them costs no further tmux command.
	sessions, err := server.Sessions(ctx)
	if err != nil {
		fmt.Println("list sessions:", err)
		return
	}
	for _, session := range sessions {
		name, _ := session.Name()
		windows, _ := session.Windows()
		for _, window := range windows {
			windowName, _ := window.Name()
			panes, _ := window.Panes()
			fmt.Println(name, windowName, len(panes))
		}
	}
	// Output: build editor 1
}

func ExampleServer_Cmd() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-cmd",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// Cmd runs a tmux command this package has no typed method for. It reports
	// tmux's own failure through the result rather than through err, which is
	// reserved for the command not running at all.
	result, err := server.Cmd(ctx, "display-message", "-p", "#{session_name}")
	if err != nil {
		fmt.Println("run display-message:", err)
		return
	}
	if result.ExitCode != 0 {
		fmt.Println(result.Stderr)
		return
	}
	fmt.Println(result.Stdout)
	fmt.Printf("%q\n", result.RawStdout)
	// Output:
	// [build]
	// "build\n"
}

func ExampleServer_OpenControl() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-open-control",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	client, err := server.OpenControl(ctx, session)
	if err != nil {
		fmt.Println("open control:", err)
		return
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(
			context.Background(),
			exampleWaitBudget,
		)
		defer closeCancel()
		_ = client.CloseContext(closeCtx)
	}()

	result, err := client.Cmd(ctx, "display-message", "-p", "ready")
	if err != nil || result.Failed {
		fmt.Println("command over the control client:", err)
		return
	}

	// A control frame carries its payload bytes, line feed included, rather
	// than a decoded string: the frame is what tmux sent.
	fmt.Printf("%q\n", result.RawStdout)

	// Reconnect registers the replacement before spending the old client. A
	// non-nil replacement is caller-owned even when closing the old client
	// also returns an error.
	reconnected, err := client.Reconnect(ctx)
	if reconnected != nil {
		client = reconnected
	}
	if err != nil {
		fmt.Println("reconnect:", err)
		return
	}

	result, err = client.Cmd(ctx, "display-message", "-p", "still here")
	if err != nil {
		fmt.Println("command after reconnecting:", err)
		return
	}
	fmt.Printf("%q\n", result.RawStdout)
	// Output:
	// "ready\n"
	// "still here\n"
}

func ExampleServer_ShowBufferBytes() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-show-buffer",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}
	name := "clipboard"
	if err := server.SetBuffer(ctx, tmux.SetBufferRequest{
		Name: &name, Data: "copied text",
	}); err != nil {
		fmt.Println("set buffer:", err)
		return
	}

	// A buffer holds whatever was copied into it, which need not be text, so
	// the bytes accessor returns it undecoded.
	output, err := server.ShowBufferBytes(ctx, &name)
	if err != nil {
		fmt.Println("show buffer:", err)
		return
	}
	fmt.Printf("%q\n", output)
	// Output: "copied text"
}

func ExampleServer_Snapshot() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-snapshot",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A snapshot reads the whole server once. Every record it holds carries its
	// relations, so walking the hierarchy afterwards runs no further command
	// and cannot see the server change underneath it.
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		fmt.Println("snapshot:", err)
		return
	}
	for _, session := range snapshot.Sessions() {
		name, _ := session.Name()
		panes, _ := session.Panes()
		fmt.Println(name, len(panes))
	}
	fmt.Println(len(snapshot.Windows()), len(snapshot.Panes()))
	// Output:
	// build 1
	// 1 1
}

func ExampleSession_ResolveActiveWindow() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-resolve-window",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "build", WindowName: "editor",
	})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A session record names its active window but does not carry it. Resolving
	// asks tmux, so the answer reflects a window selected since.
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}
	name, _ := window.Name()
	fmt.Println(name)
	// Output: editor
}

func ExamplePaneFilter_Predicate() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-pane-filter",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}
	if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		fmt.Println("split pane:", err)
		return
	}
	panes, err := window.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}

	// A filter compiles to a predicate once and is then applied in Go, which is
	// what makes it usable against records already in hand.
	minimumIndex := 0
	predicate, err := (tmux.PaneFilter{IndexGT: &minimumIndex}).Predicate()
	if err != nil {
		fmt.Println("compile filter:", err)
		return
	}

	fmt.Println(len(panes), len(tmuxq.Where(panes, predicate)))
	// Output: 2 1
}

func ExamplePtr() {
	value := tmux.Ptr(0)
	fmt.Println(*value)

	// A zero-size type still gets a distinct address, which is what Ptr adds
	// over new.
	first, second := tmux.Ptr(struct{}{}), tmux.Ptr(struct{}{})
	fmt.Println(first != second)

	// Output:
	// 0
	// true
}

func ExamplePaneCommandIs() {
	filter := tmux.PaneCommandIs("nvim")
	fmt.Println(*filter.Command)

	// Output:
	// nvim
}

func ExampleSparseArray() {
	values, err := tmux.NewSparseArray(
		tmux.SparseEntry[string]{Index: 1, Value: "first"},
		tmux.SparseEntry[string]{Index: 4, Value: "fourth"},
	)
	if err != nil {
		return
	}

	value, present := values.Get(2)
	fmt.Println(values.Indices())
	fmt.Println(value, present)
	// Output:
	// [1 4]
	//  false
}

func ExampleErrNoServer() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-no-server",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	// Nothing has started a server on this socket yet, which is the state
	// ErrNoServer reports.
	report := func() {
		sessions, err := server.Sessions(ctx)
		switch {
		case errors.Is(err, tmux.ErrNoServer):
			// Nothing is running yet, which is not a failure worth reporting: a
			// tmux server holding no sessions exits, so an absent server and an
			// empty one are the same state.
			fmt.Println("no sessions")
		case err != nil:
			// Anything else means the question could not be answered: a socket
			// that cannot be read, a path that is not a socket, a tmux too old.
			if commandError, ok := errors.AsType[*tmux.CommandError](err); ok {
				fmt.Println(
					commandError.Subcommand,
					commandError.Result.ExitCode,
				)
			}
		default:
			fmt.Println(len(sessions), "sessions")
		}
	}

	report()
	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}
	report()
	// Output:
	// no sessions
	// 1 sessions
}

func ExampleSession_Options() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-session-options",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	if err := session.SetMouse(ctx, true); err != nil {
		fmt.Println("set mouse:", err)
		return
	}

	options, err := session.Options(ctx)
	if err != nil {
		fmt.Println("read options:", err)
		return
	}

	// Origin separates a value set at this scope from one reaching it from a
	// parent, which is the difference between configured here and merely in
	// effect here.
	mouse, present := options.Mouse().Get()
	mouseOrigin, _ := options.Mouse().Origin()
	fmt.Println(mouse, present, mouseOrigin)

	// base-index was never set on this session, so it reaches it from the
	// global scope. What it holds depends on the configuration tmux loaded;
	// where it came from does not.
	baseOrigin, _ := options.BaseIndex().Origin()
	fmt.Println(baseOrigin)
	// Output:
	// true true local
	// inherited
}

func ExampleServer_SetTheme() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	dir, err := os.MkdirTemp("", "tmux-theme-")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(dir, "sock"),
		ConfigFile: os.DevNull,
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer killExampleServer(server)
	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "theme"},
	); err != nil {
		fmt.Println(err)
		return
	}

	// Theme is a server option.
	// A pane-created hook belongs to a window or pane.
	if err := server.SetTheme(ctx, tmux.ThemeDark); err != nil {
		fmt.Println(err)
		return
	}
	windows := server.GlobalWindowScope()
	if err := windows.SetHook(
		ctx,
		"pane-created",
		"display-message 'pane ready'",
	); err != nil {
		fmt.Println(err)
		return
	}
	options, err := server.Options(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	hooks, err := windows.Hooks(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	theme, _ := options.Theme().Get()
	onCreate, _ := hooks.PaneCreated().Get()
	fmt.Println(theme, onCreate.Indices())
	// Output: dark [0]
}

func ExampleSession_SetMouse() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-set-mouse",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// The typed setter takes the option's own type, so a boolean option is set
	// with a bool rather than with tmux's "on" and "off".
	if err := session.SetMouse(ctx, true); err != nil {
		fmt.Println("set mouse:", err)
		return
	}

	options, err := session.Options(ctx)
	if err != nil {
		fmt.Println("read options:", err)
		return
	}
	mouse, _ := options.Mouse().Get()
	fmt.Println(mouse)
	// Output: true
}

func ExampleSession_SetUpdateEnvironment() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-update-environment",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// An array option is addressed by index, and the indices need not be
	// contiguous: this sets 0 and 3 and leaves 1 and 2 unset.
	values, err := tmux.NewSparseArray(
		tmux.SparseEntry[string]{Index: 0, Value: "DISPLAY"},
		tmux.SparseEntry[string]{Index: 3, Value: "SSH_AUTH_SOCK"},
	)
	if err != nil {
		fmt.Println("build array:", err)
		return
	}
	result, err := session.SetUpdateEnvironment(ctx, values)
	if err != nil {
		fmt.Println("set update-environment:", err)
		return
	}
	fmt.Println(result.Replaced, result.AppliedIndices)
	// Output: true [0 3]
}

func ExampleGlobalSessionScope_SetHook() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-global-hook",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// The global scope sets a hook for every session, including ones created
	// after it, rather than for one session that already exists.
	global := server.GlobalSessionScope()
	if err := global.SetHook(
		ctx,
		"client-attached",
		"display-message 'client attached'",
	); err != nil {
		fmt.Println("set hook:", err)
		return
	}
	hooks, err := global.Hooks(ctx)
	if err != nil {
		fmt.Println("read hooks:", err)
		return
	}
	// A hook holds an array of commands rather than one, so the value is
	// sparse: tmux numbers the entries and any index may be absent.
	commands, present := hooks.ClientAttached().Get()
	if !present {
		fmt.Println("no client-attached hook")
		return
	}
	command, _ := commands.Get(0)
	fmt.Println(commands.Indices(), command)
	// Output: [0] display-message "client attached"
}

func ExampleServer_SearchPanes() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-server-search-panes",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// tmux evaluates the filter, so a pane is matched by what it is running
	// rather than by anything this program has to fetch and compare.
	editors := tmux.TmuxFilter("#{==:#{pane_current_command},nvim}")
	matched, err := server.SearchPanes(ctx, &editors)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}
	fmt.Println("editors:", len(matched))

	// A nil filter asks for every pane.
	all, err := server.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}
	fmt.Println("panes:", len(all))
	// Output:
	// editors: 0
	// panes: 1
}

func ExampleNewServer() {
	// NewServer validates and records configuration; it does not start tmux.
	server, err := tmux.NewServer(
		tmux.ServerOptions{SocketPath: "/tmp/libtmux-go-example.sock"},
	)
	if err != nil {
		fmt.Println("new server:", err)
		return
	}

	fmt.Println(server.SocketPath())
	// Output: /tmp/libtmux-go-example.sock
}

func ExampleServer_WithSocketPath() {
	executable, err := os.Executable()
	if err != nil {
		fmt.Println("test executable:", err)
		return
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary:     executable,
		SocketName: "application",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	sibling, err := server.WithSocketPath("/tmp/sibling.sock")
	if err != nil {
		fmt.Println("sibling server:", err)
		return
	}

	fmt.Println(server)
	fmt.Println(sibling)
	// Output:
	// Server(socket_name=application)
	// Server(socket_path=/tmp/sibling.sock)
}

func ExampleServer_WithProcessEnvironmentValue() {
	executable, err := os.Executable()
	if err != nil {
		fmt.Println("test executable:", err)
		return
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary:     executable,
		SocketPath: "/tmp/libtmux-go-owner.sock",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	launcher, err := server.WithProcessEnvironmentValue(
		"LIBTMUX_MCP_OWNER",
		"nonce",
	)
	if err != nil {
		fmt.Println("launch environment:", err)
		return
	}

	// The derived server keeps the endpoint it was already pointed at, so an
	// environment value such as TMUX_TMPDIR cannot retarget it, and the
	// inherited environment stays private.
	fmt.Println(launcher)
	fmt.Println(launcher.ProcessEnvironment() == nil)
	// Output:
	// Server(socket_path=/tmp/libtmux-go-owner.sock)
	// true
}

func ExampleServer_SocketSelection() {
	executable, err := os.Executable()
	if err != nil {
		fmt.Println("test executable:", err)
		return
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary:     executable,
		SocketPath: "/tmp/application.sock",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	selection, err := server.SocketSelection()
	if err != nil {
		fmt.Println("socket selection:", err)
		return
	}

	fmt.Println(selection.Path)
	// Output: /tmp/application.sock
}

func ExampleServer_NewSession() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-new-session",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	name, ok := session.Name()
	fmt.Println(name, ok)
	// Output: build true
}

func ExampleSelectLayoutRequest_ValidateForPanes() {
	preset := tmux.SelectLayoutRequest{Layout: "tiled"}
	fmt.Println("preset fits two panes:", preset.ValidateForPanes(2) == nil)

	saved := tmux.SelectLayoutRequest{Layout: "b25d,80x24,0,0,0"}
	fmt.Println("saved layout fits one pane:", saved.ValidateForPanes(1) == nil)
	err := saved.ValidateForPanes(2)
	fmt.Println(
		"saved layout has too few cells:",
		errors.Is(err, tmux.ErrInvalidServerCommandRequest),
	)
	// Output:
	// preset fits two panes: true
	// saved layout fits one pane: true
	// saved layout has too few cells: true
}

func ExampleSession_NewWindow() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-new-window",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	// A pointer to an empty Name passes an explicit -n operand.
	// A nil Name lets tmux apply automatic-rename.
	windowName := "editor"
	window, err := session.NewWindow(
		ctx,
		tmux.NewWindowRequest{Name: &windowName},
	)
	if err != nil {
		fmt.Println("create window:", err)
		return
	}

	name, ok := window.Name()
	fmt.Println(name, ok)
	// Output: editor true
}

func ExampleSession_NewWindow_recover() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	createCtx, cancelCreate := context.WithCancel(ctx)
	defer cancelCreate()

	directory, err := os.MkdirTemp("", "libtmux-go-")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(directory) }()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(directory, "s"),
		ConfigFile: os.DevNull,
		CommandObserver: func(trace tmux.CommandTrace) {
			succeeded := trace.Err == nil && trace.ExitCode == 0
			if trace.Subcommand == "new-window" && succeeded {
				cancelCreate()
			}
		},
	})
	if err != nil {
		panic(err)
	}
	defer killExampleServer(server)
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "work", WindowName: "editor", Command: "cat",
	})
	if err != nil {
		panic(err)
	}

	request := tmux.NewWindowRequest{Name: new("logs"), Command: "cat"}
	canceledCtx, cancelBeforeCreate := context.WithCancel(ctx)
	cancelBeforeCreate()
	empty, err := session.NewWindow(canceledCtx, request)
	fmt.Println("canceled before creation:", errors.Is(err, context.Canceled))
	fmt.Println("empty ID:", empty.ID() == "")

	// The observer cancels createCtx after tmux creates the window.
	window, err := session.NewWindow(createCtx, request)
	if err != nil {
		if window.ID() == "" {
			fmt.Println("create window:", err)
			return
		}
		id := window.ID()
		fmt.Println("partial index:", window.Index())
		refreshCtx, cancelRefresh := context.WithTimeout(
			context.WithoutCancel(createCtx), 5*time.Second,
		)
		defer cancelRefresh()
		window, err = window.Refresh(refreshCtx)
		if err != nil {
			fmt.Println("refresh window:", err)
			return
		}
		fmt.Println("same ID:", window.ID() == id)
	}
	name, _ := window.Name()
	fmt.Println("recovered window:", name, window.Index())
	// Output:
	// canceled before creation: true
	// empty ID: true
	// partial index: -1
	// same ID: true
	// recovered window: logs 1
}

func ExampleWindow_SplitPane() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-split-pane",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}
	if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{
		Direction: tmux.PaneDirectionRight,
	}); err != nil {
		fmt.Println("split pane:", err)
		return
	}

	// Window.Panes reads the record's own materialized state and never queries
	// tmux, so a record from a point lookup carries none. Ask tmux for the
	// window's current panes instead; a nil filter matches every pane.
	panes, err := window.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("list panes:", err)
		return
	}
	fmt.Println(len(panes))
	// Output: 2
}

// Both directories exist when tmux expands the format in StartDirectory.
func ExampleNewWindowRequest_startDirectory() {
	run := func() (err error) {
		root, err := os.MkdirTemp("", "lt")
		if err != nil {
			return err
		}
		server, err := tmux.NewServer(tmux.ServerOptions{
			SocketPath: filepath.Join(root, "s"),
			ConfigFile: os.DevNull,
		})
		if err != nil {
			return errors.Join(err, os.RemoveAll(root))
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(
				context.Background(), 5*time.Second,
			)
			defer cancel()
			stopErr := server.Kill(cleanup)
			if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
				err = errors.Join(err, stopErr)
				return
			}
			err = errors.Join(err, os.RemoveAll(root))
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		literal := filepath.Join(root, "cwd-#{session_name}")
		expanded := filepath.Join(root, "cwd-demo")
		for _, path := range []string{literal, expanded} {
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
		}
		session, err := server.NewSession(
			ctx,
			tmux.NewSessionRequest{Name: "demo"},
		)
		if err != nil {
			return err
		}
		window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
			StartDirectory: literal,
			Command:        "sleep 30",
		})
		if err != nil {
			return err
		}
		pane, err := window.ResolveActivePane(ctx)
		if err != nil {
			return err
		}
		path, _ := pane.CurrentPath()
		usedExpansion := filepath.Base(path) == filepath.Base(expanded)
		fmt.Println("tmux used the expanded directory:", usedExpansion)
		return nil
	}
	if err := run(); err != nil {
		panic(err)
	}
	// Output: tmux used the expanded directory: true
}

func ExamplePane_Capture() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-capture",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	// ResolveActivePane reports absence as ok=false rather than as an error,
	// because a session can exist with no active pane.
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	command := "printf '\\nbuild ready\\n'"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}

	// tmux accepts the keys before the shell has run them, so poll the pane
	// until the output appears or ctx expires.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		lines, err := pane.Capture(ctx, tmux.CapturePaneRequest{})
		if err != nil {
			fmt.Println("capture:", err)
			return
		}
		if slices.Contains(lines, "build ready") {
			fmt.Println("build ready")
			return
		}
		select {
		case <-ctx.Done():
			fmt.Println("timed out waiting for output")
			return
		case <-ticker.C:
		}
	}
	// Output: build ready
}

func ExampleServerOptions_Binary() {
	executable, err := os.Executable()
	if err != nil {
		fmt.Println("test executable:", err)
		return
	}
	server, err := tmux.NewServer(tmux.ServerOptions{Binary: executable})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	fmt.Println(filepath.IsAbs(server.Executable()))
	// Output: true
}

func ExampleServer_Session() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-session-lookup",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	created, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A point lookup asks tmux for one object by its stable identifier.
	session, err := server.Session(ctx, created.ID())
	if err != nil {
		fmt.Println("look up session:", err)
		return
	}
	name, _ := session.Name()
	fmt.Println(name)
	// Output: build
}

func ExampleServer_Window() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-window-lookup",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "build", WindowName: "editor",
	})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	created, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}

	window, err := server.Window(ctx, created.ID())
	if err != nil {
		fmt.Println("look up window:", err)
		return
	}
	name, _ := window.Name()
	fmt.Println(name)
	// Output: editor
}

func ExampleServer_Pane() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-pane-lookup",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	created, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	pane, err := server.Pane(ctx, created.ID())
	if err != nil {
		fmt.Println("look up pane:", err)
		return
	}
	fmt.Println(pane.ID() == created.ID())
	// Output: true
}

func ExampleServer_Client() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-client-lookup",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A detached server has no clients, so the lookup reports absence as a
	// classified error rather than an empty value.
	_, err = server.Client(ctx, tmux.ClientName("/dev/pts/999"))
	fmt.Println(errors.Is(err, tmux.ErrNotFound))
	// Output: true
}

func ExampleWindow_SearchPanes() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-search-panes",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}
	if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		fmt.Println("split:", err)
		return
	}

	// SearchPanes asks tmux; a nil filter matches every pane in the window.
	panes, err := window.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}
	fmt.Println(len(panes))
	// Output: 2
}

func ExampleWindow_Panes() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-window-panes",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		fmt.Println("resolve window:", err)
		return
	}

	// Panes reads the record's own materialized state and never queries tmux.
	// The second result says whether the record carries relations at all, which
	// is the difference between "this window has no panes" -- a window tmux
	// would have destroyed -- and "this record cannot answer". A targeted point
	// lookup cannot; a resolver can.
	looked, err := server.Window(ctx, window.ID())
	if err != nil {
		fmt.Println("look up window:", err)
		return
	}
	lookedPanes, ok := looked.Panes()
	fmt.Println("from a point lookup:", len(lookedPanes), ok)

	resolvedPanes, ok := window.Panes()
	fmt.Println("from a resolver:", len(resolvedPanes), ok)

	// A snapshot materializes the whole hierarchy, so its records carry them.
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		fmt.Println("snapshot:", err)
		return
	}
	for _, materialized := range snapshot.Windows() {
		panes, ok := materialized.Panes()
		fmt.Println("from a snapshot:", len(panes), ok)
	}

	// A record that cannot answer still can, through tmux: SearchPanes asks.
	searched, err := looked.SearchPanes(ctx, nil)
	if err != nil {
		fmt.Println("search panes:", err)
		return
	}
	fmt.Println("from a search:", len(searched))
	// Output:
	// from a point lookup: 0 false
	// from a resolver: 1 true
	// from a snapshot: 1 true
	// from a search: 1
}

func ExampleServer_SetOption() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-set-option",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// SetOption takes any tmux option name, including one outside the generated
	// catalog. The empty options value states that no mutation flag applies.
	if err := server.SetOption(
		ctx,
		"exit-empty",
		"off",
		tmux.SetOptionOptions{},
	); err != nil {
		fmt.Println("set option:", err)
		return
	}
	value, ok, err := server.RawOption(ctx, "exit-empty")
	fmt.Println(value, ok, err)
	// Output: off true <nil>
}

func ExampleServer_RawOption() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-raw-option",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// An option tmux does not have reports absence through ok, not through err.
	_, ok, err := server.RawOption(ctx, "no-such-option")
	fmt.Println(ok, err)
	// Output: false <nil>
}

func ExampleSession_SetBellAction() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-bell-action",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A typed setter rejects a value tmux would not take, at compile time for
	// the type and through Valid for the connected tmux version.
	if err := session.SetBellAction(ctx, tmux.BellActionNone); err != nil {
		fmt.Println("set bell-action:", err)
		return
	}
	values, err := session.Options(ctx)
	if err != nil {
		fmt.Println("read options:", err)
		return
	}
	action, ok := values.BellAction().Get()
	fmt.Println(action, ok)
	// Output: none true
}

func ExampleControlClient_Call() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-control-call",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	alias := "go-two=display-message -p one ; display-message -p two"
	configured, err := server.Cmd(
		ctx,
		"set-option",
		"-s",
		"command-alias[80]",
		alias,
	)
	if err != nil || configured.ExitCode != 0 {
		fmt.Println("set alias:", err)
		return
	}
	client, err := server.OpenControl(ctx, session)
	if err != nil {
		fmt.Println("open control:", err)
		return
	}
	defer func() { _ = client.Close() }()

	// Call preserves every reply from an alias; Cmd requires exactly one.
	results, err := client.Call(ctx, "go-two")
	if err != nil {
		fmt.Println("call alias:", err)
		return
	}
	fmt.Println(
		len(results),
		string(bytes.TrimSpace(results[0].RawStdout)),
		string(bytes.TrimSpace(results[1].RawStdout)),
	)
	// Output: 2 one two
}

func ExampleServer_WaitFor() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-wait-for",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// WaitFor is tmux's wait-for channel between commands, not a way to wait
	// for a pane's output. A waiter blocks until something signals the channel,
	// so signal it from another goroutine.
	go func() {
		signalCtx, signalCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer signalCancel()
		_ = server.WaitFor(signalCtx, tmux.WaitForRequest{
			Channel: "ready",
			Mode:    tmux.WaitForModeSignal,
		})
	}()

	if err := server.WaitFor(
		ctx,
		tmux.WaitForRequest{Channel: "ready"},
	); err != nil {
		fmt.Println("wait:", err)
		return
	}
	fmt.Println("signalled")
	// Output: signalled
}

// ExampleServer_WaitFor_paneCompletion gates on a pane command finishing
// without reading the pane at all, which no echo can defeat.
func ExampleServer_WaitFor_paneCompletion() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	socket := "libtmux-go-example-wait-for-pane"
	server, err := tmux.NewServer(tmux.ServerOptions{SocketName: socket})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	// The command signals the channel itself, so the wait ends when the work
	// ends rather than when a matching line happens to reach the screen. It
	// names the server's own binary because a pane's PATH may hold another
	// tmux, and a client cannot signal a server built from a different release.
	command := "printf 'building\n'; " +
		server.Executable() + " -L " + socket + " wait-for -S built"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}
	if err := server.WaitFor(
		ctx,
		tmux.WaitForRequest{Channel: "built"},
	); err != nil {
		fmt.Println("wait:", err)
		return
	}
	fmt.Println("build finished")
	// Output: build finished
}

func ExamplePoll() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-poll",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	command := "printf '\\nbuild ready\\n'"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}

	// tmux accepts keys before the shell runs them, so poll for output.
	// Match a whole line to avoid matching the echoed command.
	err = tmux.Poll(
		ctx,
		10*time.Millisecond,
		func(ctx context.Context) (bool, error) {
			lines, err := pane.Capture(ctx, tmux.CapturePaneRequest{})
			if err != nil {
				return false, err
			}
			return slices.Contains(lines, "build ready"), nil
		},
	)
	if err != nil {
		fmt.Println("wait for output:", err)
		return
	}
	fmt.Println("build ready")
	// Output: build ready
}

// ExampleControlClient_NextNotification waits for a pane's output without
// reading the pane. tmux sends what a pane writes as it is written, so nothing
// polls, nothing forks a tmux process per round, and no screen is searched.
//
// The window runs the program directly instead of typing it into a shell, so
// there is no echoed command line to tell apart from the program's own output.
func ExampleControlClient_NextNotification() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-output-events",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "stream"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	control, err := server.OpenControl(ctx, session)
	if err != nil {
		fmt.Println("open control:", err)
		return
	}
	defer func() { _ = control.Close() }()

	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Command: "sh -c 'sleep 1; printf \"service ready\\n\"; sleep 60'",
	})
	if err != nil {
		fmt.Println("create window:", err)
		return
	}
	pane, err := window.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	var written []byte
	for !bytes.Contains(written, []byte("service ready")) {
		notification, err := control.NextNotification(ctx)
		if err != nil {
			fmt.Println("wait for output:", err)
			return
		}
		id, data, isOutput := notification.Output()
		if isOutput && id == pane.ID() {
			written = append(written, data...)
		}
	}
	fmt.Println("the pane reported it was ready")
	// Output: the pane reported it was ready
}

// ExamplePane_CaptureToFile watches a pane on a connected handle. Every tmux
// command it sends prints nothing, so the loop reuses the control connection
// instead of starting a tmux process per round the way Pane.Capture does.
func ExamplePane_CaptureToFile() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-capture-to-file",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	// tmux writes this file, so it has to be a path the tmux server can reach.
	// A directory this process owns is one, because both run on this machine.
	directory, err := os.MkdirTemp("", "libtmux-go-capture")
	if err != nil {
		fmt.Println("create a directory for the capture:", err)
		return
	}
	defer func() { _ = os.RemoveAll(directory) }()
	path := filepath.Join(directory, "pane.txt")

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "build"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	command := "printf '\\nbuild ready\\n'"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}

	// The lines are the ones Pane.Capture reports, so the whole-line comparison
	// that survives the shell's echo is unchanged.
	err = tmux.Poll(
		ctx,
		10*time.Millisecond,
		func(ctx context.Context) (bool, error) {
			lines, err := pane.CaptureToFile(
				ctx,
				path,
				tmux.CapturePaneRequest{},
			)
			if err != nil {
				return false, err
			}
			return slices.Contains(lines, "build ready"), nil
		},
	)
	if err != nil {
		fmt.Println("wait for output:", err)
		return
	}
	fmt.Println("build ready")
	// Output: build ready
}

// ExampleSession_OpenControl binds ordinary model values to owned control-mode
// lanes.
func ExampleSession_OpenControl() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-control-pool",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "work"})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	connection, err := session.OpenControl(ctx, tmux.ConnectionOptions{})
	if err != nil {
		fmt.Println("open control connection:", err)
		return
	}
	defer func() { _ = connection.Close() }()

	windows, err := connection.Session().SearchWindows(ctx, nil)
	if err != nil {
		fmt.Println("search windows:", err)
		return
	}
	fmt.Println("windows:", len(windows))
	// Output: windows: 1
}

func ExamplePane_OpenObservation() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-pane-observation",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "observe"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}

	// The observation owns a dedicated control client. Close releases it.
	observation, err := pane.OpenObservation(ctx)
	if err != nil {
		fmt.Println("open observation:", err)
		return
	}
	defer func() { _ = observation.Close() }()

	command := "printf 'observation ready\\n'"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}
	var output []byte
	for !bytes.Contains(output, []byte("observation ready")) {
		notification, err := observation.NextNotification(ctx)
		if err != nil {
			fmt.Println("next notification:", err)
			return
		}
		paneID, data, isOutput := notification.Output()
		if isOutput && paneID == pane.ID() {
			output = append(output, data...)
		}
	}
	fmt.Println(
		"observed:",
		bytes.Contains(output, []byte("observation ready")),
	)

	if err := observation.Close(); err != nil {
		fmt.Println("close observation:", err)
		return
	}
	_, err = observation.NextNotification(ctx)
	fmt.Println("closed:", errors.Is(err, os.ErrClosed))
	// Output:
	// observed: true
	// closed: true
}

func ExampleServer_OpenNotifications() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-server-notifications",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "work"})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	stream, err := server.OpenNotifications(
		ctx,
		session,
		tmux.NotificationOptions{},
	)
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = stream.Close() }()

	fmt.Println("opened")
	// Output: opened
}

func ExampleSession_OpenNotifications() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := exampleServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-session-notifications",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "work"})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// The stream owns its observation-only control client. Close releases it.
	stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = stream.Close() }()

	if _, err := session.Rename(ctx, "renamed"); err != nil {
		fmt.Println("rename session:", err)
		return
	}
	for {
		notification, err := stream.Next(ctx)
		if err != nil {
			fmt.Println("next notification:", err)
			return
		}
		arguments := notification.Arguments()
		if notification.Kind() == tmux.ControlNotificationSessionRenamed &&
			len(arguments) == 2 && arguments[1] == "renamed" {
			fmt.Println("renamed:", arguments[1])
			break
		}
	}

	if err := stream.Close(); err != nil {
		fmt.Println("close notifications:", err)
		return
	}
	_, err = stream.Next(ctx)
	fmt.Println("closed:", errors.Is(err, os.ErrClosed))
	// Output:
	// renamed: renamed
	// closed: true
}

func ExamplePane_Writer() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-pane-writer",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	// A plain POSIX shell keeps the pane's startup out of the example.
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "type", Command: "sh"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	observation, err := pane.OpenObservation(ctx)
	if err != nil {
		fmt.Println("open observation:", err)
		return
	}
	defer func() { _ = observation.Close() }()

	// Typing and reading take turns. A terminal echoes what is typed as it
	// arrives, so a second command typed while the first is still printing
	// shares a line with that output: the echo has no newline of its own yet.
	writer := pane.Writer(ctx)
	scanner := bufio.NewScanner(observation.Reader(ctx))
	// Each newline is the Enter key, so each pass types one command.
	for _, word := range []string{"one", "two"} {
		if _, err := fmt.Fprintln(writer, "printf '"+word+"\\n'"); err != nil {
			fmt.Println("write:", err)
			return
		}
		// These are the terminal's bytes: the echo comes first, and a shell
		// still starting prints its prompt on the reply's line. The typed
		// line ends in a quote, so only the reply ends in the word.
		for scanner.Scan() {
			if strings.HasSuffix(scanner.Text(), word) {
				fmt.Println(word)
				break
			}
		}
	}
	// Output:
	// one
	// two
}

func ExamplePaneObservation_WaitFor() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-observation-waitfor",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "wait", Command: "sh"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	// Open the wait before typing, so output between the two is not missed.
	observation, err := pane.OpenObservation(ctx)
	if err != nil {
		fmt.Println("open observation:", err)
		return
	}
	defer func() { _ = observation.Close() }()

	if _, err := fmt.Fprintln(
		pane.Writer(ctx),
		"printf '\\nbuild ready\\n'",
	); err != nil {
		fmt.Println("write:", err)
		return
	}
	// tmux wakes the wait as the pane writes; nothing polls. The shell echoes
	// the command first, so match the line the command prints, not its text.
	text, err := observation.WaitFor(ctx, func(text string) bool {
		return strings.Contains(text, "build ready\n")
	})
	if err != nil {
		fmt.Println("wait for output:", err)
		return
	}
	fmt.Println(strings.Contains(text.Text, "build ready"))
	// Output: true
}

func ExamplePaneObservation_Reader() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-observation-reader",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "read", Command: "sh"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	observation, err := pane.OpenObservation(ctx)
	if err != nil {
		fmt.Println("open observation:", err)
		return
	}
	defer func() { _ = observation.Close() }()

	if _, err := fmt.Fprintln(
		pane.Writer(ctx),
		"printf 'ready\\n'",
	); err != nil {
		fmt.Println("write:", err)
		return
	}
	// The reader is a byte stream, so any consumer of an io.Reader works on
	// it. The typed command echoes first and ends in a quote; the reply is
	// the line that ends in the word, whether or not a prompt precedes it.
	reader := bufio.NewReader(observation.Reader(ctx))
	matched, err := regexp.MatchReader(`(?m)\bready\r?$`, reader)
	fmt.Println(matched, err)
	// Output: true <nil>
}

func ExamplePaneObservation_Notifications() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-observation-range",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "range", Command: "sh"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	observation, err := pane.OpenObservation(ctx)
	if err != nil {
		fmt.Println("open observation:", err)
		return
	}
	defer func() { _ = observation.Close() }()

	if _, err := fmt.Fprintln(
		pane.Writer(ctx),
		"printf 'seen\\n'",
	); err != nil {
		fmt.Println("write:", err)
		return
	}
	// Every notification on the connection, as a range loop; output for this
	// pane is picked out by identity. tmux chooses where one notification's
	// bytes end, which need not be where a line does, so what is looked for
	// is collected across them rather than expected within one.
	var heard []byte
	for notification, err := range observation.Notifications(ctx) {
		if err != nil {
			fmt.Println("notification:", err)
			return
		}
		if id, data, isOutput := notification.Output(); isOutput &&
			id == pane.ID() {
			heard = append(heard, data...)
		}
		if bytes.Contains(heard, []byte("seen\r\n")) {
			fmt.Println("heard the pane")
			break
		}
	}
	// Output: heard the pane
}

// A stream that overflowed, or that tmux ended, cannot be resumed: close it,
// open another, and arm its subscriptions again. Anything that happened in the
// gap is not replayed, so read the state that matters from tmux first.
func ExampleNotificationStream() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-stream-recovery",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "watch"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	// A small backlog and a reader that is busy elsewhere while a pane prints
	// a mebibyte. A second stream, which sees no pane output, says when the
	// pane is gone.
	stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{
		IncludePaneOutput: true,
		BacklogBytes:      64 << 10,
	})
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = stream.Close() }()
	done, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = done.Close() }()

	if _, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Command: "sh -c 'yes xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" +
			" | head -c 1048576'",
	}); err != nil {
		fmt.Println("new window:", err)
		return
	}
	for notification, err := range done.Notifications(ctx) {
		if err != nil {
			fmt.Println("wait for the pane:", err)
			return
		}
		// tmux 3.8 reports the window closing in the attached session as
		// window-close; earlier releases as unlinked-window-close.
		kind := notification.Kind()
		if kind == tmux.ControlNotificationWindowClose ||
			kind == tmux.ControlNotificationUnlinkedWindowClose {
			break
		}
	}

	// Reads return what was queued, then the overflow.
	for err == nil {
		_, err = stream.Next(ctx)
	}
	fmt.Println(
		"overflowed:",
		errors.Is(err, tmux.ErrControlNotificationOverflow),
	)
	fmt.Println("ended:", errors.Is(err, tmux.ErrControlClosed))

	// Recover: close, reopen, subscribe again.
	if err := stream.Close(); err != nil {
		fmt.Println("close:", err)
		return
	}
	stream, err = session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		fmt.Println("reopen:", err)
		return
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Subscribe(ctx, tmux.SubscriptionRequest{
		Name: "windows", Format: "#{session_windows}",
	}); err != nil {
		fmt.Println("subscribe:", err)
		return
	}
	if _, err := session.NewWindow(ctx, tmux.NewWindowRequest{}); err != nil {
		fmt.Println("new window:", err)
		return
	}
	for notification, err := range stream.Notifications(ctx) {
		if err != nil {
			fmt.Println("notification:", err)
			return
		}
		if change, ok := notification.Subscription(); ok &&
			change.Value == "2" {
			fmt.Println("recovered:", change.Name, "=", change.Value)
			break
		}
	}
	// Output:
	// overflowed: true
	// ended: false
	// recovered: windows = 2
}

func ExampleNotificationStream_Subscribe() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-subscribe",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "watch"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = stream.Close() }()

	// tmux evaluates the format itself and reports each change; nothing here
	// asks twice.
	if err := stream.Subscribe(ctx, tmux.SubscriptionRequest{
		Name: "windows", Format: "#{session_windows}",
	}); err != nil {
		fmt.Println("subscribe:", err)
		return
	}
	if _, err := session.NewWindow(ctx, tmux.NewWindowRequest{}); err != nil {
		fmt.Println("new window:", err)
		return
	}
	for notification, err := range stream.Notifications(ctx) {
		if err != nil {
			fmt.Println("notification:", err)
			return
		}
		if change, ok := notification.Subscription(); ok &&
			change.Value == "2" {
			fmt.Println(change.Name, "=", change.Value)
			break
		}
	}
	// Output: windows = 2
}

func ExampleNotificationStream_Unsubscribe() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-unsubscribe",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "watch"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		fmt.Println("open notifications:", err)
		return
	}
	defer func() { _ = stream.Close() }()

	request := tmux.SubscriptionRequest{Name: "name", Format: "#{session_name}"}
	if err := stream.Subscribe(ctx, request); err != nil {
		fmt.Println("subscribe:", err)
		return
	}
	// The name is all tmux needs to stop reporting it.
	fmt.Println("unsubscribed:", stream.Unsubscribe(ctx, request.Name))
	// Output: unsubscribed: <nil>
}

func ExampleSession_Run() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-session-run",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "run"})
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// The command has a terminal, and its exit status is a result rather
	// than an error. The window it ran in is gone by the time Run returns.
	result, err := session.Run(
		ctx,
		"printf 'built\\n'; exit 3",
		tmux.RunOptions{},
	)
	if err != nil {
		fmt.Println("run:", err)
		return
	}
	fmt.Println(result.Lines, result.Status)
	// Output: [built] 3
}

func ExampleServer_LoadBufferFrom() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-load-buffer-from",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	if _, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "payload"},
	); err != nil {
		fmt.Println("create session:", err)
		return
	}

	// A payload tmux reads as a stream: no quoting applies to it, and neither
	// argv nor tmux's command-length limit bounds it.
	name := "example"
	if err := server.LoadBufferFrom(
		ctx,
		strings.NewReader("$HOME 'quoted'\x00"),
		tmux.LoadBufferFromOptions{Name: &name},
	); err != nil {
		fmt.Println("load buffer:", err)
		return
	}
	var buffer bytes.Buffer
	if err := server.SaveBufferTo(
		ctx, &buffer, tmux.SaveBufferToOptions{Name: &name},
	); err != nil {
		fmt.Println("save buffer:", err)
		return
	}
	fmt.Printf("%q\n", buffer.String())
	// Output: "$HOME 'quoted'\x00"
}

func ExamplePane_CaptureTo() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-capture-to",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "capture"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	pane, err := session.ResolveActivePane(ctx)
	if err != nil {
		fmt.Println("resolve pane:", err)
		return
	}
	command := "printf '\\ncaptured\\n'"
	if err := pane.SendKeys(
		ctx,
		tmux.SendKeysRequest{Command: &command},
	); err != nil {
		fmt.Println("send keys:", err)
		return
	}

	// The screen is written to a writer rather than returned, so a long
	// scrollback never lands in this program's memory. It is a point in time,
	// so this reads until the line the shell was asked to print is there.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var screen bytes.Buffer
		if err := pane.CaptureTo(
			ctx,
			&screen,
			tmux.CapturePaneRequest{},
		); err != nil {
			fmt.Println("capture:", err)
			return
		}
		// A whole line, because the shell echoed the command as it was typed
		// and that echo contains the same word.
		if slices.Contains(strings.Split(screen.String(), "\n"), "captured") {
			fmt.Println("captured")
			return
		}
		select {
		case <-ctx.Done():
			fmt.Println("timed out waiting for output")
			return
		case <-ticker.C:
		}
	}
	// Output: captured
}

func ExampleRunning_StreamTo() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-stream-to",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "stream"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}

	// Start returns while the command runs; StreamTo copies what it prints
	// and returns the same result Wait would. The command waits before its
	// first line because the stream begins where StreamTo opens it, and after
	// it because tmux can drop the last write before a process exits.
	running, err := session.Start(ctx,
		"sleep 1; printf 'streaming\\n'; sleep 1", tmux.RunOptions{},
	)
	if err != nil {
		fmt.Println("start:", err)
		return
	}
	var printed bytes.Buffer
	result, err := running.StreamTo(ctx, &printed)
	if err != nil {
		fmt.Println("stream:", err)
		return
	}
	fmt.Println(strings.TrimSpace(printed.String()), result.Status)
	// Output: streaming 0
}

func ExampleErrNotFound() {
	ctx, cancel := context.WithTimeout(context.Background(), exampleWaitBudget)
	defer cancel()
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-go-example-notfound",
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	defer killExampleServer(server)

	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "project"},
	)
	if err != nil {
		fmt.Println("create session:", err)
		return
	}
	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{})
	if err != nil {
		fmt.Println("create window:", err)
		return
	}
	pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{})
	if err != nil {
		fmt.Println("split pane:", err)
		return
	}
	if err := pane.Kill(ctx); err != nil {
		fmt.Println("kill pane:", err)
		return
	}

	// A lookup that found nothing and a command tmux refused for a target
	// that is gone are the same condition, so one check covers both.
	_, lookupErr := server.Pane(ctx, tmux.PaneID("%999999"))
	commandErr := pane.Kill(ctx)
	fmt.Println(
		errors.Is(lookupErr, tmux.ErrNotFound),
		errors.Is(commandErr, tmux.ErrNotFound),
	)
	// Output: true true
}

func ExampleCommandObserver() {
	var commands []string
	server, err := tmux.NewServer(tmux.ServerOptions{
		// A socket of this example's own, so it never reaches a tmux the
		// reader happens to be running.
		SocketName: "libtmux-go-example-observer",
		CommandObserver: func(trace tmux.CommandTrace) {
			if trace.Subcommand == "list-sessions" {
				commands = append(
					commands,
					trace.Subcommand+" over "+trace.Transport.String(),
				)
			}
		},
	})
	if err != nil {
		fmt.Println("new server:", err)
		return
	}
	// Observers also see version probes. Select the command of interest;
	// it is observed whether or not tmux liked it.
	_, _ = server.Cmd(context.Background(), "list-sessions")
	fmt.Println(commands[0])
	// Output: list-sessions over process
}

func ExamplePane_MarshalJSON() {
	// A record encodes its identity and what tmux said when it was
	// materialized. The zero record has neither, which is what makes the
	// shape readable here without a tmux.
	encoded, err := json.Marshal(tmux.Pane{})
	if err != nil {
		fmt.Println("marshal:", err)
		return
	}
	fmt.Println(string(encoded))
	// Output: {"id":"","sessionId":"","windowId":"","windowIndex":0,"index":0,"formats":{}}
}

func ExampleSelectLayoutRequest_Validate() {
	request := tmux.SelectLayoutRequest{Layout: "b25d,80x24,0,0,0"}
	fmt.Println(request.Validate())

	request.Spread = true
	fmt.Println(
		errors.Is(request.Validate(), tmux.ErrInvalidServerCommandRequest),
	)
	// Output:
	// <nil>
	// true
}

func ExampleServer_ValidateLayouts() {
	server := tmux.Server{}
	err := server.ValidateLayouts(
		context.Background(),
		func(yield func(string, int) bool) {
			if yield("even-h", 2) {
				yield("b25d,80x24,0,0,0", 2)
			}
		},
	)
	fmt.Println(errors.Is(err, tmux.ErrInvalidServerCommandRequest))
	// Output: true
}
