package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func (s Session) startManagedProgram(ctx context.Context, operands []string, options RunOptions) (running *Running, err error) {
	if err := validateTypedTarget("new-window", "Target", "session", s.ID().String()); err != nil {
		return nil, err
	}
	respawn := RespawnRequest{Kill: true, Environment: options.Environment}
	if options.StartDirectory != "" {
		respawn.StartDirectory = &options.StartDirectory
	}
	respawnOptions, err := respawnRequestArguments("respawn-pane", respawn)
	if err != nil {
		return nil, err
	}
	own, startErr := s.newPlaceholder(ctx, options.WindowName, startSettleLimit, func(pane Pane) []string {
		return []string{"kill-pane", "-t", pane.ID().String()}
	})
	pane := own.pane
	if pane.ID() == "" {
		return nil, startErr
	}
	window := Window{server: s.server, sessionID: s.ID(), windowID: pane.windowID, windowIndex: pane.windowIndex}
	lifetime := &programLifetime{session: s, pane: pane, gate: make(chan struct{}, 1), birth: &own}
	channel := "libtmux-go-run-" + rand.Text()
	running = &Running{session: s, window: window, pane: pane, channel: channel, keep: options.Keep, lifetime: lifetime}
	if startErr != nil {
		lifetime.birth = nil // newPlaceholder removed it
		return running, startErr
	}
	defer func() {
		if err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			err = errors.Join(err, running.remove(cleanupCtx))
		}
	}()
	target, err := exactPaneTarget(pane)
	if err != nil {
		return running, err
	}
	for _, command := range [][]string{
		{"set-option", "-t", target, "-p", "--", "remain-on-exit-format", ""},
		{"set-hook", "-t", target, "-p", "--", "pane-died", "wait-for -S " + channel},
	} {
		if _, err = guardedProgramCommand(ctx, pane, own.condition(), command); err != nil {
			return running, err
		}
	}
	arguments := append([]string{"respawn-pane", "-t", target}, respawnOptions...)
	arguments = append(arguments, "--")
	arguments = append(arguments, operands...)
	running.pane, running.process, err = lifetime.launch(ctx, arguments)
	if err != nil {
		return running, fmt.Errorf("start command: %w", withContextError(ctx, err))
	}
	return running, nil
}

// placeholder is the pane a start makes and then gives its command. The
// placeholder's own command names the start, and no other pane's does.
type placeholder struct {
	pane             Pane
	process, command string
}

// condition is a format that is true in the placeholder alone. A user's hook
// can print another pane's IDs in the form new-window prints them, so the IDs
// by themselves are no proof.
func (p placeholder) condition() string {
	return "#{&&:#{&&:#{==:#{pane_id}," + p.pane.ID().String() + "},#{==:#{window_id}," + p.pane.windowID.String() + "}}," +
		"#{&&:#{==:#{pane_pid}," + p.process + "},#{==:#{pane_start_command},\"" + p.command + "\"}}}"
}

// run runs command in the same command group as the check that the pane is the
// placeholder, and returns [ErrProgramReplaced] if it is not.
func (p placeholder) run(ctx context.Context, command []string) error {
	_, err := guardedProgramCommand(ctx, p.pane, p.condition(), command)
	return err
}

