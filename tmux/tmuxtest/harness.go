// Package tmuxtest runs your program inside a real tmux and lets a test assert
// on what it drew. It isolates servers and polls panes instead of sleeping.
//
// It needs a real tmux, so it runs on Unix; [Main] reports an unsupported
// platform rather than starting one. [StartPTYProcess] needs Linux.
//
// # Testing a program
//
// [RunInPane] owns the server, session, and pane for the test:
//
//	func TestReadyBanner(t *testing.T) {
//		ctx := context.Background()
//		pane := tmuxtest.RunInPane(ctx, t, "./mytui --watch")
//
//		tmuxtest.WaitForText(ctx, t, pane, "ready")
//		tmuxtest.Type(ctx, t, pane, "q")
//	}
//
// Failed waits print the last screen. [WaitForLine] matches a whole line,
// [WaitForScreen] takes a condition, and [Screen] reads without waiting. Screen
// waits use notifications on qualified daemons and bounded polling below 3.7.
//
// [RunInPane] uses a startup-file-free POSIX shell and fixed [ShellPrompt]. Use
// [ServerOptions.FixedShell] for the same behavior on a custom server.
//
// # Testing tmux itself
//
// [NewServer] returns an isolated [tmux.Server]. [NewSession] and [NewWindow]
// register resource cleanup with the test.
//
// # Setup and lifecycle
//
// Call [Main] exactly once from TestMain before creating servers. It redirects
// temporary and tmux socket roots, clears the variables that point a tmux
// client at a server outside them, then cleans registered servers. A server a
// test leaves running in the root is stopped, and the run fails for it.
//
//	func TestMain(m *testing.M) {
//		os.Exit(tmuxtest.Main(m))
//	}
//	func TestWindow(t *testing.T) {
//		ctx := context.Background()
//		server := tmuxtest.NewServer(ctx, t)
//		session := tmuxtest.NewSession(ctx, t, server, tmux.NewSessionRequest{})
//		window := tmuxtest.NewWindow(ctx, t, session, tmux.NewWindowRequest{})
//		_ = window
//	}
//
// Setup failures call [testing.TB.Fatal].
//
// # Isolation and compatibility
//
// Each server uses a short private socket, harness-owned config, and environment
// without tmux targeting variables. tmux 3.3a or newer is required. The harness
// supports Unix; [StartPTYProcess] requires Linux. Cleanup uses stable tmux IDs,
// remains owned by the creating test, and is bounded and retried.
//
// # Context and failures
//
// [NewServer] and [NewControlMode] contexts bound startup, not returned-resource
// lifetime. [StartPTYProcess] is the exception: its context owns the child.
// Resource cleanup uses fresh bounded contexts, and request inputs are copied.
// Nil and empty environments or names retain their documented distinction.
// Failure guidance omits commands, output, paths, options, and environment values.
//
// # Control clients and subprocesses
//
// [NewControlMode] requires tmux 3.7 before attaching a control client with one
// output reader and a disk-backed spool. [StartPTYProcess] starts a child with a private controlling
// terminal and a memory-backed transcript. Call [ControlMode.Close] or
// [PTYProcess.Close] to release these owned resources.
//
// # Concurrency
//
// [WaitFor] calls its condition serially. [ControlMode.Read] has one reader,
// and [PTYProcess.Write] serializes writers. Close operations on [ControlMode]
// and [PTYProcess] are safe to call concurrently and more than once.
package tmuxtest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/internal/tmuxcmd"
)

// ServerOptions configures a harness-owned [tmux.Server]. All inputs are copied
// before filesystem or process operations, so callers retain ownership.
type ServerOptions struct {
	// Binary is the tmux executable.
	// An empty value uses LIBTMUX_TEST_TMUX, falling back to LIBTMUX_TMUX and
	// then resolving tmux from PATH.
	// An empty or whitespace-only variable counts as unset.
	Binary string
	// Config is appended to the harness-owned config file; it cannot replace the
	// private file that prevents user configuration from loading.
	Config []byte
	// ProcessEnvironment supplies the server environment. Nil snapshots the
	// current process environment, while a non-nil empty slice remains empty.
	// TMUX, TMUX_PANE, and every LIBTMUX_SOCKET* variable are removed in
	// either case. TMUX_TMPDIR is kept.
	ProcessEnvironment []string
	// InitialSession starts the daemon with this copied request. Nil returns a
	// lazy bare server; a later tmux command may start it.
	InitialSession *tmux.NewSessionRequest
	// FixedShell gives panes without an explicit command a POSIX shell with no
	// startup files and the prompt ShellPrompt. RunInPane sets it; the default
	// preserves tmux process behavior for tests that need it.
	FixedShell bool
}

// RequireVersion skips a feature's positive test when the selected daemon, or
// the executable that would start it, is older than minimum. Other version-check
// failures fail the test. Refusal tests should call the operation directly.
func RequireVersion(ctx context.Context, t testing.TB, server tmux.Server, minimum string) {
	t.Helper()
	version, err := tmux.ParseVersion(minimum)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.RequireVersion(ctx, version); err != nil {
		if errors.Is(err, tmux.ErrVersionTooLow) {
			t.Skip(err)
		}
		t.Fatal(harnessFailure("qualify feature version", err))
	}
}

