package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/internal/tmuxcmd"
)

func TestTrimScreenKeepsOnlyWhatTheCommandShowed(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
		want  []string
	}{
		{name: "padding only", lines: []string{"one", "two", "", ""}, want: []string{"one", "two"}},
		{
			name:  "command output that resembles a pane notice",
			lines: []string{"Pane is dead (status 1, faked)", ""},
			want:  []string{"Pane is dead (status 1, faked)"},
		},
		{name: "nothing shown", lines: []string{"", "", ""}, want: []string{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := trimScreen(slices.Clone(test.lines))
			if !slices.Equal(got, test.want) {
				t.Errorf("trimScreen(%q) = %q, want %q", test.lines, got, test.want)
			}
		})
	}
}

// TestOutcomeRecordedWaitsForTmuxToReapTheCommand covers the state a pane
// passes through on its way to dead: tmux closes the pane's terminal, which is
// all pane_dead reports through tmux 3.5a, and only reaps the command
// afterwards. A wait that accepted the first of those would report every
// command as having exited zero.
func TestOutcomeRecordedWaitsForTmuxToReapTheCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		formats map[string]string
		want    bool
	}{
		{
			name:    "terminal closed before tmux reaped the command",
			formats: map[string]string{"pane_dead": "1"},
			want:    false,
		},
		{
			name: "outcome fields present but still empty",
			formats: map[string]string{
				"pane_dead": "1", "pane_dead_status": "", "pane_dead_signal": "",
			},
			want: false,
		},
		{
			name:    "nonzero exit status recorded",
			formats: map[string]string{"pane_dead": "1", "pane_dead_status": "7"},
			want:    true,
		},
		{
			name:    "zero exit status recorded",
			formats: map[string]string{"pane_dead": "1", "pane_dead_status": "0"},
			want:    true,
		},
		{
			name:    "signal recorded, as tmux 3.3 and later report it",
			formats: map[string]string{"pane_dead": "1", "pane_dead_signal": "KILL"},
			want:    true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			pane := Pane{formats: formatValues{values: test.formats}}
			if got := outcomeRecorded(pane); got != test.want {
				t.Errorf("outcomeRecorded(%v) = %v, want %v", test.formats, got, test.want)
			}
		})
	}
}

// A deadline is the caller saying how long an answer is worth, so it raises
// the floor on waiting for tmux to reap rather than being overridden by it.
// A machine loaded enough to need more than five seconds is exactly where a
// caller who allowed a minute does not want ErrOutcomeUnrecorded.
func TestSettleLimitTakesTheLongerOfTheFloorAndTheDeadline(t *testing.T) {
	t.Parallel()

	if got := settleLimit(context.Background()); got != outcomeSettleLimit {
		t.Errorf("settleLimit(no deadline) = %v, want %v", got, outcomeSettleLimit)
	}

	short, cancelShort := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancelShort()
	if got := settleLimit(short); got != outcomeSettleLimit {
		t.Errorf("settleLimit(short deadline) = %v, want the floor %v", got, outcomeSettleLimit)
	}

	long, cancelLong := context.WithTimeout(context.Background(), time.Minute)
	defer cancelLong()
	if got := settleLimit(long); got <= outcomeSettleLimit {
		t.Errorf("settleLimit(minute deadline) = %v, want more than %v", got, outcomeSettleLimit)
	}
}

// The limit is read once. Reading it each pass would shrink it by the same
// step the settled total grows by, and the wait would end at half the time
// the caller allowed rather than at the deadline.
func TestSettleLimitIsReadOnceRatherThanEachPass(t *testing.T) {
	t.Parallel()

	deadline := time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()

	once := settleLimit(ctx)
	var settledOnce, settledEachPass time.Duration
	for settledOnce < once {
		settledOnce += outcomeSettleDelay
	}
	// Replay the loop as it would run if the limit moved with the clock.
	for remaining := deadline; settledEachPass < max(outcomeSettleLimit, remaining); {
		settledEachPass += outcomeSettleDelay
		remaining -= outcomeSettleDelay
	}
	if settledEachPass >= settledOnce {
		t.Fatalf("recomputing each pass settled for %v, reading once %v: the "+
			"replay does not reproduce the halving it guards against",
			settledEachPass, settledOnce)
	}
	if settledOnce < deadline-time.Second {
		t.Errorf("settled for %v of a %v deadline, want nearly all of it",
			settledOnce, deadline)
	}
}

// deadPaneRunner answers every listing with one pane tmux calls dead and has
// not recorded an outcome for, and never signals the wait-for channel. It is
// the state waitForExit settles through.
type deadPaneRunner struct {
	version Version
	mu      sync.Mutex
	settles int
}

func (r *deadPaneRunner) Run(
	ctx context.Context,
	request tmuxcmd.Request,
) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "list-panes"):
		r.mu.Lock()
		r.settles++
		r.mu.Unlock()
		fields, err := formatFieldsFor("list-panes", r.version)
		if err != nil {
			return tmuxcmd.Result{}, err
		}
		return tmuxcmd.Result{RawStdout: framedSnapshotRecord(fields, snapshotRowValues(
			r.version, map[string]string{
				"session_id": "$1", "window_id": "@1", "window_index": "0",
				"pane_id": "%1", "pane_index": "0", "pane_dead": "1",
			},
		))}, nil
	case slices.Contains(request.Arguments, "wait-for"):
		<-ctx.Done()
		return tmuxcmd.Result{ExitCode: -1}, ctx.Err()
	}
	return tmuxcmd.Result{}, nil
}

