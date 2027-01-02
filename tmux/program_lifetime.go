package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// A pending pane-created waiter attests that no later respawn occurred.
// Consumption and the protected operation share one daemon command group.
type programWitness struct {
	client   *ControlClient
	pool     *controlLanePool
	finished chan struct{}
	replies  chan ControlCommandResult
	process  int // what a launch started, zero if tmux reported no ID
	err      error
}

type programLifetime struct {
	session Session
	pane    Pane
	gate    chan struct{}
	birth   *placeholder // what the pane holds until the launch

	witnessMu     sync.Mutex
	current       *programWitness
	stopOperation context.CancelFunc
}

// launch runs before the waiter in its command group. A nonempty receipt marks
// the reply to launch that names the process, as [processReceipt] prints it.
func openProgramWitness(ctx context.Context, session Session, pane Pane, launch [][]string, receipt string) (*programWitness, error) {
	server := session.server
	var client *ControlClient
	var pool *controlLanePool
	var err error
	if server.connection != nil {
		pool = server.connection.pool
		client, err = pool.open(ctx)
		if err == nil && !pool.adopt(client) {
			return nil, errors.Join(ErrControlClosed, client.Close())
		}
	} else {
		client, err = server.openControl(ctx, session, controlCommands)
	}
	if err != nil {
		return nil, err
	}
	wait := []string{
		"wait-for", "-E", "-F",
		"#{==:#{pane}," + pane.ID().String() + "}", "pane-created",
	}
	commands := append(slices.Clone(launch), wait)
	witness := &programWitness{
		client: client, pool: pool, finished: make(chan struct{}),
		// The report in launch is a branch that adds one reply of its own.
		replies: make(chan ControlCommandResult, len(commands)+1),
	}
	var lines []string
	var arguments []string
	for _, command := range commands {
		line, encodeErr := encodeControlCommand(command, false)
		if encodeErr != nil {
			return nil, errors.Join(encodeErr, witness.close())
		}
		lines = append(lines, line)
		if len(arguments) != 0 {
			arguments = append(arguments, ";")
		}
		arguments = append(arguments, command...)
	}
	line := strings.Join(lines, " ; ")
	request := &controlRequest{
		ctx: context.WithoutCancel(ctx), command: arguments, line: line,
		response: make(chan controlResponse, 1), replies: witness.replies,
	}
	go func() {
		results, callErr := client.submitControlRequest(request)
		if callErr == nil {
			for _, result := range results {
				if result.Failed {
					callErr = newRedactedCommandError("program", controlCommandResults(arguments, results))
					break
				}
			}
		}
		witness.err = callErr
		close(witness.finished)
	}()
	// tmux runs a launch whether or not ctx ends, and cleanup can only remove
	// the pane of one whose waiter is known to be pending.
	if launch != nil {
		settling, stop := outlive(ctx, startSettleLimit)
		defer stop()
		ctx = settling
	}
	awaited, named := len(commands), receipt == ""
	for {
		select {
		case <-ctx.Done():
			return witness, errors.Join(ctx.Err(), witness.close())
		case <-witness.finished:
			return witness, errors.Join(ErrProgramReplaced, witness.err, witness.close())
		case reply := <-witness.replies:
			awaited--
			if !named {
				witness.process, named = receivedProcess(strings.Split(string(reply.RawStdout), "\n"), receipt)
				if !named && awaited > 0 {
					continue
				}
			}
			pending, probeErr := witness.pending(ctx, server)
			if probeErr != nil {
				return witness, errors.Join(probeErr, witness.close())
			}
			if pending {
				return witness, nil
			}
		}
	}
}

func (w *programWitness) pending(ctx context.Context, server Server) (bool, error) {
	select {
	case <-w.finished:
		return false, errors.Join(ErrProgramReplaced, w.err)
	default:
	}
	result, err := server.literalCmd(ctx, "wait-for", "-E", "-l", "pane-created")
	if _, err := requireRedactedLifecycleSuccess("wait-for", result, err); err != nil {
		return false, err
	}
	return slices.Contains(result.Stdout, w.client.clientName.String()), nil
}

func (w *programWitness) close() error {
	if w.pool != nil {
		return w.pool.retire(w.client)
	}
	return w.client.Close()
}

