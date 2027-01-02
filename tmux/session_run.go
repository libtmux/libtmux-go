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

// RunOptions configures [Session.Run], [Session.Start], [Session.RunProgram]
// and [Session.StartProgram]. Its zero value
// runs the command in a window tmux names, in the session's default directory
// and environment, and removes that window once the command has finished.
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
	// history included, without the blank lines tmux pads a screen with. A
	// line the window's width wrapped is joined back into one, and each line
	// ends at its last character that is not a space: a screen cannot tell
	// spaces a program wrote from the blank cells after them. tmux keeps at
	// most the session's history-limit lines above the screen, 2000 by
	// default, so the start of a longer output is gone.
	//
	// The end can be missing too: what a command writes right before it
	// exits does not always reach the screen tmux keeps. Status and Signal
	// are not affected. A command whose last lines matter waits before it
	// exits, for input or for a moment, or writes them to a file.
	//
	// Something the command started can still be writing to the terminal when
	// the command ends. Lines then holds what tmux has read about half a
	// second after Wait found the end: the other output is in it too, and can
	// have pushed the command's own lines out.
	//
	// For a command of Session.Start or Session.Run, Lines can also end early
	// while the only clients attached to the server are control-mode clients,
	// such as tmux -CC, that have stopped reading. tmux then stops reading the
	// pane, and Wait does not wait for it to go on.
	//
	// Lines is the text tmux rendered, not the bytes written: colour and
	// other attributes are dropped, a carriage return overwrites the line it
	// is on, wide characters and combining marks are kept, tabs stay literal
	// from tmux 3.6 and become spaces before it, and a byte that is not
	// valid UTF-8 reads as U+FFFD from tmux 3.6 and is dropped before it.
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
// bounded history and can lack what the command wrote right before it exited;
// see [RunResult.Lines]. For a large output, have the command write it to a
// file, or follow it with [Running.StreamTo].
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
// the window ID, it attempts to remove that window regardless of
// [RunOptions.Keep]. If removal fails, the error names the window ID
// alongside the original cause. Use [Session.Start] and [Running.Wait] separately
// to retry a failed wait or clean up the window yourself.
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
	if !outcome.windowRemoved && (outcome.err != nil || outcome.cleanupErr != nil) {
		outcome.cleanupErr = removeRunWindow(ctx, running.window)
	}
	return outcome.result, withRunCleanupError(outcome.err, outcome.cleanupErr)
}