// waitForExit reads its settle limit once. Reading it each pass shrinks it by
// the same step the settled total grows by, so the wait ends at half the time
// the caller allowed - which is what this drives the real loop to catch.
func TestWaitForExitReadsItsSettleLimitOnce(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	runner := &deadPaneRunner{version: version}
	server := serverWithRunner(runner)

	var asked atomic.Int32
	running := &Running{
		session: Session{server: server, sessionID: "$1"},
		pane: Pane{
			server: server, sessionID: "$1", windowID: "@1", paneID: "%1",
		},
		channel: "settle",
		settle: func(context.Context) time.Duration {
			asked.Add(1)
			return 3 * outcomeSettleDelay
		},
	}

	err := running.waitForExit(context.Background())
	if !errors.Is(err, ErrOutcomeUnrecorded) {
		t.Fatalf("waitForExit() error = %v, want ErrOutcomeUnrecorded", err)
	}
	if got := asked.Load(); got != 1 {
		t.Errorf("settle limit read %d times, want once: reading it per pass "+
			"is what halves the caller's deadline", got)
	}
}

// The settle poll backs off. A caller who allowed minutes should not spend
// them listing panes fifty times a second while tmux catches up.
func TestSettlePollBacksOff(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	runner := &deadPaneRunner{version: version}
	server := serverWithRunner(runner)
	running := &Running{
		session: Session{server: server, sessionID: "$1"},
		pane: Pane{
			server: server, sessionID: "$1", windowID: "@1", paneID: "%1",
		},
		channel: "settle",
		settle:  func(context.Context) time.Duration { return 500 * time.Millisecond },
	}

	started := time.Now()
	if err := running.waitForExit(context.Background()); !errors.Is(err, ErrOutcomeUnrecorded) {
		t.Fatalf("waitForExit() error = %v, want ErrOutcomeUnrecorded", err)
	}
	elapsed := time.Since(started)

	runner.mu.Lock()
	settles := runner.settles
	runner.mu.Unlock()
	// Flat 20ms polling over half a second would be twenty-five listings.
	if settles > 10 {
		t.Errorf("settled with %d listings in %v, want a backing-off handful",
			settles, elapsed)
	}
	if settles < 2 {
		t.Errorf("settled with %d listings, want it to keep asking", settles)
	}
}

// aliveThenDeadRunner reports a live pane for a while and a dead, unreaped one
// after, which is what a command that runs before it exits looks like. A pane
// that is already dead on the first look never exercises the liveness backoff.
type aliveThenDeadRunner struct {
	version    Version
	mu         sync.Mutex
	livePolls  int
	reapAsked  bool
	settlePoll int
}

func (r *aliveThenDeadRunner) Run(
	ctx context.Context,
	request tmuxcmd.Request,
) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "list-panes"):
		r.mu.Lock()
		dead := "0"
		if r.livePolls >= 3 {
			dead = "1"
			r.settlePoll++
		} else {
			r.livePolls++
		}
		r.mu.Unlock()
		fields, err := formatFieldsFor("list-panes", r.version)
		if err != nil {
			return tmuxcmd.Result{}, err
		}
		return tmuxcmd.Result{RawStdout: framedSnapshotRecord(fields, snapshotRowValues(
			r.version, map[string]string{
				"session_id": "$1", "window_id": "@1", "window_index": "0",
				"pane_id": "%1", "pane_index": "0", "pane_dead": dead, "pane_tty": "/dev/pts/1",
			},
		))}, nil
	case slices.Contains(request.Arguments, "wait-for"):
		<-ctx.Done()
		return tmuxcmd.Result{ExitCode: -1}, ctx.Err()
	}
	r.mu.Lock()
	r.reapAsked = true
	r.mu.Unlock()
	return tmuxcmd.Result{}, nil
}

// Settling is timed on its own. Charging it the liveness backoff that ran
// before the pane died spends the whole allowance on the poll that found it,
// which both cuts the wait short and skips the reap nudge that exists for a
// tmux which lost the child's signal.
func TestSettlingIsNotChargedTheLivenessBackoff(t *testing.T) {
	t.Parallel()

	version := mustParseVersion(t, "3.7")
	runner := &aliveThenDeadRunner{version: version}
	server := serverWithRunner(runner)
	running := &Running{
		session: Session{server: server, sessionID: "$1"},
		pane: Pane{
			server: server, sessionID: "$1", windowID: "@1", paneID: "%1",
		},
		channel: "settle",
		settle:  func(context.Context) time.Duration { return 2 * time.Second },
	}

	if err := running.waitForExit(context.Background()); !errors.Is(err, ErrOutcomeUnrecorded) {
		t.Fatalf("waitForExit() error = %v, want ErrOutcomeUnrecorded", err)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	// One lump of stale liveness delay would end the settle in a poll or two.
	if runner.settlePoll < 4 {
		t.Errorf("settled over %d polls, want the allowance spent on settling",
			runner.settlePoll)
	}
	if !runner.reapAsked {
		t.Error("the reap nudge never fired, which the settle allowance is for")
	}
}

// emptiedRunner answers for a pane another client emptied, either while its
// command ran or once it had ended.
type emptiedRunner struct {
	version Version
	ended   bool
	removed atomic.Bool
}

func (r *emptiedRunner) Run(ctx context.Context, request tmuxcmd.Request) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "list-panes"):
		fields, err := formatFieldsFor("list-panes", r.version)
		if err != nil {
			return tmuxcmd.Result{}, err
		}
		return tmuxcmd.Result{RawStdout: framedSnapshotRecord(fields, snapshotRowValues(
			r.version, map[string]string{
				"session_id": "$1", "window_id": "@1", "window_index": "0",
				"pane_id": "%1", "pane_index": "0", "pane_dead": "0", "pane_tty": "",
			},
		))}, nil
	case slices.Contains(request.Arguments, "wait-for") && !r.ended:
		<-ctx.Done()
		return tmuxcmd.Result{ExitCode: -1}, ctx.Err()
	case slices.Contains(request.Arguments, "kill-pane"):
		r.removed.Store(true)
	}
	return tmuxcmd.Result{}, nil
}

