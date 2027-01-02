//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestSessionWindowNavigationAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	session := snapshot.Sessions()[0]
	first := relatedWindows(t, session)[0]
	second, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("nav-second"), Attach: true,
	})
	if err != nil {
		t.Fatalf("NewWindow(second) error = %v", err)
	}
	third, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("nav-third"), Attach: true,
	})
	if err != nil {
		t.Fatalf("NewWindow(third) error = %v", err)
	}

	active, err := session.LastWindow(ctx)
	if err != nil {
		t.Fatalf("LastWindow() error = %v", err)
	}
	assertRealActiveWindow(t, active, session.ID(), second.ID())
	active, err = session.NextWindow(ctx)
	if err != nil {
		t.Fatalf("NextWindow() error = %v", err)
	}
	assertRealActiveWindow(t, active, session.ID(), third.ID())
	active, err = session.PreviousWindow(ctx)
	if err != nil {
		t.Fatalf("PreviousWindow() error = %v", err)
	}
	assertRealActiveWindow(t, active, session.ID(), second.ID())
	active, err = session.SelectWindow(ctx, tmux.SelectWindowRequest{WindowID: first.ID()})
	if err != nil {
		t.Fatalf("SelectWindow(WindowID) error = %v", err)
	}
	assertRealActiveWindow(t, active, session.ID(), first.ID())
	thirdIndex := third.Index()
	active, err = session.SelectWindow(ctx, tmux.SelectWindowRequest{Index: &thirdIndex})
	if err != nil {
		t.Fatalf("SelectWindow(Index) error = %v", err)
	}
	assertRealActiveWindow(t, active, session.ID(), third.ID())
}

func TestWindowLayoutAndResizeAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	window := snapshot.Windows()[0]
	height := 30
	width := 100
	window, err := window.Resize(ctx, tmux.ResizeWindowRequest{Height: height, Width: width})
	if err != nil {
		t.Fatalf("Resize(dimensions) error = %v", err)
	}
	assertRealWindowSize(t, window, 100, 30)

	adjustment := 2
	window, err = window.Resize(ctx, tmux.ResizeWindowRequest{
		Direction: tmux.WindowResizeDirectionDown, Adjustment: adjustment,
	})
	if err != nil {
		t.Fatalf("Resize(down) error = %v", err)
	}
	assertRealWindowSize(t, window, 100, 32)
	window, err = window.Resize(ctx, tmux.ResizeWindowRequest{
		Direction: tmux.WindowResizeDirectionUp, Adjustment: adjustment,
	})
	if err != nil {
		t.Fatalf("Resize(up) error = %v", err)
	}
	assertRealWindowSize(t, window, 100, 30)
	window, err = window.Resize(ctx, tmux.ResizeWindowRequest{
		Direction: tmux.WindowResizeDirectionRight, Adjustment: adjustment,
	})
	if err != nil {
		t.Fatalf("Resize(right) error = %v", err)
	}
	assertRealWindowSize(t, window, 102, 30)
	window, err = window.Resize(ctx, tmux.ResizeWindowRequest{
		Direction: tmux.WindowResizeDirectionLeft, Adjustment: adjustment,
	})
	if err != nil {
		t.Fatalf("Resize(left) error = %v", err)
	}
	assertRealWindowSize(t, window, 100, 30)
	if _, err := window.Resize(ctx, tmux.ResizeWindowRequest{Expand: true}); err != nil {
		t.Fatalf("Resize(Expand) error = %v", err)
	}
	if _, err := window.Resize(ctx, tmux.ResizeWindowRequest{Shrink: true}); err != nil {
		t.Fatalf("Resize(Shrink) error = %v", err)
	}
	window, err = window.Resize(ctx, tmux.ResizeWindowRequest{Height: height, Width: width})
	if err != nil {
		t.Fatalf("Resize(reset dimensions) error = %v", err)
	}
	if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		t.Fatalf("SplitPane() error = %v", err)
	}

	if err := window.SelectLayout(ctx, tmux.SelectLayoutRequest{Layout: "even-horizontal"}); err != nil {
		t.Fatalf("SelectLayout(named) error = %v", err)
	}
	before := realWindowLayout(ctx, t, server, window.ID())
	if err := window.NextLayout(ctx); err != nil {
		t.Fatalf("NextLayout() error = %v", err)
	}
	after := realWindowLayout(ctx, t, server, window.ID())
	if before == after {
		t.Fatalf("NextLayout() layout = %q, want change from %q", after, before)
	}
	if err := window.PreviousLayout(ctx); err != nil {
		t.Fatalf("PreviousLayout() error = %v", err)
	}
	if restored := realWindowLayout(ctx, t, server, window.ID()); restored != before {
		t.Fatalf("PreviousLayout() layout = %q, want %q", restored, before)
	}
	if err := window.SelectLayout(ctx, tmux.SelectLayoutRequest{Next: true}); err != nil {
		t.Fatalf("SelectLayout(Next) error = %v", err)
	}
	if err := window.SelectLayout(ctx, tmux.SelectLayoutRequest{Previous: true}); err != nil {
		t.Fatalf("SelectLayout(Previous) error = %v", err)
	}
	if err := window.SelectLayout(ctx, tmux.SelectLayoutRequest{Spread: true}); err != nil {
		t.Fatalf("SelectLayout(Spread) error = %v", err)
	}
	if err := window.SelectLayout(ctx, tmux.SelectLayoutRequest{}); err != nil {
		t.Fatalf("SelectLayout(zero) error = %v", err)
	}
	// A name tmux does not know is refused before it is sent, because tmux 3.3a
	// answers one by exiting and taking every session on the socket with it.
	if err := window.SelectLayout(
		ctx, tmux.SelectLayoutRequest{Layout: "not-a-layout"},
	); !errors.Is(err, tmux.ErrInvalidServerCommandRequest) {
		t.Fatalf("SelectLayout(invalid) error = %v, want ErrInvalidServerCommandRequest", err)
	}
	// A layout string tmux cannot apply still reaches tmux and is refused
	// there, which is the shape this package cannot check for the caller.
	if err := window.SelectLayout(
		ctx, tmux.SelectLayoutRequest{Layout: "b25d,80x24,0,0,0"},
	); !errors.Is(err, tmux.ErrCommand) {
		t.Fatalf("SelectLayout(unapplicable layout string) error = %v, want ErrCommand", err)
	}
}