// RunProgram runs an executable with literal arguments in a new terminal window.
// It requires the program-owned capability (tmux 3.8). Nonzero exits are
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
// The executable resolves on the PATH of the environment tmux gives the pane,
// which [RunOptions.Environment] can set, in the requested directory.
// Arguments are copied before I/O; NUL and an empty executable fail before
// creation. Argument values never become shell source.
//
// An executable without arguments starts through /usr/bin/env, which becomes
// it. One whose name begins with - or contains =, which env would misread,
// starts through a fixed /bin/sh script, and that shell's own messages, such
// as bash's about a locale that is not installed, reach the program's screen.
// Where one of the two is absent, the env or sh on the PATH of the [Server]'s
// environment serves; [ServerOptions.ProcessEnvironment] replaces that.
// A file the system refuses to execute, such as a binary for another machine,
// can be read by /bin/sh as a script.
//
// The program-owned capability requires tmux 3.8, a filesystem that can
// hard-link the tmux socket, and capture files readable by this process and
// writable by the daemon. One control client stays open until Wait
// finishes or ownership is lost; Kill alone does not release that observation.
// A canceled Wait leaves the program available for another wait. Keep retains
// the completed pane; cleanup preserves other panes added to its window.
//
// Respawn, movement or observation loss makes owned input and destruction refuse
// with ErrProgramReplaced. On uncertain launch, a nonnil Running may accompany
// the error: inspect its Pane before choosing manual recovery. A dropped handle
// or a crashed controller supplies no automatic application cleanup.
// Final capture uses an owned private directory, removed even after a failed
// write. Cleanup failures report their path through [os.PathError].
//
// Common outcomes (see tmux/docs/contracts.md for the full failure and output
// tables):
//
//   - tmux older than 3.8: [VersionTooLowError] naming program-owned.
//   - Empty executable or NUL byte: [ErrInvalidServerCommandRequest].
//   - Missing executable: status 1 (with arguments) or 127 (alone).
//   - Respawn or lost witness: [ErrProgramReplaced]; replacement preserved.
//   - Uncertain launch: error with partial Running naming the intended pane.
func (s Session) StartProgram(ctx context.Context, executable string, arguments []string, options RunOptions) (*Running, error) {
	operands, err := programArguments(executable, arguments, s.server.effectiveProcessEnvironment(), nil)
	if err != nil {
		return nil, err
	}
	capability, err := s.server.Capability(ctx, "program-owned")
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

func programArguments(
	executable string, arguments, environment []string, stat func(string) (os.FileInfo, error),
) ([]string, error) {
	if executable == "" {
		return nil, invalidServerCommandRequest("respawn-pane", "Executable", "", "is required")
	}
	operands := append([]string{executable}, arguments...)
	for index, operand := range operands {
		if err := validateServerCommandArgument("respawn-pane", fmt.Sprintf("Argv[%d]", index), operand, true); err != nil {
			return nil, err
		}
	}
	if len(operands) > 1 {
		return operands, nil
	}
	// tmux gives a single operand to the default shell as a command line. env
	// becomes the program and adds nothing. A shell can print on the program's
	// screen and drops environment names that are not identifiers, so it takes
	// only the names env reads as an option or an assignment.
	if !strings.HasPrefix(executable, "-") && !strings.Contains(executable, "=") {
		if env := tmuxcmd.ResolveEnv(environment, stat); env != "" {
			return []string{env, executable}, nil
		}
	}
	return []string{tmuxcmd.ResolveShell(environment, stat), "-c", singletonProgramExec, "libtmux-program", executable}, nil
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
// outcome is read, whether or not Keep leaves the window itself in place.
//
// If startup fails after tmux returns the window ID, Start attempts to
// remove that window. A removal failure names the window ID and is joined
// to the startup error. After a successful Start, the window stays in place
// until Wait removes it or the caller removes it.
//
// A session bound to a [Connection] can Start: [Running.Wait] holds a control
// client of its own, not a lane, so [Running.Kill] and every other command stay
// available while it waits.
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
	request := NewWindowRequest{Command: "cat"}
	if options.WindowName != "" {
		request.Name = &options.WindowName
	}
	window, err := s.NewWindow(ctx, request)
	defer func() {
		if err == nil || window.ID() == "" {
			return
		}
		err = withRunCleanupError(err, removeRunWindow(ctx, window))
	}()
	if err != nil {
		return nil, fmt.Errorf("start window: %w", err)
	}
	pane, err := window.ResolveActivePane(ctx)
	if err != nil {
		return nil, err
	}
	if err := pane.EditOptions().SetRemainOnExit(ctx, RemainOnExitOn); err != nil {
		return nil, err
	}
	// An empty notice keeps tmux's status text out of captured command output.
	if err := pane.EditOptions().SetRemainOnExitFormat(ctx, ""); err != nil {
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
		installedPipe = pane.Pipe(ctx, PipePaneRequest{Command: new("exec cat")}) == nil
	}
	// Channels are server-global, and tmux keeps a signal nobody is waiting
	// for until the next waiter takes it, so each run owns a fresh name.
	channel := "libtmux-go-run-" + rand.Text()
	if err := pane.SetHook(ctx, "pane-died", "wait-for -S "+channel); err != nil {
		return nil, err
	}
	respawn.Kill = true
	respawn.Environment = options.Environment
	if options.StartDirectory != "" {
		respawn.StartDirectory = &options.StartDirectory
	}
	respawned, err := pane.Respawn(ctx, respawn)
	if err != nil {
		return nil, fmt.Errorf("start command: %w", err)
	}
	return &Running{session: s, window: window, pane: respawned, channel: channel, keep: options.Keep, installedPipe: installedPipe}, nil
}

// Running is a command started by [Session.Start] or [Session.StartProgram]:
// a real process in a pane of its own. [Running.Pane] exposes that pane for
// [Pane.OpenObservation]; [Running.Writer], [Running.SendKeys] and
// [Running.SendKeySequence] deliver input while the command runs.
// [Running.Wait] and [Running.Kill]
// wait for and stop it. The pane has a pane-died hook of its own, so a user's
// global one does not run for it. [RunResult.Lines] from Wait captures the final
// rendered screen and bounded history. What a command prints right before it
// exits can be missing from those lines, and separately from
// [PaneObservation.Reader].
type Running struct {
	session       Session
	window        Window
	pane          Pane
	channel       string
	keep          bool
	installedPipe bool
	lifetime      *programLifetime
	// settle answers how long to let tmux catch up before reporting that it
	// never recorded an outcome. Nil uses settleLimit; a test supplies one to
	// drive waitForExit without waiting out a real deadline.
	settle func(context.Context) time.Duration

	// exited records that some Wait saw the command end; finishing reads the
	// outcome once after that, and finished closes when completion holds it.
	exited     atomic.Bool
	finishing  sync.Once
	mu         sync.Mutex
	finished   chan struct{}
	completion runOutcome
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
// showed. Unless [RunOptions.Keep] was set, Start removes its window and
// StartProgram removes its owned pane, preserving panes added by others.
//
// The command's own end is what counts, not that of everything it started.
// tmux 3.7 and later do not signal it while something else holds the terminal
// and output is left to read. Only the liveness check finds it then, at most 5
// seconds later, and Wait can return about 6 seconds after the end. It looks
// more often as a deadline of ctx comes near, but an end in about the last half
// second before that, or earlier on a busy server, can still be reported as the
// deadline. A later Wait returns it.
//
// A [Pane.Pipe] command that has yet to read all output also keeps tmux from
// signalling the end. Wait then leaves the pane to it until it has, but only
// until shortly before the deadline or, without one, for 30 seconds. What it
// has not read by then is lost with the pane. Something the command started
// that goes on writing can keep the pipe busy, and Wait waiting, that long.
//
// A command whose process tmux never reaps has no outcome to report, and
// Wait ends with [ErrOutcomeUnrecorded] rather than the zero status that would
// make a failed command look successful. A removal failure names the window
// or owned pane ID and is joined to any error from reading the outcome.
//
// Wait may be called more than once and concurrently; every call observes the
// same completion. The outcome is read once, as soon as any call sees the
// command end, on a context no caller's cancellation reaches, because from
// then on it belongs to every caller. A call whose context ends first reports
// that context and leaves the window alone; a later call gets the outcome.
//
// On a [Connection]-bound session the wait holds a control client of its own
// rather than a lane, and ending it closes that client. Closing the
// connection ends it with [ErrControlClosed].
func (r *Running) Wait(ctx context.Context) (RunResult, error) {
	outcome := r.wait(ctx)
	return outcome.result, withRunCleanupError(outcome.err, outcome.cleanupErr)
}

func (r *Running) wait(ctx context.Context) runOutcome {
	finished := r.finishedSignal()
	if !r.exited.Load() {
		if err := r.waitForExit(ctx); err != nil {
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
			finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishLimit)
			defer cancel()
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

// finishLimit bounds reading an ended command's outcome: a handful of tmux
// commands, which only a server that has stopped answering takes this long.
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

// outcome returns the stored outcome as a copy the caller owns.
func (r *Running) outcome() runOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	outcome := r.completion
	outcome.result = outcome.result.clone()
	return outcome
}

// livenessDelay bounds how long waitForExit trusts tmux's signal before it
// asks whether the command has ended, and how far that interval backs off.
// The first check is soon enough to rescue a short command whose signal was
// missed; the ceiling keeps the looks at a long command few, and bounds how
// late an end tmux never signals is noticed.
const (
	initialLivenessDelay = 250 * time.Millisecond
	maximumLivenessDelay = 5 * time.Second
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
// arrives between the two. While something the command started holds the
// terminal, that point may never come, and this is all the time tmux gets to
// read what the command printed.
const signalHandoverDelay = 500 * time.Millisecond

// pipeDrainLimit is how long a wait whose ctx has no deadline leaves an ended
// command's pane to a pipe-pane command that has yet to read all output.
// Something that goes on writing can keep such a pipe busy forever. Before a
// deadline the wait stops early enough to read the outcome and the screen: by
// pipeDrainMargin, or by pipeDrainLooks times what the last look took if that
// is longer, as it is on a busy server.
const (
	pipeDrainLimit  = 30 * time.Second
	pipeDrainMargin = 1500 * time.Millisecond
	pipeDrainLooks  = 8
)

// waitForExit returns when tmux signals the pane's death, or when the command's
// outcome is found recorded. The signal is edge-triggered and arrives once, so a
// wait that trusted it alone would hang for as long as ctx allowed if it never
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
	var ended time.Time // when a look first found the outcome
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
		looked := time.Now()
		pane, err := r.pane.Refresh(ctx)
		if err != nil {
			return err
		}
		if err := r.checkProgram(ctx); err != nil {
			return err
		}
		// A reaped command has ended even where the pane does not read dead.
		// tmux reaps it once. If the terminal still holds unread bytes then,
		// tmux 3.7 and later keep the pane open and unsignaled until
		// everything else that holds the terminal has closed it.
		if outcomeRecorded(pane) {
			if ended.IsZero() {
				ended = time.Now()
			}
			// A pipe-pane command that has yet to read all output keeps the
			// pane open too, and loses the rest with the pane. tmux looks at
			// the pane again, and signals, each time it has passed on all it
			// had, which is at once for the pipe Start installs. Up to 3.7c
			// a dead pane still reports the pipe.
			left := pipeDrainLeft(ctx, ended, time.Since(looked))
			dead, _ := pane.Dead()
			if piping, _ := pane.Formats().PanePipe(); dead || !piping || left <= 0 {
				return awaitDeathSignal(ctx, signaled, ended)
			}
			delay = min(nextLivenessDelay(ctx, delay), left)
			continue
		}
		if dead, ok := pane.Dead(); ok && dead {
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
			// grows to seconds for a long command, and charging that to the
			// first settle would spend the whole allowance on the wait that
			// found the pane dead - the reap nudge below included.
			settleDelay = nextSettleDelay(settleDelay)
			settling += settleDelay
			delay = settleDelay
			continue
		}
		delay = nextLivenessDelay(ctx, delay)
	}
}

// pipeDrainLeft returns how much longer a wait leaves the pane of a command to
// a pipe-pane command. It found the outcome at ended, and its last look at the
// pane took look.
func pipeDrainLeft(ctx context.Context, ended time.Time, look time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return time.Until(deadline) - max(pipeDrainMargin, pipeDrainLooks*look)
	}
	return pipeDrainLimit - time.Since(ended)
}

// nextLivenessDelay doubles the time between two looks at a running command up
// to maximumLivenessDelay, and keeps it to half of what ctx has left, so that
// few ends tmux never signals are lost to a deadline. One in about the last
// half second before it still can be.
func nextLivenessDelay(ctx context.Context, current time.Duration) time.Duration {
	next := min(current*2, maximumLivenessDelay)
	if deadline, ok := ctx.Deadline(); ok {
		next = max(initialLivenessDelay, min(next, time.Until(deadline)/2))
	}
	return next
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
// 3.5a pane_dead is that closed descriptor and nothing more. The reverse
// happens too: a pane whose terminal is still open has an outcome and does not
// read as dead. Either field being readable is proof the command has been
// reaped, and a respawn clears both.
func outcomeRecorded(pane Pane) bool {
	if _, ok := pane.DeadStatus(); ok {
		return true
	}
	_, ok := pane.DeadSignal()
	return ok
}

// awaitDeathSignal gives tmux's own signal a short grace period after the
// liveness check finds the command ended. tmux sends that signal once it has
// finished with the pane's terminal, so the last of what the command printed
// reaches the screen between the two. The wait gives up after a delay no
// healthy pane needs, counted from ended, or after half of what ctx has left,
// leaving the other half to read the outcome (which can still miss the
// deadline).
func awaitDeathSignal(ctx context.Context, signaled <-chan error, ended time.Time) error {
	limit := signalHandoverDelay - time.Since(ended)
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)/2)
	}
	timer := time.NewTimer(limit)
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
// observation and removes the pane from StartProgram or the window from Start
// unless Keep was set. A kept window loses any compatibility pipe from Start.
func (r *Running) finish(ctx context.Context) (outcome runOutcome) {
	defer func() {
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
		if r.keep {
			// Nothing else ever stops a compatibility pipe on a kept window,
			// so it runs on every path out of this function, not only the one
			// that reads the outcome cleanly.
			if r.installedPipe {
				stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				_ = r.pane.Pipe(stopCtx, PipePaneRequest{})
			}
			return
		}
		outcome.cleanupErr = removeRunWindow(ctx, r.window)
		outcome.windowRemoved = outcome.cleanupErr == nil
	}()
	finished, err := r.pane.Refresh(ctx)
	if err != nil {
		return runOutcome{err: err}
	}
	if err := r.checkProgram(ctx); err != nil {
		return runOutcome{err: err}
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
	return runOutcome{result: result}
}

func removeRunWindow(ctx context.Context, window Window) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	if err := window.killForCleanup(cleanupCtx); err != nil {
		return fmt.Errorf("remove window %s: %w", window.ID(), err)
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
// exactly what [Running.Wait] returns and, like Wait, removes the window unless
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
// command's exit. [RunResult.Lines] is a screen capture rather than a
// notification stream, so it holds what the screen kept, within the limits
// that field states. Streaming needs a control client, which a
// [Connection]-bound value does not have, so it returns
// [ErrConnectionRequiresProcess] there before waiting and leaves the command
// running; Wait alone does not.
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
// Kill runs through [Server.RunShell] with the pane as its target, so tmux
// resolves the process group id itself, at the moment it runs, on whatever
// host the server is on, rather than trusting a process id this program read
// earlier. Kill reports only whether tmux could dispatch the request, not
// whether a process still existed to receive it. If the pane no longer exists
// while another client is attached, tmux can expand #{pane_pid} for that
// client's active pane until libtmux-go issue 354 is fixed.
//
// A StartProgram owner first consumes its pending generation witness in the
// same daemon command group. Respawn or lost observation returns ErrProgramReplaced.
// tmux expands the process-group ID before dispatching the background signal
// job; kernel PID reuse and descendants that leave the group remain outside
// this guarantee. Once Wait has cached completion, Kill has no effect.
func (r *Running) Kill(ctx context.Context) error {
	if r.lifetime != nil {
		if r.exited.Load() {
			return nil
		}
		_, err := r.lifetime.operation(ctx, true, "run-shell", "-b", "-t", r.pane.ID().String(), "--", `[ -n "#{pane_pid}" ] && kill -s KILL -- -#{pane_pid} 2>/dev/null; true`)
		return err
	}
	if _, err := r.session.server.RunShell(ctx, RunShellRequest{
		TargetPane: r.pane.ID(),
		Background: true,
		// Nothing to kill is not a failure. Background never reports this
		// command's exit to the caller, but tmux still posts a nonzero one as
		// a message once the job finishes, so a pane that has gone must leave
		// this exiting zero rather than surfacing kill's own failure.
		Command: "[ -n \"#{pane_pid}\" ] && kill -s KILL -- -#{pane_pid} 2>/dev/null; true",
	}); err != nil {
		return fmt.Errorf("kill command: %w", err)
	}
	return nil
}

func (r *Running) checkProgram(ctx context.Context) error {
	if r.lifetime == nil {
		return nil
	}
	return r.lifetime.check(ctx)
}

func (r *Running) remove(ctx context.Context) error {
	if r.lifetime == nil {
		return r.window.Kill(ctx)
	}
	if r.lifetime.birthPID != "" {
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