func TestWaitRefusesAnEmptiedPane(t *testing.T) {
	t.Parallel()

	for _, ended := range []bool{false, true} {
		t.Run(fmt.Sprintf("command ended first %t", ended), func(t *testing.T) {
			t.Parallel()

			runner := &emptiedRunner{version: mustParseVersion(t, "3.8a"), ended: ended}
			server := serverWithRunner(runner)
			running := &Running{
				session: Session{server: server, sessionID: "$1"},
				window:  Window{server: server, sessionID: "$1", windowID: "@1"},
				pane:    Pane{server: server, sessionID: "$1", windowID: "@1", paneID: "%1"},
				channel: "emptied",
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if result, err := running.Wait(ctx); !errors.Is(err, ErrProgramReplaced) {
				t.Errorf("Wait() = (%+v, %v), want ErrProgramReplaced", result, err)
			}
			if runner.removed.Load() {
				t.Error("Wait() removed the window that holds the emptied pane")
			}
		})
	}
}

// The settle poll doubles and then stops doubling. Without the ceiling a wait
// bounded by a long deadline would sleep for minutes between asks and answer
// long after tmux caught up.
func TestSettleDelayDoublesToACeiling(t *testing.T) {
	t.Parallel()

	delay := outcomeSettleDelay / 2
	for range 4 {
		doubled := nextSettleDelay(delay)
		if doubled != delay*2 {
			t.Fatalf("nextSettleDelay(%v) = %v, want it doubled", delay, doubled)
		}
		delay = doubled
	}
	if got := nextSettleDelay(maximumSettleDelay); got != maximumSettleDelay {
		t.Errorf("nextSettleDelay(%v) = %v, want the ceiling held",
			maximumSettleDelay, got)
	}
	if got := nextSettleDelay(maximumSettleDelay * 4); got != maximumSettleDelay {
		t.Errorf("nextSettleDelay(%v) = %v, want the ceiling", maximumSettleDelay*4, got)
	}
}

// finishingRunner answers for a command that has already ended: its signal
// arrives at once, and the first read of its outcome blocks until released,
// which is where a caller's deadline can land.
type finishingRunner struct {
	version Version
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	kills   atomic.Int32
}

func (r *finishingRunner) Run(
	ctx context.Context,
	request tmuxcmd.Request,
) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "list-panes"):
		r.once.Do(func() { close(r.entered) })
		select {
		case <-r.release:
		case <-ctx.Done():
			return tmuxcmd.Result{ExitCode: -1}, ctx.Err()
		}
		fields, err := formatFieldsFor("list-panes", r.version)
		if err != nil {
			return tmuxcmd.Result{}, err
		}
		return tmuxcmd.Result{RawStdout: framedSnapshotRecord(fields, snapshotRowValues(
			r.version, map[string]string{
				"session_id": "$1", "window_id": "@1", "window_index": "0",
				"pane_id": "%1", "pane_index": "0", "pane_dead": "1", "pane_dead_status": "7",
			},
		))}, nil
	case slices.Contains(request.Arguments, "kill-pane"):
		r.kills.Add(1)
	}
	return tmuxcmd.Result{}, nil
}

// unreadableOutcomeRunner fails every list-panes lookup, the way a loaded
// server answering finish's own listing might, and tracks pipe-pane and
// kill-pane calls separately.
type unreadableOutcomeRunner struct {
	version   Version
	pipeStops atomic.Int32
	kills     atomic.Int32
}

func (r *unreadableOutcomeRunner) Run(
	_ context.Context,
	request tmuxcmd.Request,
) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "list-panes"):
		return tmuxcmd.Result{ExitCode: -1}, errors.New("pane listing unreachable")
	case slices.Contains(request.Arguments, "pipe-pane"):
		r.pipeStops.Add(1)
	case slices.Contains(request.Arguments, "kill-pane"):
		r.kills.Add(1)
	}
	return tmuxcmd.Result{}, nil
}

// TestFinishStopsAKeptPipeEvenWhenTheOutcomeIsUnreadable pins that a Keep'd
// Running's Start-installed compatibility pipe is stopped on every path out of
// finish, not only the one that reads the outcome cleanly: Keep never kills
// the window, so nothing else ever stops that pipe, and a pane listing that
// fails while reading the outcome must not leave a "cat" process piping the
// kept pane forever.
func TestFinishStopsAKeptPipeEvenWhenTheOutcomeIsUnreadable(t *testing.T) {
	t.Parallel()

	runner := &unreadableOutcomeRunner{version: mustParseVersion(t, "3.6")}
	server := serverWithRunner(runner)
	running := &Running{
		session:       Session{server: server, sessionID: "$1"},
		window:        Window{server: server, sessionID: "$1", windowID: "@1"},
		pane:          Pane{server: server, sessionID: "$1", windowID: "@1", paneID: "%1"},
		keep:          true,
		installedPipe: true,
	}

	if outcome := running.finish(context.Background()); outcome.err == nil {
		t.Fatal("finish() error = nil, want the pane listing failure")
	}
	if got := runner.pipeStops.Load(); got != 1 {
		t.Errorf("pipe-pane stop calls = %d, want 1", got)
	}
	if got := runner.kills.Load(); got != 0 {
		t.Errorf("kill-pane calls = %d, want 0 for Keep", got)
	}
}

