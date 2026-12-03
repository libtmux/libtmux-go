package mcp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// waitForTextInput waits for a pane to write something.
type waitForTextInput struct {
	// PaneID is the tmux pane id, such as %1. Empty watches the active pane.
	PaneID string `json:"paneId,omitempty" jsonschema:"the tmux pane id to watch; empty watches the active pane"`
	// SessionName picks the session when PaneID is empty.
	SessionName string `json:"sessionName,omitempty" jsonschema:"which session's active pane to watch when paneId is empty"`
	// Patterns are what to wait for; the first one to appear ends the wait.
	// An empty list waits for the pane to write anything at all.
	Patterns []string `json:"patterns,omitempty" jsonschema:"any one of these ends the wait; empty waits for any output"`
	// Stop are the markers of failure. One of these ends the wait too, and
	// says so, which is how a run that failed in a second is not waited out to
	// the deadline.
	Stop []string `json:"stop,omitempty" jsonschema:"markers of failure that end the wait early, such as \"error:\""`
	// Regex reads Patterns and Stop as regular expressions. They are matched
	// across the retained output tail with ^ and $ anchoring at line ends.
	Regex bool `json:"regex,omitempty" jsonschema:"read the patterns as regular expressions"`
	// MatchCase requires the capitalisation to match too.
	MatchCase bool `json:"matchCase,omitempty" jsonschema:"require the capitalisation to match"`
	// SinceEntry ignores the exact screen baseline captured after the watcher
	// attaches, so only later output can match. Use it when the pattern is
	// something the pane may have said before and the question is whether it
	// says it again.
	SinceEntry bool `json:"sinceEntry,omitempty" jsonschema:"ignore what the pane already shows and match only new output"`
	// Cursor resumes from a cursor a previous capture_since or wait_for_text
	// returned, checking what the pane wrote between that point and now
	// before watching further, instead of checking the attached screen
	// baseline. Empty checks the baseline as usual.
	Cursor string `json:"cursor,omitempty" jsonschema:"a cursor an earlier capture_since or wait_for_text returned; checks output since that point instead of the attached baseline"`
	// IdleSeconds ends the wait when the pane has written nothing for that
	// long. It is the ending for a program whose output cannot be predicted:
	// a caller that does not know what "done" prints still knows that done
	// means quiet. Zero waits for a pattern or the deadline instead.
	IdleSeconds int `json:"idleSeconds,omitempty" jsonschema:"end the wait once the pane has written nothing for this many seconds"`
	// TimeoutSeconds bounds the wait. Zero uses a default.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty" jsonschema:"how long to wait before giving up"`
	// MaxLines caps the returned output, keeping the last lines.
	MaxLines int `json:"maxLines,omitempty" jsonschema:"how many lines of output to return at most, keeping the last ones"`
	// MaxBytes caps the returned output's size, keeping the last lines.
	MaxBytes int `json:"maxBytes,omitempty" jsonschema:"how many bytes of output to return at most, keeping the last lines"`
}

// Wait outcomes, which say why the wait ended rather than only whether it
// succeeded. A client branching on a boolean cannot tell a failure marker from
// a deadline, and those call for opposite next steps.
const (
	// outcomeMatched means one of Patterns appeared.
	outcomeMatched = "matched"
	// outcomeAlreadyOnScreen means a pattern was already on the pane when the
	// wait attached, so it is not evidence of anything the wait saw happen.
	// The usual way to reach it is waiting for a marker contained in a command
	// just sent: a shell echoes the line before running it.
	outcomeAlreadyOnScreen = "alreadyOnScreen"
	// outcomeStopped means one of Stop appeared, so the thing being waited for
	// is not going to happen.
	outcomeStopped = "stopped"
	// outcomeOutput means the pane wrote something, which is what an empty
	// Patterns waits for.
	outcomeOutput = "output"
	// outcomeIdle means the pane went quiet for idleSeconds. Lines reports
	// what it wrote before it did, and an empty Lines with this outcome means
	// the pane never wrote at all, which is what a command that was never
	// started looks like.
	outcomeIdle = "idle"
	// outcomeTimeout means the deadline arrived first.
	outcomeTimeout = "timeout"
	// outcomePaneDied means the pane stopped existing before anything ended the
	// wait: it was killed or its window or session went, or the server
	// stopped. The thing waited for is not going to happen on this pane. Lines
	// holds the output it wrote first.
	outcomePaneDied = "paneDied"
	// outcomeStreamLost means the wait could no longer see the pane's output
	// although the pane is still alive. Lines holds what was read, and output
	// written after the last of it may be missing: read the pane again, from a
	// cursor, instead of treating the pane as finished.
	outcomeStreamLost = "streamLost"
)