func TestWindowResizeUsesReceiverWinlinkAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	firstSession := snapshot.Sessions()[0]
	shared := relatedWindows(t, firstSession)[0]
	secondSession, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "resize-linked-target",
	})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	linkIndex := 7
	if err := shared.Link(ctx, tmux.LinkWindowRequest{
		TargetSession: secondSession.ID(),
		TargetIndex:   &linkIndex,
		Detach:        true,
	}); err != nil {
		t.Fatalf("Link() error = %v", err)
	}

	snapshot = mustRealSnapshot(t, server)
	canonical, err := server.Window(ctx, shared.ID())
	if err != nil {
		t.Fatalf("Window() error = %v", err)
	}
	var receiverSession, canonicalSession tmux.Session
	switch canonical.SessionID() {
	case firstSession.ID():
		canonicalSession = firstSession
		receiverSession = secondSession
	case secondSession.ID():
		canonicalSession = secondSession
		receiverSession = firstSession
	default:
		t.Fatalf("canonical session = %s, want one linked session", canonical.SessionID())
	}
	if err := receiverSession.SetOption(
		ctx,
		"default-size",
		"80x24",
		tmux.SetOptionOptions{},
	); err != nil {
		t.Fatalf("receiver SetOption(default-size) error = %v", err)
	}
	if err := canonicalSession.SetOption(
		ctx,
		"default-size",
		"120x40",
		tmux.SetOptionOptions{},
	); err != nil {
		t.Fatalf("canonical SetOption(default-size) error = %v", err)
	}
	receiver := exactRealWindow(
		t,
		snapshot,
		receiverSession.ID(),
		shared.ID(),
	)

	height := 20
	width := 60
	operations := []struct {
		name    string
		request tmux.ResizeWindowRequest
	}{
		{name: "expand", request: tmux.ResizeWindowRequest{Expand: true}},
		{name: "shrink", request: tmux.ResizeWindowRequest{Shrink: true}},
	}
	for _, operation := range operations {
		t.Run(operation.name, func(t *testing.T) {
			if _, err := receiver.Resize(ctx, tmux.ResizeWindowRequest{
				Height: height,
				Width:  width,
			}); err != nil {
				t.Fatalf("Resize(reset) error = %v", err)
			}
			resized, err := receiver.Resize(ctx, operation.request)
			if err != nil {
				t.Fatalf("Resize() error = %v", err)
			}
			assertRealWindowSize(t, resized, 80, 24)
		})
	}
}

func TestWindowSelectLayoutUsesReceiverWinlinkAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	firstSession := snapshot.Sessions()[0]
	shared := relatedWindows(t, firstSession)[0]
	if _, err := shared.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		t.Fatalf("SplitPane() error = %v", err)
	}
	secondSession, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "layout-linked-target",
	})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	linkIndex := 7
	if err := shared.Link(ctx, tmux.LinkWindowRequest{
		TargetSession: secondSession.ID(),
		TargetIndex:   &linkIndex,
		Detach:        true,
	}); err != nil {
		t.Fatalf("Link() error = %v", err)
	}

	snapshot = mustRealSnapshot(t, server)
	canonical, err := server.Window(ctx, shared.ID())
	if err != nil {
		t.Fatalf("Window() error = %v", err)
	}
	var receiverSession, canonicalSession tmux.Session
	switch canonical.SessionID() {
	case firstSession.ID():
		canonicalSession = firstSession
		receiverSession = secondSession
	case secondSession.ID():
		canonicalSession = secondSession
		receiverSession = firstSession
	default:
		t.Fatalf("canonical session = %s, want one linked session", canonical.SessionID())
	}
	const marker = "@layout-hit"
	if err := receiverSession.SetHook(
		ctx,
		"after-select-layout",
		"set-option -t "+receiverSession.ID().String()+" "+marker+" receiver",
	); err != nil {
		t.Fatalf("receiver SetHook() error = %v", err)
	}
	if err := canonicalSession.SetHook(
		ctx,
		"after-select-layout",
		"set-option -t "+canonicalSession.ID().String()+" "+marker+" canonical",
	); err != nil {
		t.Fatalf("canonical SetHook() error = %v", err)
	}
	receiver := exactRealWindow(
		t,
		snapshot,
		receiverSession.ID(),
		shared.ID(),
	)
	if err := receiver.SelectLayout(ctx, tmux.SelectLayoutRequest{
		Layout: "even-horizontal",
	}); err != nil {
		t.Fatalf("SelectLayout() error = %v", err)
	}

	value, present, err := receiverSession.RawOption(ctx, marker)
	if err != nil {
		t.Fatalf("receiver RawOption() error = %v", err)
	}
	if !present || value != "receiver" {
		t.Fatalf("receiver marker = (%q, %t), want (receiver, true)", value, present)
	}
	value, present, err = canonicalSession.RawOption(ctx, marker)
	if err != nil {
		t.Fatalf("canonical RawOption() error = %v", err)
	}
	if present {
		t.Fatalf("canonical marker = (%q, true), want absent", value)
	}
}