func (l *programLifetime) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *programLifetime) activeWitness() *programWitness {
	l.witnessMu.Lock()
	defer l.witnessMu.Unlock()
	return l.current
}

func (l *programLifetime) replaceWitness(old, next *programWitness) bool {
	l.witnessMu.Lock()
	defer l.witnessMu.Unlock()
	if l.current != old {
		return false
	}
	l.current = next
	return true
}

// release ends observation of a kept pane without waiting for the command
// gate. An in-flight operation cannot adopt a successor after retirement.
func (l *programLifetime) release() error {
	l.witnessMu.Lock()
	witness, stop := l.current, l.stopOperation
	l.current = nil
	l.witnessMu.Unlock()
	if stop != nil {
		stop()
	}
	if witness == nil {
		return nil
	}
	return witness.close()
}

func (l *programLifetime) changed(ctx context.Context) (<-chan struct{}, error) {
	if err := l.acquire(ctx); err != nil {
		return nil, err
	}
	defer func() { <-l.gate }()
	witness := l.activeWitness()
	if witness == nil {
		return nil, ErrProgramReplaced
	}
	return witness.finished, nil
}

func (l *programLifetime) check(ctx context.Context) error {
	if err := l.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-l.gate }()
	witness := l.activeWitness()
	if witness == nil {
		return ErrProgramReplaced
	}
	pending, err := witness.pending(ctx, l.session.server)
	if err != nil || !pending {
		if err == nil {
			err = ErrProgramReplaced
		}
		if errors.Is(err, ErrProgramReplaced) {
			l.replaceWitness(witness, nil)
			err = errors.Join(err, witness.close())
		}
		return err
	}
	if l.activeWitness() != witness {
		return ErrProgramReplaced
	}
	return nil
}

