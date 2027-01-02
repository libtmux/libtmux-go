package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libtmux/libtmux-go/tmux/internal/tmuxcmd"
)

// paneExitDrainPipeVersion is the first release that drains a pane's pending
// terminal bytes on exit without an open pipe. It is a repair applied
// internally, not something a caller can request or be refused, so it has no
// capability record.
var paneExitDrainPipeVersion = Version{raw: "3.7", major: 3, minor: 7}

var errProcessUnknown = errors.New("tmux reported no process ID for the command")

// RunOptions configures [Session.Run], [Session.Start], [Session.RunProgram]
// and [Session.StartProgram]. Its zero value
// runs the command in a window tmux names, in the session's default directory
// and environment, and removes its pane (and window when last) once finished.
type RunOptions struct {
	// WindowName names the window the command runs in; empty lets tmux choose.
	WindowName string
	// StartDirectory expands ~ and ~/... for the current user; empty inherits
	// the session's default.
	// A directory that does not exist is not an error: tmux starts the
	// process in the home directory instead, or in / without one.
	StartDirectory string
	// Environment is added to the command's environment. The map is not
	// retained.
	Environment map[string]string
	// Keep leaves the finished window in place, showing what the command
	// printed, instead of removing it.
	Keep bool
}

// ErrOutcomeUnrecorded reports that a command's pane is dead while tmux has
// not recorded how the command ended, which it does by reaping the command's
// process. tmux is known to leave a pane in that state indefinitely, so this
// is reported rather than waited out, and rather than passed off as a zero
// exit status that would call a failed command successful.
var ErrOutcomeUnrecorded = errors.New("tmux: command outcome was never recorded")

// ErrProgramReplaced reports a changed pane generation or loss of its lifetime
// witness. The owner refuses input and destruction without that evidence.
var ErrProgramReplaced = errors.New("tmux: program generation or placement was lost")

// RunResult reports how a command finished and what its terminal showed.
type RunResult struct {
	// Status is the command's exit status, or -1 when the command did not
	// exit on its own, as when a signal ended it, so zero always means it
	// succeeded. os.ProcessState.ExitCode reads the same way.
	Status int
	// Signal is the signal that ended the command, when one did, and nil
	// otherwise. Compare it with os.Kill or a syscall constant: tmux reports
	// a number on Linux and a name on macOS and the BSDs, and Signal holds
	// the same value on each. On Linux with tmux 3.7 and newer built without
	// libutempter, programs that close all PTY descriptors before _exit (such
	// as GNU cat after EOF) can receive SIGHUP if tmux closes the master PTY
	// before reaping the child.
	Signal os.Signal
	// Lines is what the terminal showed when the command finished, its
	// history included, without the blank lines tmux pads a screen with.
	// Capture runs without escape sequences, so colour and SGR attributes are
	// dropped. Wide and combining cells, tabs, and line wraps follow tmux's
	// rendered grid: wrapped lines are joined back into one, and each line
	// ends at its last character that is not a space because a screen cannot
	// tell spaces a program wrote from blank cells after them. Bytes that are
	// not valid UTF-8 are passed through as tmux stored and rendered them.
	// tmux keeps at most the session's history-limit lines above the screen,
	// 2000 by default, so the start of a longer output is gone. Output
	// printed immediately before exit can be missing, and removing the pane
	// cuts any unread output still waiting for a user's pipe-pane command.
	Lines []string
	// Pane is the pane the command ran in. It is live only when the run kept
	// its window.
	Pane PaneID
}

// clone returns result with an independently owned Lines, so a cached result
// handed to more than one caller cannot be corrupted by one of them.
func (result RunResult) clone() RunResult {
	result.Lines = slices.Clone(result.Lines)
	return result
}

// deadSignal turns tmux's pane_dead_signal into the signal it reports. A
// name this platform has no number for keeps tmux's spelling.
func deadSignal(reported string) os.Signal {
	if reported == "" {
		return nil
	}
	if signal, ok := platformSignal(reported); ok {
		return signal
	}
	return reportedSignal(reported)
}

// reportedSignal is a signal tmux named that this platform has no number for.
type reportedSignal string

func (s reportedSignal) String() string { return string(s) }

// Signal makes reportedSignal an [os.Signal].
func (reportedSignal) Signal() {}

// Run starts command in a new window of this session, waits for it to finish,
// and reports its exit status and what its terminal showed. It is [os/exec]
// for a program that needs a terminal: the command runs with a tty, so it
// sees isatty, colour, and a width, and what comes back is the screen tmux
// rendered rather than the bytes the program wrote. That screen holds a
// bounded history; see [RunResult.Lines]. For a large output, have the
// command write it to a file, or follow it with [Running.StreamTo].
//
// tmux runs command as default-shell -c command, so it is written in the
// language of the session's default-shell option, which tmux takes from
// $SHELL when it starts the server: under fish, echo $((1+2)) is an error.
// For one language on every machine, set default-shell, or write the
// command as sh -c '...'.
//
// A nonzero status is a result, not an error; the error reports what tmux
// could not do. The wait is tmux's own signal, backed by a liveness check that
// widens from a quarter second in case that signal is lost: it needs no tmux
// binary on the command's PATH and returns as the process exits. A command
// that never exits holds Run until ctx ends. If Run fails after tmux returns
// the pane ID, it attempts to remove its pane regardless of
// [RunOptions.Keep], except after [ErrProgramReplaced]: the pane then holds
// what another client put there. If removal fails, the error names the pane ID
// (or window ID for placeholder creation failures) alongside the original cause. Use [Session.Start] and [Running.Wait]
// separately to retry a failed wait or clean up the pane yourself.
// [Server.RunShell] runs a command with no pane at all.
//
// On a session bound to a [Connection], Run works as it does elsewhere: the
// wait uses a control client of its own rather than a lane, so one lane is
// enough, and the final screen is read through a scratch tmux buffer and a
// temporary file that tmux writes and this process reads.
func (s Session) Run(ctx context.Context, command string, options RunOptions) (RunResult, error) {
	running, err := s.Start(ctx, command, options)
	return waitForRun(ctx, running, err)
}

