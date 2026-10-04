//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package tmuxtest

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
)

func TestStartControlModeRequiresExplicitSocketProvenance(t *testing.T) {
	materializedSession := onlyInternalControlSession(t, NewServer(context.Background(), t))
	tests := []struct {
		name    string
		server  tmux.Server
		session tmux.Session
		want    string
	}{
		{
			name:    "server",
			server:  tmux.Server{},
			session: materializedSession,
			want:    "server socket path is empty",
		},
		{
			name:    "session identity",
			server:  mustNewTmuxServer(t, tmux.ServerOptions{SocketPath: "/explicit.sock"}),
			session: tmux.Session{},
			want:    "session id is empty",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			control, err := startControlMode(ctx, test.server, test.session)
			if control != nil {
				_ = control.Close()
				t.Fatal("startControlMode() returned a control client")
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("startControlMode() error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestControlProcessEnvironmentRejectsPrivateInheritedSnapshot(t *testing.T) {
	t.Parallel()

	server := mustNewTmuxServer(t, tmux.ServerOptions{Binary: os.Args[0]})
	if _, err := controlProcessEnvironment(server); err == nil ||
		!strings.Contains(err.Error(), "explicit ProcessEnvironment") {
		t.Fatalf(
			"controlProcessEnvironment() error = %v, want explicit-environment requirement",
			err,
		)
	}
}

func TestStartControlModeRefusesOlderSupportedDaemon(t *testing.T) {
	old := os.Getenv("LIBTMUX_OPTIONAL_OLD_TMUX")
	if old == "" {
		t.Skip("set LIBTMUX_OPTIONAL_OLD_TMUX to exact tmux3.3a")
	}
	server := NewServerWithOptions(t.Context(), t, ServerOptions{Binary: old, InitialSession: &tmux.NewSessionRequest{Name: "keeper"}})
	session := onlyInternalControlSession(t, server)
	client, err := startControlMode(t.Context(), server, session)
	if client != nil {
		_ = client.Close()
	}
	if !errors.Is(err, tmux.ErrVersionTooLow) {
		t.Fatalf("native harness acquisition = %v, want version refusal", err)
	}
	clients, err := server.Clients(t.Context())
	if err != nil || len(clients) != 0 {
		t.Fatalf("refused harness left clients: %v %v", clients, err)
	}
}

func TestControlCommandPrefixPinsTheEffectiveSocketPath(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	record := filepath.Join(root, "arguments")
	proxy := filepath.Join(t.TempDir(), "tmux")
	writeExecutableProxy(t, proxy, []byte(`#!/bin/sh
case "$*" in
    *'#{q:version}'*)
        for argument in "$@"; do
            case $argument in libtmux-version-*) marker=${argument%%'#{'*};; esac
        done
        printf 'unknown command: %s123|456|3.7d|/fixture/control.sock=\n' "$marker" >&2
        exit 1
        ;;
esac
printf '%s\n' "$@" > "$LIBTMUX_CONTROL_PREFIX_ARGUMENTS"
`))
	server := mustNewTmuxServer(t, tmux.ServerOptions{
		Binary:     proxy,
		SocketName: "named",
		ConfigFile: "relative.conf",
		Colors:     tmux.Color256,
		ProcessEnvironment: []string{
			"TMUX_TMPDIR=" + root,
			"LIBTMUX_CONTROL_PREFIX_ARGUMENTS=" + record,
		},
	})
	prefix, err := controlCommandPrefix(context.Background(), server)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{proxy, "-2", "-S" + server.SocketPath()}
	if !slices.Equal(prefix, want) {
		t.Fatalf("controlCommandPrefix() = %#v, want %#v", prefix, want)
	}
	recorded, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read proxy arguments: %v", err)
	}
	wantArguments := []string{
		"-N",
		"-u",
		"-2",
		"-frelative.conf",
		"-Lnamed",
		"display-message",
		"-p",
		"#{pid}",
	}
	arguments := strings.Split(strings.TrimSpace(string(recorded)), "\n")
	if len(arguments) != 14 || arguments[5] != "if-shell" ||
		!strings.HasPrefix(arguments[9], "__libtmux_daemon_replaced_") {
		t.Fatalf("tmux proxy omitted the checked daemon guard: %#v", arguments)
	}
	arguments = append(slices.Clone(arguments[:5]), arguments[11:]...)
	if !slices.Equal(arguments, wantArguments) {
		t.Fatalf("tmux proxy arguments = %#v, want %#v", arguments, wantArguments)
	}
}

func TestControlRegistrationExitErrorHandlesSuccessfulProcessExit(t *testing.T) {
	t.Parallel()
	err := controlRegistrationExitError(nil, "diagnostic")
	if err == nil || strings.Contains(err.Error(), "%!") {
		t.Fatalf("controlRegistrationExitError(nil) = %v, want a well-formed error", err)
	}
	if !strings.Contains(err.Error(), `stderr="diagnostic"`) {
		t.Fatalf("controlRegistrationExitError(nil) = %v, want stderr diagnostic", err)
	}

	cause := errors.New("wait failed")
	err = controlRegistrationExitError(cause, "")
	if !errors.Is(err, cause) {
		t.Fatalf("controlRegistrationExitError(cause) = %v, want wrapped cause", err)
	}
}

func TestStartControlModeRejectsSessionFromAnotherServer(t *testing.T) {
	server := NewServer(context.Background(), t)
	other := NewServer(context.Background(), t)
	serverSession := onlyInternalControlSession(t, server)
	otherSession := onlyInternalControlSession(t, other)
	if serverSession.ID() != "$0" || otherSession.ID() != "$0" {
		t.Fatalf(
			"session IDs = (%q, %q), want both $0 to exercise cross-server ambiguity",
			serverSession.ID(),
			otherSession.ID(),
		)
	}

	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	control, err := startControlMode(ctx, server, otherSession)
	if control != nil {
		_ = control.Close()
		t.Fatal("startControlMode() accepted a session from another server")
	}
	if err == nil || !strings.Contains(err.Error(), "does not match server socket path") {
		t.Fatalf("startControlMode() error = %v, want socket provenance mismatch", err)
	}
}

func TestControlModeUsesServerProcessEnvironment(t *testing.T) {
	base := NewServer(context.Background(), t)
	session := onlyInternalControlSession(t, base)
	prefix, err := controlCommandPrefix(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if len(prefix) == 0 {
		t.Fatal("control command prefix is empty")
	}

	proxyPath := filepath.Join(t.TempDir(), "tmux-environment-proxy")
	declaredTemporary := t.TempDir()
	proxy := []byte("#!/bin/sh\n" +
		"if [ \"$LIBTMUX_CONTROL_REQUIRED\" != configured ]; then exit 91; fi\n" +
		"if [ \"$TMPDIR\" != \"$LIBTMUX_CONTROL_EXPECTED_TMPDIR\" ]; then exit 92; fi\n" +
		"exec \"$LIBTMUX_CONTROL_REAL_TMUX\" \"$@\"\n")
	writeExecutableProxy(t, proxyPath, proxy)
	environment := append(
		scrubTmuxEnvironment(os.Environ()),
		"LIBTMUX_CONTROL_REQUIRED=configured",
		"LIBTMUX_CONTROL_REAL_TMUX="+prefix[0],
		"TMPDIR="+declaredTemporary,
		"LIBTMUX_CONTROL_EXPECTED_TMPDIR="+declaredTemporary,
	)
	server := mustNewTmuxServer(t, tmux.ServerOptions{
		Binary:             proxyPath,
		SocketPath:         base.SocketPath(),
		ConfigFile:         base.ConfigFile(),
		ProcessEnvironment: environment,
	})

	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
	control, err := startControlMode(ctx, server, session)
	if err != nil {
		t.Fatalf("startControlMode() error = %v", err)
	}
	if err := control.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestControlModeCloseBoundsInheritedOutputPipes(t *testing.T) {
	base := NewServer(context.Background(), t)
	session := onlyInternalControlSession(t, base)
	prefix, err := controlCommandPrefix(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}

	proxyPath := filepath.Join(t.TempDir(), "tmux-orphan-output-proxy")
	pidPath := filepath.Join(t.TempDir(), "orphan.pid")
	proxy := []byte("#!/bin/sh\n" +
		"for argument do\n" +
		"  if [ \"$argument\" = -C ]; then\n" +
		"    sleep 30 &\n" +
		"    echo \"$!\" > \"$LIBTMUX_CONTROL_ORPHAN_PID\"\n" +
		"    break\n" +
		"  fi\n" +
		"done\n" +
		"exec \"$LIBTMUX_CONTROL_REAL_TMUX\" \"$@\"\n")
	writeExecutableProxy(t, proxyPath, proxy)
	t.Cleanup(func() {
		pidBytes, readErr := os.ReadFile(pidPath)
		if readErr != nil {
			if !errors.Is(readErr, os.ErrNotExist) {
				t.Errorf("read orphan pid: %v", readErr)
			}
			return
		}
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
		if parseErr != nil {
			t.Errorf("parse orphan pid: %v", parseErr)
			return
		}
		process, findErr := os.FindProcess(pid)
		if findErr != nil {
			t.Errorf("find orphan process: %v", findErr)
			return
		}
		if killErr := process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			t.Errorf("kill orphan process: %v", killErr)
		}
	})

	environment := append(
		scrubTmuxEnvironment(os.Environ()),
		"LIBTMUX_CONTROL_REAL_TMUX="+prefix[0],
		"LIBTMUX_CONTROL_ORPHAN_PID="+pidPath,
	)
	server := mustNewTmuxServer(t, tmux.ServerOptions{
		Binary:             proxyPath,
		SocketPath:         base.SocketPath(),
		ConfigFile:         base.ConfigFile(),
		ProcessEnvironment: environment,
	})

	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
	control, err := startControlMode(ctx, server, session)
	if err != nil {
		t.Fatalf("startControlMode() error = %v", err)
	}
	if err := control.Close(); err != nil {
		t.Fatalf("Close() with inherited output pipe error = %v", err)
	}
	select {
	case <-control.done:
	default:
		t.Fatal("Close() returned before the control wait goroutine finished")
	}
}

func TestControlModeRegistrationBindsEachSubprocessPIDToItsClientName(t *testing.T) {
	server := NewServer(context.Background(), t)
	session := onlyInternalControlSession(t, server)
	controls := []*ControlMode{
		NewControlMode(context.Background(), t, server, session),
		NewControlMode(context.Background(), t, server, session),
	}
	if controls[0].ClientName() == controls[1].ClientName() {
		t.Fatalf("simultaneous client names are both %q, want distinct identities", controls[0].ClientName())
	}

	result := runCommand(
		context.Background(), server, "list-clients", "-F", "#{client_pid}\t#{client_name}",
	)
	if err := commandFailure("list-clients", result); err != nil {
		t.Fatal(err)
	}
	if len(result.Stdout) != len(controls) {
		t.Fatalf("list-clients rows = %#v, want exactly two control clients", result.Stdout)
	}
	clientsByPID := make(map[string]string, len(result.Stdout))
	for _, line := range result.Stdout {
		pid, name, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("list-clients row = %q, want PID and name", line)
		}
		clientsByPID[pid] = name
	}
	for _, control := range controls {
		pid := strconv.Itoa(control.command.Process.Pid)
		if got := clientsByPID[pid]; got != control.ClientName().String() {
			t.Fatalf(
				"client for subprocess PID %s = %q, ClientName() = %q",
				pid,
				got,
				control.ClientName(),
			)
		}
	}
}

func TestControlModeWaitThenDrainLargeProtocolOutput(t *testing.T) {
	server := NewServer(context.Background(), t)
	control := NewControlMode(context.Background(), t, server, onlyInternalControlSession(t, server))

	const commandCount = 1024
	payload := strings.Repeat("x", 4096)
	writeErr := make(chan error, 1)
	go func() {
		var err error
		for range commandCount {
			if _, err = io.WriteString(
				control.stdin,
				"display-message -p "+payload+"\n",
			); err != nil {
				break
			}
		}
		writeErr <- errors.Join(err, control.stdin.Close())
	}()

	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	if err := control.Wait(ctx); err != nil {
		t.Fatalf("Wait() before draining large output error = %v", err)
	}
	select {
	case err := <-writeErr:
		if err != nil {
			t.Fatalf("write control commands error = %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("writing control commands did not finish: %v", ctx.Err())
	}
	output, err := io.ReadAll(controlModeContextReader{ctx: ctx, control: control})
	if err != nil {
		t.Fatalf("Read() after Wait() error = %v", err)
	}
	if got, want := strings.Count(string(output), payload), commandCount; got != want {
		t.Fatalf("payload count = %d, want %d in %d output bytes", got, want, len(output))
	}
}

func TestControlModePreservesUTF8ProtocolOutput(t *testing.T) {
	server := NewServer(context.Background(), t)
	control := NewControlMode(context.Background(), t, server, onlyInternalControlSession(t, server))
	const payload = "control-utf8-café-你好-λ"
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()

	lineResult := make(chan struct {
		line string
		err  error
	}, 1)
	go func() {
		scanner := bufio.NewScanner(controlModeContextReader{ctx: ctx, control: control})
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, payload) {
				lineResult <- struct {
					line string
					err  error
				}{line: line}
				return
			}
		}
		lineResult <- struct {
			line string
			err  error
		}{err: scanner.Err()}
	}()
	if _, err := io.WriteString(control.stdin, "display-message -p '"+payload+"'\n"); err != nil {
		t.Fatalf("write UTF-8 control command error = %v", err)
	}

	select {
	case result := <-lineResult:
		if result.err != nil {
			t.Fatalf("read UTF-8 protocol output error = %v", result.err)
		}
		if !utf8.ValidString(result.line) || !strings.Contains(result.line, payload) {
			t.Fatalf("protocol line = %q, want valid UTF-8 payload %q", result.line, payload)
		}
	case <-ctx.Done():
		_ = control.Close()
		t.Fatalf("UTF-8 protocol output did not arrive: %v", ctx.Err())
	}
}

func TestControlOutputSpoolReadHonorsContextWhileIdle(t *testing.T) {
	spool, err := newControlOutputSpool()
	if err != nil {
		t.Fatalf("newControlOutputSpool() error = %v", err)
	}
	t.Cleanup(func() {
		if err := spool.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := spool.ReadContext(ctx, make([]byte, 1))
		result <- err
	}()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadContext() error = %v, want context canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ReadContext() did not unblock after context cancellation")
	}
}

type controlModeContextReader struct {
	ctx     context.Context
	control *ControlMode
}

func (r controlModeContextReader) Read(data []byte) (int, error) {
	return r.control.Read(r.ctx, data)
}

func TestStartControlModeCleansFailedRegistrationProcessAndSpool(t *testing.T) {
	base := NewServer(context.Background(), t)
	session := onlyInternalControlSession(t, base)
	prefix, err := controlCommandPrefix(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}

	proxyDir := t.TempDir()
	spoolDir := t.TempDir()
	t.Setenv("TMPDIR", spoolDir)
	proxyPath := filepath.Join(proxyDir, "tmux-failed-registration-proxy")
	pidPath := filepath.Join(proxyDir, "failed-registration.pid")
	proxy := []byte("#!/bin/sh\n" +
		// The hook-free identity probe is run-shell -C, not a control client.
		"case \" $* \" in *' run-shell '*) exec \"$LIBTMUX_CONTROL_REAL_TMUX\" \"$@\" ;; esac\n" +
		"for argument in \"$@\"; do\n" +
		"  if [ \"$argument\" = -C ]; then\n" +
		"    printf '%s' \"$$\" > \"$LIBTMUX_CONTROL_PID_FILE\"\n" +
		"    printf 'registration failed' >&2\n" +
		"    exit 71\n" +
		"  fi\n" +
		"done\n" +
		"exec \"$LIBTMUX_CONTROL_REAL_TMUX\" \"$@\"\n")
	writeExecutableProxy(t, proxyPath, proxy)
	environment := append(
		scrubTmuxEnvironment(os.Environ()),
		"LIBTMUX_CONTROL_PID_FILE="+pidPath,
		"LIBTMUX_CONTROL_REAL_TMUX="+prefix[0],
	)
	server := mustNewTmuxServer(t, tmux.ServerOptions{
		Binary:             proxyPath,
		SocketPath:         base.SocketPath(),
		ConfigFile:         base.ConfigFile(),
		ProcessEnvironment: environment,
	})

	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
	control, err := startControlMode(ctx, server, session)
	if control != nil {
		_ = control.Close()
		t.Fatal("startControlMode() returned a control client after registration failure")
	}
	if err == nil || !strings.Contains(err.Error(), "registration failed") {
		t.Fatalf("startControlMode() error = %v, want registration diagnostic", err)
	}
	pidBytes, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatalf("read failed-registration pid error = %v", err)
	}
	pid, err := strconv.Atoi(string(pidBytes))
	if err != nil {
		t.Fatalf("parse failed-registration pid %q: %v", pidBytes, err)
	}
	if processAlive(pid) {
		t.Fatalf("failed-registration process %d remains alive", pid)
	}
	entries, err := os.ReadDir(spoolDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "libtmux-control-output-") {
			t.Fatalf("failed-registration output spool remains: %q", entry.Name())
		}
	}
}

func TestControlModeCloseRemovesOutputSpool(t *testing.T) {
	server := NewServer(context.Background(), t)
	control := NewControlMode(context.Background(), t, server, onlyInternalControlSession(t, server))
	spoolPath := control.stdout.path
	if _, err := os.Stat(spoolPath); err != nil {
		t.Fatalf("stat live output spool error = %v", err)
	}

	if err := control.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Stat(spoolPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat closed output spool error = %v, want not exist", err)
	}
}

func onlyInternalControlSession(t *testing.T, server tmux.Server) tmux.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	sessions, err := server.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions() error = %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("len(Sessions()) = %d, want 1", len(sessions))
	}
	return sessions[0]
}

// writeExecutableProxy writes a script and waits until it can actually be
// executed. Go's os.OpenFile sets O_CLOEXEC, but a concurrent fork elsewhere in
// the package still holds a copy of the write descriptor until its own execve
// runs, and exec of the file fails with ETXTBSY for that window. Tests here run
// in parallel and each forks a proxy, so the window is reached: the tmux matrix
// saw "fork/exec ...: text file busy" from a script this package had already
// closed. Retrying the exec is what closes it, because the condition clears on
// its own.
func writeExecutableProxy(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o700); err != nil {
		t.Fatalf("write tmux proxy: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := exec.Command(path, "-V").Run()
		if !errors.Is(err, syscall.ETXTBSY) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tmux proxy %s stayed busy", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