func TestWindowHighLevelOperationsUseReceiverWinlinkAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	firstSession := snapshot.Sessions()[0]
	shared := relatedWindows(t, firstSession)[0]
	secondSession, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "typed-window-linked-target",
	})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	linkIndex := 7
	if err := shared.Link(ctx, tmux.LinkWindowRequest{
		TargetSession: secondSession.ID(),
		TargetIndex:   &linkIndex,
		Detach:        true,
	}); err != nil {
		t.Fatalf("Link() error = %v", err)
	}

	canonical, err := server.Window(ctx, shared.ID())
	if err != nil {
		t.Fatalf("Window() error = %v", err)
	}
	var receiverSession, canonicalSession tmux.Session
	switch canonical.SessionID() {
	case firstSession.ID():
		canonicalSession = firstSession
		receiverSession = secondSession
	case secondSession.ID():
		canonicalSession = secondSession
		receiverSession = firstSession
	default:
		t.Fatalf("canonical session = %s, want one linked session", canonical.SessionID())
	}
	receiverBase, err := receiverSession.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("typed-window-receiver-base"), Attach: true,
	})
	if err != nil {
		t.Fatalf("receiver NewWindow() error = %v", err)
	}
	canonicalBase, err := canonicalSession.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("typed-window-canonical-base"), Attach: true,
	})
	if err != nil {
		t.Fatalf("canonical NewWindow() error = %v", err)
	}
	snapshot = mustRealSnapshot(t, server)
	receiver := exactRealWindow(
		t,
		snapshot,
		receiverSession.ID(),
		shared.ID(),
	)

	format := "#{session_id}"
	output, err := receiver.DisplayMessage(ctx, tmux.DisplayMessageRequest{
		Print: true, Format: &format,
	})
	if err != nil {
		t.Fatalf("DisplayMessage() error = %v", err)
	}
	if !slices.Equal(output, []string{receiverSession.ID().String()}) {
		t.Fatalf("DisplayMessage() = %#v, want receiver session", output)
	}

	const optionMarker = "@typed-window-option-context"
	if err := receiver.SetOption(
		ctx,
		optionMarker,
		"#{session_id}",
		tmux.SetOptionOptions{ExpandFormat: true},
	); err != nil {
		t.Fatalf("SetOption() error = %v", err)
	}
	value, present, err := receiver.RawOption(ctx, optionMarker)
	if err != nil {
		t.Fatalf("RawOption() error = %v", err)
	}
	if !present || value != receiverSession.ID().String() {
		t.Fatalf("window option = (%q, %t), want receiver session", value, present)
	}

	const runHookMarker = "@typed-window-run-hook-context"
	if err := receiver.SetHook(
		ctx,
		"pane-died",
		"set-option -g -F "+runHookMarker+" '#{session_id}'",
	); err != nil {
		t.Fatalf("SetHook() error = %v", err)
	}
	if err := receiver.RunHook(ctx, "pane-died"); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	value, present, err = server.GlobalSessionScope().RawOption(ctx, runHookMarker)
	if err != nil {
		t.Fatalf("GlobalSessionScope.RawOption() error = %v", err)
	}
	if !present || value != receiverSession.ID().String() {
		t.Fatalf("run-hook context = (%q, %t), want receiver session", value, present)
	}

	receiverPanes := relatedPanes(t, receiver)
	if len(receiverPanes) != 1 {
		t.Fatalf("receiver panes = %#v, want one", receiverPanes)
	}
	receiverPane := receiverPanes[0]
	paneOutput, err := receiverPane.DisplayMessage(ctx, tmux.PaneDisplayMessageRequest{
		DisplayMessageRequest: tmux.DisplayMessageRequest{Print: true, Format: &format},
	})
	if err != nil {
		t.Fatalf("Pane.DisplayMessage() error = %v", err)
	}
	if !slices.Equal(paneOutput, []string{receiverSession.ID().String()}) {
		t.Fatalf("Pane.DisplayMessage() = %#v, want receiver session", paneOutput)
	}

	const paneOptionMarker = "@typed-pane-option-context"
	if err := receiverPane.SetOption(
		ctx,
		paneOptionMarker,
		"#{session_id}",
		tmux.SetOptionOptions{ExpandFormat: true},
	); err != nil {
		t.Fatalf("Pane.SetOption() error = %v", err)
	}
	value, present, err = receiverPane.RawOption(ctx, paneOptionMarker)
	if err != nil {
		t.Fatalf("Pane.RawOption() error = %v", err)
	}
	if !present || value != receiverSession.ID().String() {
		t.Fatalf("pane option = (%q, %t), want receiver session", value, present)
	}

	const paneRunHookMarker = "@typed-pane-run-hook-context"
	if err := receiverPane.SetHook(
		ctx,
		"pane-mode-changed",
		"set-option -g -F "+paneRunHookMarker+" '#{session_id}'",
	); err != nil {
		t.Fatalf("Pane.SetHook() error = %v", err)
	}
	if err := receiverPane.RunHook(ctx, "pane-mode-changed"); err != nil {
		t.Fatalf("Pane.RunHook() error = %v", err)
	}
	value, present, err = server.GlobalSessionScope().RawOption(ctx, paneRunHookMarker)
	if err != nil {
		t.Fatalf("GlobalSessionScope.RawOption(pane hook) error = %v", err)
	}
	if !present || value != receiverSession.ID().String() {
		t.Fatalf("pane run-hook context = (%q, %t), want receiver session", value, present)
	}

	paneFilter := tmux.FormatFilter(
		"#{==:#{session_id}," + receiverSession.ID().String() + "}",
	)
	searchedPanes, err := receiver.SearchPanes(ctx, &paneFilter)
	if err != nil {
		t.Fatalf("Window.SearchPanes() error = %v", err)
	}
	if len(searchedPanes) != len(receiverPanes) {
		t.Fatalf("Window.SearchPanes() = %#v, want %d receiver panes", searchedPanes, len(receiverPanes))
	}
	for _, pane := range searchedPanes {
		if pane.SessionID() != receiverSession.ID() || pane.WindowID() != shared.ID() {
			t.Fatalf("Window.SearchPanes() pane = %#v, want receiver winlink", pane)
		}
	}

	const resetMarker = "@typed-pane-reset-context"
	if err := receiverSession.SetHook(
		ctx,
		"after-send-keys",
		"set-option -t "+receiverSession.ID().String()+" "+resetMarker+" receiver",
	); err != nil {
		t.Fatalf("receiver SetHook(after-send-keys) error = %v", err)
	}
	if err := canonicalSession.SetHook(
		ctx,
		"after-send-keys",
		"set-option -t "+canonicalSession.ID().String()+" "+resetMarker+" canonical",
	); err != nil {
		t.Fatalf("canonical SetHook(after-send-keys) error = %v", err)
	}
	if err := receiverPane.Reset(ctx); err != nil {
		t.Fatalf("Pane.Reset() error = %v", err)
	}
	value, present, err = receiverSession.RawOption(ctx, resetMarker)
	if err != nil {
		t.Fatalf("receiver RawOption(reset marker) error = %v", err)
	}
	if !present || value != "receiver" {
		t.Fatalf("receiver reset marker = (%q, %t), want receiver", value, present)
	}
	value, present, err = canonicalSession.RawOption(ctx, resetMarker)
	if err != nil {
		t.Fatalf("canonical RawOption(reset marker) error = %v", err)
	}
	if present {
		t.Fatalf("canonical reset marker = (%q, true), want absent", value)
	}

	const renameMarker = "@typed-window-rename-context"
	if err := receiverSession.SetHook(
		ctx,
		"after-rename-window",
		"set-option -t "+receiverSession.ID().String()+" "+renameMarker+" receiver",
	); err != nil {
		t.Fatalf("receiver SetHook(after-rename-window) error = %v", err)
	}
	if err := canonicalSession.SetHook(
		ctx,
		"after-rename-window",
		"set-option -t "+canonicalSession.ID().String()+" "+renameMarker+" canonical",
	); err != nil {
		t.Fatalf("canonical SetHook(after-rename-window) error = %v", err)
	}
	if _, err := receiver.Rename(ctx, "typed-window-renamed"); err != nil {
		t.Fatalf("Rename() error = %v", err)
	}
	value, present, err = receiverSession.RawOption(ctx, renameMarker)
	if err != nil {
		t.Fatalf("receiver RawOption(rename marker) error = %v", err)
	}
	if !present || value != "receiver" {
		t.Fatalf("receiver rename marker = (%q, %t), want receiver", value, present)
	}
	value, present, err = canonicalSession.RawOption(ctx, renameMarker)
	if err != nil {
		t.Fatalf("canonical RawOption(rename marker) error = %v", err)
	}
	if present {
		t.Fatalf("canonical rename marker = (%q, true), want absent", value)
	}

	const splitMarker = "@typed-window-split-context"
	if err := receiverSession.SetHook(
		ctx,
		"after-split-window",
		"set-option -t "+receiverSession.ID().String()+" "+splitMarker+" receiver",
	); err != nil {
		t.Fatalf("receiver SetHook(after-split-window) error = %v", err)
	}
	if err := canonicalSession.SetHook(
		ctx,
		"after-split-window",
		"set-option -t "+canonicalSession.ID().String()+" "+splitMarker+" canonical",
	); err != nil {
		t.Fatalf("canonical SetHook(after-split-window) error = %v", err)
	}
	if _, err := receiver.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		t.Fatalf("SplitPane() error = %v", err)
	}
	value, present, err = receiverSession.RawOption(ctx, splitMarker)
	if err != nil {
		t.Fatalf("receiver RawOption(split marker) error = %v", err)
	}
	if !present || value != "receiver" {
		t.Fatalf("receiver split marker = (%q, %t), want receiver", value, present)
	}
	value, present, err = canonicalSession.RawOption(ctx, splitMarker)
	if err != nil {
		t.Fatalf("canonical RawOption(split marker) error = %v", err)
	}
	if present {
		t.Fatalf("canonical split marker = (%q, true), want absent", value)
	}

	if _, err := receiverSession.SelectWindow(ctx, tmux.SelectWindowRequest{
		WindowID: receiverBase.ID(),
	}); err != nil {
		t.Fatalf("receiver SelectWindow(base) error = %v", err)
	}
	if _, err := canonicalSession.SelectWindow(ctx, tmux.SelectWindowRequest{
		WindowID: canonicalBase.ID(),
	}); err != nil {
		t.Fatalf("canonical SelectWindow(base) error = %v", err)
	}
	if _, err := receiver.Select(ctx); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	refreshedReceiver, err := receiverSession.Refresh(ctx)
	if err != nil {
		t.Fatalf("receiver Refresh() error = %v", err)
	}
	activeID, _ := refreshedReceiver.Formats().WindowID()
	if activeID != shared.ID() {
		t.Fatalf("receiver active window = %s, want %s", activeID, shared.ID())
	}
	refreshedCanonical, err := canonicalSession.Refresh(ctx)
	if err != nil {
		t.Fatalf("canonical Refresh() error = %v", err)
	}
	activeID, _ = refreshedCanonical.Formats().WindowID()
	if activeID != canonicalBase.ID() {
		t.Fatalf("canonical active window = %s, want %s", activeID, canonicalBase.ID())
	}
}

func TestWindowLinkUnlinkAndMoveAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	sourceSession := snapshot.Sessions()[0]
	shared := relatedWindows(t, sourceSession)[0]
	targetSession, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "window-ops-target", WindowName: "target-base",
	})
	if err != nil {
		t.Fatalf("NewSession(target) error = %v", err)
	}
	targetBaseID, _ := targetSession.Formats().WindowID()
	linkIndex := 7
	if err := shared.Link(ctx, tmux.LinkWindowRequest{
		TargetSession: targetSession.ID(),
		TargetIndex:   &linkIndex,
		Detach:        true,
	}); err != nil {
		t.Fatalf("Link() error = %v", err)
	}
	snapshot = mustRealSnapshot(t, server)
	linked := exactRealWindow(t, snapshot, targetSession.ID(), shared.ID())
	if linked.Index() != linkIndex {
		t.Fatalf("linked index = %d, want %d", linked.Index(), linkIndex)
	}
	if err := linked.Unlink(ctx, tmux.UnlinkWindowRequest{}); err != nil {
		t.Fatalf("Unlink() error = %v", err)
	}
	if hasExactRealWindow(mustRealSnapshot(t, server), targetSession.ID(), shared.ID()) {
		t.Fatal("target session retained unlinked window")
	}
	if err := shared.Unlink(ctx, tmux.UnlinkWindowRequest{}); !errors.Is(err, tmux.ErrCommand) {
		t.Fatalf("Unlink(sole link) error = %v, want ErrCommand", err)
	}

	moving, err := sourceSession.NewWindow(ctx, tmux.NewWindowRequest{Name: new("moving")})
	if err != nil {
		t.Fatalf("NewWindow(moving) error = %v", err)
	}
	moveIndex := 9
	moving, err = moving.Move(ctx, tmux.MoveWindowRequest{
		TargetSession: targetSession.ID(),
		TargetIndex:   &moveIndex,
		NoSelect:      true,
	})
	if err != nil {
		t.Fatalf("Move(cross-session) error = %v", err)
	}
	if moving.SessionID() != targetSession.ID() || moving.Index() != moveIndex {
		t.Fatalf("moved winlink = %s:%d, want %s:%d", moving.SessionID(), moving.Index(), targetSession.ID(), moveIndex)
	}
	refreshedTarget, err := targetSession.Refresh(ctx)
	if err != nil {
		t.Fatalf("target Refresh() error = %v", err)
	}
	activeID, _ := refreshedTarget.Formats().WindowID()
	if activeID != targetBaseID {
		t.Fatalf("NoSelect active window = %s, want %s", activeID, targetBaseID)
	}

	victimIndex := 15
	victim, err := sourceSession.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("move-victim"), Index: &victimIndex,
	})
	if err != nil {
		t.Fatalf("NewWindow(victim) error = %v", err)
	}
	killer, err := sourceSession.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("move-killer"),
	})
	if err != nil {
		t.Fatalf("NewWindow(killer) error = %v", err)
	}
	killer, err = killer.Move(ctx, tmux.MoveWindowRequest{
		TargetIndex: &victimIndex,
		KillTarget:  true,
	})
	if err != nil {
		t.Fatalf("Move(KillTarget) error = %v", err)
	}
	if killer.Index() != victimIndex {
		t.Fatalf("killer index = %d, want %d", killer.Index(), victimIndex)
	}
	if _, err := server.Window(ctx, victim.ID()); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("victim lookup error = %v, want ErrNotFound", err)
	}

	highIndex := 30
	high, err := sourceSession.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("renumber"), Index: &highIndex,
	})
	if err != nil {
		t.Fatalf("NewWindow(renumber) error = %v", err)
	}
	if _, err := high.Move(ctx, tmux.MoveWindowRequest{Renumber: true}); err != nil {
		t.Fatalf("Move(Renumber) error = %v", err)
	}
	snapshot = mustRealSnapshot(t, server)
	indices := make([]int, 0)
	relatedWindows := snapshot.Windows()
	for _, window := range relatedWindows {
		if window.SessionID() == sourceSession.ID() {
			indices = append(indices, window.Index())
		}
	}
	slices.Sort(indices)
	for index := 1; index < len(indices); index++ {
		if indices[index] != indices[index-1]+1 {
			t.Fatalf("renumbered indices = %#v, want contiguous", indices)
		}
	}
}