func waitForRun(ctx context.Context, running *Running, err error) (RunResult, error) {
	if err != nil {
		if running != nil && running.lifetime != nil {
			return RunResult{Status: -1, Pane: running.pane.ID()}, err
		}
		return RunResult{}, err
	}
	if running.lifetime != nil {
		result, waitErr := running.Wait(ctx)
		if waitErr == nil {
			return result, nil
		}
		if result.Pane == "" {
			result = RunResult{Status: -1, Pane: running.pane.ID()}
		}
		// Once completion starts, finish owns removal or witness release.
		if running.exited.Load() || errors.Is(waitErr, ErrProgramReplaced) {
			return result, waitErr
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		return result, errors.Join(waitErr, running.remove(cleanupCtx))
	}
	outcome := running.wait(ctx)
	// Skip retry while finish() may still be running, so a 1-lane Connection
	// cannot deadlock waiting for the lane finish() holds.
	if !outcome.windowRemoved && !running.replaced.Load() && !errors.Is(outcome.err, ErrProgramReplaced) && (outcome.err != nil || outcome.cleanupErr != nil) {
		if !running.exited.Load() || running.isFinished() {
			outcome.cleanupErr = removeRunPane(ctx, running.pane)
		}
	}
	return outcome.result, withRunCleanupError(outcome.err, outcome.cleanupErr)
}

// RunProgram runs an executable with literal arguments in a new terminal window.
// It requires the program-lifetime capability (tmux 3.8). Nonzero exits are
// results; terminal stdout and stderr are merged. Capture and stream limits
// are those of [RunResult] and [Running.StreamTo].
//
// Failed startup and an interrupted wait before completion attempt bounded
// pane cleanup. Once completion starts, [RunOptions.Keep] retains the pane
// even if capture fails. An application that ignores terminal hangup may
// survive cleanup. Use [Session.StartProgram], [Running.Kill] and
// [Running.Wait] to observe the main process's exit. Cleanup refuses a changed
// generation with [ErrProgramReplaced], preserving the replacement.
// A partial result identifies the intended pane for inspection after failure.
func (s Session) RunProgram(ctx context.Context, executable string, arguments []string, options RunOptions) (RunResult, error) {
	running, err := s.StartProgram(ctx, executable, arguments, options)
	return waitForRun(ctx, running, err)
}

// StartProgram starts an executable with literal arguments and returns its owner.
// The executable runs in the requested directory and environment; because
// StartProgram launches through a control client attached to the session,
// PATH in [RunOptions.Environment] overrides the session's PATH
// (https://github.com/tmux/tmux/blob/3.8/spawn.c#L418-L422,
// https://github.com/tmux/tmux/blob/3.8/spawn.c#L544-L552).
// Arguments are copied before I/O; NUL and an empty executable fail before
// creation. A singleton uses /bin/sh (or sh resolved from PATH when /bin/sh is
// absent) with a fixed positional exec script. Argument values never become
// shell source.
//
// The program-lifetime capability requires tmux 3.8, a filesystem that can
// hard-link the tmux socket, and capture files readable by this process and
// writable by the daemon. One control client stays open until Wait
// finishes or ownership is lost; Kill alone does not release that observation.
// A canceled Wait leaves the program available for another wait. Keep retains
// the completed pane; cleanup preserves other panes added to its window.
//
// Respawn, movement or observation loss makes owned input and destruction refuse
// with ErrProgramReplaced. A start whose context ends removes the pane it
// created, and waits up to two seconds for tmux to name that pane or confirm
// the launch. On uncertain launch, a nonnil Running may accompany
// the error: inspect its Pane before choosing manual recovery. A dropped handle
// or a crashed controller supplies no automatic application cleanup.
// Final capture uses an owned private directory, removed even after a failed
// write. Cleanup failures report their path through [os.PathError].
func (s Session) StartProgram(ctx context.Context, executable string, arguments []string, options RunOptions) (*Running, error) {
	operands, err := programArguments(executable, arguments, tmuxcmd.ResolveShell(s.server.effectiveProcessEnvironment(), nil))
	if err != nil {
		return nil, err
	}
	capability, err := s.server.Capability(ctx, "program-lifetime")
	if err != nil {
		return nil, err
	}
	if !capability.Supported {
		return nil, &VersionTooLowError{Current: capability.Current, Minimum: capability.Since, Subcommand: "respawn-pane", Feature: capability.ID}
	}
	return s.start(ctx, RespawnRequest{}, operands, options)
}

// The sentinel preserves filename newlines that command substitution trims.
const singletonProgramExec = `case "$1" in
-*)
    p=$(command -v -- "$1" && printf .) || exit 127
    p=${p%.}
    p=${p%?}
    case "$p" in -*) p=./$p;; esac
    shift
    exec "$p" "$@"
    ;;
*) exec "$@";;
esac`

func programArguments(executable string, arguments []string, singletonShell string) ([]string, error) {
	if executable == "" {
		return nil, invalidServerCommandRequest("respawn-pane", "Executable", "", "is required")
	}
	operands := append([]string{executable}, arguments...)
	for index, operand := range operands {
		if err := validateServerCommandArgument("respawn-pane", fmt.Sprintf("Argv[%d]", index), operand, true); err != nil {
			return nil, err
		}
	}
	if len(operands) == 1 {
		if singletonShell == "" {
			singletonShell = "/bin/sh"
		}
		return []string{singletonShell, "-c", singletonProgramExec, "libtmux-program", executable}, nil
	}
	return operands, nil
}

// Start runs command in a new window of this session and returns once it is
// under way, without waiting for it to finish. The returned [Running] reports
// the pane it runs in and blocks on demand: [Running.Wait] waits for the exit
// status and screen [Session.Run] would have returned, and [Running.Kill]
// stops the command. Options are exactly Run's.
//
// Before tmux 3.7, Start attempts to install an output pipe running cat
// unless the pane already has a pipe; a failed attempt only forfeits that
// compatibility help. [Running.Wait] stops a pipe Start installed once the
// outcome is read, whether or not Keep leaves the pane itself in place.
//
// If startup fails after tmux returns the pane ID, Start attempts to remove
// its pane (preserving panes added by others). A removal failure names the pane
// or window ID and is joined to the startup error. After a successful Start,
// the pane stays in place until Wait removes it or the caller removes it.
//
// A session bound to a [Connection] can Start: [Running.Wait] holds a control
// client of its own, not a lane, so [Running.Kill] and every other command stay
// available while it waits. On an unbound subprocess server, tmux replaces
// PATH with the unattached client's PATH
// (https://github.com/tmux/tmux/blob/3.8/spawn.c#L418-L422).
func (s Session) Start(
	ctx context.Context,
	command string,
	options RunOptions,
) (running *Running, err error) {
	if command == "" {
		return nil, invalidServerCommandRequest("respawn-pane", "Command", "", "is required")
	}
	return s.start(ctx, RespawnRequest{Command: &command}, nil, options)
}

func (s Session) start(ctx context.Context, respawn RespawnRequest, operands []string, options RunOptions) (running *Running, err error) {
	if operands != nil {
		return s.startManagedProgram(ctx, operands, options)
	}
	// The command's own exit would destroy the window before remain-on-exit
	// could be set on it, so the window starts with cat, which holds its
	// terminal until it is replaced once the pane is armed.
	own, err := s.newPlaceholder(ctx, options.WindowName, 0, func(pane Pane) []string {
		return []string{"kill-pane", "-t", pane.ID().String()}
	})
	if err != nil {
		return nil, err
	}
	window := Window{server: s.server, sessionID: s.ID(), windowID: own.pane.windowID, windowIndex: own.pane.windowIndex}
	launched := false
	defer func() {
		if err == nil || errors.Is(err, ErrProgramReplaced) {
			return
		}
		if !launched {
			removeErr := own.run(context.WithoutCancel(ctx), []string{"kill-pane", "-t", own.pane.ID().String()})
			if errors.Is(removeErr, ErrProgramReplaced) {
				return
			}
			if removeErr != nil {
				err = withRunCleanupError(err, fmt.Errorf("remove pane %s: %w", own.pane.ID(), removeErr))
			}
			return
		}
		err = withRunCleanupError(err, removeRunPane(ctx, own.pane))
	}()
	pane, err := refreshExactPane(ctx, own.pane)
	if err != nil {
		return nil, err
	}
	if got, ok := pane.StartCommand(); ok && got != `"`+own.command+`"` {
		return nil, ErrProgramReplaced
	}
	target, err := exactPaneTarget(own.pane)
	if err != nil {
		return nil, err
	}
	// An empty notice keeps tmux's status text out of captured command output.
	if err := own.run(ctx, []string{"set-option", "-t", target, "-p", "--", "remain-on-exit-format", ""}); err != nil {
		return nil, err
	}
	version := pane.formats.tmuxVersion()
	if version == (Version{}) {
		var versionErr error
		version, versionErr = s.server.Version(ctx)
		if versionErr != nil {
			return nil, versionErr
		}
	}
	// Before 3.7, tmux drains pending terminal bytes on exit only when a
	// pipe is open. Failing to install one only forfeits that compatibility
	// help, so it is tolerated rather than failing Start; installedPipe
	// records the attempt's own result so finish stops only the pipe it
	// opened, never one a caller's own hook installed.
	var installedPipe bool
	if piping, _ := pane.Formats().PanePipe(); !piping && !version.AtLeast(paneExitDrainPipeVersion) {
		pipeErr := own.run(ctx, []string{"pipe-pane", "-t", target, "--", "exec cat"})
		if errors.Is(pipeErr, ErrProgramReplaced) {
			return nil, pipeErr
		}
		installedPipe = pipeErr == nil
	}
	// Channels are server-global, and tmux keeps a signal nobody is waiting
	// for until the next waiter takes it, so each run owns a fresh name.
	channel := "libtmux-go-run-" + rand.Text()
	if err := own.run(ctx, []string{"set-hook", "-t", target, "-p", "--", "pane-died", "wait-for -S " + channel}); err != nil {
		return nil, err
	}
	respawn.Kill = true
	respawn.Environment = options.Environment
	if options.StartDirectory != "" {
		respawn.StartDirectory = &options.StartDirectory
	}
	started, process, dispatched, err := startInPlaceholder(ctx, own, pane, respawn)
	launched = dispatched
	if err != nil {
		return nil, fmt.Errorf("start command: %w", err)
	}
	return &Running{session: s, window: window, pane: started, process: process, channel: channel, keep: options.Keep, installedPipe: installedPipe}, nil
}

// startInPlaceholder guards pane against replacement, respawns it with the
// command, and returns the pane, the process ID tmux started (or zero if none),
// and whether the respawn command list ran cleanly.
func startInPlaceholder(ctx context.Context, own placeholder, pane Pane, request RespawnRequest) (Pane, int, bool, error) {
	target, err := exactPaneTarget(pane)
	if err != nil {
		return Pane{}, 0, false, err
	}
	respawn, err := respawnArguments("respawn-pane", target, request)
	if err != nil {
		return Pane{}, 0, false, err
	}
	// In a command list a bare ";" separates commands, and a subprocess's tmux
	// also takes one that ends an operand.
	if pane.server.connection == nil {
		respawn = escapeCommandListSeparators(respawn)
	} else if last := len(respawn) - 1; respawn[last] == ";" {
		respawn[last] = " ;"
	}
	marker := "__libtmux_program_moved_" + rand.Text()
	guard := []string{"if-shell", "-F", "-t", pane.ID().String(), own.condition(), "", marker}
	report, receipt := processReceipt(pane)
	commands := make([]string, 0, len(guard)+len(respawn)+len(report)+2)
	commands = append(commands, guard...)
	commands = append(commands, ";")
	commands = append(commands, respawn...)
	commands = append(commands, ";")
	commands = append(commands, report...)
	result, err := pane.server.dispatchCommandList(ctx, commands)
	if slices.Contains(result.Stderr, "unknown command: "+marker) {
		return Pane{}, 0, false, ErrProgramReplaced
	}
	if _, err := requireRedactedLifecycleSuccess("respawn-pane", result, err); err != nil {
		return Pane{}, 0, false, err
	}
	process, _ := receivedProcess(result.Stdout, receipt)
	launchCmd, hasLaunchCmd := receivedLaunchCommand(result.Stdout, receipt)
	started, err := pane.Refresh(ctx)
	if err != nil {
		return Pane{}, process, true, err
	}
	// An after-list-panes hook may respawn a fast-exiting command before
	// Refresh returns; compare against the receipt captured with respawn-pane.
	if hasLaunchCmd && launchCmd != "" {
		if got, ok := started.StartCommand(); ok && got != launchCmd {
			return Pane{}, process, true, ErrProgramReplaced
		}
	}
	if process != 0 {
		if gotPID, ok := started.ProcessPID(); ok && gotPID != 0 && gotPID != process {
			return Pane{}, process, true, ErrProgramReplaced
		}
	}
	return started, process, true, nil
}

// processReceipt returns a command that prints the ID and start command of the
// process pane was just given, and the marker its line starts with. It belongs
// in the command group that starts the process: tmux 3.8 stops printing the ID
// once it sees that the process closed its terminal, which it cannot see within
// the group.
//
// A user's after hook can follow the command that prints it. This one is
// list-panes because each start reads its panes with that command anyway, so
// a hook that prints or fails after it ends the start with or without this.
func processReceipt(pane Pane) (command []string, marker string) {
	marker = "libtmux-go-process-" + rand.Text() + ":"
	id := pane.ID().String()
	// The marker ends in the pane's ID, so that the line a hook prints in the
	// same form for another pane does not start with it.
	return []string{"list-panes", "-t", id, "-f", "#{==:#{pane_id}," + id + "}", "-F", marker + "#{pane_id}:#{pane_pid}|#{pane_start_command}|END"}, marker + id + ":"
}

// receivedProcess finds the line processReceipt printed. A line without its
// trailing |END sentinel was cut short, and its digits may name another process.
func receivedProcess(lines []string, marker string) (process int, reported bool) {
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, marker)
		if !ok {
			continue
		}
		trimmed, ended := strings.CutSuffix(value, "|END")
		if !ended {
			return 0, true
		}
		digits, _, whole := strings.Cut(trimmed, "|")
		process, err := strconv.Atoi(digits)
		if !whole || err != nil || process <= 1 {
			return 0, true
		}
		return process, true
	}
	return 0, false
}

