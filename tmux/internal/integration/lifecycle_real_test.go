//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestCreationNamesFollowNativeFormatExpansion(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	anchor, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "format-anchor"})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []struct {
		name   string
		native func(name, tag string) []string
		create func(name, tag string) (string, error)
	}{
		{
			"session name",
			func(name, _ string) []string {
				return []string{"new-session", "-d", "-P", "-F", "#{session_name}", "-s", name}
			},
			func(name, _ string) (string, error) {
				session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: name})
				actual, _ := session.Name()
				return actual, err
			},
		},
		{
			"initial window name",
			func(name, tag string) []string {
				return []string{"new-session", "-d", "-P", "-F", "#{window_name}", "-s", "initial-" + tag, "-n", name}
			},
			func(name, tag string) (string, error) {
				session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "initial-" + tag, WindowName: name})
				if err != nil {
					return "", err
				}
				window, err := session.ResolveActiveWindow(ctx)
				actual, _ := window.Name()
				return actual, err
			},
		},
		{
			"new window name",
			func(name, _ string) []string {
				return []string{"new-window", "-d", "-P", "-F", "#{window_name}", "-t", anchor.ID().String(), "-n", name}
			},
			func(name, _ string) (string, error) {
				window, err := anchor.NewWindow(ctx, tmux.NewWindowRequest{Name: &name})
				actual, _ := window.Name()
				return actual, err
			},
		},
	} {
		t.Run(field.name, func(t *testing.T) {
			for index, format := range []string{"#{?version,ready,missing}", "#{version}"} {
				nativeTag, goTag := "native-"+strconv.Itoa(index), "go-"+strconv.Itoa(index)
				native, err := server.Cmd(ctx, field.native(nativeTag+"-"+format, nativeTag)...)
				if err != nil {
					t.Fatal(err)
				}
				name, err := field.create(goTag+"-"+format, goTag)
				if native.ExitCode != 0 && index != 0 {
					if err == nil {
						t.Errorf("native refused %q, library created %q", format, name)
					}
					t.Logf("native refused %s: %v", format, native.Stderr)
					continue
				}
				expansion := strings.TrimPrefix(strings.TrimSpace(string(native.RawStdout)), nativeTag+"-")
				if index == 0 && expansion != "ready" {
					t.Fatalf("native positive control: %q", expansion)
				}
				want := goTag + "-" + expansion
				if err != nil || name != want {
					t.Errorf("create with %q = %q, %v, want %q", format, name, err, want)
				}
				t.Logf("%s expanded to %s", format, expansion)
			}
		})
	}
}

func TestExpandedSessionNameWithPeriodKeepsItsID(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	tmuxtest.RequireVersion(ctx, t, server, "3.8")

	_, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "literal.period"})
	if !errors.Is(err, tmux.ErrInvalidRequest) {
		t.Fatalf("Go new-session with a supplied period = %v, want ErrInvalidRequest", err)
	}
	native, err := server.Cmd(ctx, "new-session", "-d", "-P", "-F", "#{session_id}", "-s", "literal:colon")
	if err != nil || native.ExitCode != 0 || len(native.Stdout) != 1 {
		t.Fatalf("native new-session = %v, %v", native, err)
	}

	created, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "expanded-#{version}"})
	if err != nil {
		t.Fatal(err)
	}
	name, ok := created.Name()
	if !ok || !strings.Contains(name, ".") {
		t.Fatalf("expanded name = %q, want a period", name)
	}
	for _, lookup := range []struct {
		name string
		id   tmux.SessionID
	}{
		{name: name, id: created.ID()},
		{name: "literal:colon", id: tmux.SessionID(native.Stdout[0])},
	} {
		found, err := server.SessionByName(ctx, lookup.name)
		foundName, _ := found.Name()
		if err != nil || found.ID() != lookup.id || foundName != lookup.name {
			t.Errorf("SessionByName(%q) = (%q, %q, %v), want (%q, %q, nil)",
				lookup.name, found.ID(), foundName, err, lookup.id, lookup.name)
		}
	}
	for _, pattern := range []bool{false, true} {
		if _, err := server.HasSession(ctx, tmux.HasSessionRequest{Target: name, Pattern: pattern}); !errors.Is(err, tmux.ErrInvalidRequest) {
			t.Errorf("HasSession(%q, Pattern %t) = %v, want ErrInvalidRequest", name, pattern, err)
		}
	}
	found, err := server.Session(ctx, created.ID())
	foundName, _ := found.Name()
	if err != nil || found.ID() != created.ID() || foundName != name {
		t.Errorf("Session(%q) = %q, %v, want %q, nil", created.ID(), foundName, err, name)
	}
}