// claimedWhileWaitingRunner answers wait-for by claiming the command's end on
// running itself, exactly as a concurrent Wait's success would, before
// wait-for's own answer is returned - so the claim happens-before the error
// this test needs a Wait call to survive, with no timing race to arrange.
type claimedWhileWaitingRunner struct {
	version       Version
	running       *Running
	releaseFinish chan struct{}
	kills         atomic.Int32
}

func (r *claimedWhileWaitingRunner) Run(
	_ context.Context,
	request tmuxcmd.Request,
) (tmuxcmd.Result, error) {
	switch {
	case slices.Contains(request.Arguments, "-V"):
		return tmuxcmd.Result{Stdout: []string{"tmux " + r.version.String()}}, nil
	case isIdentityProbeRequest(request):
		return tmuxcmd.Result{ExitCode: 1, Stderr: identityProbeStderr(
			snapshotIdentityFields(), snapshotRowValues(r.version, nil),
		)}, nil
	case slices.Contains(request.Arguments, "wait-for"):
		r.running.finishing.Do(func() {
			r.running.exited.Store(true)
			go func() {
				<-r.releaseFinish
				r.running.mu.Lock()
				r.running.completion = runOutcome{result: RunResult{Status: 42}}
				r.running.mu.Unlock()
				close(r.running.finishedSignal())
			}()
		})
		return tmuxcmd.Result{ExitCode: -1}, errors.New("signal lost")
	case slices.Contains(request.Arguments, "kill-pane"):
		r.kills.Add(1)
	}
	return tmuxcmd.Result{}, nil
}

// TestWaitDoesNotBlameAConcurrentClaimsCleanupOnItself pins that a Wait call
// whose own waitForExit fails after another claim already committed to
// reading the outcome waits for that outcome instead of reporting the
// claim's own cleanup as this call's failure. exited is stored before that
// claim's cleanup can make anything look gone, so seeing it true here means
// the claimed outcome is the true answer, however long it takes to read.
func TestWaitDoesNotBlameAConcurrentClaimsCleanupOnItself(t *testing.T) {
	t.Parallel()

	runner := &claimedWhileWaitingRunner{
		version:       mustParseVersion(t, "3.7"),
		releaseFinish: make(chan struct{}),
	}
	server := serverWithRunner(runner)
	running := &Running{
		session: Session{server: server, sessionID: "$1"},
		window:  Window{server: server, sessionID: "$1", windowID: "@1"},
		pane:    Pane{server: server, sessionID: "$1", windowID: "@1", paneID: "%1"},
		channel: "claimed",
	}
	runner.running = running

	type outcome struct {
		result RunResult
		err    error
	}
	waitDone := make(chan outcome, 1)
	go func() {
		result, err := running.Wait(context.Background())
		waitDone <- outcome{result, err}
	}()

	select {
	case got := <-waitDone:
		t.Fatalf("Wait() returned (%+v, %v) before the claimed outcome was "+
			"ready, want it to wait for that outcome instead", got.result, got.err)
	case <-time.After(100 * time.Millisecond):
	}

	close(runner.releaseFinish)

	select {
	case got := <-waitDone:
		if got.err != nil {
			t.Fatalf("Wait() error = %v, want the claimed outcome", got.err)
		}
		if got.result.Status != 42 {
			t.Errorf("Wait() result.Status = %d, want 42", got.result.Status)
		}
	case <-time.After(hangguard.Wait):
		t.Fatal("Wait() did not return after the claimed outcome was released")
	}
	if got := runner.kills.Load(); got != 0 {
		t.Errorf("kill-pane calls = %d, want 0: this call's own failed "+
			"waitForExit must not trigger its own cleanup", got)
	}
}

// Once the command has ended its outcome belongs to every caller, so no one
// caller's deadline may decide it: a Wait whose context ends while the outcome
// is being read reports only its own context, a concurrent Wait answers within
// its own deadline, and the next Wait gets the command's real status.
func TestWaitOutcomeOutlivesTheCallerThatReadIt(t *testing.T) {
	t.Parallel()

	for _, keep := range []bool{true, false} {
		t.Run(fmt.Sprintf("keep=%v", keep), func(t *testing.T) {
			t.Parallel()

			version := mustParseVersion(t, "3.7")
			runner := &finishingRunner{
				version: version,
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}
			server := serverWithRunner(runner)
			running := &Running{
				session: Session{server: server, sessionID: "$1"},
				window:  Window{server: server, sessionID: "$1", windowID: "@1"},
				pane: Pane{
					server: server, sessionID: "$1", windowID: "@1", paneID: "%1",
				},
				channel: "finish",
				keep:    keep,
			}

			first, cancelFirst := context.WithCancel(context.Background())
			firstDone := make(chan error, 1)
			go func() {
				_, err := running.Wait(first)
				firstDone <- err
			}()
			<-runner.entered

			hurried, cancelHurried := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancelHurried()
			hurriedDone := make(chan error, 1)
			go func() {
				_, err := running.Wait(hurried)
				hurriedDone <- err
			}()
			select {
			case err := <-hurriedDone:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("concurrent Wait() error = %v, want its own deadline", err)
				}
			case <-time.After(hangguard.Wait):
				t.Error("concurrent Wait() held past its own deadline by another caller's read")
			}
			cancelFirst()
			if err := <-firstDone; !errors.Is(err, context.Canceled) {
				t.Errorf("first Wait() error = %v, want its own cancellation", err)
			}

			close(runner.release)
			result, err := running.Wait(context.Background())
			if err != nil || result.Status != 7 {
				t.Fatalf("Wait() after release = (%d, %v), want status 7", result.Status, err)
			}
			wantKills := int32(1)
			if keep {
				wantKills = 0
			}
			if got := runner.kills.Load(); got != wantKills {
				t.Errorf("kill-pane sent %d times with Keep %v, want %d", got, keep, wantKills)
			}
		})
	}
}