// waitForTextOutput reports how the wait ended.
type waitForTextOutput struct {
	// PaneID is the pane that was watched.
	PaneID string `json:"paneId"`
	// Outcome is why the wait ended: matched, alreadyOnScreen, stopped,
	// output, idle, timeout, paneDied, or streamLost.
	Outcome string `json:"outcome"`
	// Found reports whether one of Patterns appeared, which is the common
	// question and would otherwise mean comparing Outcome against two values.
	Found bool `json:"found"`
	// Matched is the pattern that ended the wait, whether it came from
	// Patterns or from Stop.
	Matched string `json:"matched,omitempty"`
	// MatchedAtEntry reports that a match was already on the attached screen
	// baseline rather than written after it. A client that cares whether
	// something just happened, as opposed to having happened, checks this.
	MatchedAtEntry bool `json:"matchedAtEntry"`
	// PendingInputOnly reports that every entry-baseline occurrence sits on
	// this pane's own unsubmitted input line - text this server typed but
	// has not pressed Enter on - rather than output the pane produced. It is
	// only meaningful alongside MatchedAtEntry, and is the discriminator
	// between "I am about to type this" and "this already ran": the same
	// outcomeAlreadyOnScreen reply before and after Enter differs only here.
	PendingInputOnly bool `json:"pendingInputOnly"`
	// EntryNote says what happened when a wait ran its whole deadline with the
	// text it was waiting for already on the pane. That pairing is the one
	// shape here that reads as a hang, and a client cannot be expected to
	// reason it out from two other fields: sinceEntry ignored what was already
	// there, and the same call without it would have returned at once.
	EntryNote string `json:"entryNote,omitempty"`
	// EndNote says what paneDied and streamLost mean for the next step, since
	// they are the two endings a client is most likely to treat alike.
	EndNote string `json:"endNote,omitempty"`
	// Lines are what the pane wrote while waiting, or what it already showed
	// when the match was there on entry.
	Lines []string `json:"lines,omitempty"`
	// ElapsedSeconds is how long the wait took.
	ElapsedSeconds float64 `json:"elapsedSeconds"`
	// EffectiveTimeoutSeconds is the wait this call actually ran, which is
	// what timeoutSeconds asked for unless the server's ceiling was lower.
	EffectiveTimeoutSeconds int `json:"effectiveTimeoutSeconds"`
	// TimeoutClamped reports that the ceiling shortened the wait, so a caller
	// that asked for longer learns the policy from a reply rather than from a
	// failed call.
	TimeoutClamped bool `json:"timeoutClamped,omitempty"`
	// truncation reports what the bounds dropped from Lines.
	truncation
}