// receivedLaunchCommand returns the pane_start_command field from the whole
// processReceipt line ending in |END.
func receivedLaunchCommand(lines []string, marker string) (string, bool) {
	for _, line := range lines {
		value, ok := strings.CutPrefix(line, marker)
		if !ok {
			continue
		}
		_, rest, found := strings.Cut(value, "|")
		if !found {
			return "", false
		}
		command, whole := strings.CutSuffix(rest, "|END")
		if !whole {
			return "", false
		}
		return command, true
	}
	return "", false
}

// Running is a command started by [Session.Start] or [Session.StartProgram]:
// a real process in a pane of its own. [Running.Pane] exposes that pane for
// [Pane.OpenObservation]; [Running.Writer], [Running.SendKeys] and
// [Running.SendKeySequence] deliver input while the command runs.
// [Running.Wait] and [Running.Kill]
// wait for and stop it. A line printed with nothing separating it from the
// command's own exit can race tmux's control-mode notification of it and
// never reach [PaneObservation.Reader]. [RunResult.Lines] from Wait captures
// the final rendered screen and bounded history.
type Running struct {
	session       Session
	window        Window
	pane          Pane
	channel       string
	keep          bool
	installedPipe bool
	lifetime      *programLifetime
	// process is the ID tmux gave the command's process, which leads its own
	// process group. Zero means that tmux reported none.
	process int
	// settle answers how long to let tmux catch up before reporting that it
	// never recorded an outcome. Nil uses settleLimit; a test supplies one to
	// drive waitForExit without waiting out a real deadline.
	settle func(context.Context) time.Duration

	// exited records that some Wait saw the command end; finishing reads the
	// outcome once after that, and finished closes when completion holds it.
	exited     atomic.Bool
	replaced   atomic.Bool
	finishing  sync.Once
	mu         sync.Mutex
	finished   chan struct{}
	completion runOutcome
}