func TestOwningProgramErrorRetainsRecoveryPane(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	running := &Running{pane: Pane{paneID: PaneID("%42")}, lifetime: &programLifetime{gate: make(chan struct{}, 1)}}
	result, err := waitForRun(ctx, running, nil)
	if err == nil || result.Pane != PaneID("%42") || result.Status != -1 {
		t.Fatalf("owning error = %#v, %v", result, err)
	}
}

func TestProgramRemovalReportsObserverCloseFailure(t *testing.T) {
	closeFailure := errors.New("observer shutdown failed")
	closed := make(chan struct{})
	close(closed)
	client := &ControlClient{clientName: ClientName("client-42"), closeDone: closed, closeErr: closeFailure}
	// Shutdown has finished, preserving the error the owner must report.
	client.closeOnce.Do(func() {})
	server := rawVersionServer(t, &versionRunner{binary: "3.8", daemon: "3.8"})
	pane := Pane{server: server, paneID: PaneID("%42"), windowID: WindowID("@42")}
	lifetime := &programLifetime{
		session: Session{server: server}, pane: pane, gate: make(chan struct{}, 1),
		current: &programWitness{client: client, finished: make(chan struct{})},
	}
	running := &Running{pane: pane, lifetime: lifetime}
	if err := running.remove(t.Context()); !errors.Is(err, closeFailure) || err.Error() != closeFailure.Error() {
		t.Fatalf("program removal hid observer close failure: %v", err)
	}
}

func TestManagedProgramKeepReleasesObservationWithBusyGate(t *testing.T) {
	closeFailure := errors.New("observer shutdown failed")
	closed := make(chan struct{})
	close(closed)
	client := &ControlClient{clientName: ClientName("client-42"), closeDone: closed, closeErr: closeFailure}
	client.closeOnce.Do(func() {})
	runner := &finishingRunner{
		version: mustParseVersion(t, "3.8"),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	server := serverWithRunner(runner)
	pane := Pane{server: server, sessionID: "$1", paneID: "%1", windowID: "@1"}
	lifetime := &programLifetime{
		session: Session{server: server}, pane: pane, gate: make(chan struct{}, 1),
		current: &programWitness{client: client, finished: make(chan struct{})},
	}
	lifetime.gate <- struct{}{}
	running := &Running{pane: pane, keep: true, lifetime: lifetime}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	outcome := running.finish(ctx)
	<-lifetime.gate
	err := withRunCleanupError(outcome.err, outcome.cleanupErr)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, closeFailure) {
		t.Errorf("finish with expired observation and busy gate = %v; want deadline and close error", err)
	}
	if _, err := lifetime.changed(t.Context()); !errors.Is(err, ErrProgramReplaced) {
		t.Errorf("observe after completion = %v, want ErrProgramReplaced", err)
	}
}