// waitForText follows pane output from tmux 3.7 control and polls below it.
// Both paths end the same way when the pane goes: paneDied, with the output it
// wrote first, for a pane that was killed, whose window or session went, or
// whose server stopped, or whose program exited under remain-on-exit, and
// streamLost for a pane that is still alive but can no longer be followed.
// Tmux's answer decides which: a hook-free query, asked when a read fails and
// once a second for the whole wait, because a pane that stays in its window
// after its program exits raises no error to react to.
// Text already on the screen answers outcomeAlreadyOnScreen rather than a
// match, unless SinceEntry skips the entry read; an authored command should use
// run_shell_command, which reports its exit status.
func (t *tools) waitForText(
	ctx context.Context,
	request *mcp.CallToolRequest,
	input waitForTextInput,
) (*mcp.CallToolResult, waitForTextOutput, error) {
	if input.TimeoutSeconds < 0 || input.IdleSeconds < 0 {
		return nil, waitForTextOutput{}, errors.New(
			"timeoutSeconds and idleSeconds must not be negative",
		)
	}
	limits, err := resolveBounds(input.MaxLines, input.MaxBytes)
	if err != nil {
		return nil, waitForTextOutput{}, err
	}
	if err := validatePatternInputs(input.Patterns, input.Stop); err != nil {
		return nil, waitForTextOutput{}, err
	}
	patterns, err := compileNamedMatchers(input.Patterns, input.Regex, input.MatchCase)
	if err != nil {
		return nil, waitForTextOutput{}, err
	}
	stops, err := compileNamedMatchers(input.Stop, input.Regex, input.MatchCase)
	if err != nil {
		return nil, waitForTextOutput{}, err
	}
	var cursor *captureCursor
	if strings.TrimSpace(input.Cursor) != "" {
		decoded, err := decodeCursor(input.Cursor)
		if err != nil {
			return nil, waitForTextOutput{}, err
		}
		cursor = &decoded
	}

	timeout, clamped := t.resolveWaitTimeout(input.TimeoutSeconds)
	started := time.Now()
	waitCtx, waitCancel := context.WithTimeout(ctx, timeout)
	defer waitCancel()
	output := waitForTextOutput{
		Outcome:                 outcomeTimeout,
		EffectiveTimeoutSeconds: int(timeout.Seconds()),
		TimeoutClamped:          clamped,
	}
	finishTimeout := func(err error) (*mcp.CallToolResult, waitForTextOutput, error) {
		if isOwnWaitDeadline(ctx, waitCtx, err) {
			return finishWait(
				&output, outcomeTimeout, "", false, false, nil, limits, truncation{}, started,
			)
		}
		return nil, output, err
	}
	// finishEnded answers an error from reading the pane: the wait's own
	// deadline is a timeout, a pane that no longer exists is paneDied, and
	// anything else stays the error it was.
	var processPane tmux.Pane
	finishEnded := func(err error) (*mcp.CallToolResult, waitForTextOutput, error) {
		if isOwnWaitDeadline(ctx, waitCtx, err) {
			return finishTimeout(err)
		}
		if ended, probeErr := probePane(waitCtx, processPane); probeErr == nil && ended == paneEnded {
			return finishWait(
				&output, outcomePaneDied, "", false, false, nil, limits, truncation{}, started,
			)
		}
		return finishTimeout(err)
	}
	reporter := newProgressReporter(waitCtx, request, timeout, "watching the pane")
	defer reporter.stop()

	process, err := t.runtime.process(waitCtx)
	if err != nil {
		return finishTimeout(err)
	}
	pane, err := t.resolvePane(waitCtx, input.PaneID, input.SessionName)
	if err != nil {
		return finishTimeout(err)
	}
	if cursor != nil && pane.ID().String() != cursor.PaneID {
		// Resuming on another pane's cursor would report that pane's
		// history as this one's, which is worse than refusing.
		return nil, waitForTextOutput{}, fmt.Errorf(
			"the cursor belongs to pane %s, not %s", cursor.PaneID, pane.ID())
	}
	output.PaneID = pane.ID().String()
	processPane, err = process.Pane(waitCtx, pane.ID())
	if err != nil {
		return finishTimeout(err)
	}

	// Below tmux 3.7 no control observation exists, so the wait polls with
	// capture-pane. That is chosen before any control client is attempted.
	var observation paneTextSource
	var entry []string
	polling, err := controlObservationUnavailable(waitCtx, processPane)
	if err != nil {
		return finishTimeout(err)
	}
	if polling {
		polled, err := openPollingObservation(waitCtx, processPane)
		if err != nil {
			return finishEnded(err)
		}
		observation, entry = polled, polled.Baseline()
	} else {
		controlled, err := t.runtime.openObservation(waitCtx, processPane)
		if err != nil {
			return finishEnded(err)
		}
		defer t.runtime.releaseObservation(controlled)
		observation, entry = controlled, controlled.Baseline()
	}
	// The server knows every key it sent this pane; a match confined to that
	// unsubmitted line is not a match, however new the bytes look. Every read
	// of it is fresh. It has to be for the cursor branch below, which reads
	// what the pane wrote up to that moment rather than the baseline captured
	// when the watch attached: text typed between the two is in what it reads
	// and would not be in a snapshot taken here. The live watch reads it again
	// on every attempt, because a wait that attaches before anything is typed
	// must still catch a submit, or more typing, that happens while it runs.
	paneID := pane.ID()
	pendingNow := func() string { return t.pending.snapshot(paneID) }

	// Read entry text even when ignored so a timeout can report that the match
	// was already present rather than implying the pattern failed.
	presentAtEntry := false
	pendingOnlyAtEntry := false
	switch {
	case cursor != nil && (len(patterns) > 0 || len(stops) > 0):
		since, err := t.readSince(waitCtx, processPane, cursor)
		if err != nil {
			return finishTimeout(err)
		}
		shown := strings.Join(since.lines, "\n")
		if stopName, isReal, _ := pendingAwareMatch(stops, shown, pendingNow()); isReal {
			return finishWait(
				&output, outcomeStopped, stopName, false, false, since.lines,
				limits, truncation{}, started,
			)
		}
		if patternName, isReal, _ := pendingAwareMatch(patterns, shown, pendingNow()); isReal {
			// Genuinely written since the cursor - a match, not a baseline
			// the wait merely happened to attach after.
			return finishWait(
				&output, outcomeMatched, patternName, false, false, since.lines,
				limits, truncation{}, started,
			)
		}
	case len(patterns) > 0 || len(stops) > 0:
		shown := strings.Join(entry, "\n")
		stopName, stopReal, stopPending := pendingAwareMatch(stops, shown, pendingNow())
		patternName, patternReal, patternPending := pendingAwareMatch(patterns, shown, pendingNow())
		presentAtEntry = stopReal || stopPending || patternReal || patternPending
		pendingOnlyAtEntry = presentAtEntry && !stopReal && !patternReal
		if !input.SinceEntry {
			if stopReal || stopPending {
				return finishWait(
					&output, outcomeStopped, stopName, true, pendingOnlyAtEntry,
					entry, limits, truncation{}, started,
				)
			}
			if patternReal || patternPending {
				// Not outcomeMatched: a caller reading the outcome alone would
				// otherwise take the echo of a command it just sent for the
				// command's own output. sinceEntry skips this read entirely.
				return finishWait(
					&output, outcomeAlreadyOnScreen, patternName, true, pendingOnlyAtEntry,
					entry, limits, truncation{}, started,
				)
			}
		}
	}
	idle := time.Duration(input.IdleSeconds) * time.Second
	// A pane whose program exited stays readable under remain-on-exit, so no
	// read fails and nothing else ends the wait. Asking tmux now and then is
	// the only signal there is.
	watchCtx, watchStop := context.WithCancelCause(waitCtx)
	defer watchStop(nil)
	go watchForExitedPane(watchCtx, processPane, watchStop)
	watched := watchPane(watchCtx, observation, patterns, stops, pendingNow, idle, t.runtime.deps.observeWaitOutput)
	if watched.err != nil && errors.Is(context.Cause(watchCtx), errPaneExited) && waitCtx.Err() == nil {
		watched.err, watched.outcome = nil, outcomePaneDied
	}
	if watched.err != nil {
		switch {
		case isOwnWaitDeadline(ctx, waitCtx, watched.err):
			watched.outcome = outcomeTimeout
		default:
			ended, ok := t.classifyEnd(waitCtx, processPane, polling, watched.err)
			if !ok {
				return nil, output, watched.err
			}
			watched.outcome = ended
		}
	}
	if watched.outcome == outcomeTimeout {
		logToClient(ctx, request, "warning", map[string]any{
			"event":    "wait_for_text timed out",
			"pane":     pane.ID().String(),
			"patterns": input.Patterns,
			"written":  len(watched.written),
			"seconds":  int(timeout.Seconds()),
		})
	}
	return finishWait(
		&output,
		watched.outcome,
		watched.matched,
		presentAtEntry,
		pendingOnlyAtEntry,
		splitWritten(watched.written),
		limits,
		watched.truncation,
		started,
	)
}