func TestCreationDirectoriesExpandFormats(t *testing.T) {
	ctx := t.Context()
	server := tmuxtest.NewServer(ctx, t)
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	literal := filepath.Join(root, "cwd-#{version}")
	expanded := filepath.Join(root, "cwd-"+version.String())
	for _, path := range []string{literal, expanded} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "directory-probe", StartDirectory: literal, Command: "sleep 30",
	})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pane, err := initial.ResolveActivePane(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertRealPaneLaunch(ctx, t, server, pane.ID(), expanded)

	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("explicit-window"), StartDirectory: literal, Command: "sleep 30",
	})
	if err != nil {
		t.Fatal(err)
	}
	pane, err = window.ResolveActivePane(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertRealPaneLaunch(ctx, t, server, pane.ID(), expanded)
	pane, err = window.SplitPane(ctx, tmux.SplitPaneRequest{StartDirectory: literal, Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	assertRealPaneLaunch(ctx, t, server, pane.ID(), expanded)

	t.Run("floating pane", func(t *testing.T) {
		tmuxtest.RequireVersion(ctx, t, server, "3.7")
		pane, err := window.NewPane(ctx, tmux.NewPaneRequest{StartDirectory: literal, Command: "sleep 30"})
		if err != nil {
			t.Fatal(err)
		}
		assertRealPaneLaunch(ctx, t, server, pane.ID(), expanded)
	})
	t.Logf("each pane started in cwd-%s", version)
}

func TestLifecycleOperationsAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	assertHasSession(ctx, t, server, tmux.HasSessionRequest{Target: "work"}, true)
	assertHasSession(ctx, t, server, tmux.HasSessionRequest{Target: "wo*", Pattern: true}, true)
	assertHasSession(ctx, t, server, tmux.HasSessionRequest{Target: "wo*"}, false)

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name:       "phase5-created",
		WindowName: "initial",
	})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	session, err = session.Rename(ctx, "phase5-renamed")
	if err != nil {
		t.Fatalf("Session.Rename() error = %v", err)
	}
	if name, _ := session.Name(); name != "phase5-renamed" {
		t.Fatalf("renamed session name = %q, want phase5-renamed", name)
	}

	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{Name: new("second")})
	if err != nil {
		t.Fatalf("Session.NewWindow() error = %v", err)
	}
	window, err = window.Rename(ctx, "renamed-window")
	if err != nil {
		t.Fatalf("Window.Rename() error = %v", err)
	}

	pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{Direction: tmux.PaneDirectionRight})
	if err != nil {
		t.Fatalf("Window.SplitPane() error = %v", err)
	}
	window, err = window.Select(ctx)
	if err != nil {
		t.Fatalf("Window.Select() error = %v", err)
	}
	if active, _ := window.Active(); !active {
		t.Fatal("selected window active = false, want true")
	}
	pane, err = pane.Select(ctx, tmux.PaneSelectRequest{})
	if err != nil {
		t.Fatalf("Pane.Select() error = %v", err)
	}
	if active, _ := pane.Active(); !active {
		t.Fatal("selected pane active = false, want true")
	}

	if err := pane.Kill(ctx); err != nil {
		t.Fatalf("Pane.Kill() error = %v", err)
	}
	if _, err := server.Pane(ctx, pane.ID()); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("lookup killed pane error = %v, want ErrNotFound", err)
	}
	if err := window.Kill(ctx); err != nil {
		t.Fatalf("Window.Kill() error = %v", err)
	}
	if _, err := server.Window(ctx, window.ID()); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("lookup killed window error = %v, want ErrNotFound", err)
	}
	if err := session.Kill(ctx); err != nil {
		t.Fatalf("Session.Kill() error = %v", err)
	}
	if _, err := server.Session(ctx, session.ID()); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("lookup killed session error = %v, want ErrNotFound", err)
	}
	if err := server.Kill(ctx); err != nil {
		t.Fatalf("Server.Kill() error = %v", err)
	}
	if err := server.Kill(ctx); err != nil {
		t.Fatalf("second Server.Kill() error = %v", err)
	}
	alive, err := server.IsAlive(ctx)
	if err != nil {
		t.Fatalf("IsAlive() after Kill() error = %v", err)
	}
	if alive {
		t.Fatal("IsAlive() after Kill() = true, want false")
	}
}

func TestLifecycleCreationOptionsAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	version, err := server.Version(ctx)
	if err != nil {
		t.Fatalf("Version() error = %v", err)
	}
	startDirectory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	first, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name:           "phase5-options",
		StartDirectory: startDirectory,
		WindowName:     "base",
		Command:        "sleep 30",
	})
	if err != nil {
		t.Fatalf("NewSession(options) error = %v", err)
	}
	assertRealPaneLaunch(
		ctx, t, server, requiredRealPaneID(t, first.Formats().PaneID), startDirectory,
	)
	firstID := first.ID()

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name:           "phase5-options",
		KillExisting:   true,
		StartDirectory: startDirectory,
		WindowName:     "replacement",
		Command:        "sleep 30",
	})
	if err != nil {
		t.Fatalf("NewSession(KillExisting) error = %v", err)
	}
	if session.ID() == firstID {
		t.Fatalf("replacement session ID = %s, want a new identity", session.ID())
	}
	if _, err := server.Session(ctx, firstID); !errors.Is(err, tmux.ErrNotFound) {
		t.Fatalf("lookup replaced session error = %v, want ErrNotFound", err)
	}

	index := 7
	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name:           new("indexed"),
		Index:          &index,
		StartDirectory: startDirectory,
		Command:        "sleep 30",
	})
	if err != nil {
		t.Fatalf("NewWindow(options) error = %v", err)
	}
	if window.Index() != index {
		t.Fatalf("indexed window index = %d, want %d", window.Index(), index)
	}
	assertRealPaneLaunch(
		ctx, t, server, requiredRealPaneID(t, window.Formats().PaneID), startDirectory,
	)
	if active, _ := window.Active(); active {
		t.Fatal("detached new window active = true, want false")
	}

	selected, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name:    new("selected"),
		Attach:  true,
		Command: "sleep 30",
	})
	if err != nil {
		t.Fatalf("NewWindow(Attach) error = %v", err)
	}
	if active, _ := selected.Active(); !active {
		t.Fatal("attached new window active = false, want true")
	}

	for _, test := range []struct {
		name      string
		direction tmux.PaneDirection
		edge      func(tmux.FormatValues) (bool, bool)
		dimension func(tmux.Pane) (int, bool)
	}{
		{name: "above", direction: tmux.PaneDirectionAbove, edge: tmux.FormatValues.PaneAtTop, dimension: tmux.Pane.Height},
		{name: "below", direction: tmux.PaneDirectionBelow, edge: tmux.FormatValues.PaneAtBottom, dimension: tmux.Pane.Height},
		{name: "left", direction: tmux.PaneDirectionLeft, edge: tmux.FormatValues.PaneAtLeft, dimension: tmux.Pane.Width},
		{name: "right", direction: tmux.PaneDirectionRight, edge: tmux.FormatValues.PaneAtRight, dimension: tmux.Pane.Width},
	} {
		t.Run("split "+test.name, func(t *testing.T) {
			window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
				Name:    new("split-" + test.name),
				Command: "sleep 30",
			})
			if err != nil {
				t.Fatalf("NewWindow() error = %v", err)
			}
			mustRealCommand(t, server, "resize-window", "-t", window.ID().String(), "-x", "80", "-y", "24")
			size := 6
			pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{
				Direction:      test.direction,
				Size:           &size,
				StartDirectory: startDirectory,
				Command:        "sleep 30",
			})
			if err != nil {
				t.Fatalf("SplitPane() error = %v", err)
			}
			if edge, _ := test.edge(pane.Formats()); !edge {
				t.Fatalf("%s split edge = false, want true", test.name)
			}
			if dimension, _ := test.dimension(pane); dimension != 6 {
				t.Fatalf("%s split dimension = %d, want 6", test.name, dimension)
			}
			if active, _ := pane.Active(); active {
				t.Fatalf("detached %s pane active = true, want false", test.name)
			}
			assertRealPaneLaunch(ctx, t, server, pane.ID(), startDirectory)
		})
	}

	t.Run("split percentage", func(t *testing.T) {
		if version.String() == "3.4" {
			// tmux 3.4 checks the size flag while parsing -p and rejects the
			// valid request. Upstream fixed split-window -p in tmux 3.5.
			t.Skip("split-window -p is broken in tmux 3.4")
		}
		percentageWindow, err := session.NewWindow(ctx, tmux.NewWindowRequest{
			Name:    new("split-percentage"),
			Attach:  true,
			Command: "sleep 30",
		})
		if err != nil {
			t.Fatalf("NewWindow(percentage) error = %v", err)
		}
		mustRealCommand(t, server, "resize-window", "-t", percentageWindow.ID().String(), "-x", "80", "-y", "24")
		percentage := 25
		percentagePane, err := percentageWindow.SplitPane(ctx, tmux.SplitPaneRequest{
			Attach:     true,
			Direction:  tmux.PaneDirectionBelow,
			Percentage: &percentage,
			Command:    "sleep 30",
		})
		if err != nil {
			t.Fatalf("SplitPane(Percentage) error = %v\n%s", err,
				diagnoseRefusedSplit(ctx, server, percentageWindow.ID()))
		}
		if active, _ := percentagePane.Active(); !active {
			t.Fatal("attached percentage pane active = false, want true")
		}
		if bottom, _ := percentagePane.Formats().PaneAtBottom(); !bottom {
			t.Fatal("below percentage pane at bottom = false, want true")
		}
		paneHeight := realFormatInt(t, percentagePane.Height)
		windowHeight := realFormatInt(t, percentagePane.Formats().WindowHeight)
		if scaled := paneHeight * 100; scaled < windowHeight*20 || scaled > windowHeight*30 {
			t.Fatalf("percentage pane height = %d of %d, want approximately 25%%", paneHeight, windowHeight)
		}
	})

	zero := 0
	for _, test := range []struct {
		name    string
		request tmux.SplitPaneRequest
	}{
		{name: "zero size", request: tmux.SplitPaneRequest{Size: &zero, Command: "sleep 30"}},
		{name: "zero percentage", request: tmux.SplitPaneRequest{Percentage: &zero, Command: "sleep 30"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "zero percentage" && version.String() == "3.4" {
				t.Skip("split-window -p is broken in tmux 3.4")
			}
			window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
				Name:    new("split-" + test.name),
				Command: "sleep 30",
			})
			if err != nil {
				t.Fatalf("NewWindow() error = %v", err)
			}
			mustRealCommand(t, server, "resize-window", "-t", window.ID().String(), "-x", "80", "-y", "24")
			pane, err := window.SplitPane(ctx, test.request)
			if err != nil {
				t.Fatalf("SplitPane() error = %v", err)
			}
			if pane.ID() == "" {
				t.Fatal("SplitPane() returned an empty pane identity")
			}
		})
	}
}