// markReplaced remembers that another client replaced or emptied this pane, so
// subsequent Wait, Kill and remove calls refuse and leave the replacement.
func (r *Running) markReplaced() {
	r.replaced.Store(true)
	if r.lifetime != nil {
		_ = r.lifetime.release()
	}
}

type runOutcome struct {
	result        RunResult
	err           error
	cleanupErr    error
	windowRemoved bool
}

// Pane returns the pane the command runs in, materialized immediately after
// Start returned. Like any materialized record it does not refresh itself; a
// call after Wait or Kill may no longer describe a live pane.
// Pane methods operate on the raw tmux object without the program's generation
// admission. Use Running's input methods to preserve managed ownership.
func (r *Running) Pane() Pane {
	return r.pane
}

// Wait blocks until the command exits, on tmux's own wait-for signal backed by
// a widening liveness check, and reports its exit status and what its terminal
// showed. Unless [RunOptions.Keep] was set, Start and StartProgram remove
// the run's own pane, preserving panes added by others (the window disappears
// when its last pane is removed).
// A command whose process tmux never reaps has no outcome to report, and
// Wait ends with [ErrOutcomeUnrecorded] rather than the zero status that would
// make a failed command look successful. A removal failure names the pane ID
// (or window ID for placeholder creation failures) and is joined to any error
// from reading the outcome.
// From tmux 3.8a, if another client emptied the command's pane with
// respawn-pane -E, Wait ends with [ErrProgramReplaced] and leaves the pane. It
// looks for that at growing intervals, so it can notice up to 30 seconds late.
// It ends the same way if another client respawned the pane after the command
// ended and before Wait had read its status and screen.
//
// Wait may be called more than once and concurrently; every call observes the
// same completion. The outcome is read once, as soon as any call sees the
// command end, on a context no caller's cancellation reaches, because from
// then on it belongs to every caller. A call whose context ends first reports
// that context and leaves the pane alone; a later call gets the outcome.
//
// On a [Connection]-bound session the wait holds a control client of its own
// rather than a lane, and ending it closes that client. Closing the
// connection ends it with [ErrControlClosed].
func (r *Running) Wait(ctx context.Context) (RunResult, error) {
	outcome := r.wait(ctx)
	return outcome.result, withRunCleanupError(outcome.err, outcome.cleanupErr)
}

func (r *Running) wait(ctx context.Context) runOutcome {
	if r.replaced.Load() {
		return runOutcome{err: ErrProgramReplaced}
	}
	finished := r.finishedSignal()
	if !r.exited.Load() {
		if err := r.waitForExit(ctx); err != nil {
			if errors.Is(err, ErrProgramReplaced) {
				r.markReplaced()
			}
			// Another Wait may have claimed the command's end while this one
			// was waiting: exited is stored before that claim's own tmux
			// round trips run, so seeing it true here means this call's
			// failure is that claim's cleanup making the pane look gone,
			// not a real outcome of its own. That completion is the answer
			// every caller shares once claimed, however long finishing it
			// takes, so this waits for it rather than reporting the
			// cleanup's side effect as this call's own failure.
			if r.exited.Load() {
				select {
				case <-finished:
					return r.outcome()
				case <-ctx.Done():
					return runOutcome{err: fmt.Errorf("wait for command: %w", context.Cause(ctx))}
				}
			}
			return runOutcome{err: fmt.Errorf("wait for command: %w", err)}
		}
	}
	r.finishing.Do(func() {
		r.exited.Store(true)
		go func() {
			// Let Start/Run finish without a library-chosen timeout so a
			// printing after-hook cannot crash tmux 3.5 to 3.7c. Managed
			// programs (3.8+) keep finishLimit to release the witness on a
			// hung capture.
			finishCtx := context.WithoutCancel(ctx)
			cancelFinish := func() {}
			if r.lifetime != nil {
				finishCtx, cancelFinish = context.WithTimeout(finishCtx, finishLimit)
			}
			defer cancelFinish()
			outcome := r.finish(finishCtx)
			r.mu.Lock()
			r.completion = outcome
			r.mu.Unlock()
			close(finished)
		}()
	})
	select {
	case <-finished:
		return r.outcome()
	case <-ctx.Done():
		return runOutcome{err: fmt.Errorf("wait for command: %w", context.Cause(ctx))}
	}
}

// finishLimit bounds reading a managed program's outcome on tmux 3.8+ so a
// hung capture still releases its witness client.
const finishLimit = 10 * time.Second

// finishedSignal returns the channel closed once the outcome is stored.
func (r *Running) finishedSignal() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished == nil {
		r.finished = make(chan struct{})
	}
	return r.finished
}