// classifyEnd decides what a failed read of the pane means. It asks tmux, once,
// whether the pane is alive. A pane that is gone died, on either path. A live
// pane is a lost stream only on the control path, where the failure is the
// observation's; a polling read that failed on a live pane is an error of its
// own, and not a verdict on the pane.
func (t *tools) classifyEnd(
	ctx context.Context,
	pane tmux.Pane,
	polling bool,
	err error,
) (string, bool) {
	liveness, probeErr := probePane(ctx, pane)
	if probeErr != nil {
		return "", false
	}
	switch {
	case liveness == paneEnded:
		return outcomePaneDied, true
	case !polling && errors.Is(err, tmux.ErrPaneObservationLost):
		return outcomeStreamLost, true
	}
	return "", false
}

type paneWatchResult struct {
	written string
	outcome string
	matched string
	truncation
	err error
}

// watchPane reads a pane's output until something matches or the wait ends.
//
// A nonzero idle ends the wait once the pane has been quiet for that long. The
// window is measured from this pane's output alone: tmux reports structural
// changes on the same connection, and a window opening elsewhere is not this
// pane saying something, so it must not count as the pane still working.
func watchPane(
	ctx context.Context,
	source paneTextSource,
	patterns, stops []namedMatcher,
	pendingNow func() string,
	idle time.Duration,
	observeOutput func(string),
) paneWatchResult {
	var result paneWatchResult
	waitCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var quiet *time.Timer
	if idle > 0 {
		quiet = time.AfterFunc(idle, func() { stop(errPaneQuiet) })
		defer quiet.Stop()
	}
	// stickyPending remembers the last nonempty pending text this watch saw,
	// even once a submit clears it: the bytes it named can still be sitting,
	// freshly written, exactly where they were typed, and masking has to
	// outlive the clear or the same race reopens right after Enter. One watch
	// call only ever tracks one pane's one line this way, so remembering it
	// for the rest of this call is enough.
	var stickyPending string
	text, err := source.WaitFor(waitCtx, func(seen string) bool {
		if observeOutput != nil {
			observeOutput(seen)
		}
		if quiet != nil {
			quiet.Reset(idle)
		}
		// Read fresh on every attempt, not once up front: a wait that
		// attaches before anything is typed must still catch a submit, or
		// more typing, that happens while it is already running.
		if pendingNow != nil {
			if fresh := pendingNow(); fresh != "" {
				stickyPending = fresh
			}
		}
		// A match confined to pending - text this server itself typed but
		// never submitted, or submitted so recently its echo may still be
		// the only thing on the stream - is never reported here, however new
		// the bytes look. It keeps waiting instead: either the line is
		// submitted and its real output arrives, or genuinely different
		// output appears elsewhere.
		if name, isReal, _ := pendingAwareMatch(stops, seen, stickyPending); isReal {
			result.outcome, result.matched = outcomeStopped, name
			return true
		}
		if name, isReal, _ := pendingAwareMatch(patterns, seen, stickyPending); isReal {
			result.outcome, result.matched = outcomeMatched, name
			return true
		}
		if len(patterns) == 0 && len(stops) == 0 && idle == 0 {
			result.outcome = outcomeOutput
			return true
		}
		return false
	})
	result.written = text.Text
	result.truncation = truncation{
		Truncated:      text.DroppedBytes > 0,
		TruncatedLines: text.DroppedLines,
		TruncatedBytes: text.DroppedBytes,
	}
	if err != nil {
		// The idle window closing is an answer; the whole wait running out
		// is not. Only the outer context being live tells them apart.
		if errors.Is(context.Cause(waitCtx), errPaneQuiet) && ctx.Err() == nil {
			result.outcome = outcomeIdle
			return result
		}
		result.err = paneObservationError(err)
	}
	return result
}