func TestNewSessionScrubsAmbientTMUXAgainstRealTmux(t *testing.T) {
	server := tmuxtest.NewServer(context.Background(), t)
	realBinary := testTmuxBinary(t)
	proxyPath := filepath.Join(t.TempDir(), "tmux-lifecycle-proxy")
	proxy := []byte("#!/bin/sh\n" +
		"if [ \"${TMUX+x}\" = x ]; then\n" +
		"  echo 'TMUX leaked into session lifecycle' >&2\n" +
		"  exit 73\n" +
		"fi\n" +
		"exec \"$LIBTMUX_LIFECYCLE_REAL_TMUX\" \"$@\"\n")
	if err := os.WriteFile(proxyPath, proxy, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIBTMUX_LIFECYCLE_REAL_TMUX", realBinary)
	t.Setenv("TMUX", "/tmp/foreign,424242,7")
	ambient, err := tmux.NewServer(tmux.ServerOptions{
		Binary:     proxyPath,
		SocketPath: server.SocketPath(),
		ConfigFile: server.ConfigFile(),
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()

	session, err := ambient.NewSession(ctx, tmux.NewSessionRequest{
		Name:    "ambient-clean",
		Command: "sleep 30",
	})
	if err != nil {
		t.Fatalf("NewSession() with ambient TMUX error = %v", err)
	}
	if name, _ := session.Name(); name != "ambient-clean" {
		t.Fatalf("new session name = %q, want ambient-clean", name)
	}
}

func TestNewSessionKeepsTheSocketSelectedByTMUX(t *testing.T) {
	primary := tmuxtest.NewServer(context.Background(), t)
	root := t.TempDir()
	environment := []string{"TMUX_TMPDIR=" + root, "PATH=" + os.Getenv("PATH")}
	distractor, err := tmux.NewServer(tmux.ServerOptions{
		SocketName:         "default",
		ProcessEnvironment: environment,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := distractor.NewSession(ctx, tmux.NewSessionRequest{
		Name: "distractor",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer cleanupCancel()
		_ = distractor.Kill(cleanupCtx)
	})

	target, err := tmux.NewServer(tmux.ServerOptions{
		ProcessEnvironment: []string{
			"TMUX=" + primary.SocketPath() + ",424242,7",
			"TMUX_TMPDIR=" + root,
			"PATH=" + os.Getenv("PATH"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.NewSession(ctx, tmux.NewSessionRequest{
		Name: "implicit-target",
	}); err != nil {
		t.Fatal(err)
	}
	if found, err := primary.HasSession(ctx, tmux.HasSessionRequest{
		Target: "implicit-target",
	}); err != nil || !found {
		t.Fatalf("primary HasSession() = (%t, %v), want (true, nil)", found, err)
	}
	if found, err := distractor.HasSession(ctx, tmux.HasSessionRequest{
		Target: "implicit-target",
	}); err != nil || found {
		t.Fatalf("distractor HasSession() = (%t, %v), want (false, nil)", found, err)
	}
}

func assertRealPaneLaunch(
	ctx context.Context,
	t *testing.T,
	server tmux.Server,
	paneID tmux.PaneID,
	wantPath string,
) {
	t.Helper()
	pane, err := server.Pane(ctx, paneID)
	if err != nil {
		t.Fatalf("Server.Pane(%s) error = %v", paneID, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, hangguard.Wait)
	defer cancel()
	var path, command string
	var pathOK, commandOK bool
	err = tmuxtest.WaitFor(waitCtx, 10*time.Millisecond, func(ctx context.Context) (bool, error) {
		pane, err = pane.Refresh(ctx)
		if err != nil {
			return false, err
		}
		path, pathOK = pane.CurrentPath()
		command, commandOK = pane.StartCommand()
		command = normalizeRealPaneStartCommand(command)
		return pathOK && path == wantPath && commandOK && command == "sleep 30", nil
	})
	if err != nil {
		t.Fatalf(
			"wait for pane launch: %v; current path = (%q, %t), start command = (%q, %t)",
			err,
			path,
			pathOK,
			command,
			commandOK,
		)
	}
}

func normalizeRealPaneStartCommand(command string) string {
	if unquoted, err := strconv.Unquote(command); err == nil {
		return unquoted
	}
	return strings.Trim(command, "'\"")
}

func requiredRealPaneID(
	t *testing.T,
	value func() (tmux.PaneID, bool),
) tmux.PaneID {
	t.Helper()
	paneID, ok := value()
	if !ok {
		t.Fatal("created object has no materialized pane ID")
	}
	return paneID
}

func realFormatInt(t *testing.T, accessor func() (int, bool)) int {
	t.Helper()
	value, ok := accessor()
	if !ok {
		t.Fatal("numeric format value is unavailable")
	}
	return value
}

func assertHasSession(
	ctx context.Context,
	t *testing.T,
	server tmux.Server,
	request tmux.HasSessionRequest,
	want bool,
) {
	t.Helper()
	got, err := server.HasSession(ctx, request)
	if err != nil {
		t.Fatalf("HasSession(%q) error = %v", request.Target, err)
	}
	if got != want {
		t.Fatalf("HasSession(%q) = %t, want %t", request.Target, got, want)
	}
}

// TestStartKeepsAnEmptyServerOnlyThroughTheConfigFile pins the escape hatch
// Start documents. tmux reads exit-empty as the server starts, and a later
// command cannot turn it off because that command needs the very server the
// setting exists to keep alive.
func TestStartKeepsAnEmptyServerOnlyThroughTheConfigFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	configuration := filepath.Join(t.TempDir(), "tmux.conf")
	if err := os.WriteFile(
		configuration, []byte("set -s exit-empty off\n"), 0o600,
	); err != nil {
		t.Fatalf("write config: %v", err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(t.TempDir(), "tmux.sock"),
		ConfigFile: configuration,
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	t.Cleanup(func() {
		killCtx, killCancel := context.WithTimeout(context.Background(), hangguard.Wait)
		defer killCancel()
		_ = server.Kill(killCtx)
	})

	if err := server.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	alive, err := server.IsAlive(ctx)
	if err != nil {
		t.Fatalf("is alive: %v", err)
	}
	if !alive {
		t.Fatal("an empty server with exit-empty off in its config did not survive Start")
	}
}

// diagnoseRefusedSplit reports what tmux says about a refused percentage
// split. The library's own error for a request that carries a command keeps
// only the exit code, so the reason is otherwise lost. It repeats the split
// against the window, which is harmless in a test that is already failing.
func diagnoseRefusedSplit(ctx context.Context, server tmux.Server, window tmux.WindowID) string {
	target := window.String()
	var report strings.Builder
	for _, arguments := range [][]string{
		{"display-message", "-p", "-t", target, "window #{window_width}x#{window_height} panes #{window_panes} clients #{session_attached}"},
		{"split-window", "-d", "-v", "-p", "25", "-t", target, "sleep 30"},
	} {
		result, err := server.Cmd(ctx, arguments...)
		fmt.Fprintf(&report, "tmux %v: err=%v exit=%d stdout=%q stderr=%q\n",
			arguments, err, result.ExitCode, result.Stdout, result.Stderr)
	}
	return report.String()
}