func (l *programLifetime) operation(ctx context.Context, rollover bool, arguments ...string) (result CommandResult, err error) {
	if err := l.acquire(ctx); err != nil {
		return CommandResult{}, err
	}
	defer func() { <-l.gate }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.witnessMu.Lock()
	old := l.current
	if old != nil {
		l.stopOperation = cancel
	}
	l.witnessMu.Unlock()
	if old == nil {
		return CommandResult{}, ErrProgramReplaced
	}
	defer func() {
		l.witnessMu.Lock()
		l.stopOperation = nil
		l.witnessMu.Unlock()
	}()
	select {
	case <-old.finished:
		l.replaceWitness(old, nil)
		return CommandResult{}, errors.Join(ErrProgramReplaced, old.err, old.close())
	default:
	}
	var next *programWitness
	adopted := false
	if rollover {
		next, err = openProgramWitness(ctx, l.session, l.pane, nil, "")
		if err != nil {
			return CommandResult{}, err
		}
		defer func() {
			if !adopted {
				err = errors.Join(err, next.close())
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	// Dispatch can consume old even when the caller gets no reply. Retire it
	// unless the guarded command confirms the handoff to a pending successor.
	defer func() {
		l.replaceWitness(old, nil)
		err = errors.Join(err, old.close())
	}()
	// if-shell accepts a pane that no longer exists and tests the target
	// client's active pane instead, which may be a sibling in the owned window.
	condition := "#{&&:#{==:#{pane_id}," + l.pane.ID().String() + "},#{==:#{window_id}," + l.pane.windowID.String() + "}}"
	consume := []string{"wait-for", "-E", "-w", old.client.clientName.String(), "pane-created"}
	if next == nil {
		return guardedProgramCommand(ctx, l.pane, condition, consume, arguments)
	}
	receipt := "__libtmux_program_continued_" + rand.Text()
	report := []string{"display-message", "-p", receipt}
	result, err = guardedProgramCommand(ctx, l.pane, condition, consume, report, arguments)
	if err != nil {
		return result, err
	}
	if !slices.Contains(result.Stdout, receipt) {
		return result, ErrProgramReplaced
	}
	pending, err := next.pending(ctx, l.session.server)
	if err != nil || !pending {
		return result, errors.Join(ErrProgramReplaced, err)
	}
	adopted = l.replaceWitness(old, next)
	if !adopted {
		return result, ErrProgramReplaced
	}
	return result, nil
}

func guardedProgramCommand(ctx context.Context, pane Pane, condition string, commands ...[]string) (CommandResult, error) {
	marker := "__libtmux_program_moved_" + rand.Text()
	var lines []string
	subcommand := "program"
	for _, command := range commands {
		if len(command) == 0 {
			continue
		}
		subcommand = command[0]
		line, err := encodeControlCommand(command, false)
		if err != nil {
			return CommandResult{}, err
		}
		lines = append(lines, line)
	}
	// The branch is parsed once as tmux commands; caller values stay quoted
	// even when an operand is itself a semicolon or contains backslashes.
	result, err := pane.server.literalCmd(ctx,
		"if-shell", "-F", "-t", pane.ID().String(), condition, strings.Join(lines, " ; "), marker)
	for _, line := range result.Stderr {
		if line == "unknown command: "+marker || (strings.HasPrefix(line, "waiter ") && strings.HasSuffix(line, " not found")) {
			return result, ErrProgramReplaced
		}
	}
	return requireRedactedLifecycleSuccess(subcommand, result, err)
}

func (l *programLifetime) launch(ctx context.Context, arguments []string) (Pane, int, error) {
	observer := l.session.server.commandObserver()
	var started time.Time
	if observer != nil {
		started = time.Now()
	}
	guard := []string{"if-shell", "-F", "-t", l.pane.ID().String(), l.birth.condition(), "", "__libtmux_program_moved_" + rand.Text()}
	// A hook after the report would run before the waiter is pending, and a
	// respawn in between would go unnoticed.
	report, receipt := processReceipt(l.pane)
	line, err := encodeControlCommand(report, false)
	if err != nil {
		return l.pane, 0, err
	}
	report = []string{"if-shell", "-F", "-t", l.pane.ID().String(), "#{after-list-panes}", "", line}
	witness, err := openProgramWitness(ctx, l.session, l.pane, [][]string{guard, arguments, report}, receipt)
	if observer != nil {
		exitCode := 0
		if err != nil {
			exitCode = -1
			if commandError, ok := errors.AsType[*CommandError](err); ok {
				exitCode = commandError.Result.ExitCode
			}
		}
		observeCommand(observer, arguments, started, CommandTransportConnection, exitCode, err)
	}
	l.witnessMu.Lock()
	l.current = witness
	l.witnessMu.Unlock()
	process := 0
	if witness != nil {
		l.birth = nil
		process = witness.process
	}
	if err != nil {
		return l.pane, process, fmt.Errorf("observe program launch: %w", err)
	}
	// Cleanup targets the returned pane, and tmux reads an empty target as
	// the current pane, so a failed refresh keeps the owned pane's record.
	refreshed, err := l.pane.Refresh(ctx)
	if err != nil {
		return l.pane, process, err
	}
	// With such a hook the ID is read late, when a program that closed its
	// terminal has none left. A respawn by now ends the witness, so an ID that
	// belongs to another process is never signalled.
	if process == 0 {
		process, _ = refreshed.ProcessPID()
	}
	return refreshed, process, nil
}

// startSettleLimit is how long a start whose context ended waits for tmux to
// answer the command that creates its pane or its program. Without the answer
// there is nothing cleanup could safely remove.
const startSettleLimit = 2 * time.Second

// outlive returns a context that ends limit after ctx does, with ctx's error.
func outlive(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	bound, expire := context.WithoutCancel(ctx), func() {}
	deadline, timed := ctx.Deadline()
	if timed {
		bound, expire = context.WithDeadline(bound, deadline.Add(limit))
	}
	settling, cancel := context.WithCancel(bound)
	stop := context.AfterFunc(ctx, func() {
		if timed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return // The later deadline ends settling, and only it says why.
		}
		select {
		case <-time.After(limit):
			cancel()
		case <-settling.Done():
		}
	})
	return settling, func() {
		stop()
		cancel()
		expire()
	}
}

// withContextError adds the error of a context that has ended to err, unless
// err already holds it. A command that outlives ctx can fail by itself.
func withContextError(ctx context.Context, err error) error {
	ended := ctx.Err()
	if ended == nil || errors.Is(err, ended) {
		return err
	}
	return errors.Join(ended, err)
}