// errPaneExited ends a wait whose pane is still in its window but no longer
// runs anything.
var errPaneExited = errors.New("pane program exited")

// paneExitedPollInterval is how often a wait asks whether its pane's program
// exited.
const paneExitedPollInterval = time.Second

// watchForExitedPane stops the wait once the pane's program has exited. It
// returns when ctx ends.
func watchForExitedPane(ctx context.Context, pane tmux.Pane, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(paneExitedPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if liveness, err := probePane(ctx, pane); err == nil && liveness == paneEnded {
				stop(errPaneExited)
				return
			}
		}
	}
}

// errPaneQuiet ends a wait whose pane wrote nothing for its idle window.
var errPaneQuiet = errors.New("pane went quiet")

// finishWait fills in the parts of the reply that every ending shares.
func finishWait(
	output *waitForTextOutput,
	outcome, matched string,
	atEntry, pendingOnly bool,
	lines []string,
	limits bounds,
	earlier truncation,
	started time.Time,
) (*mcp.CallToolResult, waitForTextOutput, error) {
	kept, report := limits.apply(lines)
	output.Outcome = outcome
	output.Found = outcome == outcomeMatched
	output.Matched = matched
	output.MatchedAtEntry = atEntry
	output.PendingInputOnly = atEntry && pendingOnly
	// Only on the pairings that puzzle, so a note that appears on every wait
	// is not a note anybody reads.
	switch {
	case atEntry && outcome == outcomeTimeout:
		output.EntryNote = "the text was already on the pane's attached " +
			"baseline, and sinceEntry ignored it, so the " +
			"deadline ran out waiting " +
			"for it to be written again. The same call without sinceEntry " +
			"returns at once."
	case atEntry && outcome == outcomeAlreadyOnScreen && pendingOnly:
		output.EntryNote = "every occurrence is this server's own " +
			"unsubmitted input on the pane's current line - text it typed " +
			"but has not pressed Enter on - not output the pane produced; " +
			"pendingInputOnly is set for exactly this reason."
	case atEntry && outcome == outcomeAlreadyOnScreen && !pendingOnly:
		output.EntryNote = "this text was already real output on the pane " +
			"before this wait attached, not something the wait saw happen."
	}
	switch outcome {
	case outcomePaneDied:
		output.EndNote = "the pane no longer exists, its program exited, or its server stopped, so " +
			"the text cannot appear on it. lines is the output it wrote first."
	case outcomeStreamLost:
		output.EndNote = "the pane is still alive but its output stream " +
			"ended, so output after the last line here may be missing. Read " +
			"the pane with capture_since, or wait again."
	}
	output.Lines = kept
	output.truncation = addTruncation(report, earlier)
	output.ElapsedSeconds = time.Since(started).Seconds()
	if len(kept) == 0 {
		// A client that reads content alone must not mistake an empty block
		// for a call that returned nothing.
		return textResult([]string{outcome + ": no lines to report"}), *output, nil
	}
	return textResult(kept), *output, nil
}