// newPlaceholder makes a window for a start and sets its pane to stay when the
// process in it ends. If it fails it runs remove, and returns with the error
// the placeholder it removed, or the zero value if it removed none. It waits up
// to settle after ctx ends for tmux to say which pane it made.
func (s Session) newPlaceholder(ctx context.Context, name string, settle time.Duration, remove func(Pane) []string) (placeholder, error) {
	command := "cat - libtmux-go-start-" + rand.Text()
	request := NewWindowRequest{Command: command}
	if name != "" {
		request.Name = &name
	}
	create, err := newWindowArguments(s.ID().String(), request)
	if err != nil {
		return placeholder{}, err
	}
	marker := "libtmux-program-birth-" + rand.Text() + ":"
	for index, argument := range create {
		if argument == "-F#{window_id}" {
			create[index] = "-F" + marker + "#{window_id}|#{pane_id}|#{pane_pid}|#{window_index}|#{pane_index}|END"
		}
	}
	creating, settled := ctx, func() {}
	if settle > 0 {
		creating, settled = outlive(ctx, settle)
	}
	result, err := s.server.literalCmd(creating, create...)
	settled()
	_, err = requireRedactedLifecycleSuccess("new-window", result, err)
	refused := err != nil
	err = withContextError(ctx, err)
	made, receiptErr := placeholderReceipt(s, marker, result.Stdout)
	failed := func(err error) error { return fmt.Errorf("start window: %w", err) }
	if receiptErr != nil {
		if err == nil {
			err = receiptErr
		}
		return placeholder{}, failed(err)
	}
	made.command = command
	if err == nil {
		err = made.run(ctx, []string{"set-option", "-t", made.pane.ID().String(), "-p", "--", "remain-on-exit", RemainOnExitOn.String()})
		if err == nil {
			return made, nil
		}
		if errors.Is(err, ErrProgramReplaced) {
			return placeholder{}, failed(err)
		}
	}
	// Keep the 2s cleanup bound only for StartProgram (settle > 0, tmux 3.8+).
	// Start/Run may run on tmux 3.5 to 3.7c, where stopping a kill-pane client
	// during a printing after-kill-pane hook ends the tmux server.
	cleanupCtx := context.WithoutCancel(ctx)
	cancelCleanup := func() {}
	if settle > 0 {
		cleanupCtx, cancelCleanup = context.WithTimeout(cleanupCtx, 2*time.Second)
	}
	defer cancelCleanup()
	switch removeErr := made.run(cleanupCtx, remove(made.pane)); {
	case removeErr == nil:
		return made, failed(err)
	case errors.Is(removeErr, ErrProgramReplaced):
		return placeholder{}, failed(err) // not the placeholder, or gone
	case refused: // the line can name another pane, so the error does not
		return placeholder{}, failed(errors.Join(err, fmt.Errorf("remove the window: %w", removeErr)))
	default:
		return placeholder{}, failed(errors.Join(err, fmt.Errorf("remove window %s: %w", made.pane.windowID, removeErr)))
	}
}

// placeholderReceipt reads the line new-window printed for the window it made.
// That line comes before any hook can print one, so a later one is not looked
// at. The first can still be a hook's, if tmux made no window or the line was
// lost, and only [placeholder.run] can tell.
func placeholderReceipt(session Session, marker string, lines []string) (placeholder, error) {
	var receipt []string
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line, marker); ok {
			trimmed, whole := strings.CutSuffix(value, "|END")
			if !whole {
				return placeholder{}, ErrInvalidCommandOutput
			}
			receipt = strings.Split(trimmed, "|")
			break
		}
	}
	if len(receipt) != 5 {
		return placeholder{}, ErrInvalidCommandOutput
	}
	if validateStableTarget("window", receipt[0]) != nil || validateStableTarget("pane", receipt[1]) != nil {
		return placeholder{}, ErrInvalidCommandOutput
	}
	pid, err := strconv.Atoi(receipt[2])
	if err != nil || pid <= 0 || strconv.Itoa(pid) != receipt[2] {
		return placeholder{}, ErrInvalidCommandOutput
	}
	windowIndex, windowErr := strconv.Atoi(receipt[3])
	paneIndex, paneErr := strconv.Atoi(receipt[4])
	if windowErr != nil || paneErr != nil || windowIndex < 0 || paneIndex < 0 {
		return placeholder{}, ErrInvalidCommandOutput
	}
	return placeholder{process: receipt[2], pane: Pane{
		server: session.server, sessionID: session.ID(), windowID: WindowID(receipt[0]), paneID: PaneID(receipt[1]),
		windowIndex: windowIndex, paneIndex: paneIndex,
	}}, nil
}

func (l *programLifetime) removePlaceholder(ctx context.Context) error {
	if err := l.acquire(ctx); err != nil {
		return err
	}
	defer func() { <-l.gate }()
	if l.birth == nil {
		return nil
	}
	err := l.birth.run(ctx, []string{"kill-pane", "-t", l.pane.ID().String()})
	if err == nil {
		l.birth = nil
	}
	return err
}
