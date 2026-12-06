package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/workspace/internal/hangguard"
)

func TestPairedFlagsLastOccurrence(t *testing.T) {
	for _, args := range [][]string{nil, {"--no-startup", "--use-pythonrc", "--no-vi-mode", "--use-vi-mode"}, {"--use-pythonrc", "--no-startup", "--use-vi-mode", "--no-vi-mode"}} {
		r := &invocation{ctx: context.Background(), in: strings.NewReader(""), out: io.Discard, err: io.Discard}
		root := r.tree()
		shell, _, err := root.Find([]string{"shell"})
		if err != nil {
			t.Fatal(err)
		}
		if err := shell.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		startup := shell.Flags().Lookup("use-pythonrc").Value.String()
		vi := shell.Flags().Lookup("use-vi-mode").Value.String()
		want := "false"
		if len(args) != 0 && args[0] == "--no-startup" {
			want = "true"
		}
		if startup != want || vi != want {
			t.Fatalf("%v: startup=%s vi=%s", args, startup, vi)
		}
	}
}

func TestListHumanTreeGroupsDirectoriesAndEscapesNames(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "project")
	globalName := "global\x1b]2;directory\a"
	global := filepath.Join(home, globalName)
	for _, directory := range []string{project, global} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	unsafeName := "gamma\x1b]2;title\a\nname"
	for _, path := range []string{filepath.Join(project, ".tmuxp.json"), filepath.Join(global, "alpha.json"), filepath.Join(global, "beta.json"), filepath.Join(global, unsafeName+".json")} {
		if err := os.WriteFile(path, []byte(`{"session_name":"listed","windows":[{"panes":["blank"]}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("TMUXP_CONFIGDIR", global)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "unused"))
	t.Setenv("NO_COLOR", "1")
	t.Chdir(project)
	for _, args := range [][]string{{"ls"}, {"ls", "--full"}, {"ls", "--tree"}, {"ls", "--tree", "--full"}} {
		code, out, diagnostic := invoke(t, args...)
		if code != 0 || diagnostic != "" {
			t.Fatalf("%v: %d %q %q", args, code, out, diagnostic)
		}
		if strings.ContainsAny(out, "\x1b\a") || strings.Contains(out, "title\nname") {
			t.Errorf("%v emitted terminal controls: %q", args, out)
		}
		if !strings.Contains(out, `gamma\x1b]2;title\x07\x0aname`) {
			t.Errorf("%v did not escape the workspace name: %q", args, out)
		}
		if strings.Contains(strings.Join(args, " "), "--tree") {
			expected := "~/project\n  └─ .tmuxp  ~/project/.tmuxp.json  local\n"
			if !strings.HasPrefix(out, expected) || strings.Count(out, "~/global\\x1b]2;directory\\x07\n") != 1 {
				t.Errorf("tree directory groups missing: %q", out)
			}
			first, second, last := strings.Index(out, "  ├─ alpha"), strings.Index(out, "  ├─ beta"), strings.Index(out, "  └─ gamma")
			if first < 0 || second < first || last < second {
				t.Errorf("tree changed sibling ordering or branch markers: %q", out)
			}
		}
		if strings.Contains(strings.Join(args, " "), "--full") && strings.Count(out, "session_name: listed") != 4 {
			t.Errorf("full configuration missing: %q", out)
		}
		if len(args) == 3 && (!strings.Contains(out, "\n     session_name: listed\n") || !strings.Contains(out, "\n  │  session_name: listed\n")) {
			t.Errorf("tree configuration is not nested under its workspace: %q", out)
		}
	}
	for _, mode := range []string{"--json", "--ndjson"} {
		for _, full := range []bool{false, true} {
			args := []string{"ls", mode}
			if full {
				args = append(args, "--full")
			}
			code, before, diagnostic := invoke(t, args...)
			treeCode, after, treeDiagnostic := invoke(t, append(args, "--tree")...)
			if code != 0 || treeCode != 0 || diagnostic != "" || treeDiagnostic != "" || before != after || strings.ContainsAny(after, "\x1b\a") {
				t.Fatalf("tree changed %v: %d %q %q / %d %q %q", args, code, before, diagnostic, treeCode, after, treeDiagnostic)
			}
			if !strings.Contains(after, `gamma\u001b]2;title\u0007\nname`) {
				t.Errorf("machine output changed the underlying name: %q", after)
			}
		}
	}
	t.Setenv("NO_COLOR", "")
	code, out, diagnostic := invoke(t, "ls", "--tree", "--color", "always")
	if code != 0 || diagnostic != "" || !strings.HasPrefix(out, "\x1b[") || strings.Contains(out, "\x1b]") || strings.ContainsRune(out, '\a') {
		t.Errorf("styled listing leaked terminal controls or lost color: %d %q %q", code, out, diagnostic)
	}
	r := &invocation{ctx: t.Context(), out: rejectingWriter{}, err: io.Discard}
	if err := r.list(nil, &options{tree: true}, nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("directory heading lost output failure: %v", err)
	}
}

func TestSearchHumanOutputEscapesNames(t *testing.T) {
	global := t.TempDir()
	unsafeName := "gamma\x1b]2;title\a\nname"
	if err := os.WriteFile(filepath.Join(global, unsafeName+".json"), []byte(`{"session_name":"listed","windows":[{"panes":["blank"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", global)
	t.Setenv("TMUXP_CONFIGDIR", global)
	t.Setenv("NO_COLOR", "1")
	t.Chdir(global)
	code, out, diagnostic := invoke(t, "search", "gamma")
	if code != 0 || diagnostic != "" {
		t.Fatalf("search: %d %q %q", code, out, diagnostic)
	}
	if strings.ContainsAny(out, "\x1b\a") || strings.Contains(out, "title\nname") {
		t.Errorf("search emitted terminal controls: %q", out)
	}
	if !strings.Contains(out, `gamma\x1b]2;title\x07\x0aname`) {
		t.Errorf("search did not escape the matched name: %q", out)
	}
	code, machine, diagnostic := invoke(t, "search", "--json", "gamma")
	if code != 0 || diagnostic != "" || !strings.Contains(machine, `gamma\u001b]2;title\u0007\nname`) {
		t.Errorf("machine search changed the underlying name: %d %q %q", code, machine, diagnostic)
	}
}

func TestPythonVersionCheckSurvivesOptimization(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python compatibility runtime unavailable")
	}
	dir := t.TempDir()
	metadata := filepath.Join(dir, "tmuxp-0.0.dist-info")
	if err := os.Mkdir(metadata, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadata, "METADATA"), []byte("Name: tmuxp\nVersion: 0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PYTHONPATH", dir)
	t.Setenv("PYTHONOPTIMIZE", "1")
	r := &invocation{ctx: t.Context(), out: io.Discard, err: io.Discard}
	if err := r.checkPython(true); err == nil {
		t.Fatal("optimized Python bypassed the tmuxp distribution version check")
	}
}

// TestCheckPythonReplacesTracebackWithASentence checks that a bridge
// interpreter unable to import tmuxp fails with one sentence, not its traceback.
func TestCheckPythonReplacesTracebackWithASentence(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "python3")
	script := "#!/bin/sh\ncat <<'EOF' >&2\n" +
		"Traceback (most recent call last):\n" +
		"  File \"<string>\", line 4, in <module>\n" +
		"    if version('tmuxp') != '1.74.0': raise RuntimeError('tmuxp 1.74.0 required')\n" +
		"importlib.metadata.PackageNotFoundError: No package metadata was found for tmuxp\n" +
		"EOF\n" +
		"exit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_WORKSPACE_PYTHON", fake)
	r := &invocation{ctx: t.Context(), out: io.Discard, err: io.Discard}
	err := r.checkPython(true)
	if err == nil {
		t.Fatal("expected a compatibility failure")
	}
	message := err.Error()
	if strings.Contains(message, "Traceback") {
		t.Fatalf("checkPython leaked a Python traceback: %q", message)
	}
	if !strings.Contains(message, referenceVersion) {
		t.Fatalf("checkPython did not name the required tmuxp version: %q", message)
	}
	if !strings.Contains(message, "TMUX_WORKSPACE_PYTHON") {
		t.Fatalf("checkPython did not name TMUX_WORKSPACE_PYTHON: %q", message)
	}
}

type rejectingWriter struct {
	rejectedAt *time.Time
}

func (w rejectingWriter) Write([]byte) (int, error) {
	if w.rejectedAt != nil && w.rejectedAt.IsZero() {
		*w.rejectedAt = time.Now()
	}
	return 0, io.ErrClosedPipe
}

func TestChildDrainFailureCancelsProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), hangguard.Wait)
	defer cancel()
	var rejectedAt time.Time
	r := &invocation{ctx: ctx, out: rejectingWriter{rejectedAt: &rejectedAt}, err: io.Discard, ndjson: true}
	// Establish the descendant before its parent's output triggers cancellation.
	result, err := r.process([]string{"/bin/sh", "-c", "sleep 60 & printf output; wait"}, "", nil, true)
	returnedAt := time.Now()
	outputErr, ok := errors.AsType[*failure](err)
	if !ok || outputErr.Code != "output_failed" || rejectedAt.IsZero() || result.Status == 0 {
		t.Fatalf("child did not stop on the writer error: %+v %v", result, err)
	}
	const cancellationBudget = 700 * time.Millisecond
	if elapsed := returnedAt.Sub(rejectedAt); elapsed > cancellationBudget {
		t.Errorf("child took %s to return after writer rejection, want at most %s", elapsed, cancellationBudget)
	}
}