// isFinished reports whether finish() has stored the outcome and returned.
func (r *Running) isFinished() bool {
	r.mu.Lock()
	finished := r.finished
	r.mu.Unlock()
	if finished == nil {
		return false
	}
	select {
	case <-finished:
		return true
	default:
		return false
	}
}

// outcome returns the stored outcome as a copy the caller owns.
func (r *Running) outcome() runOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	outcome := r.completion
	outcome.result = outcome.result.clone()
	return outcome
}

// livenessDelay bounds how long waitForExit trusts tmux's signal before it
// asks whether the pane is already dead, and how far that interval backs off.
// The first check is soon enough to rescue a short command whose signal was
// missed; the ceiling keeps a long command from being polled.
const (
	initialLivenessDelay = 250 * time.Millisecond
	maximumLivenessDelay = 30 * time.Second
)

// outcomeSettleDelay is how soon a pane found dead is re-read while tmux has
// yet to record how its command ended, and the first of a series that doubles
// from there; outcomeReapDelay is how long the settling may take before the
// server is asked to reap, and outcomeSettleLimit how long the whole wait is
// worth before reporting ErrOutcomeUnrecorded. Both are far past the moment
// tmux normally needs and are none of a healthy command's time.
// outcomeSettleLimit is a floor rather than a ceiling: a caller who gave ctx
// a longer deadline asked to wait that long, and a loaded machine is exactly
// where tmux takes more than five seconds to reap.
const (
	outcomeSettleDelay = 20 * time.Millisecond
	outcomeReapDelay   = 200 * time.Millisecond
	outcomeSettleLimit = 5 * time.Second
	// maximumSettleDelay caps the backoff, so a wait bounded by a long
	// deadline still asks often enough to answer soon after tmux catches up.
	maximumSettleDelay = time.Second
)

// signalHandoverDelay is how long the liveness check waits for tmux's own
// signal once it has found the command's outcome readable. tmux records the
// outcome as it reaps the command and signals afterwards, from the point where
// it has finished with the pane's terminal, so the screen the command printed
// arrives between the two.
const signalHandoverDelay = 500 * time.Millisecond

// userPipeDrainLimit bounds waiting for a user's pipe-pane to drain after the
// command's exit status is already recorded when the caller set no deadline.
// userPipeDrainMinMargin is the minimum reserve kept before a caller's deadline
// when returning the recorded exit early.
const (
	userPipeDrainLimit     = 30 * time.Second
	userPipeDrainMinMargin = 250 * time.Millisecond
)

// waitForExit returns when tmux signals the pane's death, or when the pane is
// found already dead. The signal is edge-triggered and arrives once, so a wait
// that trusted it alone would hang for as long as ctx allowed if it never
// came; the liveness check is the second exit, and it backs off so a command
// that runs for an hour is asked about a handful of times.
func (r *Running) waitForExit(ctx context.Context) error {
	if err := r.checkProgram(ctx); err != nil {
		return err
	}
	signaled := make(chan error, 1)
	waitCtx, endWait := context.WithCancel(ctx)
	defer endWait()
	go func() {
		signaled <- r.session.server.WaitFor(waitCtx, WaitForRequest{Channel: r.channel})
	}()

	// Read once. Recomputing it each pass would compare a limit shrinking with
	// the deadline against a total growing toward it, and the two would meet
	// at half the time the caller allowed.
	limit := r.settleFor(ctx)
	delay := initialLivenessDelay
	// settleDelay doubles from half a step, so the first settle waits one.
	settleDelay := outcomeSettleDelay / 2
	var settling time.Duration
	var asked bool
	var pipeWaitStart time.Time
	for {
		var changed <-chan struct{}
		if r.lifetime != nil {
			var err error
			changed, err = r.lifetime.changed(ctx)
			if err != nil {
				return err
			}
		}
		timer := time.NewTimer(delay)
		select {
		case err := <-signaled:
			timer.Stop()
			return err
		case <-ctx.Done():
			timer.Stop()
			return context.Cause(ctx)
		case <-changed:
			timer.Stop()
			if err := r.checkProgram(ctx); err != nil {
				return err
			}
			continue
		case <-timer.C:
		}
		pollStarted := time.Now()
		pane, err := r.pane.Refresh(ctx)
		lastPoll := time.Since(pollStarted)
		if err != nil {
			return err
		}
		if err := r.checkProgram(ctx); err != nil {
			return err
		}
		if r.lifetime == nil && startChanged(r.pane, pane) {
			return ErrProgramReplaced
		}
		if emptied(pane) {
			return ErrProgramReplaced
		}
		dead, _ := pane.Dead()
		if outcomeRecorded(pane) {
			if dead {
				return awaitDeathSignal(ctx, signaled)
			}
			piping, _ := pane.Formats().PanePipe()
			if !piping || r.installedPipe {
				return nil
			}
			// A user's pipe-pane is still draining while pane_dead stays 0.
			// Keep waiting until it finishes, the caller's deadline is near,
			// or userPipeDrainLimit elapses, then return the recorded exit.
			if pipeWaitStart.IsZero() {
				pipeWaitStart = time.Now()
			}
			margin := max(userPipeDrainMinMargin, 3*lastPoll)
			if deadline, ok := ctx.Deadline(); ok {
				remaining := time.Until(deadline)
				if remaining <= margin {
					return nil
				}
				delay = min(initialLivenessDelay, remaining-margin)
			} else {
				if time.Since(pipeWaitStart) >= userPipeDrainLimit {
					return nil
				}
				delay = initialLivenessDelay
			}
			continue
		}
		if dead {
			if settling >= limit {
				return fmt.Errorf("%w: pane %s is dead and its command unreaped",
					ErrOutcomeUnrecorded, pane.ID())
			}
			if settling >= outcomeReapDelay && !asked {
				asked = true
				r.askForAReap(ctx)
			}
			// tmux closes a pane's terminal before it reaps the command,
			// and reports pane_dead from that closed descriptor alone, so
			// reading the outcome now would call a command that exited 7 a
			// command that exited 0. Wait for tmux to catch up, asking less
			// often the longer it takes: tmux normally needs one or two of
			// these, and a caller who allowed minutes should not spend them
			// listing panes fifty times a second.
			//
			// Settling is timed on its own. The liveness backoff before it
			// grows to half a minute for a long command, and charging that
			// to the first settle would spend the whole allowance on the
			// wait that found the pane dead - the reap nudge below included.
			settleDelay = nextSettleDelay(settleDelay)
			settling += settleDelay
			delay = settleDelay
			continue
		}
		delay = min(delay*2, maximumLivenessDelay)
	}
}

// nextSettleDelay is how long to wait before asking tmux again whether it has
// recorded an outcome. It doubles, so a pane tmux is slow to reap is asked
// about a handful of times rather than fifty times a second, and stops
// doubling at maximumSettleDelay, so a wait bounded by a long deadline still
// answers soon after tmux catches up.
func nextSettleDelay(current time.Duration) time.Duration {
	return min(current*2, maximumSettleDelay)
}