//libtmux:real-tmux
func TestManagedProgramReportsUnadoptedWitnessCloseFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	binary, explicit := configuredLiveTestTmux()
	if !explicit {
		binary = "tmux"
	}
	if _, err := exec.LookPath(binary); err != nil {
		if explicit {
			t.Fatal(err)
		}
		t.Skip("tmux is not installed")
	}
	var afterProbe atomic.Pointer[func()]
	server, err := NewServer(ServerOptions{
		Binary: binary, SocketPath: filepath.Join(t.TempDir(), "s"), ConfigFile: os.DevNull,
		CommandObserver: func(trace CommandTrace) {
			if trace.Subcommand == "wait-for" && trace.Err == nil && trace.ExitCode == 0 {
				if hook := afterProbe.Swap(nil); hook != nil {
					(*hook)()
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := server.NewSession(ctx, NewSessionRequest{Name: "witness", Command: "cat"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Kill(cleanup); err != nil && !errors.Is(err, ErrNoServer) {
			t.Error(err)
		}
	})
	capability, err := server.Capability(ctx, "program-lifetime")
	if err != nil {
		t.Fatal(err)
	}
	if !capability.Supported {
		t.Skip("managed programs need tmux 3.8")
	}
	connection, err := session.OpenControl(ctx, ConnectionOptions{Lanes: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := connection.Close(); err != nil {
			t.Error(err)
		}
	})
	running, err := connection.Session().StartProgram(ctx, "cat", nil, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old := running.lifetime.activeWitness().client
	closeFailure := errors.New("successor shutdown failed")
	inputCtx, stopInput := context.WithCancel(ctx)
	defer stopInput()
	hook := func() {
		connection.pool.mu.Lock()
		defer connection.pool.mu.Unlock()
		for client := range connection.pool.exclusive {
			if client != old {
				client.closeErr = closeFailure
			}
		}
		stopInput()
	}
	afterProbe.Store(&hook)
	if err := running.Enter(inputCtx); !errors.Is(err, context.Canceled) || !errors.Is(err, closeFailure) {
		t.Errorf("canceled input = %v, want cancellation and successor close failure", err)
	}
	if err := running.Enter(ctx); err != nil {
		t.Errorf("next input lost the previous witness: %v", err)
	}
}

func TestProgramCaptureCleansPrivateDirectoryOnFailure(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("TMPDIR", directory)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	server := rawVersionServer(t, &versionRunner{binary: "3.8", daemon: "3.8"})
	pane := Pane{server: server, sessionID: "$0", windowID: "@0", paneID: "%0"}
	_, err := captureFinishedScreen(ctx, pane, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("capture after cancellation = %v", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("capture left %d temporary artifacts", len(entries))
	}
}

// closesItsTerminal is a shell command that closes its terminal, ignores the
// hangup that follows, and runs on until its tmux server is gone.
const closesItsTerminal = `exec /bin/sh -c 'trap "" HUP; exec 0<&- 1>&- 2>&-; while kill -0 $PPID; do sleep 1; done'`

// signalsSent runs the signal job tmux expanded, in shell, with an echo in
// place of its kill, and returns what the job would have asked kill for. The
// job finds the programs it runs on path.
func signalsSent(ctx context.Context, t *testing.T, shell, path, job string) string {
	t.Helper()
	command := exec.CommandContext(ctx, shell, "-c", strings.Replace(job, "kill -s", "echo -s", 1))
	command.Env = []string{"PATH=" + path}
	output, err := command.Output()
	if err != nil {
		t.Fatalf("signal job %q: %v", job, err)
	}
	return strings.TrimSpace(string(output))
}

// startBystander starts a process that is no child of a tmux server.
func startBystander(t *testing.T) *exec.Cmd {
	t.Helper()
	bystander := exec.Command("sleep", "300")
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if bystander.ProcessState != nil {
			return
		}
		if err := bystander.Process.Kill(); err != nil {
			t.Error(err)
		}
		if _, err := bystander.Process.Wait(); err != nil {
			t.Error(err)
		}
	})
	return bystander
}

// The states a pane can print for the recorded ID, and who holds that ID by
// then. Only a pane tmux still reads from vouches for it alone.
func TestKillCommandSparesAReusedProcessID(t *testing.T) {
	holder := startBystander(t).Process.Pid
	ended := startBystander(t)
	if err := ended.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := ended.Wait(); ended.ProcessState == nil {
		t.Fatal(err)
	}
	none := ended.Process.Pid
	server, stranger := os.Getpid(), os.Getppid()
	for _, test := range []struct {
		name      string
		recorded  int
		pane      string
		printed   string
		dead      string
		server    int
		signalled bool
	}{
		{"open terminal", holder, "%1", "the ID", "0", server, true},
		{"open terminal of a traced process", holder, "%1", "the ID", "0", stranger, true},
		{"closed terminal before 3.8", holder, "%1", "the ID", "1", server, true},
		{"reused after an exit before 3.8", holder, "%1", "the ID", "1", stranger, false},
		{"free after an exit before 3.8", none, "%1", "the ID", "1", server, true},
		{"closed terminal from 3.8", holder, "%1", "", "0", server, true},
		{"reused after a respawn from 3.8", holder, "%1", "", "0", stranger, false},
		{"free after a respawn from 3.8", none, "%1", "", "0", server, false},
		{"ended from 3.8", holder, "%1", "", "1", server, false},
		{"emptied from 3.8a", holder, "%1", "", "", server, false},
		{"another process in the pane", holder, "%1", "1234567", "0", server, false},
		{"another pane", holder, "%2", "the ID", "0", server, false},
	} {
		for _, source := range []string{"/proc", "ps"} {
			t.Run(test.name+"/"+source, func(t *testing.T) {
				job, path := killCommand("%1", test.recorded), ""
				if source == "ps" {
					path = os.Getenv("PATH")
					if _, err := exec.LookPath("ps"); err != nil {
						t.Skip("ps is not installed")
					}
					job = strings.Replace(job, "/proc/", filepath.Join(t.TempDir(), "proc")+"/", 1)
				} else if _, err := os.Stat("/proc/self/status"); err != nil {
					t.Skip("no Linux /proc here")
				}
				printed, want := test.printed, ""
				if printed == "the ID" {
					printed = strconv.Itoa(test.recorded)
				}
				if test.signalled {
					want = "-s KILL -- -" + strconv.Itoa(test.recorded)
				}
				expanded := strings.NewReplacer(
					"#{pane_id}", test.pane, "#{pane_pid}", printed,
					"#{?pane_tty,#{pane_dead},}", test.dead, "#{pid}", strconv.Itoa(test.server),
				).Replace(job)
				// tmux 3.5 runs the job in the user's default shell.
				for _, shell := range []string{"/bin/sh", "zsh", "fish", "csh"} {
					installed, err := exec.LookPath(shell)
					if err != nil {
						continue
					}
					if got := signalsSent(t.Context(), t, installed, path, expanded); got != want {
						t.Errorf("signal job in %s sent %q, want %q; tmux expanded it to %s", shell, got, want, expanded)
					}
				}
			})
		}
	}
}

// A run-shell job writes down the command tmux expanded for it, which shows
// what the signal job would do for each pane tmux could resolve.
//
//libtmux:real-tmux
func TestKillCommandSignalsOnlyItsOwnPaneAndProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	binary, explicit := configuredLiveTestTmux()
	if !explicit {
		binary = "tmux"
	}
	if _, err := exec.LookPath(binary); err != nil {
		if explicit {
			t.Fatal(err)
		}
		t.Skip("tmux is not installed")
	}
	server, err := NewServer(ServerOptions{
		Binary: binary, SocketPath: filepath.Join(t.TempDir(), "s"), ConfigFile: os.DevNull,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := server.NewSession(ctx, NewSessionRequest{Name: "kill", Command: "cat"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Kill(cleanup); err != nil && !errors.Is(err, ErrNoServer) {
			t.Error(err)
		}
	})
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// From 3.8 tmux hides the process ID of a closed terminal, and can clear
	// the record of an exit without starting another process.
	hidesClosed := version.AtLeast(mustParseVersion(t, "3.8"))
	start := func(command string) *Running {
		t.Helper()
		running, err := session.Start(ctx, command, RunOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if running.process == 0 {
			t.Fatalf("Start(%q) recorded no process ID", command)
		}
		return running
	}
	waitForRow := func(pane Pane, want string) {
		t.Helper()
		for {
			result, err := server.literalCmd(ctx, "display-message", "-p", "-t", pane.ID().String(), "[#{pane_dead}|#{pane_dead_status}|#{pane_pid}]")
			if err != nil {
				t.Fatalf("pane %s never read %s: %v", pane.ID(), want, err)
			}
			if slices.Equal(result.Stdout, []string{want}) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	respawn := func(pane Pane, arguments ...string) {
		t.Helper()
		result, err := server.literalCmd(ctx, append([]string{"respawn-pane", "-t", pane.ID().String()}, arguments...)...)
		if err != nil || len(result.Stderr) != 0 {
			t.Fatalf("respawn-pane %q = (%+v, %v)", arguments, result, err)
		}
	}

	owned, other, respawned := start("exec cat"), start("exec cat"), start("exec cat")
	respawn(respawned.pane, "-k", "exec cat")
	type kill struct {
		name     string
		handle   *Running
		resolved Pane
		want     bool
	}
	tests := []kill{
		{"its own pane", owned, owned.pane, true},
		{"another pane", owned, other.pane, false},
		{"its own pane after a respawn", respawned, respawned.pane, false},
	}
	if !hidesClosed {
		// The pane prints the ID of its ended process. Nothing holds it, so the
		// signal can reach only what is left of the group.
		exited := start("exit 7")
		waitForRow(exited.pane, fmt.Sprintf("[1|7|%d]", exited.process))
		tests = append(tests, kill{"its own pane once the process ended", exited, exited.pane, true})
	} else {
		closed, exited, reclosed, revived := start(closesItsTerminal), start("exit 7"), start("exec cat"), start("exit 7")
		waitForRow(closed.pane, "[0||]")
		waitForRow(exited.pane, "[1|7|]")
		respawn(reclosed.pane, "-k", closesItsTerminal)
		waitForRow(reclosed.pane, "[0||]")
		waitForRow(revived.pane, "[1|7|]")
		respawn(revived.pane, "-E")
		waitForRow(revived.pane, "[0||]")
		// The process lives on, but from tmux 3.8a its pane says it was emptied.
		emptied := start(closesItsTerminal)
		waitForRow(emptied.pane, "[0||]")
		respawn(emptied.pane, "-E")
		terminal, err := server.literalCmd(ctx, "display-message", "-p", "-t", emptied.pane.ID().String(), "#{pane_tty}")
		if err != nil {
			t.Fatal(err)
		}
		held := strings.Join(terminal.Stdout, "") != ""
		// Another process got the ID the start recorded.
		reused := &Running{pane: revived.pane, process: startBystander(t).Process.Pid}
		tests = append(
			tests,
			kill{"its own pane once the process closed its terminal", closed, closed.pane, true},
			kill{"another pane whose process closed its terminal", owned, closed.pane, false},
			kill{"its own pane once the process ended", exited, exited.pane, false},
			kill{"its own pane after a respawn whose process closed its terminal", reclosed, reclosed.pane, false},
			kill{"its own pane after a respawn without a process", revived, revived.pane, false},
			kill{"its own pane once it was emptied", emptied, emptied.pane, held},
			kill{"its own pane when another process got the ID", reused, reused.pane, false},
		)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			want := ""
			if test.want {
				want = fmt.Sprintf("-s KILL -- -%d", test.handle.process)
			}
			expanded := filepath.Join(t.TempDir(), "job")
			quoted := strings.ReplaceAll(killCommand(test.handle.pane.ID(), test.handle.process), "'", `'\''`)
			write := "printf %s '" + quoted + "' > '" + expanded + "'"
			if _, err := server.literalCmd(ctx, "run-shell", "-t", test.resolved.ID().String(), "--", write); err != nil {
				t.Fatal(err)
			}
			job, err := os.ReadFile(expanded)
			if err != nil {
				t.Fatal(err)
			}
			if got := signalsSent(ctx, t, "/bin/sh", os.Getenv("PATH"), string(job)); got != want {
				t.Errorf("signal job for pane %s when tmux resolves pane %s sent %q, want %q; tmux expanded it to %s",
					test.handle.pane.ID(), test.resolved.ID(), got, want, job)
			}
		})
	}
}

func TestOutliveEndsLaterForTheSameReason(t *testing.T) {
	for _, test := range []struct {
		name     string
		deadline time.Duration
		cancel   time.Duration
		want     error
	}{
		{"deadline", time.Minute, 0, context.DeadlineExceeded},
		{"canceled", 0, time.Second, context.Canceled},
		{"canceled before the deadline", time.Minute, time.Second, context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if test.deadline != 0 {
					ctx, cancel = context.WithTimeout(ctx, test.deadline)
					defer cancel()
				}
				if test.cancel != 0 {
					time.AfterFunc(test.cancel, cancel)
				}
				settling, stop := outlive(ctx, startSettleLimit)
				defer stop()
				<-ctx.Done()
				ended := time.Now()
				<-settling.Done()
				if later := time.Since(ended); later != startSettleLimit || !errors.Is(settling.Err(), test.want) {
					t.Errorf("ended %v later with %v, want %v later with %v", later, settling.Err(), startSettleLimit, test.want)
				}
			})
		})
	}
}

func TestKillReportsAnUnknownProcess(t *testing.T) {
	runner := &versionRunner{binary: "3.8", daemon: "3.8"}
	server := rawVersionServer(t, runner)
	pane := Pane{server: server, paneID: "%42", windowID: "@42"}

	command := &Running{session: Session{server: server}, pane: pane}
	if err := command.Kill(t.Context()); !errors.Is(err, errProcessUnknown) {
		t.Errorf("Kill() of a command without a process ID = %v, want %v", err, errProcessUnknown)
	}
	program := &Running{pane: pane, lifetime: &programLifetime{gate: make(chan struct{}, 1)}}
	if err := program.Kill(t.Context()); !errors.Is(err, errProcessUnknown) || errors.Is(err, ErrProgramReplaced) {
		t.Errorf("Kill() of a program without a process ID = %v, want %v only", err, errProcessUnknown)
	}
	if runner.requests != 0 {
		t.Errorf("Kill() without a process ID sent tmux %d commands, want none", runner.requests)
	}
}

func TestPlaceholderReceiptRequiresEndSentinel(t *testing.T) {
	session := Session{sessionID: SessionID("$1")}
	for _, test := range []struct {
		name  string
		lines []string
		want  bool
	}{
		{"whole", []string{"m:@1|%2|4321|0|12|END"}, true},
		{"cut in pane_index", []string{"m:@1|%2|4321|0|1"}, false},
		{"cut before END", []string{"m:@1|%2|4321|0|12|EN"}, false},
		{"missing", []string{"@1|%2|4321|0|12|END"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := placeholderReceipt(session, "m:", test.lines)
			if (err == nil) != test.want {
				t.Errorf("placeholderReceipt(%q) = (%+v, %v), want ok=%v", test.lines, got, err, test.want)
			}
		})
	}
}

func TestReceivedProcessTakesOnlyAWholeReceipt(t *testing.T) {
	for _, test := range []struct {
		name     string
		lines    []string
		process  int
		reported bool
	}{
		{"whole", []string{"from a hook", "id:4321||END"}, 4321, true},
		{"whole with command", []string{"id:4321|\"echo a|b\"|END"}, 4321, true},
		{"cut before END", []string{"id:4321|"}, 0, true},
		{"cut in command", []string{"id:4321|\"echo"}, 0, true},
		{"cut short", []string{"id:43"}, 0, true},
		{"no process", []string{"id:||END"}, 0, true},
		{"every process", []string{"id:1||END"}, 0, true},
		{"missing", []string{"4321||END"}, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if process, reported := receivedProcess(test.lines, "id:"); process != test.process || reported != test.reported {
				t.Errorf("receivedProcess(%q) = (%d, %v), want (%d, %v)", test.lines, process, reported, test.process, test.reported)
			}
		})
	}
	if cmd, ok := receivedLaunchCommand([]string{`id:4321|"echo a|b"|END`}, "id:"); !ok || cmd != `"echo a|b"` {
		t.Errorf("receivedLaunchCommand whole = (%q, %v), want (%q, true)", cmd, ok, `"echo a|b"`)
	}
	if cmd, ok := receivedLaunchCommand([]string{`id:4321|"echo a|b"`}, "id:"); ok {
		t.Errorf("receivedLaunchCommand cut = (%q, %v), want (_, false)", cmd, ok)
	}
}

func TestResolveShellExecutableFallsBackToPath(t *testing.T) {
	binDir := t.TempDir()
	customShell := filepath.Join(binDir, "sh")
	if err := os.WriteFile(customShell, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	missingBinSh := func(string) (os.FileInfo, error) {
		return nil, os.ErrNotExist
	}
	got := tmuxcmd.ResolveShell([]string{"PATH=" + binDir}, missingBinSh)
	if got != customShell {
		t.Fatalf("resolveShellExecutable() = %q, want %q", got, customShell)
	}

	// Default NewServer(ServerOptions{}) keeps ProcessEnvironment() nil while
	// capturing PATH in its snapshotted processEnvironment; StartProgram relies
	// on that snapshot rather than configuredProcessEnvironment.
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	server, err := NewServer(ServerOptions{Binary: customShell})
	if err != nil {
		t.Fatal(err)
	}
	if server.ProcessEnvironment() != nil {
		t.Fatalf("default ProcessEnvironment() = %v, want nil", server.ProcessEnvironment())
	}
	if inherited := tmuxcmd.ResolveShell(server.effectiveProcessEnvironment(), missingBinSh); inherited != customShell {
		t.Fatalf("inherited server ResolveShell() = %q, want %q", inherited, customShell)
	}

	operands, err := programArguments("echo", nil, got)
	if err != nil {
		t.Fatalf("programArguments() error = %v", err)
	}
	if len(operands) < 1 || operands[0] != customShell {
		t.Fatalf("programArguments()[0] = %v, want %q", operands, customShell)
	}

	if _, err := (Session{}).StartProgram(t.Context(), "echo", nil, RunOptions{}); !errors.Is(err, ErrInvalidServer) {
		t.Fatalf("zero Session.StartProgram() error = %v, want ErrInvalidServer", err)
	}
}