func TestEventPreservesTheCallersRecord(t *testing.T) {
	var out bytes.Buffer
	r := &invocation{ctx: t.Context(), out: &out, err: io.Discard, ndjson: true, command: "load"}
	entry := map[string]any{"stage": "completed"}
	summary := map[string]any{"status": "ok", "results": []map[string]any{entry}}
	if err := r.event("workspace-completed", entry); err != nil {
		t.Fatal(err)
	}
	if err := r.event("completed", summary); err != nil {
		t.Fatal(err)
	}
	envelope := []string{"schema_version", "command", "event", "sequence"}
	for _, key := range envelope {
		if _, annotated := entry[key]; annotated {
			t.Errorf("event added %q to the record its caller retains", key)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(out.String()))
	var records []map[string]any
	for decoder.More() {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	nested, ok := records[len(records)-1]["results"].([]any)
	if !ok || len(nested) == 0 {
		t.Fatalf("summary lost its results: %q", out.String())
	}
	for _, key := range envelope {
		if _, annotated := nested[0].(map[string]any)[key]; annotated {
			t.Errorf("summary result carries the %q of an earlier event: %q", key, out.String())
		}
	}
}

func TestCancelledTerminalChildCleansUp(t *testing.T) {
	directory := t.TempDir()
	ready, cleaned := filepath.Join(directory, "ready"), filepath.Join(directory, "cleaned")
	editor := filepath.Join(directory, "editor.sh")
	body := "#!/bin/sh\ntrap 'printf cleaned > " + cleaned + "; exit 0' INT\nprintf ready > " + ready + "\nwhile true; do sleep 0.05; done\n"
	if err := os.WriteFile(editor, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(directory, "workspace.yaml")
	if err := os.WriteFile(workspace, []byte("session_name: edited\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(ready); err == nil {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	r := &invocation{ctx: ctx, in: strings.NewReader(""), out: io.Discard, err: io.Discard}
	err := r.edit(nil, &options{}, []string{workspace})
	if _, statErr := os.Stat(cleaned); statErr != nil {
		t.Errorf("cancelled editor was killed before handling SIGINT: %v (edit: %v)", statErr, err)
	}
}

type failingLogFile struct {
	closeFailure bool
	writes       int
}

func (f *failingLogFile) Write(data []byte) (int, error) {
	f.writes++
	if !f.closeFailure {
		return 0, io.ErrClosedPipe
	}
	return len(data), nil
}

func (f *failingLogFile) Close() error { return io.ErrClosedPipe }

func TestLogFailurePreservesChildCompletion(t *testing.T) {
	for _, closeFailure := range []bool{false, true} {
		for _, status := range []int{0, 7} {
			for _, rejectDiagnostic := range []bool{false, true} {
				marker := filepath.Join(t.TempDir(), "completed")
				t.Setenv("LOG_CHILD_MARKER", marker)
				file := &failingLogFile{closeFailure: closeFailure}
				var diagnostic bytes.Buffer
				r := &invocation{ctx: t.Context(), out: io.Discard, err: &diagnostic, json: true, log: newDiagnosticLog(file, slog.LevelDebug)}
				if rejectDiagnostic {
					r.err = rejectingWriter{}
				}
				result, err := r.process([]string{"/bin/sh", "-c", `printf first; sleep 0.01; printf second >&2; printf done > "$LOG_CHILD_MARKER"; exit ` + strconv.Itoa(status)}, "", nil, true)
				r.closeLog()
				r.closeLog()
				_, markerErr := os.Stat(marker)
				if err != nil || result.Status != status || markerErr != nil || (!closeFailure && file.writes != 1) {
					t.Errorf("close=%t status=%d stderr=%t: %+v err=%v marker=%v writes=%d", closeFailure, status, rejectDiagnostic, result, err, markerErr, file.writes)
				}
				if !rejectDiagnostic && strings.Count(diagnostic.String(), "log_file_failed") != 1 {
					t.Errorf("secondary warning: %q", diagnostic.String())
				}
			}
		}
	}
}

func TestLogDestinationsPrecedeBackend(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := exec.Command("mkfifo", fifo).Run(); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(dir, "regular")
	if err := os.WriteFile(regular, []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "backend-called")
	for _, name := range []string{"python", "tmux"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n: > \"$LOG_BACKEND_MARKER\"\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("TMUX_WORKSPACE_PYTHON", filepath.Join(dir, "python"))
	t.Setenv("LOG_BACKEND_MARKER", marker)
	path := filepath.Join(dir, "workspace.yaml")
	if err := os.WriteFile(path, []byte("session_name: unused\nplugins: [never.Imported]\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, destination := range []string{dir, fifo, link, "/dev/null"} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		var out, diagnostic bytes.Buffer
		done := make(chan int, 1)
		go func() {
			done <- Run(ctx, []string{"load", "-S", filepath.Join(dir, "socket"), "-d", "--json", "--log-file", destination, path}, strings.NewReader(""), &out, &diagnostic)
		}()
		var code int
		select {
		case code = <-done:
		case <-time.After(hangguard.Wait):
			t.Error("log destination remained blocked after cancellation")
			reader, err := os.OpenFile(fifo, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case code = <-done:
			case <-time.After(hangguard.Wait):
				t.Fatal("owned FIFO opener did not join after reader release")
			}
			_ = reader.Close()
		}
		cancel()
		if code != 1 || out.Len() != 0 || !strings.Contains(diagnostic.String(), "regular file") {
			t.Errorf("invalid log destination: %d %q %q", code, out.String(), diagnostic.String())
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Errorf("backend ran before log preflight: %v", err)
		}
	}
}

func TestReadLeavesAndOutputPrecedence(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python compatibility runtime unavailable")
	}
	dir := t.TempDir()
	t.Setenv("TMUXP_CONFIGDIR", dir)
	t.Chdir(dir)
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	workspace := write("hello.yaml", "session_name: héllo\nwindows:\n- window_name: editor\n  panes: [vim]\n")
	tmuxinator := write("importer.yml", "name: imported\nwindows:\n- editor: vim\n")
	teamocil := write("teamocil.yml", "session:\n  name: imported\n  windows:\n  - name: editor\n    panes:\n    - cmd: vim\n")
	editor := write("editor.sh", "#!/bin/sh\nprintf '%s' \"$1\"\n")
	if err := os.Chmod(editor, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor+" 'quoted argument'")
	for _, args := range [][]string{{"ls", "--json", "--full"}, {"search", "--regex-engine", "python", "--json", "(?<=h)éllo"}, {"search", "--json", "missing"}, {"edit", workspace, "--json"}, {"convert", workspace, "--json"}, {"import", "teamocil", teamocil, "--json"}, {"import", "tmuxinator", tmuxinator, "--json"}, {"debug-info", "--json"}} {
		code, out, diagnostic := invoke(t, args...)
		if code != 0 || !json.Valid([]byte(out)) || diagnostic != "" {
			t.Fatalf("%v: %d %q %q", args, code, out, diagnostic)
		}
	}
	code, out, diagnostic := invoke(t, "search", "--json", "missing")
	if code != 0 || strings.TrimSpace(out) != "[]" || diagnostic != "" {
		t.Fatalf("empty search %d %q %q", code, out, diagnostic)
	}
	code, out, diagnostic = invoke(t, "--color", "always", "--json", "ls", "--ndjson")
	if code != 0 || diagnostic != "" || strings.Contains(out, "\x1b") {
		t.Fatalf("NDJSON %d %q %q", code, out, diagnostic)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !json.Valid([]byte(line)) {
			t.Fatalf("invalid record %q", line)
		}
	}
	code, out, diagnostic = invoke(t, "search", "--json", "[")
	if code != 2 || out != "" || !json.Valid([]byte(diagnostic)) {
		t.Fatalf("invalid regex %d %q %q", code, out, diagnostic)
	}
}

func TestSearchNativeDoesNotRequirePythonAndGroupsWholeWords(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUXP_CONFIGDIR", dir)
	t.Setenv("TMUX_WORKSPACE_PYTHON", filepath.Join(dir, "missing-python"))
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "words.yaml"), []byte("session_name: words\nwindows:\n- panes:\n  - foobar\n  - shell_command:\n    - {cmd: deploy, enter: false}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args  []string
		count int
	}{
		{[]string{"pane:deploy"}, 1},
		{[]string{"-w", "pane:foo|bar"}, 0},
		{[]string{"-F", `pane:"cmd":"deploy"`}, 1},
		{[]string{"pane:^"}, 1},
		{[]string{"--any", "pane:deploy", "pane:missing"}, 1},
		{[]string{"pane:deploy", "pane:missing"}, 0},
		{[]string{"-v", "pane:missing"}, 1},
	} {
		code, out, diagnostic := invoke(t, append([]string{"search", "--json"}, test.args...)...)
		var matches []map[string]any
		if code != 0 || diagnostic != "" || json.Unmarshal([]byte(out), &matches) != nil || len(matches) != test.count {
			t.Fatalf("native search %v: %d %q %q", test.args, code, out, diagnostic)
		}
	}
	code, out, diagnostic := invoke(t, "search", "--json", "(?<=foo)bar")
	if code != 2 || out != "" || !strings.Contains(diagnostic, "--regex-engine python") {
		t.Fatalf("unsupported native expression: %d %q %q", code, out, diagnostic)
	}
}

func TestPaneSearchFindsCommandShorthand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUXP_CONFIGDIR", dir)
	t.Setenv("TMUX_WORKSPACE_PYTHON", filepath.Join(dir, "missing-python"))
	t.Chdir(dir)
	for name, pane := range map[string]string{
		"bare-list":   `[{"cmd":"printf IDX-LIST","enter":false}]`,
		"bare-string": `"printf IDX-LIST"`,
		"list-map":    `{"shell_command":[{"cmd":"printf IDX-LIST","enter":false}]}`,
		"single-map":  `{"shell_command":{"cmd":"printf IDX-LIST","enter":false}}`,
		"blank":       `"blank"`,
	} {
		content := `{"session_name":"` + name + `","windows":[{"panes":[` + pane + `]}]}`
		if err := os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct{ name, pattern, want string }{
		{"substring", "IDX-LIST", "bare-list,bare-string,list-map,single-map"},
		{"metadata", `"enter":false`, "bare-list,list-map,single-map"},
		{"whole command", "^printf IDX-LIST$", "bare-string"},
		{"blank placeholder", "^blank$", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, out, diagnostic := invoke(t, "search", "--json", "--field", "pane", test.pattern)
			var matches []struct{ Name string }
			if code != 0 || diagnostic != "" || json.Unmarshal([]byte(out), &matches) != nil {
				t.Fatalf("search %q: %d %q %q", test.pattern, code, out, diagnostic)
			}
			var names []string
			for _, match := range matches {
				names = append(names, match.Name)
			}
			if got := strings.Join(names, ","); got != test.want {
				t.Errorf("search %q matched %s, want %s", test.pattern, got, test.want)
			}
		})
	}
}

func TestSearchExplicitPythonKeepsObjectMatchingAndGroupsWholeWords(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python compatibility runtime unavailable")
	}
	dir := t.TempDir()
	t.Setenv("TMUXP_CONFIGDIR", dir)
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "words.yaml"), []byte("session_name: words\nwindows:\n- panes:\n  - foobar\n  - shell_command:\n    - {cmd: deploy, enter: false}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"search", "--regex-engine", "python", "--json", "pane:(?<=foo)bar"}, {"search", "--regex-engine", "python", "--json", "-F", "pane:'cmd': 'deploy'"}} {
		code, out, diagnostic := invoke(t, args...)
		if code != 0 || !strings.Contains(out, `"name":"words"`) {
			t.Fatalf("Python search semantics %v: %d %q %q", args, code, out, diagnostic)
		}
	}
	code, out, diagnostic := invoke(t, "search", "--regex-engine", "python", "--json", "-w", "pane:foo|bar")
	if code != 0 || strings.TrimSpace(out) != "[]" || diagnostic != "" {
		t.Fatalf("grouped Python whole words: %d %q %q", code, out, diagnostic)
	}
}

func TestMachineControlBytesAndBoundedChildOutput(t *testing.T) {
	var out strings.Builder
	r := &invocation{ctx: context.Background(), out: &out, err: io.Discard, ndjson: true, command: "shell"}
	result, err := r.process([]string{"/bin/sh", "-c", "printf 'line\\n\\033[31m\\t'; printf 'diagnostic\\n' >&2"}, "", nil, true)
	if err != nil || result.Status != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatal("raw control bytes leaked")
	}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if !json.Valid([]byte(line)) {
			t.Fatalf("invalid NDJSON %q", line)
		}
	}
	result, err = r.process([]string{"/bin/sh", "-c", "head -c 1100000 /dev/zero; head -c 1100000 /dev/zero >&2"}, "", nil, false)
	if err != nil || !result.Truncated || len(result.Stdout) != captureLimit || len(result.Stderr) != captureLimit {
		t.Fatalf("bounded concurrent drain %+v %v", struct {
			Out, Err  int
			Truncated bool
		}{len(result.Stdout), len(result.Stderr), result.Truncated}, err)
	}
}