// settleLimit is how long to let tmux catch up before reporting that it never
// recorded an outcome. A caller whose ctx runs longer than the built-in floor
// gets its whole remaining time, because a deadline is the caller saying how
// long the answer is worth. A shorter deadline still ends the wait: ctx.Done
// is selected on alongside this.
func settleLimit(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return outcomeSettleLimit
	}
	return max(outcomeSettleLimit, time.Until(deadline))
}

// settleFor answers this run's settle limit.
func (r *Running) settleFor(ctx context.Context) time.Duration {
	if r.settle != nil {
		return r.settle(ctx)
	}
	return settleLimit(ctx)
}

// outcomeRecorded reports whether tmux has recorded how the command in pane
// ended. A pane reads as dead as soon as tmux closes its terminal, which it
// does before reaping the command: server_destroy_pane closes the descriptor
// and only then returns early when the status is not ready, and through tmux
// 3.5a pane_dead is that closed descriptor and nothing more. Either field
// being readable is proof the command has been reaped.
func outcomeRecorded(pane Pane) bool {
	if _, ok := pane.DeadStatus(); ok {
		return true
	}
	_, ok := pane.DeadSignal()
	return ok
}

// emptied reports whether another client took the command out of pane with
// respawn-pane -E. From tmux 3.8a such a pane is not dead and has no terminal
// name, and tmux never reports how the command it held ended.
func emptied(pane Pane) bool {
	dead, ok := pane.Dead()
	_, terminal := pane.Formats().PaneTTY()
	return ok && !dead && !terminal
}