// ShellPrompt is the prompt drawn when [ServerOptions.FixedShell] is enabled.
const ShellPrompt = "tmuxtest$ "

func fixedShellConfigFor(shell string) string {
	if shell == "" || shell == "/bin/sh" {
		return fixedShellConfig
	}
	innerShell := shellSingleQuote(shell)
	return "set -g default-shell " + tmuxDoubleQuote(shell) + "\n" +
		"set -g default-command " + tmuxDoubleQuote("ENV= PS1="+shellSingleQuote(ShellPrompt)+" "+innerShell+" -i") + "\n"
}

func tmuxDoubleQuote(value string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`)
	return `"` + replacer.Replace(value) + `"`
}

func shellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

const (
	// An empty private config still prevents tmux from loading user configuration.
	harnessIsolationConfig = ""
	// fixedShellConfig supplies the default command for panes without one.
	fixedShellConfig = "set -g default-shell /bin/sh\n" +
		"set -g default-command \"ENV= PS1='" + ShellPrompt + "' /bin/sh -i\"\n"
	maxSocketPathBytes = 103
	// maxDefaultSocketBytes bounds the default socket,
	// TMUX_TMPDIR/tmux-<uid>/default, so that it stays well inside the limit
	// of a Unix socket path.
	maxDefaultSocketBytes = 100
	cleanupTimeout        = 3 * time.Second
	// leakGrace is how long a server found at the end of the run may take to
	// finish exiting before it counts as left running.
	leakGrace           = time.Second
	perTestCleanupTries = 3
	// cleanupRetryGap gives an in-progress daemon shutdown time to complete.
	cleanupRetryGap = 100 * time.Millisecond
	// lostServerMessage is what a tmux client reports when the connection it
	// made is closed without a reply.
	lostServerMessage = "server exited unexpectedly"
)

var (
	errInvalidHarnessState  = errors.New("tmuxtest: invalid harness state")
	errHarnessProcessExited = errors.New("tmuxtest: process exited")
	errHarnessOperation     = errors.New("tmuxtest: operation error")
)

type harnessOperationError struct {
	operation      string
	status         string
	classification error
}

func (e *harnessOperationError) Error() string {
	return fmt.Sprintf("tmuxtest: %s failed: %s", e.operation, e.status)
}

func (e *harnessOperationError) Unwrap() error { return e.classification }

func harnessFailure(operation string, cause error) error {
	if cause == nil {
		return nil
	}
	status := "operation error"
	classification := errHarnessOperation
	switch {
	case errors.Is(cause, context.Canceled):
		status = "canceled"
		classification = context.Canceled
	case errors.Is(cause, context.DeadlineExceeded):
		status = "deadline exceeded"
		classification = context.DeadlineExceeded
	case errors.Is(cause, exec.ErrNotFound):
		status = "not found"
		classification = exec.ErrNotFound
	case errors.Is(cause, os.ErrNotExist):
		status = "not found"
		classification = os.ErrNotExist
	case errors.Is(cause, os.ErrPermission):
		status = "permission denied"
		classification = os.ErrPermission
	case errors.Is(cause, tmux.ErrCommand):
		status = "command failed"
		classification = tmux.ErrCommand
	case errors.Is(cause, errInvalidHarnessState):
		status = "invalid state"
		classification = errInvalidHarnessState
	default:
		if _, ok := errors.AsType[*exec.ExitError](cause); ok {
			status = "process exited"
			classification = errHarnessProcessExited
		}
	}
	return &harnessOperationError{
		operation:      operation,
		status:         status,
		classification: classification,
	}
}

type serverRecord struct {
	server        tmux.Server
	tempDir       string
	socketPath    string
	configFile    string
	pid           int
	daemonStopped bool
}

var suite = struct {
	sync.Mutex
	active  bool
	root    string
	records map[string]*serverRecord
}{records: make(map[string]*serverRecord)}

type failureGuidanceState struct {
	sync.Mutex
	allSocketsCleaned bool
}

var failureGuidance = struct {
	sync.Mutex
	states map[testing.TB]*failureGuidanceState
}{states: make(map[testing.TB]*failureGuidanceState)}

// These variables keep derived paths short and named sockets inside the suite root.
var suiteEnvironment = []string{"TMPDIR", "GOTMPDIR", "TMUX_TMPDIR"}

// socketSelectorPrefix starts every variable a libtmux port may read to pick a
// socket. The suite clears them with TMUX and TMUX_PANE, which tmux follows
// to the server a command was typed inside and to the pane it targets.
const socketSelectorPrefix = "LIBTMUX_SOCKET"

const (
	testTmuxVariable       = "LIBTMUX_TEST_TMUX"
	legacyTestTmuxVariable = "LIBTMUX_TMUX"
)

// SuiteRootTagVariable names the environment variable that tags a suite's
// temporary root. go test runs packages in parallel and every suite among them
// creates a root beside the others, so a test spawning a child suite sets this
// to tell its child's root from theirs.
const SuiteRootTagVariable = "LIBTMUX_SUITE_ROOT_TAG"

func suiteRootPrefix() string {
	if tag := os.Getenv(SuiteRootTagVariable); tag != "" {
		return "ltg-" + tag + "-"
	}
	return "ltg-"
}

// Main runs the one-call package lifecycle for tmuxtest. It prepares short
// temporary paths, redirects [suiteEnvironment] into them, clears the
// variables that select a server outside them, stages LIBTMUX_TEST_TMUX (or
// LIBTMUX_TMUX) first on PATH when set, runs m, cleans registered servers,
// restores the environment, and returns the final status. It returns 2 without
// running m when a configured test executable cannot be resolved or the
// environment would still reach a server outside the suite.
//
// After m returns, Main scans the whole suite root for sockets and stops each
// server still answering on one with kill-server. Such a server is a test's
// leak: Main reports how many it found, without naming a path, and returns 1
// even when every test passed. The root is kept while a server still answers
// in it. TestMain should return its result through [os.Exit].
func Main(m *testing.M) int {
	if !platformSupported() {
		fmt.Fprintf(os.Stderr, "tmuxtest: real tmux tests are unsupported on %s\n", runtime.GOOS)
		return 2
	}
	return runSuite(m.Run)
}

func runSuite(run func() int) int {
	var suiteTmux string
	if _, configured := configuredTestTmux(os.Environ()); configured {
		resolved, err := resolveTestTmux()
		if err != nil {
			fmt.Fprintln(os.Stderr, harnessFailure("resolve tmux executable", err))
			return 2
		}
		suiteTmux = resolved
	}
	root, err := os.MkdirTemp(shortTempBase(), suiteRootPrefix())
	if err != nil {
		fmt.Fprintln(os.Stderr, harnessFailure("create short temporary root", err))
		return 2
	}
	restoreEnvironment, err := replaceSuiteEnvironment(root, suiteTmux)
	if err != nil {
		fmt.Fprintln(os.Stderr, harnessFailure("redirect the suite environment", err))
		_ = os.RemoveAll(root)
		return 2
	}
	if err := assertSandboxed(root); err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = restoreEnvironment()
		_ = os.RemoveAll(root)
		return 2
	}

	suite.Lock()
	if suite.active {
		suite.Unlock()
		fmt.Fprintln(os.Stderr, "tmuxtest: Main called while another suite is active")
		_ = restoreEnvironment()
		_ = os.RemoveAll(root)
		return 2
	}
	suite.active = true
	suite.root = root
	suite.records = make(map[string]*serverRecord)
	suite.Unlock()

	code := run()
	if code != 0 && suiteTmux != "" {
		logSelectedTmuxVersion(suiteTmux)
	}
	cleanupErr := cleanupRegisteredServers()
	surviving := registeredServers()
	if cleanupErr != nil {
		fmt.Fprintln(os.Stderr, "tmuxtest: suite cleanup failed")
		if code == 0 {
			code = 1
		}
	}
	tmuxPath := suiteTmux
	if tmuxPath == "" {
		tmuxPath, _ = resolveTestTmux()
	}
	leaks := stopLeakedServers(root, tmuxPath)
	if message := leaks.message(); message != "" {
		fmt.Fprintln(os.Stderr, message)
		if code == 0 {
			code = 1
		}
	}

	suite.Lock()
	suite.active = false
	suite.root = ""
	suite.records = make(map[string]*serverRecord)
	suite.Unlock()
	if err := restoreEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, harnessFailure("restore the suite environment", err))
		if code == 0 {
			code = 1
		}
	}
	if !leaks.keepsRoot() && (cleanupErr == nil || !reachableDaemonRemains(surviving)) {
		if err := os.RemoveAll(root); err != nil {
			fmt.Fprintln(os.Stderr, harnessFailure("remove temporary root", err))
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}

// NewServer starts an isolated [tmux.Server] with a session named "work".
// Startup uses ctx and the harness timeout, whichever ends first. It registers
// bounded cleanup with t; setup failures call [testing.TB.Fatal]. The context
// does not govern later server cleanup or daemon lifetime.
func NewServer(ctx context.Context, t testing.TB) tmux.Server {
	t.Helper()
	initialSession := tmux.NewSessionRequest{Name: "work"}
	server := NewServerWithOptions(ctx, t, ServerOptions{InitialSession: &initialSession})
	return server
}

// NewServerWithOptions prepares an isolated harness-owned [tmux.Server] from
// options. Initial startup uses ctx and the harness timeout, whichever ends
// first. The daemon starts only when [ServerOptions.InitialSession] is non-nil
// or a later tmux command starts it. It registers bounded cleanup with t; setup
// failures call [testing.TB.Fatal]. The context does not govern later cleanup
// or daemon lifetime.
func NewServerWithOptions(
	ctx context.Context,
	t testing.TB,
	options ServerOptions,
) tmux.Server {
	t.Helper()
	server, _ := newServerWithOptions(ctx, t, captureServerOptions(options), true, true)
	return server
}

func newServer(
	ctx context.Context,
	t testing.TB,
	binary string,
	registerCleanup bool,
	exactConfig bool,
) (tmux.Server, *serverRecord) {
	t.Helper()
	initialSession := tmux.NewSessionRequest{Name: "work"}
	return newServerWithOptions(ctx, t, ServerOptions{
		Binary:         binary,
		InitialSession: &initialSession,
	}, registerCleanup, exactConfig)
}

func newServerWithOptions(
	ctx context.Context,
	t testing.TB,
	options ServerOptions,
	registerCleanup bool,
	exactConfig bool,
) (tmux.Server, *serverRecord) {
	t.Helper()
	var guidance *failureGuidanceState
	if registerCleanup {
		guidance = registerFailureGuidance(t)
	}

	binary := options.Binary
	if binary == "" {
		var err error
		binary, err = resolveTestTmux()
		if err != nil {
			t.Fatal(harnessFailure("resolve tmux executable", err))
		}
	}
	root, err := activeSuiteRoot()
	if err != nil {
		t.Fatal(err)
	}
	tempDir, err := os.MkdirTemp(root, "s-")
	if err != nil {
		t.Fatal(harnessFailure("create server directory", err))
	}
	socketPath := filepath.Join(tempDir, "s")
	processEnvironment := options.ProcessEnvironment
	if processEnvironment == nil {
		processEnvironment = os.Environ()
	}
	configFile := ""
	if exactConfig {
		configFile = filepath.Join(tempDir, "tmux.conf")
		config := make([]byte, 0, len(harnessIsolationConfig)+len(options.Config))
		config = append(config, harnessIsolationConfig...)
		if options.FixedShell {
			config = append(config, fixedShellConfigFor(tmuxcmd.ResolveShell(processEnvironment, nil))...)
		}
		config = append(config, options.Config...)
		if err := os.WriteFile(configFile, config, 0o600); err != nil {
			_ = os.RemoveAll(tempDir)
			t.Fatal(harnessFailure("create isolated tmux config", err))
		}
	}
	if len([]byte(socketPath)) > maxSocketPathBytes {
		_ = os.RemoveAll(tempDir)
		t.Fatal(harnessFailure("validate socket path", errInvalidHarnessState))
	}

	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary:             binary,
		SocketPath:         socketPath,
		ConfigFile:         configFile,
		ProcessEnvironment: scrubTmuxEnvironment(processEnvironment),
	})
	if err != nil {
		_ = os.RemoveAll(tempDir)
		t.Fatal(harnessFailure("construct tmux server", err))
	}
	record := &serverRecord{
		server:     server,
		tempDir:    tempDir,
		socketPath: socketPath,
		configFile: configFile,
	}
	registerServer(record)
	if registerCleanup {
		t.Cleanup(func() {
			err := cleanupWithRetries(record, perTestCleanupTries)
			recordSocketCleanup(guidance, err == nil)
			if err != nil {
				t.Errorf(
					"tmuxtest: harness-owned socket cleanup failed after %d attempts",
					perTestCleanupTries,
				)
			}
		})
	}

	if options.InitialSession == nil {
		return server, record
	}
	startupCtx, cancel := context.WithTimeout(ctx, hangguard.Wait)
	defer cancel()
	_, err = server.NewSession(startupCtx, *options.InitialSession)
	if err != nil {
		t.Fatal(harnessFailure("create initial session", err))
	}
	pidResult := runCommand(startupCtx, server, "display-message", "-p", "#{pid}")
	if err := commandFailure("display-message", pidResult); err != nil {
		t.Fatal(err)
	}
	if len(pidResult.Stdout) != 1 {
		t.Fatal(harnessFailure("read server pid", errInvalidHarnessState))
	}
	pid, err := strconv.Atoi(pidResult.Stdout[0])
	if err != nil {
		t.Fatal(harnessFailure("parse server pid", err))
	}
	record.pid = pid
	return server, record
}

func registerFailureGuidance(t testing.TB) *failureGuidanceState {
	failureGuidance.Lock()
	defer failureGuidance.Unlock()
	if state, ok := failureGuidance.states[t]; ok {
		return state
	}
	state := &failureGuidanceState{allSocketsCleaned: true}
	failureGuidance.states[t] = state
	t.Cleanup(func() {
		failureGuidance.Lock()
		delete(failureGuidance.states, t)
		failureGuidance.Unlock()
		if !t.Failed() {
			return
		}
		state.Lock()
		cleaned := state.allSocketsCleaned
		state.Unlock()
		logTestReproduction(t)
		if cleaned {
			t.Log("tmuxtest: harness-owned socket cleaned: yes")
			return
		}
		t.Log("tmuxtest: harness-owned socket cleaned: no")
	})
	return state
}

func logTestReproduction(t testing.TB) {
	t.Helper()
	name := sanitizedTopLevelTestName(t.Name())
	if info, ok := debug.ReadBuildInfo(); ok {
		if path, ok := strings.CutSuffix(info.Path, ".test"); ok && path != "" && path != "command-line-arguments" {
			t.Logf("tmuxtest: reproduce: go test -run '^%s$' %s", name, shellQuote(path))
			return
		}
	}
	t.Logf("tmuxtest: reproduce from the package directory: go test -run '^%s$' .", name)
}

func logSelectedTmuxVersion(binary string) {
	server, err := tmux.NewServer(tmux.ServerOptions{Binary: binary})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if version, err := server.Version(ctx); err == nil {
		fmt.Fprintf(os.Stderr, "tmuxtest: selected tmux %s\n", version)
	}
}

func recordSocketCleanup(state *failureGuidanceState, cleaned bool) {
	if cleaned {
		return
	}
	state.Lock()
	state.allSocketsCleaned = false
	state.Unlock()
}

func sanitizedTopLevelTestName(name string) string {
	name, _, _ = strings.Cut(name, "/")
	var sanitized strings.Builder
	for _, character := range name {
		if character >= 'a' && character <= 'z' ||
			character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' ||
			character == '_' {
			sanitized.WriteRune(character)
		} else {
			sanitized.WriteByte('_')
		}
		if sanitized.Len() == 128 {
			break
		}
	}
	if sanitized.Len() == 0 {
		return "Test"
	}
	return sanitized.String()
}

func captureServerOptions(options ServerOptions) ServerOptions {
	options.Config = slices.Clone(options.Config)
	options.ProcessEnvironment = slices.Clone(options.ProcessEnvironment)
	if options.InitialSession != nil {
		initialSession := captureNewSessionRequest(*options.InitialSession)
		options.InitialSession = &initialSession
	}
	return options
}

func activeSuiteRoot() (string, error) {
	suite.Lock()
	defer suite.Unlock()
	if !suite.active {
		return "", errors.New("tmuxtest: NewServer requires tmuxtest.Main in TestMain")
	}
	return suite.root, nil
}

func runCommand(ctx context.Context, server tmux.Server, args ...string) tmux.CommandResult {
	result, err := server.Cmd(ctx, args...)
	if err != nil {
		return tmux.CommandResult{Command: result.Command, Stderr: []string{err.Error()}, ExitCode: -1}
	}
	return result
}

func runCleanupCommand(server tmux.Server, args ...string) tmux.CommandResult {
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	return runCommand(ctx, server, args...)
}

func commandFailure(operation string, result tmux.CommandResult) error {
	if result.ExitCode == 0 {
		return nil
	}
	cause := tmux.ErrCommand
	if result.ExitCode == -1 && len(result.Stderr) == 1 {
		switch result.Stderr[0] {
		case context.Canceled.Error():
			cause = context.Canceled
		case context.DeadlineExceeded.Error():
			cause = context.DeadlineExceeded
		}
	}
	return harnessFailure(operation, cause)
}

func cleanupServer(record *serverRecord) error {
	if record.daemonStopped {
		return removeServerArtifacts(record)
	}
	currentPID, unavailable, err := probeServerPID(record)
	if err != nil {
		return err
	}
	if unavailable {
		record.daemonStopped = true
		return removeServerArtifacts(record)
	}
	record.pid = currentPID

	result := runCleanupCommand(record.server, "kill-server")
	wait := hangguard.Wait
	// A lost reply can follow a delivered kill.
	if result.ExitCode > 0 && !serverUnavailable(result) {
		wait = cleanupTimeout
	}
	if !waitForProcessDeath(currentPID, time.Now().Add(wait)) {
		return errors.Join(
			commandFailure("kill-server", result),
			harnessFailure("stop tmux server", errInvalidHarnessState),
		)
	}

	replacementPID, unavailable, err := probeServerPID(record)
	if err != nil {
		return errors.Join(commandFailure("kill-server", result), err)
	}
	if !unavailable {
		record.pid = replacementPID
		return harnessFailure("verify tmux server stopped", errInvalidHarnessState)
	}
	record.daemonStopped = true
	return removeServerArtifacts(record)
}

func probeServerPID(record *serverRecord) (pid int, unavailable bool, err error) {
	result := runCleanupCommand(record.server, "display-message", "-p", "#{pid}")
	if result.ExitCode != 0 {
		if serverUnavailable(result) && (record.pid <= 0 || !processAlive(record.pid)) {
			return 0, true, nil
		}
		if serverUnavailable(result) {
			return 0, false, harnessFailure(
				"probe tmux server",
				errInvalidHarnessState,
			)
		}
		return 0, false, commandFailure("display-message", result)
	}
	if len(result.Stderr) != 0 {
		return 0, false, harnessFailure("probe tmux server", tmux.ErrCommand)
	}
	if len(result.Stdout) != 1 {
		return 0, false, harnessFailure("read server pid", errInvalidHarnessState)
	}
	pid, err = strconv.Atoi(result.Stdout[0])
	if err != nil {
		return 0, false, harnessFailure("parse server pid", err)
	}
	if pid <= 0 {
		return 0, false, harnessFailure("validate server pid", errInvalidHarnessState)
	}
	return pid, false, nil
}

// serverUnavailable reports whether result says nobody is serving the socket.
//
// "server exited unexpectedly" counts. A distribution tmux built with systemd
// support moves each new pane's child into its own cgroup before it closes the
// descriptors it inherited from the server, and signals stay blocked until
// then. A server killed in that window leaves its listening socket open in the
// child, so a client connects and is reset when the child finally closes it.
// Callers still require the recorded process to be gone.
func serverUnavailable(result tmux.CommandResult) bool {
	if result.ExitCode == 0 || len(result.Stdout) != 0 {
		return false
	}
	for _, line := range result.Stderr {
		if strings.HasPrefix(line, "no server running on ") ||
			line == lostServerMessage {
			return true
		}
		if strings.HasPrefix(line, "error connecting to ") &&
			(strings.Contains(line, "No such file or directory") ||
				strings.Contains(line, "Connection refused")) {
			return true
		}
	}
	return false
}

func removeServerArtifacts(record *serverRecord) error {
	var failures []error
	if err := os.Remove(record.socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		failures = append(failures, harnessFailure("remove tmux socket", err))
	}
	if record.configFile != "" {
		if err := os.Remove(record.configFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, harnessFailure("remove tmux config", err))
		}
	}
	if record.tempDir != "" {
		if filepath.Dir(record.socketPath) != record.tempDir ||
			(record.configFile != "" && filepath.Dir(record.configFile) != record.tempDir) {
			failures = append(failures, harnessFailure("validate server directory", errInvalidHarnessState))
		} else if err := os.Remove(record.tempDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = append(failures, harnessFailure("remove server directory", err))
		}
	}
	return errors.Join(failures...)
}

func cleanupAndUnregister(record *serverRecord) error {
	if err := cleanupServer(record); err != nil {
		return err
	}
	unregisterServer(record.socketPath)
	return nil
}

func cleanupWithRetries(record *serverRecord, attempts int) error {
	return retryCleanup(attempts, cleanupRetryGap, func() error {
		return cleanupAndUnregister(record)
	})
}

// retryCleanup waits between attempts so an in-progress shutdown can complete.
func retryCleanup(attempts int, gap time.Duration, attempt func() error) error {
	if attempts < 1 {
		return errors.New("tmuxtest: cleanup requires at least one attempt")
	}
	var failures []error
	for try := range attempts {
		if try > 0 {
			time.Sleep(gap)
		}
		if err := attempt(); err != nil {
			failures = append(failures, harnessFailure("cleanup tmux server", err))
			continue
		}
		return nil
	}
	return errors.Join(failures...)
}

func waitForProcessDeath(pid int, deadline time.Time) bool {
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return !processAlive(pid)
}

func registerServer(record *serverRecord) {
	suite.Lock()
	defer suite.Unlock()
	suite.records[record.socketPath] = record
}

func unregisterServer(socketPath string) {
	suite.Lock()
	defer suite.Unlock()
	delete(suite.records, socketPath)
}

// registeredServers returns the records still registered. A record is
// unregistered as it is cleaned, so after cleanup what remains is what failed.
func registeredServers() []*serverRecord {
	suite.Lock()
	defer suite.Unlock()
	records := make([]*serverRecord, 0, len(suite.records))
	for _, record := range suite.records {
		records = append(records, record)
	}
	return records
}

// reachableDaemonRemains decides whether the suite root must survive for a
// daemon whose socket is otherwise no longer reachable.
func reachableDaemonRemains(records []*serverRecord) bool {
	for _, record := range records {
		if !record.daemonStopped && record.pid > 0 && processAlive(record.pid) {
			return true
		}
	}
	return false
}

func cleanupRegisteredServers() error {
	suite.Lock()
	records := make([]*serverRecord, 0, len(suite.records))
	for _, record := range suite.records {
		records = append(records, record)
	}
	suite.Unlock()

	var failures []error
	for _, record := range records {
		if err := cleanupAndUnregister(record); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// scrubTmuxEnvironment returns environment without the variables that select a
// server. TMUX_TMPDIR stays: it is where a command that names no socket looks,
// so a child that loses it would look in the user's directory instead of the
// suite's.
func scrubTmuxEnvironment(environment []string) []string {
	cleaned := make([]string, 0, len(environment))
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if !isAmbientTmuxName(key) {
			cleaned = append(cleaned, entry)
		}
	}
	return cleaned
}

// configuredTestTmux returns the first non-blank test executable variable in
// environment: LIBTMUX_TEST_TMUX, else LIBTMUX_TMUX. Duplicate entries keep
// their last value, matching os.Getenv.
func configuredTestTmux(environment []string) (string, bool) {
	for _, variable := range []string{testTmuxVariable, legacyTestTmuxVariable} {
		if value, found := lastEnvironmentValue(environment, variable); found && strings.TrimSpace(value) != "" {
			return value, true
		}
	}
	return "", false
}

func lastEnvironmentValue(environment []string, key string) (string, bool) {
	var (
		last  string
		found bool
	)
	for _, entry := range environment {
		name, value, hasEquals := strings.Cut(entry, "=")
		if hasEquals && name == key {
			last, found = value, true
		}
	}
	return last, found
}

func resolveTestTmux() (string, error) {
	binary := "tmux"
	if configured, ok := configuredTestTmux(os.Environ()); ok {
		binary = configured
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", err
	}
	return resolveNonShimTmux(abs), nil
}

func resolveNonShimTmux(abs string) string {
	target, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	base := filepath.Base(target)
	if base != "mise" && base != "asdf" {
		return abs
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, target, "which", "tmux").Output(); err == nil {
		if candidate := strings.TrimSpace(string(output)); candidate != "" {
			if absCandidate, err := filepath.Abs(candidate); err == nil {
				return absCandidate
			}
			return candidate
		}
	}
	for _, directory := range filepath.SplitList(os.Getenv("PATH")) {
		if directory == "" {
			continue
		}
		candidate := filepath.Join(directory, "tmux")
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		realCandidate, err := filepath.EvalSymlinks(candidate)
		if err == nil {
			candBase := filepath.Base(realCandidate)
			if candBase == "mise" || candBase == "asdf" {
				continue
			}
		}
		if absCandidate, err := filepath.Abs(candidate); err == nil {
			return absCandidate
		}
	}
	return abs
}

func prependPathEntry(directory, current string) string {
	if current == "" {
		return directory
	}
	return directory + string(os.PathListSeparator) + current
}

// replaceSuiteEnvironment points every variable in [suiteEnvironment] at root,
// stages suiteTmux first on PATH when non-empty, clears the variables
// [ambientTmuxNames] finds, and returns one call that restores all of them. A
// variable that cannot be set undoes the ones already replaced, so a failure
// leaves the environment as it was found rather than half redirected.
func replaceSuiteEnvironment(root, suiteTmux string) (func() error, error) {
	restores := make([]func() error, 0, len(suiteEnvironment)+1)
	restore := func() error {
		var first error
		for _, undo := range slices.Backward(restores) {
			if err := undo(); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
	for _, key := range suiteEnvironment {
		undo, err := replaceEnvironment(key, root)
		if err != nil {
			_ = restore()
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		restores = append(restores, undo)
	}
	if suiteTmux != "" {
		binDirectory := filepath.Join(root, "bin")
		if err := os.Mkdir(binDirectory, 0o700); err != nil {
			_ = restore()
			return nil, fmt.Errorf("create suite bin directory: %w", err)
		}
		if err := os.Symlink(suiteTmux, filepath.Join(binDirectory, "tmux")); err != nil {
			_ = restore()
			return nil, fmt.Errorf("stage suite tmux: %w", err)
		}
		undo, err := replaceEnvironment("PATH", prependPathEntry(binDirectory, os.Getenv("PATH")))
		if err != nil {
			_ = restore()
			return nil, fmt.Errorf("PATH: %w", err)
		}
		restores = append(restores, undo)
	}
	for _, key := range ambientTmuxNames(os.Environ()) {
		undo, err := unsetEnvironment(key)
		if err != nil {
			_ = restore()
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		restores = append(restores, undo)
	}
	return restore, nil
}

// ambientTmuxNames returns the names in environment through which a command
// that names no socket still reaches a server the suite did not start: TMUX,
// TMUX_PANE, and every variable starting with [socketSelectorPrefix].
func ambientTmuxNames(environment []string) []string {
	var names []string
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if isAmbientTmuxName(key) && !slices.Contains(names, key) {
			names = append(names, key)
		}
	}
	return names
}

func isAmbientTmuxName(key string) bool {
	return key == "TMUX" || key == "TMUX_PANE" || strings.HasPrefix(key, socketSelectorPrefix)
}

// sandboxFindings lists, by variable name and never by value, each way
// environment lets a tmux command that names no socket leave root: an
// ambient selector still set, or a default socket outside root.
func sandboxFindings(environment []string, root string) []string {
	var findings []string
	for _, name := range ambientTmuxNames(environment) {
		findings = append(findings, name+" is set")
	}
	directory := ""
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, "TMUX_TMPDIR="); ok {
			directory = value
		}
	}
	if directory == "" || !filepath.IsAbs(directory) {
		return append(findings, "TMUX_TMPDIR is not an absolute path")
	}
	// The spelling of root is compared as written, never resolved: it is
	// the one TMUX_TMPDIR was given.
	socket := filepath.Join(directory, "tmux-"+strconv.Itoa(os.Getuid()), "default")
	relative, err := filepath.Rel(root, socket)
	if root == "" || err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		findings = append(findings, "the default socket is outside the suite root")
	}
	if len(socket) > maxDefaultSocketBytes {
		findings = append(findings, "the default socket path is too long")
	}
	return findings
}

// privateRootFindings lists each way root fails to be a directory this
// process alone can use.
func privateRootFindings(root string) []string {
	info, err := os.Lstat(root)
	switch {
	case err != nil || !info.IsDir():
		return []string{"the suite root is not a directory"}
	case info.Mode().Perm()&0o077 != 0:
		return []string{"the suite root is not private"}
	case !ownedByCaller(info):
		return []string{"the suite root is owned by another user"}
	}
	return nil
}

// assertSandboxed fails unless the process environment holds no selector of a
// server outside root, its default socket lies inside root, and root is
// private to this process.
func assertSandboxed(root string) error {
	findings := append(sandboxFindings(os.Environ(), root), privateRootFindings(root)...)
	if len(findings) == 0 {
		return nil
	}
	return fmt.Errorf("tmuxtest: refusing to run unsandboxed: %s", strings.Join(findings, "; "))
}

// leakReport counts what the scan at the end of a run found.
type leakReport struct {
	// onDefault and elsewhere count the servers still answering on the
	// default socket of TMUX_TMPDIR and on any other socket in the root.
	onDefault, elsewhere int
	// survivors counts the servers that kept answering after kill-server.
	survivors int
	// unscanned counts the entries the scan could not read.
	unscanned int
}

// keepsRoot reports whether the root must stay: a server still answers in it,
// or part of it was never searched.
func (r leakReport) keepsRoot() bool {
	return r.survivors > 0 || r.unscanned > 0
}

// message describes the report by counts and names no path. The split between
// the default socket and another one says whether a test ran a client that
// names no socket.
func (r leakReport) message() string {
	var lines []string
	if r.onDefault+r.elsewhere > 0 {
		line := fmt.Sprintf(
			"tmuxtest: the suite left tmux servers running: %d on the default socket in TMUX_TMPDIR, %d on another socket",
			r.onDefault, r.elsewhere,
		)
		if r.survivors > 0 {
			line += fmt.Sprintf("; %d did not stop after kill-server, so the suite root was kept", r.survivors)
		} else {
			line += "; each was stopped with kill-server"
		}
		lines = append(lines, line)
	}
	if r.unscanned > 0 {
		lines = append(lines, fmt.Sprintf(
			"tmuxtest: %d entries in the suite root could not be scanned for servers, so the root was kept",
			r.unscanned,
		))
	}
	return strings.Join(lines, "\n")
}

// stopLeakedServers searches the whole of root for sockets, not only the
// directory tmux names for itself, and stops each server answering on one with
// "tmux -S socket kill-server". An empty tmuxPath stops none.
func stopLeakedServers(root, tmuxPath string) leakReport {
	sockets, unscanned := socketsUnder(root)
	report := leakReport{unscanned: unscanned}
	for _, socket := range sockets {
		if socketQuiet(socket, leakGrace) {
			continue
		}
		if isDefaultSocket(socket) {
			report.onDefault++
		} else {
			report.elsewhere++
		}
		if tmuxPath != "" {
			ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
			command := exec.CommandContext(ctx, tmuxPath, "-S", socket, "kill-server")
			command.Env = scrubTmuxEnvironment(os.Environ())
			_ = command.Run()
			cancel()
		}
		if !socketQuiet(socket, cleanupTimeout) {
			report.survivors++
		}
	}
	return report
}

// socketsUnder lists the sockets in root, reached without following symbolic
// links, and counts the entries it could not read.
func socketsUnder(root string) (sockets []string, unscanned int) {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			unscanned++
		case entry.Type()&fs.ModeSocket != 0:
			sockets = append(sockets, path)
		}
		return nil
	})
	return sockets, unscanned
}

// isDefaultSocket reports whether path is where tmux puts the server a client
// reaches when it names no socket.
func isDefaultSocket(path string) bool {
	return filepath.Base(path) == "default" &&
		strings.HasPrefix(filepath.Base(filepath.Dir(path)), "tmux-")
}

// socketQuiet reports whether nothing answers on socket within limit. A file
// no process listens on refuses the connection, and a server that is exiting
// stops answering, so both count as quiet. An error that says neither is
// treated as an answer.
func socketQuiet(socket string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		connection, err := (&net.Dialer{Timeout: time.Second}).Dial("unix", socket)
		if err == nil {
			_ = connection.Close()
		} else if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func unsetEnvironment(key string) (func() error, error) {
	previous, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		return nil, err
	}
	return func() error {
		if existed {
			return os.Setenv(key, previous)
		}
		return os.Unsetenv(key)
	}, nil
}

func replaceEnvironment(key, value string) (func() error, error) {
	previous, existed := os.LookupEnv(key)
	if err := os.Setenv(key, value); err != nil {
		return nil, err
	}
	return func() error {
		if existed {
			return os.Setenv(key, previous)
		}
		return os.Unsetenv(key)
	}, nil
}