func TestStreamPreservesSplitUTF8(t *testing.T) {
	var out strings.Builder
	r := &invocation{ctx: t.Context(), out: &out, err: io.Discard, ndjson: true, command: "shell"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &captureWriter{r: r, stream: "stdout", emit: true, cancel: cancel}
	for _, part := range [][]byte{{0xe7}, {0x95}, {0x8c, '\n'}} {
		if _, err := w.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	var reconstructed strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var event struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		reconstructed.WriteString(event.Text)
	}
	if reconstructed.String() != "界\n" || ctx.Err() != nil {
		t.Fatalf("split UTF-8 became %q", reconstructed.String())
	}
}

func TestTmuxinatorDirectoryOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUXINATOR_CONFIG", dir)
	if err := os.WriteFile(filepath.Join(dir, "example.yaml"), []byte("name: imported\nwindows:\n- editor: vim\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "import", "tmuxinator", "example", "--json")
	if code != 0 || !strings.Contains(out, `"session_name":"imported"`) || diagnostic != "" {
		t.Fatalf("override %d %q %q", code, out, diagnostic)
	}
}

func TestReadinessValidation(t *testing.T) {
	doc := document{"session_name": "ready", "windows": []any{document{"panes": []any{"blank"}}}, "workspace_builder_options": document{"pane_readiness": "sometimes"}}
	if _, err := normalize(doc, t.TempDir()); err == nil {
		t.Fatal("invalid readiness policy was silently accepted")
	}
}

func TestCommandMetadataAndDocumentation(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	code, out, diagnostic := invoke(t, "--command-tree", "--json")
	var tree struct {
		Children []struct {
			Name string `json:"name"`
		} `json:"children"`
		Flags []struct {
			Name    string `json:"name"`
			Default string `json:"default"`
		} `json:"flags"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &tree) != nil || diagnostic != "" {
		t.Fatalf("metadata %d %s %s", code, out, diagnostic)
	}
	var commands []string
	for _, child := range tree.Children {
		commands = append(commands, child.Name)
	}
	want := []string{"convert", "debug-info", "edit", "freeze", "import", "load", "ls", "search", "shell", "validate"}
	if !slices.Equal(commands, want) {
		t.Errorf("root commands = %q, want %q", commands, want)
	}
	for _, flag := range tree.Flags {
		if flag.Name == "json" && flag.Default != "false" {
			t.Fatalf("invocation changed declared default: %q", flag.Default)
		}
	}
	for _, format := range []string{"markdown", "man", "yaml"} {
		code, out, diagnostic = invoke(t, "--generate-docs", format)
		if code != 0 || !strings.Contains(out, "tmuxinator") || !strings.Contains(out, "progress-lines") || diagnostic != "" {
			t.Fatalf("docs %s: %d %s %s", format, code, out, diagnostic)
		}
	}
}

func TestParseDirectCommand(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		line string
		want []string
	}{
		{"unquoted_redirection", "python3 record.py first 10<input last", []string{"python3", "record.py", "first", "10<input", "last"}},
		{"quoted_redirection", "python3 record.py first '10<input' last", []string{"python3", "record.py", "first", "10<input", "last"}},
		{"empty_double_quoted", `python3 record.py first "" last`, []string{"python3", "record.py", "first", "", "last"}},
		{"empty_single_quoted", "python3 record.py first '' last", []string{"python3", "record.py", "first", "", "last"}},
		{"adjacent_empty_quotes", `cmd foo""bar`, []string{"cmd", "foobar"}},
		{"unquoted_escapes", `cmd a\ b c\td`, []string{"cmd", "a b", "ctd"}},
		{"double_quoted_escapes", `cmd "a\tb" "a\"b" "a\\b" "a\$b"`, []string{"cmd", `a\tb`, `a"b`, `a\b`, `a\$b`}},
		{"single_quoted_escapes", `cmd 'a\tb' 'a\b'`, []string{"cmd", `a\tb`, `a\b`}},
		{"shell_operators_literal", "cmd a)b (c) a;b a|b #tag", []string{"cmd", "a)b", "(c)", "a;b", "a|b", "#tag"}},
		{"whitespace_only", "   \t\n  ", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseDirectCommand(test.line)
			if err != nil {
				t.Fatalf("parseDirectCommand(%q) error = %v", test.line, err)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("parseDirectCommand(%q) = %q, want %q", test.line, got, test.want)
			}
		})
	}

	for _, invalid := range []string{
		"cmd 'unterminated",
		`cmd "unterminated`,
		`cmd trailing\`,
		`cmd "trailing\`,
	} {
		if got, err := parseDirectCommand(invalid); err == nil {
			t.Fatalf("parseDirectCommand(%q) = %q, want error", invalid, got)
		}
	}
}

func TestDirectCommandArgvPreservesRedirectionAndEmptyArgs(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "project.yaml")
	if err := os.WriteFile(workspace, []byte("session_name: sample\nwindows:\n  - panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "recorded.txt")
	recorder := filepath.Join(dir, "record.sh")
	script := "#!/bin/sh\n: > " + strconv.Quote(record) + "\nfor a in \"$@\"; do\n  printf 'arg:%s\\n' \"$a\" >> " + strconv.Quote(record) + "\ndone\nexit \"${RECORD_EXIT:-0}\"\n"
	if err := os.WriteFile(recorder, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	readRecorded := func(t *testing.T) []string {
		t.Helper()
		data, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		got := make([]string, 0, len(lines))
		for _, line := range lines {
			arg, ok := strings.CutPrefix(line, "arg:")
			if !ok {
				t.Fatalf("unexpected recorder line %q in %q", line, string(data))
			}
			got = append(got, arg)
		}
		return got
	}

	for _, tc := range []struct {
		name string
		args string
		want []string
	}{
		{"unquoted_redirection", "first 10<input last", []string{"first", "10<input", "last"}},
		{"quoted_redirection", "first '10<input' last", []string{"first", "10<input", "last"}},
		{"empty_argument", `first "" last`, []string{"first", "", "last"}},
	} {
		t.Run("edit/"+tc.name, func(t *testing.T) {
			_ = os.Remove(record)
			t.Setenv("RECORD_EXIT", "0")
			t.Setenv("EDITOR", recorder+" "+tc.args)
			code, _, diagnostic := invoke(t, "edit", workspace, "--json")
			if code != 0 || diagnostic != "" {
				t.Fatalf("edit failed: code=%d diagnostic=%q", code, diagnostic)
			}
			want := append(slices.Clone(tc.want), workspace)
			if got := readRecorded(t); !slices.Equal(got, want) {
				t.Fatalf("edit argv = %q, want %q", got, want)
			}
		})

		t.Run("before_script/"+tc.name, func(t *testing.T) {
			_ = os.Remove(record)
			t.Setenv("RECORD_EXIT", "23")
			doc, err := json.Marshal(document{
				"session_name":  "sample",
				"before_script": recorder + " " + tc.args,
				"windows":       []any{document{"panes": []any{nil}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			docPath := filepath.Join(dir, "before-"+tc.name+".json")
			if err := os.WriteFile(docPath, doc, 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, diagnostic := invoke(t, "load", docPath, "-d", "--yes", "--json")
			if code != 1 || !strings.Contains(diagnostic, "script_failed") {
				t.Fatalf("load before_script: code=%d out=%q diagnostic=%q", code, out, diagnostic)
			}
			if got := readRecorded(t); !slices.Equal(got, tc.want) {
				t.Fatalf("before_script argv = %q, want %q", got, tc.want)
			}
		})
	}

	t.Setenv("EDITOR", recorder+" 'unterminated")
	code, out, diagnostic := invoke(t, "edit", workspace, "--json")
	if code != 2 || out != "" || !strings.Contains(diagnostic, "EDITOR") {
		t.Fatalf("malformed EDITOR: code=%d out=%q diagnostic=%q", code, out, diagnostic)
	}
}