// awaitDeathSignal hands a wait that found the pane finished back to tmux's
// own signal, which arrives once tmux has finished with the pane's terminal
// and the last of what the command printed has reached the screen. The
// liveness check catches a lost signal, so it waits out a short delay before
// answering.
func awaitDeathSignal(ctx context.Context, signaled <-chan error) error {
	timer := time.NewTimer(signalHandoverDelay)
	defer timer.Stop()
	select {
	case err := <-signaled:
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

// askForAReap gives the server one more child to notice, which is what makes
// it collect the one it has already lost.
//
// tmux reads a command's exit status only in the waitpid drain that a SIGCHLD
// sends it through, and a server can miss that signal: a tmux linked against
// libutempter forks a helper to update utmp as a pane's terminal closes and
// raises SIGCHLD at itself afterwards to cover what the helper disturbs, which
// is the shape of the loss seen here -- the command left a zombie child of the
// server, pane_dead_status never appeared, and neither did the pane-died hook.
// The drain is unconditional and takes every child that is ready, so any later
// child death runs it again and collects the stalled one with it. This asks
// for that by the shortest command tmux will run for us, and ignores its own
// outcome: the wait's next read of the pane is the only answer that counts.
func (r *Running) askForAReap(ctx context.Context) {
	_, _ = r.session.server.Cmd(ctx, "run-shell", "-b", "true")
}

// finish reads the outcome after the pane-died hook. It retires managed
// observation and removes the run's own pane unless Keep was set. A kept pane
// loses any compatibility pipe from Start.
func (r *Running) finish(ctx context.Context) (outcome runOutcome) {
	defer func() {
		if errors.Is(outcome.err, ErrProgramReplaced) {
			r.markReplaced()
		}
		if r.lifetime != nil {
			if !r.keep && !errors.Is(outcome.err, ErrProgramReplaced) {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				if err := r.remove(cleanupCtx); err != nil {
					outcome.cleanupErr = fmt.Errorf("remove pane %s: %w", r.pane.ID(), err)
				}
			}
			outcome.cleanupErr = errors.Join(outcome.cleanupErr, r.lifetime.release())
			return
		}
		if r.keep || errors.Is(outcome.err, ErrProgramReplaced) {
			// Nothing else ever stops a compatibility pipe on a kept window,
			// so it runs on every path out of this function, not only the one
			// that reads the outcome cleanly.
			if r.installedPipe {
				_ = r.pane.Pipe(ctx, PipePaneRequest{})
			}
			return
		}
		outcome.cleanupErr = removeRunPane(ctx, r.pane)
		outcome.windowRemoved = outcome.cleanupErr == nil
	}()
	finished, err := r.pane.Refresh(ctx)
	if err != nil {
		return runOutcome{err: err}
	}
	if err := r.checkProgram(ctx); err != nil {
		return runOutcome{err: err}
	}
	if r.lifetime == nil && startChanged(r.pane, finished) {
		return runOutcome{err: ErrProgramReplaced}
	}
	if dead, ok := finished.Dead(); ok && !dead && !outcomeRecorded(finished) {
		return runOutcome{err: ErrProgramReplaced}
	}
	// A signal-killed pane reports pane_dead_signal and no pane_dead_status, so
	// a missing status is the documented Signal case rather than an error.
	result := RunResult{Pane: finished.ID(), Status: -1}
	if status, ok := finished.DeadStatus(); ok {
		result.Status = status
	}
	reported, _ := finished.DeadSignal()
	result.Signal = deadSignal(reported)
	lines, captureErr := captureFinishedScreen(ctx, finished, r.lifetime != nil)
	if err := r.checkProgram(ctx); err != nil {
		return runOutcome{err: errors.Join(captureErr, err)}
	}
	result.Lines = trimScreen(lines)
	if captureErr != nil {
		if r.lifetime == nil {
			result = RunResult{}
		}
		return runOutcome{result: result, err: fmt.Errorf("read screen: %w", captureErr)}
	}
	if r.lifetime == nil {
		if err := checkStillEnded(ctx, finished); errors.Is(err, ErrProgramReplaced) {
			return runOutcome{err: err}
		} else if err != nil {
			return runOutcome{err: fmt.Errorf("read screen: %w", err)}
		}
	}
	return runOutcome{result: result}
}

// checkStillEnded returns [ErrProgramReplaced] if pane no longer shows the end
// it was read with. Another client can respawn it after the status is read and
// before the screen is, and the two would then be of different programs.
func checkStillEnded(ctx context.Context, pane Pane) error {
	id := pane.ID().String()
	isDead, _ := pane.Dead()
	// if-shell tests another pane if this one is gone.
	end := "#{==:#{pane_id}," + id + "}"
	if isDead {
		end = "#{&&:" + end + ",#{==:#{pane_dead},1}}"
	}
	// When pane_dead was 0 (recorded exit while a writing child drained), the
	// child may exit and flip pane_dead 0 -> 1 (clearing pane_pid on 3.8+)
	// before this check runs.
	process, hasProcess := pane.ProcessPID()
	hasPID := hasProcess && process != 0
	if hasPID {
		pid := strconv.Itoa(process)
		if isDead {
			end = "#{&&:" + end + ",#{==:#{pane_pid}," + pid + "}}"
		} else {
			end = "#{&&:" + end + ",#{||:#{==:#{pane_pid}," + pid + "},#{&&:#{==:#{pane_dead},1},#{==:#{pane_pid},}}}}"
		}
	} else if died, ok := pane.Formats().PaneDeadTime(); ok {
		end = "#{&&:" + end + ",#{==:#{pane_dead_time}," + strconv.FormatInt(died.Unix(), 10) + "}}"
	}
	status := ""
	if value, ok := pane.DeadStatus(); ok {
		status = strconv.Itoa(value)
	}
	sig, _ := pane.DeadSignal()
	end = "#{&&:" + end + ",#{==:#{pane_dead_status}," + status + "}}"
	end = "#{&&:" + end + ",#{==:#{pane_dead_signal}," + sig + "}}"
	start, hasStart := pane.StartCommand()
	ver := pane.formats.tmuxVersion()
	before35 := ver != (Version{}) && !ver.AtLeast(Version{raw: "3.5", major: 3, minor: 5})
	// Through 3.4, tmux double-escapes backslashes in pane_start_command, so
	// #{==:...} rejects a matching command that contains one.
	if !hasStart || (hasPID && strings.Contains(start, `\`) && (before35 || (ver == (Version{}) && isDead))) {
		_, err := guardedProgramCommand(ctx, pane, end)
		return err
	}
	// Compare pane_start_command in a top-level inner if-shell so its escaped
	// punctuation is parsed once.
	marker := "__libtmux_program_moved_" + rand.Text()
	startCond := "#{==:#{pane_start_command}," + escapeFormatEqualityLiteral(start) + "}"
	inner, err := encodeControlCommand([]string{"if-shell", "-F", "-t", id, startCond, "", marker}, false)
	if err != nil {
		return err
	}
	result, err := pane.server.literalCmd(ctx, "if-shell", "-F", "-t", id, end, inner, marker)
	if slices.Contains(result.Stderr, "unknown command: "+marker) {
		return ErrProgramReplaced
	}
	_, err = requireRedactedLifecycleSuccess("if-shell", result, err)
	return err
}

// startChanged reports whether pane no longer shows the command or live
// process ID recorded when the command started.
func startChanged(initial, pane Pane) bool {
	want, hasWant := initial.StartCommand()
	got, hasGot := pane.StartCommand()
	if hasWant && hasGot && want != got {
		return true
	}
	wantPID, hasWantPID := initial.ProcessPID()
	gotPID, hasGotPID := pane.ProcessPID()
	return hasWantPID && wantPID != 0 && hasGotPID && gotPID != 0 && wantPID != gotPID
}

// escapeFormatEqualityLiteral escapes the characters tmux treats as literal
// with a leading # in a top-level #{==:...} comparison
// (https://github.com/tmux/tmux/blob/3.8/format.c#L6847-L6849).
// Prefixing { or : turns text into a format expansion or literal #:.
func escapeFormatEqualityLiteral(value string) string {
	return strings.NewReplacer("#", "##", ",", "#,", "}", "#}").Replace(value)
}

func removeRunPane(ctx context.Context, pane Pane) error {
	// Run on context.WithoutCancel without a library-chosen timeout so
	// stopping a kill-pane client during a printing after-kill-pane hook
	// cannot end a tmux server below 3.8.
	if err := pane.killForCleanup(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("remove pane %s: %w", pane.ID(), err)
	}
	return nil
}

func withRunCleanupError(primary, cleanupErr error) error {
	if cleanupErr == nil {
		return primary
	}
	if primary == nil {
		return cleanupErr
	}
	return errors.Join(primary, cleanupErr)
}

// Owned programs and connections stage captures through a buffer/file, so hook
// output and application text resembling control frames cannot become results.
func captureFinishedScreen(ctx context.Context, pane Pane, owned bool) (lines []string, err error) {
	request := CapturePaneRequest{
		Start: CaptureBoundary, End: CaptureBoundary, JoinWrapped: true,
	}
	if !owned && !pane.server.ConnectionBound() {
		return pane.Capture(ctx, request)
	}
	directory, err := os.MkdirTemp("", "libtmux-go-run-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		// A late save-buffer cannot recreate a removed parent directory.
		if removeErr := os.RemoveAll(directory); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove capture directory: %w", removeErr))
		}
	}()
	return pane.CaptureToFile(ctx, filepath.Join(directory, "screen"), request)
}

// StreamTo copies what the command prints into destination as it prints it and
// then reports how it ended, so following a command and collecting its outcome
// are one blocking call rather than a goroutine the caller writes. It returns
// exactly what [Running.Wait] returns and, like Wait, removes the pane unless
// [RunOptions.Keep] was set. Normal writers such as [bytes.Buffer] need no
// caller synchronization: once ctx cancels, StreamTo gates destination and
// allows an in-flight non-stalled Write to finish before returning. If a
// destination blocks inside Write past ctx cancellation, StreamTo stops
// issuing new writes and returns without waiting for the stalled Write to
// unblock. [Running.Kill] may be called from another goroutine while it runs.
//
// The stream is what tmux pushed, which is not quite everything: output the
// command printed before StreamTo opened its observation may or may not be in
// it, and tmux can drop a line printed with nothing between it and the
// command's exit. [RunResult.Lines] is a final screen capture rather than a
// notification stream; output printed right before exit may still be missing.
// Streaming needs a control client, which a [Connection]-bound value
// does not have, so it returns [ErrConnectionRequiresProcess] there before
// waiting and leaves the command running; Wait alone does not.
func (r *Running) StreamTo(
	ctx context.Context,
	destination io.Writer,
) (RunResult, error) {
	if destination == nil {
		return RunResult{}, invalidServerCommandRequest(
			"capture-pane", "destination", "", "must not be nil",
		)
	}
	observation, err := r.pane.OpenObservation(ctx)
	if err != nil {
		return RunResult{}, fmt.Errorf("observe command: %w", err)
	}
	defer func() { _ = observation.Close() }()

	return streamAndWait(ctx, observation.Reader, destination, r.Wait)
}

const streamWriterStopGrace = 250 * time.Millisecond

func streamAndWait(
	ctx context.Context,
	openReader func(context.Context) io.Reader,
	destination io.Writer,
	wait func(context.Context) (RunResult, error),
) (RunResult, error) {
	streamCtx, stopStreaming := context.WithCancel(ctx)
	defer stopStreaming()

	writer := &streamDestinationWriter{destination: destination}
	copied := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(writer, openReader(streamCtx))
		copied <- copyErr
	}()

	result, waitErr := wait(ctx)
	// The command has ended or ctx canceled: end the observation read and gate
	// destination before returning so normal callers inspect destination without races.
	stopStreaming()
	copyErr := awaitCopy(ctx, copied)
	awaitWriterStop(writer.stop())
	switch {
	case waitErr != nil:
		return result, waitErr
	case copyErr != nil && !errors.Is(copyErr, context.Canceled) &&
		!errors.Is(copyErr, ErrPaneObservationLost):
		return result, fmt.Errorf("stream command: %w", copyErr)
	default:
		return result, nil
	}
}

type streamDestinationWriter struct {
	mu          sync.Mutex
	closed      bool
	destination io.Writer
}

func (w *streamDestinationWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, context.Canceled
	}
	return w.destination.Write(data)
}

func (w *streamDestinationWriter) stop() <-chan struct{} {
	done := make(chan struct{})
	if w.mu.TryLock() {
		w.closed = true
		w.mu.Unlock()
		close(done)
		return done
	}
	go func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		close(done)
	}()
	return done
}

func awaitWriterStop(stopped <-chan struct{}) {
	select {
	case <-stopped:
		return
	default:
	}
	timer := time.NewTimer(streamWriterStopGrace)
	defer timer.Stop()
	select {
	case <-stopped:
	case <-timer.C:
	}
}

// Kill asks the tmux server to send SIGKILL to the process group running the
// command. It does not wait for the process to stop; call Wait to observe the
// resulting status or signal.
//
// Kill signals only the process its own pane was given when the command
// started. tmux accepts a target pane that no longer exists and, with a
// client attached, resolves that client's active pane in its place. So the
// signal job first compares the pane tmux resolved, and the process ID that
// pane prints, with this command's own.
//
// From tmux 3.8 a pane prints no process ID once its process closed its
// terminal. Before 3.8 it still prints that of a process that has ended. In
// both cases the kernel may have given the recorded ID to another process, so
// there the job signals a process only if it is a child of the tmux server. It
// reads that from /proc or, without one, from ps, on the server's host.
//
// The job still takes a reused ID for the command's in three cases: another
// child of the tmux server has it, such as a process of any pane, a popup or a
// pipe-pane command; it was taken while a descendant that left the process
// group keeps the terminal open; or it was taken between the check and the
// signal. A descendant that left the group is not signalled.
// If tmux reported no process ID at the start, Kill returns an error that says
// so, whatever happened to the pane since.
//
// For a [Session.Start] command, a pane that is gone, or that a respawn gave
// another process, makes Kill a no-op that returns nil. From tmux 3.8a, so does
// one that respawn-pane -E emptied. The command may still be running then, if
// it ignored the hangup it got when it lost its pane.
// Kill reports only whether tmux could dispatch the request, not whether a
// process still existed to receive it.
//
// A StartProgram owner first consumes its pending generation witness in the
// same daemon command group. Where the process ID is known, a respawned, moved
// or removed pane, or lost observation, returns ErrProgramReplaced and signals
// nothing.
// Once Wait has cached completion, Kill has no effect.
func (r *Running) Kill(ctx context.Context) error {
	if r.replaced.Load() {
		if r.lifetime != nil {
			return ErrProgramReplaced
		}
		return nil
	}
	if r.lifetime != nil && r.exited.Load() {
		return nil
	}
	if r.process == 0 {
		return fmt.Errorf("kill command: %w", errProcessUnknown)
	}
	if r.lifetime != nil {
		_, err := r.lifetime.operation(ctx, true, "run-shell", "-b", "-t", r.pane.ID().String(), "--", killCommand(r.pane.ID(), r.process))
		if errors.Is(err, ErrProgramReplaced) {
			r.markReplaced()
		}
		return err
	}
	if _, err := r.session.server.RunShell(ctx, RunShellRequest{
		TargetPane: r.pane.ID(),
		Background: true,
		Command:    killCommand(r.pane.ID(), r.process),
	}); err != nil {
		return fmt.Errorf("kill command: %w", err)
	}
	return nil
}

// killCommand returns the shell job that signals process, the one pane was
// given at the start. tmux lets run-shell continue past a missing target
// (https://github.com/tmux/tmux/blob/3.8/cmd-run-shell.c#L51) and expands
// formats for the target client's active pane
// (https://github.com/tmux/tmux/blob/3.8/format.c#L7015-L7020). The cases are:
//
//   - The pane prints the ID and its terminal is open, so the process or
//     something it started still runs.
//   - The pane prints the ID of a process that closed its terminal or ended,
//     as tmux does before 3.8. The ID must belong to a child of the server, or
//     to no process, where the signal still reaches the rest of the group.
//   - The pane prints no ID (from 3.8 once its terminal closes,
//     https://github.com/tmux/tmux/blob/3.8/format.c#L2580-L2585), and tmux has
//     collected no exit since the pane's last respawn. Another client may have
//     made that respawn, and one whose fork failed leaves the same, so only a
//     child of the server will do.
//
// A pane without a terminal name was emptied and holds no process any more.
// It names /bin/sh because tmux 3.5 runs jobs in the user's default shell. The
// final true keeps tmux from posting a failed job's status as a message.
func killCommand(pane PaneID, process int) string {
	id, pid := pane.String(), strconv.Itoa(process)
	return `/bin/sh -c 'p=; while read -r k v; do [ "$k" = PPid: ] && p=$v; done 2>/dev/null </proc/` + pid + `/status; ` +
		`[ "$p" ] || p=$(echo $(ps -o ppid= -p ` + pid + ` 2>/dev/null)); ` +
		`case "#{pane_id}/#{pane_pid}/#{?pane_tty,#{pane_dead},}/$p" in ` +
		id + "/" + pid + "/0/*|" + id + "/" + pid + "/1/|" + id + "/" + pid + "/1/#{pid}|" + id + "//0/#{pid}) " +
		"kill -s KILL -- -" + pid + " 2>/dev/null;; esac; true'"
}

func (r *Running) checkProgram(ctx context.Context) error {
	if r.lifetime == nil {
		return nil
	}
	return r.lifetime.check(ctx)
}

func (r *Running) remove(ctx context.Context) error {
	if r.replaced.Load() {
		return ErrProgramReplaced
	}
	if r.lifetime == nil {
		return removeRunPane(ctx, r.pane)
	}
	if r.lifetime.birth != nil {
		return r.lifetime.removePlaceholder(ctx)
	}
	_, err := r.lifetime.operation(ctx, false, "kill-pane", "-t", r.pane.ID().String())
	return err
}

// trimScreen drops the blank lines tmux pads a screen to its height with.
func trimScreen(lines []string) []string {
	// Joining wrapped lines keeps the spaces that pad each row out to the
	// window's width, which some tmux versions then leave in place.
	for index, line := range lines {
		lines[index] = strings.TrimRight(line, " ")
	}
	end := len(lines)
	for end > 0 && lines[end-1] == "" {
		end--
	}
	return lines[:end]
}