func TestWindowUnlinkTargetsDuplicateWinlinkByIndexAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	snapshot := mustRealSnapshot(t, server)
	shared := relatedWindows(t, snapshot.Sessions()[0])[0]
	target, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "duplicate-winlink-target"})
	if err != nil {
		t.Fatalf("NewSession(target) error = %v", err)
	}
	for _, index := range []int{7, 9} {
		if err := shared.Link(ctx, tmux.LinkWindowRequest{
			TargetSession: target.ID(), TargetIndex: &index, Detach: true,
		}); err != nil {
			t.Fatalf("Link(index %d) error = %v", index, err)
		}
	}
	selectedIndex := 9
	if _, err := target.SelectWindow(ctx, tmux.SelectWindowRequest{Index: &selectedIndex}); err != nil {
		t.Fatalf("SelectWindow(index 9) error = %v", err)
	}

	var indexSeven, indexNine tmux.Window
	for _, window := range mustRealSnapshot(t, server).WindowsByID(shared.ID()) {
		if window.SessionID() != target.ID() {
			continue
		}
		switch window.Index() {
		case 7:
			indexSeven = window
		case 9:
			indexNine = window
		}
	}
	if indexSeven.ID() == "" || indexNine.ID() == "" {
		t.Fatalf("materialized links = (%#v, %#v), want indexes 7 and 9", indexSeven, indexNine)
	}
	if err := indexSeven.Unlink(ctx, tmux.UnlinkWindowRequest{}); err != nil {
		t.Fatalf("Unlink(index 7) error = %v", err)
	}

	retainedNine := false
	for _, window := range mustRealSnapshot(t, server).WindowsByID(shared.ID()) {
		if window.SessionID() != target.ID() {
			continue
		}
		if window.Index() == 7 {
			t.Fatal("index 7 remains after Unlink(index 7)")
		}
		if window.Index() == 9 {
			retainedNine = true
		}
	}
	if !retainedNine {
		t.Fatal("index 9 was unlinked instead of index 7")
	}
}

// A record held across a renumber must reach its own window or report it
// gone; the index it was read at now names a different window.
func TestRecordsSurviveWindowRenumberAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	session := mustRealSnapshot(t, server).Sessions()[0]
	gone, err := session.NewWindow(ctx, tmux.NewWindowRequest{Name: new("gone")})
	if err != nil {
		t.Fatalf("NewWindow(gone) error = %v", err)
	}
	moved, err := session.NewWindow(ctx, tmux.NewWindowRequest{Name: new("moved")})
	if err != nil {
		t.Fatalf("NewWindow(moved) error = %v", err)
	}
	pane, err := moved.ResolveActivePane(ctx)
	if err != nil {
		t.Fatalf("ResolveActivePane() error = %v", err)
	}
	for _, args := range [][]string{
		{"kill-window", "-t", gone.ID().String()},
		{"move-window", "-r", "-t", session.ID().String()},
	} {
		if _, err := server.Cmd(ctx, args...); err != nil {
			t.Fatalf("Cmd(%v) error = %v", args, err)
		}
	}

	if _, err := gone.Rename(ctx, "stale"); !errors.Is(err, tmux.ErrNotFound) {
		t.Errorf("Rename(killed window) error = %v, want ErrNotFound", err)
	}
	neighbour, err := server.Window(ctx, moved.ID())
	if err != nil {
		t.Fatalf("Window(moved) error = %v", err)
	}
	if name, _ := neighbour.Name(); name != "moved" {
		t.Fatalf("killed window's Rename renamed %s to %q", moved.ID(), name)
	}
	renamed, err := moved.Rename(ctx, "renamed")
	if err != nil {
		t.Fatalf("Rename(renumbered window) error = %v", err)
	}
	if name, _ := renamed.Name(); renamed.ID() != moved.ID() || name != "renamed" ||
		renamed.Index() != gone.Index() {
		t.Errorf("Rename() = %s %q at %d, want %s %q at %d",
			renamed.ID(), name, renamed.Index(), moved.ID(), "renamed", gone.Index())
	}
	rotated, err := moved.Rotate(ctx, tmux.RotateWindowRequest{})
	if err != nil || rotated.ID() != moved.ID() || rotated.Index() != gone.Index() {
		t.Errorf("Rotate(renumbered window) = (%s at %d, %v), want %s at %d",
			rotated.ID(), rotated.Index(), err, moved.ID(), gone.Index())
	}
	selected, err := pane.Select(ctx, tmux.PaneSelectRequest{})
	if err != nil || selected.ID() != pane.ID() || selected.WindowIndex() != gone.Index() {
		t.Errorf("Select(pane in renumbered window) = (%s at %d, %v), want %s at %d",
			selected.ID(), selected.WindowIndex(), err, pane.ID(), gone.Index())
	}
}

func TestSessionLastWindowErrorAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()
	session := mustRealSnapshot(t, server).Sessions()[0]

	if _, err := session.LastWindow(ctx); !errors.Is(err, tmux.ErrCommand) {
		t.Fatalf("LastWindow() error = %v, want ErrCommand", err)
	}
}

func assertRealActiveWindow(
	t *testing.T,
	window tmux.Window,
	sessionID tmux.SessionID,
	windowID tmux.WindowID,
) {
	t.Helper()
	if window.SessionID() != sessionID || window.ID() != windowID {
		t.Fatalf("active winlink = %s:%s, want %s:%s", window.SessionID(), window.ID(), sessionID, windowID)
	}
	if active, _ := window.Active(); !active {
		t.Fatal("active winlink flag = false, want true")
	}
}

func assertRealWindowSize(t *testing.T, window tmux.Window, width, height int) {
	t.Helper()
	gotWidth, _ := window.Width()
	gotHeight, _ := window.Height()
	if gotWidth != width || gotHeight != height {
		t.Fatalf("window size = %dx%d, want %dx%d", gotWidth, gotHeight, width, height)
	}
}

func realWindowLayout(
	ctx context.Context,
	t *testing.T,
	server tmux.Server,
	windowID tmux.WindowID,
) string {
	t.Helper()
	window, err := server.Window(ctx, windowID)
	if err != nil {
		t.Fatalf("Window() for layout error = %v", err)
	}
	layout, _ := window.Layout()
	return layout
}

func exactRealWindow(
	t *testing.T,
	snapshot tmux.Snapshot,
	sessionID tmux.SessionID,
	windowID tmux.WindowID,
) tmux.Window {
	t.Helper()
	for _, window := range snapshot.WindowsByID(windowID) {
		if window.SessionID() == sessionID {
			return window
		}
	}
	t.Fatalf("missing exact winlink %s:%s", sessionID, windowID)
	return tmux.Window{}
}

func hasExactRealWindow(
	snapshot tmux.Snapshot,
	sessionID tmux.SessionID,
	windowID tmux.WindowID,
) bool {
	for _, window := range snapshot.WindowsByID(windowID) {
		if window.SessionID() == sessionID {
			return true
		}
	}
	return false
}