// pendingAwareMatch reports the first pattern in matchers that appears in
// text, distinguishing a genuine occurrence from one confined entirely to
// pending: the text this server itself typed into a pane but has not
// submitted. realHit is true only when a match survives with
// pending's own occurrence removed - an earlier row, a repeat elsewhere, or
// output written after a submit. pendingOnly is true when the only
// occurrence needs that removed text to match at all.
//
// One occurrence of pending is removed wherever it sits, not only a trailing
// suffix: the caller tracks pending live and its own value stops being an
// exact suffix the moment a submit is sent, while the bytes it named can
// still be sitting, freshly written, right where they were typed. Removing
// by content rather than position is what keeps that window closed.
func pendingAwareMatch(matchers []namedMatcher, text, pending string) (name string, realHit, pendingOnly bool) {
	if pending == "" {
		if name, hit := firstMatch(matchers, text); hit {
			return name, true, false
		}
		return "", false, false
	}
	masked := strings.Replace(text, pending, "", 1)
	if name, hit := firstMatch(matchers, masked); hit {
		return name, true, false
	}
	if name, hit := firstMatch(matchers, text); hit {
		return name, false, true
	}
	return "", false, false
}

// splitWritten turns the normalized pane stream into reply lines.
func splitWritten(written string) []string {
	if written == "" {
		return nil
	}
	return strings.Split(written, "\n")
}

func addTruncation(caller, earlier truncation) truncation {
	caller.TruncatedLines += earlier.TruncatedLines
	caller.TruncatedBytes += earlier.TruncatedBytes
	caller.Truncated = caller.TruncatedLines > 0 || caller.TruncatedBytes > 0
	return caller
}

// namedMatcher is a test on some text together with the pattern that made it,
// so a reply can say which one matched rather than only that one did.
type namedMatcher struct {
	name  string
	match func(string) bool
}

// compileNamedMatchers builds the tests for a list of patterns.
func compileNamedMatchers(patterns []string, asRegex, matchCase bool) ([]namedMatcher, error) {
	matchers := make([]namedMatcher, 0, len(patterns))
	for _, pattern := range patterns {
		if strings.TrimSpace(pattern) == "" {
			return nil, errors.New("a pattern must not be empty")
		}
		match, err := compileWaitMatcher(pattern, asRegex, matchCase)
		if err != nil {
			return nil, err
		}
		matchers = append(matchers, namedMatcher{name: pattern, match: match})
	}
	return matchers, nil
}

// compileWaitMatcher is compileMatcher with ^ and $ anchored at line ends,
// which is what they mean to someone writing a pattern for terminal output.
func compileWaitMatcher(pattern string, asRegex, matchCase bool) (func(string) bool, error) {
	if !asRegex {
		return compileMatcher(pattern, false, matchCase)
	}
	expression := "(?m)" + pattern
	if !matchCase {
		expression = "(?i)" + expression
	}
	compiled, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("%q is not a valid regular expression: %w", pattern, err)
	}
	return compiled.MatchString, nil
}

// firstMatch reports the first pattern that matches, in the order given, so a
// caller listing its patterns from most to least specific gets the answer it
// ordered them for.
func firstMatch(matchers []namedMatcher, text string) (string, bool) {
	for _, matcher := range matchers {
		if matcher.match(text) {
			return matcher.name, true
		}
	}
	return "", false
}