func TestSessionRunReportsStatusAndScreen(t *testing.T) {
	server := tmuxtest.NewServer(t.Context(), t)
	setup, cancelSetup := context.WithTimeout(t.Context(), hangguard.Wait)
	sessions, err := server.Sessions(setup)
	cancelSetup()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("Sessions() = (%#v, %v), want one session", sessions, err)
	}
	session := sessions[0]

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	started := time.Now()
	result, err := session.Run(ctx, "printf 'one\\ntwo\\n'; exit 7", tmux.RunOptions{})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.Status != 7 {
		t.Errorf("Run() status = %d, want 7", result.Status)
	}
	if want := []string{"one", "two"}; !slices.Equal(result.Lines, want) {
		t.Errorf("Run() lines = %q, want %q", result.Lines, want)
	}
	const completionBudget = 5 * time.Second
	if elapsed > completionBudget {
		t.Errorf("Run() of an immediate command took %s, want at most %s", elapsed, completionBudget)
	}
	windows, err := session.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count, _ := windows.WindowCount(); count != 1 {
		t.Errorf("window count after Run() = %d, want the run's window removed", count)
	}

	// A command that exits before anything could poll for it.
	fast, err := session.Run(ctx, "true", tmux.RunOptions{})
	if err != nil {
		t.Fatalf("Run(true) error = %v", err)
	}
	if fast.Status != 0 || len(fast.Lines) != 0 {
		t.Errorf("Run(true) = %+v, want status 0 and no lines", fast)
	}

	kept, err := session.Run(ctx, "echo kept", tmux.RunOptions{Keep: true, WindowName: "kept"})
	if err != nil {
		t.Fatalf("Run(keep) error = %v", err)
	}
	if kept.Pane == "" {
		t.Fatal("Run(keep) reported no pane")
	}
	if _, err := server.Pane(ctx, kept.Pane); err != nil {
		t.Errorf("kept pane %s is gone: %v", kept.Pane, err)
	}
}

func TestSessionRunKeepsPrintedUnicodeSpaceRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	session := mustRealSnapshot(t, server).Sessions()[0]

	for _, test := range []struct {
		name    string
		command string
		want    []string
	}{
		{
			name:    "final nonbreaking space",
			command: "printf 'header\\n\\302\\240\\n'",
			want:    []string{"header", "\u00a0"},
		},
		{
			name:    "final figure space",
			command: "printf 'header\\n\\342\\200\\207\\n'",
			want:    []string{"header", "\u2007"},
		},
		{
			name:    "interior nonbreaking space and empty row",
			command: "printf 'header\\n\\302\\240\\n\\nX\\n'",
			want:    []string{"header", "\u00a0", "", "X"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.Run(ctx, test.command, tmux.RunOptions{Keep: true})
			if err != nil || result.Status != 0 {
				t.Fatalf("Run() status = %d, error = %v", result.Status, err)
			}
			pane, err := server.Pane(ctx, result.Pane)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := pane.CaptureBytes(ctx, tmux.CapturePaneRequest{})
			if err != nil {
				t.Fatal(err)
			}
			screen := strings.Split(string(raw), "\n")
			n := len(test.want)
			if len(screen) <= n || !slices.Equal(screen[:n], test.want) || screen[n] != "" {
				t.Fatalf("pane screen = %q, want prefix %q followed by padding", screen, test.want)
			}
			if !slices.Equal(result.Lines, screen[:n]) {
				t.Errorf("Run() lines = %q, want captured rows %q", result.Lines, screen[:n])
			}
		})
	}
}

func TestSessionRunCleansUpCanceledStartup(t *testing.T) {
	const sessionName, jobName = "jobs", "canceled-job"
	for _, test := range []struct {
		name          string
		preCanceled   bool
		keep          bool
		removeEarly   bool
		replaceDaemon bool
	}{
		{name: "before creation", preCanceled: true},
		{name: "before creation with Keep", preCanceled: true, keep: true},
		{name: "after creation"},
		{name: "after creation with Keep", keep: true},
		{name: "window already removed", removeEarly: true},
		{name: "replacement daemon", replaceDaemon: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			runCtx, cancelRun := context.WithCancel(ctx)
			defer cancelRun()
			base := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
				InitialSession: &tmux.NewSessionRequest{
					Name: sessionName, WindowName: "anchor", Command: "exec cat",
				},
			})
			listWindows := []string{
				"list-windows", "-t", "=" + sessionName,
				"-F", "#{window_id} #{window_name}",
			}
			wantWindows := mustRealCommand(t, base, listWindows...).Stdout
			var originalWindow, originalPane string
			var created, cleanupFailed bool
			server, err := tmux.NewServer(tmux.ServerOptions{
				Binary:     base.Executable(),
				SocketPath: base.SocketPath(),
				CommandObserver: func(trace tmux.CommandTrace) {
					// The cleanup asks tmux whether the window is still the run's.
					if trace.Subcommand == "if-shell" && trace.Err == nil && trace.ExitCode != 0 {
						cleanupFailed = true
					}
					if trace.Subcommand != "new-window" || trace.Err != nil || trace.ExitCode != 0 {
						return
					}
					created = true
					if test.removeEarly {
						mustRealCommand(t, base, "kill-window", "-t", sessionName+":"+jobName)
					}
					cancelRun()
					if test.replaceDaemon {
						job := mustRealCommand(t, base, "display-message", "-p", "-t",
							sessionName+":"+jobName, "#{window_id} #{pane_id}")
						fields := strings.Fields(strings.Join(job.Stdout, " "))
						if len(fields) != 2 {
							t.Fatalf("original target IDs = %q", job.Stdout)
						}
						originalWindow, originalPane = fields[0], fields[1]
						if err := base.Kill(ctx); err != nil {
							t.Fatalf("stop original daemon: %v", err)
						}
						replacement, err := base.NewSession(ctx, tmux.NewSessionRequest{
							Name: sessionName, WindowName: "anchor", Command: "exec cat",
						})
						if err != nil {
							t.Fatalf("start replacement daemon: %v", err)
						}
						window, err := replacement.NewWindow(ctx, tmux.NewWindowRequest{
							Name: new("replacement-job"), Command: "exec cat",
						})
						if err != nil || window.ID().String() != originalWindow {
							t.Fatalf("replacement window = (%s, %v), want ID %s", window.ID(), err, originalWindow)
						}
						wantWindows = mustRealCommand(t, base, listWindows...).Stdout
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			session, err := server.SessionByName(ctx, sessionName)
			if err != nil {
				t.Fatal(err)
			}
			if test.preCanceled {
				cancelRun()
			}
			_, err = session.Run(runCtx, "true", tmux.RunOptions{WindowName: jobName, Keep: test.keep})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run() error = %v, want context.Canceled", err)
			}
			if wantCreated := !test.preCanceled; created != wantCreated {
				t.Errorf("native new-window succeeded = %v, want %v", created, wantCreated)
			}
			if test.removeEarly {
				if !cleanupFailed {
					t.Error("the cleanup did not report that the job window was missing")
				}
				if errors.Is(err, tmux.ErrNotFound) {
					t.Errorf("Run() error = %v, want only the startup cancellation", err)
				}
			}
			if test.replaceDaemon && (!errors.Is(err, tmux.ErrDaemonReplaced) ||
				!strings.Contains(err.Error(), "remove pane "+originalPane)) {
				t.Errorf("Run() error = %v, want cleanup refusal for replaced daemon pane %s", err, originalPane)
			}
			if after := mustRealCommand(t, base, listWindows...).Stdout; !slices.Equal(after, wantWindows) {
				t.Errorf("windows after canceled Run() = %q, want %q", after, wantWindows)
			}
		})
	}
}

func TestCommandWaitRecordsRetainedPaneStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := tmuxtest.NewServer(ctx, t)
	sessions, err := server.Sessions(ctx)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("Sessions() = (%#v, %v), want one session", sessions, err)
	}
	running, err := sessions[0].Start(ctx, "read -r line; exit 17", tmux.RunOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	pane := running.Pane()
	// A second child exiting can make a pre-3.6 distro build record the
	// missing status. Let the command exit without its compatibility pipe.
	if err := pane.Pipe(ctx, tmux.PipePaneRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := pane.Enter(ctx); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(400 * time.Millisecond)
	defer timer.Stop()
	nativeDelayed := false
observe:
	for {
		live, err := pane.Refresh(ctx)
		if err != nil {
			t.Fatal(err)
		}
		dead, _ := live.Dead()
		_, statusRecorded := live.DeadStatus()
		_, signalRecorded := live.DeadSignal()
		recorded := statusRecorded || signalRecorded
		if dead && recorded {
			break
		}
		select {
		case <-timer.C:
			nativeDelayed = dead && !recorded
			break observe
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Logf("dead pane still without status before Wait: %t", nativeDelayed)
	result, err := running.Wait(ctx)
	if err != nil || result.Status != 17 {
		t.Fatalf("Wait status %d, error %v, want 17", result.Status, err)
	}
}

func TestCommandWindowCleanupReportsRefusal(t *testing.T) {
	const jobName = "job"
	for _, test := range []struct {
		name           string
		primary        string
		cleanupStderr  string
		classification error
	}{
		{name: "failed start", primary: "respawn-pane", cleanupStderr: "kill-window refused"},
		{name: "failed run wait", primary: "wait-for", cleanupStderr: "kill-window refused"},
		{name: "failed outcome read", primary: "capture-pane", cleanupStderr: "kill-window refused"},
		{name: "silent nonzero exit", primary: "respawn-pane"},
		{
			name: "different target missing", primary: "respawn-pane",
			cleanupStderr: "can't find window: @999999", classification: tmux.ErrNotFound,
		},
		{
			name: "socket inaccessible", primary: "respawn-pane",
			cleanupStderr:  "error connecting to cleanup socket (Permission denied)",
			classification: tmux.ErrNoServer,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			session, base, _ := commandCleanupProxy(ctx, t, test.primary,
				test.cleanupStderr, test.cleanupStderr)
			var err error
			options := tmux.RunOptions{WindowName: jobName}
			switch test.primary {
			case "respawn-pane":
				_, err = session.Start(ctx, "true", options)
			case "wait-for":
				_, err = session.Run(ctx, "exec cat", options)
			case "capture-pane":
				running, startErr := session.Start(ctx, "true", options)
				if startErr != nil {
					t.Fatalf("Start() error = %v", startErr)
				}
				_, err = running.Wait(ctx)
			}

			primary, ok := errors.AsType[*tmux.CommandError](err)
			if !errors.Is(err, tmux.ErrCommand) || !ok || primary.Subcommand != test.primary {
				t.Fatalf("error = %v, want primary %s CommandError", err, test.primary)
			}
			job := mustRealCommand(t, base, "display-message", "-p", "-t",
				session.ID().String()+":"+jobName, "#{pane_id}")
			if len(job.Stdout) != 1 {
				t.Fatalf("pane left by failed cleanup = %q, want one ID", job.Stdout)
			}
			if !strings.Contains(err.Error(), "remove pane "+job.Stdout[0]) {
				t.Errorf("error = %v, want cleanup diagnostic for pane %s", err, job.Stdout[0])
			}
			var joined interface{ Unwrap() []error }
			if !errors.As(err, &joined) || len(joined.Unwrap()) != 2 {
				t.Fatalf("error = %v, want both the primary and cleanup errors", err)
			}
			cleanup, ok := errors.AsType[*tmux.CommandError](joined.Unwrap()[1])
			if !ok || cleanup.Subcommand != "kill-pane" || cleanup.Result.ExitCode != 71 {
				t.Errorf("cleanup error = %v, want kill-pane CommandError with status 71", joined.Unwrap()[1])
			}
			if test.classification != nil && !errors.Is(err, test.classification) {
				t.Errorf("error = %v, want it to match %v", err, test.classification)
			}
		})
	}
}

func TestSessionRunRetriesFailedCompletionCleanup(t *testing.T) {
	for _, test := range []struct {
		name     string
		primary  string
		first    string
		retry    string
		attempts int
	}{
		{
			name: "confirmed removal", primary: "capture-pane",
			first: "pass", retry: "pass", attempts: 1,
		},
		{name: "successful retry", first: "first refused", retry: "pass", attempts: 2},
		{
			name: "failed retry", primary: "capture-pane",
			first: "first refused", retry: "retry refused", attempts: 2,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			session, _, removals := commandCleanupProxy(ctx, t, test.primary, test.first, test.retry)
			result, err := session.Run(ctx, "echo done; exit 7", tmux.RunOptions{})
			attempts, readErr := os.ReadFile(removals)
			if readErr != nil || len(attempts) != test.attempts {
				t.Errorf("window removals = %d, %v, want %d", len(attempts), readErr, test.attempts)
			}
			if test.primary == "" {
				if err != nil || result.Status != 7 || !slices.Equal(result.Lines, []string{"done"}) {
					t.Fatalf("Run() after successful retry = (%+v, %v), want the completed command", result, err)
				}
				return
			}
			primary, ok := errors.AsType[*tmux.CommandError](err)
			if !ok || primary.Subcommand != test.primary {
				t.Fatalf("Run() error = %v, want %s failure", err, test.primary)
			}
			if test.retry == "pass" && strings.Contains(err.Error(), "remove pane") {
				t.Errorf("Run() error = %v, want only the read failure after removal", err)
			}
			if test.retry != "pass" && (strings.Count(err.Error(), "remove pane %") != 1 ||
				!strings.Contains(err.Error(), test.retry)) {
				t.Errorf("Run() error = %v, want one pane diagnostic for the failed retry", err)
			}
		})
	}
}

func commandCleanupProxy(
	ctx context.Context, t *testing.T, primary, cleanup, retry string,
) (tmux.Session, tmux.Server, string) {
	t.Helper()
	base := tmuxtest.NewServer(ctx, t)
	root := t.TempDir()
	proxy := filepath.Join(root, "tmux")
	removals := filepath.Join(root, "removals")
	if err := os.WriteFile(proxy, []byte(`#!/bin/sh
for argument do
    case "$argument" in
    kill-pane|"'kill-pane'"*)
        refusal=$LIBTMUX_TEST_CLEANUP_STDERR
        if [ -s "$LIBTMUX_TEST_CLEANUP_ATTEMPTS" ]; then
            refusal=$LIBTMUX_TEST_CLEANUP_RETRY
        fi
        printf . >> "$LIBTMUX_TEST_CLEANUP_ATTEMPTS"
        if [ "$refusal" != pass ]; then
            if [ -n "$refusal" ]; then
                printf '%s\n' "$refusal" >&2
            fi
            exit 71
        fi
        break
        ;;
    esac
    if [ -n "$LIBTMUX_TEST_RUN_REFUSAL" ] && [ "$argument" = "$LIBTMUX_TEST_RUN_REFUSAL" ]; then
        printf '%s refused\n' "$argument" >&2
        exit 71
    fi
done
exec "$LIBTMUX_TEST_CLEANUP_TMUX" "$@"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		Binary: proxy, SocketPath: base.SocketPath(),
		ProcessEnvironment: append(os.Environ(),
			"LIBTMUX_TEST_CLEANUP_TMUX="+base.Executable(),
			"LIBTMUX_TEST_RUN_REFUSAL="+primary,
			"LIBTMUX_TEST_CLEANUP_STDERR="+cleanup,
			"LIBTMUX_TEST_CLEANUP_RETRY="+retry,
			"LIBTMUX_TEST_CLEANUP_ATTEMPTS="+removals),
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := server.SessionByName(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	return session, base, removals
}

func TestCommandWaitDrainsOutputAfterProcessExit(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Darwin drains the controlling terminal before process exit")
	}
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	session := mustRealSnapshot(t, server).Sessions()[0]
	control := tmuxtest.NewControlMode(ctx, t, server, session)
	quote := func(value string) string {
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
	}
	command := fmt.Sprintf(
		"%[1]s -S %[2]s wait-for release-output; printf 'one\\ntwo\\n'; %[1]s -S %[2]s wait-for may-exit; exit 7",
		quote(server.Executable()), quote(server.SocketPath()))
	running, err := session.Start(ctx, command, tmux.RunOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	pane := running.Pane()
	// A control client with pane output off holds terminal reads while the
	// command exits, forcing the exit status to arrive before the screen.
	if reply, err := server.Cmd(ctx, "refresh-client", "-t", control.ClientName().String(),
		"-A", pane.ID().String()+":off"); err != nil || reply.ExitCode != 0 {
		t.Fatalf("hold pane output: %+v, %v", reply, err)
	}
	if err := server.WaitFor(ctx, tmux.WaitForRequest{
		Channel: "release-output", Mode: tmux.WaitForModeSignal,
	}); err != nil {
		t.Fatal(err)
	}
	// tmux only defers closing a dead pane's terminal when FIONREAD still
	// shows unread bytes, and FIONREAD can read zero for bytes the kernel has
	// not yet moved off the pty's flip buffer onto the line discipline it
	// checks. exit lands the moment printf returns, so without a second gate
	// tmux can occasionally close the terminal before that move happens,
	// discarding the command's output instead of merely delaying it. Signaling
	// this gate from a fresh client process is far slower than that move, so
	// it is never in flight when the command exits.
	if err := server.WaitFor(ctx, tmux.WaitForRequest{
		Channel: "may-exit", Mode: tmux.WaitForModeSignal,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tmuxtest.WaitFor(ctx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		refreshed, err := pane.Refresh(ctx)
		if err != nil {
			return false, err
		}
		status, ok := refreshed.DeadStatus()
		return ok && status == 7, nil
	}); err != nil {
		t.Fatal(err)
	}
	if reply, err := server.Cmd(ctx, "refresh-client", "-t", control.ClientName().String(),
		"-A", pane.ID().String()+":on"); err != nil || reply.ExitCode != 0 {
		t.Fatalf("release pane output: %+v, %v", reply, err)
	}
	result, err := running.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != 7 || !slices.Equal(result.Lines, []string{"one", "two"}) {
		t.Fatalf("Wait() = %+v, want status 7 and lines [one two]", result)
	}
}

func TestCommandStartPreservesAnExistingOutputPipe(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	session := mustRealSnapshot(t, server).Sessions()[0]
	output := filepath.Join(t.TempDir(), "output")
	quoted := "'" + strings.ReplaceAll(output, "'", "'\"'\"'") + "'"
	if err := session.SetHook(ctx, "after-new-window",
		fmt.Sprintf("pipe-pane %q", "exec cat > "+quoted)); err != nil {
		t.Fatal(err)
	}
	result, err := session.Run(ctx, "printf 'one\\ntwo\\n'; exit 7", tmux.RunOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != 7 || !slices.Equal(result.Lines, []string{"one", "two"}) {
		t.Fatalf("Run() = %+v, want status 7 and lines [one two]", result)
	}
	if err := tmuxtest.WaitFor(ctx, 10*time.Millisecond, func(context.Context) (bool, error) {
		data, err := os.ReadFile(output)
		return string(data) == "one\r\ntwo\r\n", err
	}); err != nil {
		t.Fatalf("the configured output pipe lost the command's output: %v", err)
	}
}

// TestRenameTreatsLeadingDashNameAsPositionalAgainstRealTmux proves the
// rename-window and rename-session "--" guards against a live tmux.
// validateLifecycleSessionName permits a leading dash (it only rejects empty
// names, ".", ":", and control bytes), so a name like "-dashed" is a legal
// request that the unguarded call below refuses at tmux's own parser -
// rename-window/rename-session have no flag using that letter, so "unknown
// flag -d" comes from tmux itself, before anything is renamed.
func TestRenameTreatsLeadingDashNameAsPositionalAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const name = "-dashed"

	t.Run("window", func(t *testing.T) {
		session, err := server.NewSession(ctx, tmux.NewSessionRequest{})
		if err != nil {
			t.Fatalf("NewSession() error = %v", err)
		}
		windows, err := session.SearchWindows(ctx, nil)
		if err != nil || len(windows) != 1 {
			t.Fatalf("SearchWindows() = (%#v, %v), want one window", windows, err)
		}
		target := windows[0].SessionID().String() + ":" + windows[0].ID().String()

		raw, err := server.Cmd(ctx, "rename-window", "-t", target, name)
		if err != nil || raw.ExitCode == 0 {
			t.Fatalf("unguarded rename-window = (%#v, %v), want a parse failure", raw, err)
		}

		renamed, err := windows[0].Rename(ctx, name)
		if err != nil {
			t.Fatalf("Window.Rename() error = %v", err)
		}
		if got, _ := renamed.Name(); got != name {
			t.Fatalf("Window.Rename() name = %q, want %q", got, name)
		}
	})

	t.Run("session", func(t *testing.T) {
		session, err := server.NewSession(ctx, tmux.NewSessionRequest{})
		if err != nil {
			t.Fatalf("NewSession() error = %v", err)
		}

		raw, err := server.Cmd(ctx, "rename-session", "-t", session.ID().String(), name)
		if err != nil || raw.ExitCode == 0 {
			t.Fatalf("unguarded rename-session = (%#v, %v), want a parse failure", raw, err)
		}

		renamed, err := session.Rename(ctx, name)
		if err != nil {
			t.Fatalf("Session.Rename() error = %v", err)
		}
		if got, _ := renamed.Name(); got != name {
			t.Fatalf("Session.Rename() name = %q, want %q", got, name)
		}
	})
}
