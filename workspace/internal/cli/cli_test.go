package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

func invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, diagnostic bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(""), &out, &diagnostic)
	return code, out.String(), diagnostic.String()
}

func TestInvalidInvocationPrecedesBackend(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{
		{"--json"},
		{"--json=1", "import", "teamocil"},
		{"--ndjson=TRUE", "load"},
		{"--json", "import", "teamocil"},
		{"import", "tmuxinator", "--ndjson"},
		{"load", "x", "-2", "-8", "--json"},
		{"load", "x", "--unknown", "--json"},
		{"--json", "search"},
		{"--json", "search", "-f", "missing", "x"},
		{"--color", "invalid", "ls", "--json"},
		{"freeze", "-f", "xml", "--json"},
		{"shell", "--pdb", "--code", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, out, diagnostic := invoke(t, args...)
			if code != 2 || out != "" || !json.Valid([]byte(diagnostic)) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out, diagnostic)
			}
			if strings.Contains(diagnostic, "executable") {
				t.Fatal("backend was reached before usage validation")
			}
		})
	}
}

func TestJSONExtensionUsesJSONSyntax(t *testing.T) {
	for _, test := range []struct{ name, input string }{
		{"yaml", "session_name: yaml\nwindows: []\n"},
		{"multiple values", `{ "session_name": "first" } { "session_name": "second" }`},
		{"trailing data", `{"session_name":"demo"} garbage`},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.json")
			if err := os.WriteFile(path, []byte(test.input), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, diagnostic := invoke(t, "convert", path, "--json")
			if code != 1 || out != "" || !strings.Contains(diagnostic, "invalid_workspace") {
				t.Fatalf("convert invalid JSON %q: %d %q %q", test.input, code, out, diagnostic)
			}
		})
	}
}

func TestValidateSharesLoadStructureWithoutExecuting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("LIBTMUX_TMUX_BIN", filepath.Join(dir, "missing-tmux"))
	marker := filepath.Join(dir, "helper-ran")
	for _, test := range []struct{ name, fields, want string }{
		{"omitted windows", "", "windows must be a nonempty sequence"},
		{"null windows", "windows: null\n", "windows must be a nonempty sequence"},
		{"empty windows", "windows: []\n", "windows must be a nonempty sequence"},
		{"boolean windows", "windows: true\n", "windows must be a nonempty sequence"},
		{"mixed window items", "windows: [{window_name: valid}, null]\n", "window 1 must be a mapping"},
		{"short layout", "windows: [{layout: 'b25d,80x24,0,0,0', panes: [null, null]}]\n", "fewer cells"},
		{"unwrapped command", "windows: [{panes: [{cmd: run}]}]\n", `unknown field "cmd"`},
		{"omitted panes", "windows: [{}]\n", ""},
		{"null panes", "windows: [{panes: null}]\n", ""},
		{"empty panes", "windows: [{panes: []}]\n", ""},
		{"mapped command", "windows: [{panes: [{shell_command: {cmd: run, enter: false}}]}]\n", ""},
		{"delegated null panes", "plugins: [test.Plugin]\nwindows: [{panes: null}]\n", "panes must be omitted or a sequence for tmuxp"},
		{"plugin with empty panes", "plugins: [test.Plugin]\nwindows: [{panes: []}]\n", "classic builder requires at least one pane"},
		{"named classic with empty panes", "workspace_builder: classic\nwindows: [{panes: []}]\n", "classic builder requires at least one pane"},
		{"custom builder with empty panes", "workspace_builder: example:Builder\nwindows: [{panes: []}]\n", ""},
		{"delegated omitted panes", "plugins: [test.Plugin]\nwindows: [{}]\n", ""},
		{"delegated blank pane", "plugins: [test.Plugin]\nwindows: [{panes: [null]}]\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.yaml")
			content := "session_name: example\nbefore_script: /bin/touch " + marker + "\n" + test.fields
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, diagnostic := invoke(t, "validate", "--json", path)
			if test.want == "" {
				if code != 0 || diagnostic != "" || !strings.Contains(out, `"status":"ok"`) {
					t.Errorf("validate accepted structure: %d %q %q", code, out, diagnostic)
				}
				return
			}
			loadCode, loadOut, loadDiagnostic := invoke(t, "load", "-d", "--json", path)
			var failureRecord failure
			if code != 1 || loadCode != code || out != "" || loadOut != "" || json.Unmarshal([]byte(diagnostic), &failureRecord) != nil || !strings.Contains(failureRecord.Message, test.want) || loadDiagnostic != diagnostic {
				t.Errorf("want shared failure %q: validate %d %q %q, load %d %q %q", test.want, code, out, diagnostic, loadCode, loadOut, loadDiagnostic)
			}
			if code, _, diagnostic := invoke(t, "convert", "--json", path); code != 0 || diagnostic != "" {
				t.Errorf("convert should still read the document: %d %q", code, diagnostic)
			}
		})
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("validation ran the helper: %v", err)
	}
}

func TestValidateNDJSONWithoutTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("LIBTMUX_TMUX_BIN", filepath.Join(dir, "missing-tmux"))
	if err := os.WriteFile(filepath.Join(dir, "project.yaml"), []byte("session_name: demo\nwindows: [{}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "validate", "--ndjson", "~/project.yaml")
	const want = `{"command":"validate","path":"~/project.yaml","schema_version":1,"status":"ok","warnings":null}` + "\n"
	if code != 0 || out != want || diagnostic != "" {
		t.Fatalf("validate --ndjson: got %d %q %q, want 0 %q and no diagnostic", code, out, diagnostic, want)
	}
}

func TestMachineCompletionEnvelope(t *testing.T) {
	code, out, diagnostic := invoke(t, "--json", "--generate-completion", "bash")
	if code != 0 || !json.Valid([]byte(out)) || diagnostic != "" {
		t.Fatalf("machine completion: %d %q %q", code, out, diagnostic)
	}
}

// TestVersionReportsItsOwnVersion checks --version prints "tmux-workspace
// <version>" with go's own version, as every port does.
func TestVersionReportsItsOwnVersion(t *testing.T) {
	code, out, diagnostic := invoke(t, "--version")
	if code != 0 || diagnostic != "" {
		t.Fatalf("--version: %d %q %q", code, out, diagnostic)
	}
	first, _, _ := strings.Cut(out, "\n")
	if first != "tmux-workspace "+Version {
		t.Fatalf("--version first line = %q, want %q", first, "tmux-workspace "+Version)
	}
	if strings.Contains(first, "(Go)") {
		t.Fatalf("--version first line still carries the port label: %q", first)
	}
	// cxx, java, rs and swift all print a bare semantic version. Go build
	// metadata is always v-prefixed, so without trimming it this port is the
	// only one that reads "v0.0.1" where its siblings read "0.0.1".
	if !regexp.MustCompile(`^tmux-workspace [0-9]+\.[0-9]+\.[0-9]+`).MatchString(first) {
		t.Fatalf("--version first line = %q, want a bare tmux-workspace <major>.<minor>.<patch>", first)
	}
	code, machine, diagnostic := invoke(t, "--version", "--json")
	if code != 0 || diagnostic != "" {
		t.Fatalf("--version --json: %d %q %q", code, machine, diagnostic)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(machine), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope["version"] != Version {
		t.Fatalf("--version --json version = %v, want %q", envelope["version"], Version)
	}
}

func TestInactiveProgressEnvironmentDoesNotRejectLoad(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	missing := filepath.Join(t.TempDir(), "absent.yaml")
	for _, mode := range []string{"", "--json", "--ndjson"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"load", "-d", missing}
			if mode != "" {
				args = append(args, mode)
			}
			t.Setenv("TMUXP_PROGRESS_LINES", "")
			wantCode, wantOut, wantError := invoke(t, args...)
			for _, invalid := range []string{"not-an-integer", "-2"} {
				t.Setenv("TMUXP_PROGRESS_LINES", invalid)
				code, out, diagnostic := invoke(t, args...)
				if code != wantCode || out != wantOut || diagnostic != wantError {
					t.Errorf("inactive progress %q: got %d %q %q; want %d %q %q", invalid, code, out, diagnostic, wantCode, wantOut, wantError)
				}
			}
		})
	}
}

func TestExplicitInvalidProgressLinesStillRejectLoad(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	code, out, diagnostic := invoke(t, "load", "-d", "--json", "--progress-lines=-2", "absent.yaml")
	if code != 2 || out != "" || !strings.Contains(diagnostic, "progress-lines must") {
		t.Fatalf("explicit progress validation: %d %q %q", code, out, diagnostic)
	}
}

func TestInvalidSizePrecedesWorkspaceAndBackend(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TMUXP_DEFAULT_COLUMNS", "invalid")
	code, out, diagnostic := invoke(t, "load", "-d", "--json", "absent.yaml")
	if code != 2 || out != "" || !strings.Contains(diagnostic, "TMUXP_DEFAULT_COLUMNS") {
		t.Fatalf("size validation: %d %q %q", code, out, diagnostic)
	}
}

func TestLegacyColorsPrecedeWorkspaceAndBackend(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, flag := range []string{"-8", "--88-colors"} {
		for _, mode := range []string{"", "--json", "--ndjson"} {
			args := []string{"load", "absent.yaml", "also-absent.yaml", "-d", flag}
			if mode != "" {
				args = append(args, mode)
			}
			code, out, diagnostic := invoke(t, args...)
			if code != 2 || out != "" || !strings.Contains(diagnostic, "88-color") || !strings.Contains(diagnostic, "3.3a+") || (mode != "" && !json.Valid([]byte(diagnostic))) {
				t.Errorf("legacy colors %v: %d %q %q", args, code, out, diagnostic)
			}
		}
	}
}

func TestMalformedBeforeScriptPrecedesBackend(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	for _, script := range []string{"printf 'unterminated", "   "} {
		doc := document{"session_name": "invalid", "before_script": script, "windows": []any{document{"panes": []any{nil}}}}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "invalid.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, diagnostic := invoke(t, "load", path, "-d", "--json")
		if code != 1 || out != "" || !json.Valid([]byte(diagnostic)) || !strings.Contains(diagnostic, "before_script") {
			t.Errorf("script %q reached backend: %d %q %q", script, code, out, diagnostic)
		}
	}
}

func TestMalformedLayoutInLaterInputPrecedesBackend(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	first := filepath.Join(dir, "first.json")
	second := filepath.Join(dir, "second.json")
	for path, content := range map[string]string{
		first:  `{"session_name":"first","windows":[{"panes":[null]}]}`,
		second: `{"session_name":"second","windows":[{"layout":"32d2,80x24,0,0{}","panes":[null]}]}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--json", first, second)
	if code == 0 || out != "" || !strings.Contains(diagnostic, "layout") || strings.Contains(diagnostic, "executable") {
		t.Fatalf("layout must fail before backend resolution: %d %q %q", code, out, diagnostic)
	}
}

func TestBridgeAppendScriptPrecedesRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("TMUX_WORKSPACE_PYTHON", filepath.Join(t.TempDir(), "missing-python"))
	for field, value := range map[string]string{"plugins": `["example.Plugin"]`, "workspace_builder": `"example.Builder"`} {
		path := filepath.Join(t.TempDir(), "unsafe.json")
		content := `{"session_name":"unsafe","before_script":"false","windows":[{"panes":[null]}],"` + field + `":` + value + `}`
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, diagnostic := invoke(t, "load", path, "--append", "--json")
		if code != 2 || out != "" || !strings.Contains(diagnostic, "usage") || !strings.Contains(diagnostic, "before_script") {
			t.Errorf("%s reached runtime: %d %q %q", field, code, out, diagnostic)
		}
	}
}

func TestAppendResolvesItsServerBeforeThePreflight(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	directory := t.TempDir()
	path := filepath.Join(directory, "ambiguous.yaml")
	// An abbreviation whose meaning depends on the tmux version is what sends
	// the preflight to a daemon for an answer.
	if err := os.WriteFile(path, []byte("session_name: ambiguous\nwindows:\n- layout: main-h\n  panes: [blank, blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "--append", "-S", filepath.Join(directory, "absent.sock"), path)
	if code != 2 || out != "" || !strings.Contains(diagnostic, "--append requires TMUX") {
		t.Fatalf("append resolution: %d %q %q", code, out, diagnostic)
	}
}

func TestHelpWithoutTmux(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, path := range []string{"", "load", "ls", "search", "edit", "freeze", "convert", "validate", "import", "import teamocil", "import tmuxinator", "shell", "debug-info"} {
		args := append(strings.Fields(path), "--help")
		code, out, diagnostic := invoke(t, args...)
		if code != 0 || !strings.Contains(out, "Usage:") || diagnostic != "" {
			t.Fatalf("%v: %d %q %q", args, code, out, diagnostic)
		}
	}
}

// TestShellHelpDocumentsThePythonOverride checks --help names
// TMUX_WORKSPACE_PYTHON, the override every bridge failure recommends.
func TestShellHelpDocumentsThePythonOverride(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	code, out, diagnostic := invoke(t, "shell", "--help")
	if code != 0 || diagnostic != "" {
		t.Fatalf("shell --help: %d %q %q", code, out, diagnostic)
	}
	if !strings.Contains(out, "TMUX_WORKSPACE_PYTHON") {
		t.Fatalf("shell --help does not mention TMUX_WORKSPACE_PYTHON: %q", out)
	}
}

func TestConvertPreservesUnknownDocumentAndProtectsFile(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "workspace.yaml")
	if err := os.WriteFile(source, []byte("session_name: demo\nplugins: [example.Plugin]\nwindows: []\ncustom: {answer: 42}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "convert", source, "--json")
	if code != 0 || !json.Valid([]byte(out)) || diagnostic != "" || !strings.Contains(out, "answer") {
		t.Fatalf("%d %q %q", code, out, diagnostic)
	}
	destination := filepath.Join(dir, "workspace.json")
	if err := os.WriteFile(destination, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, diagnostic = invoke(t, "convert", source, "--save-to", destination, "--yes", "--json")
	content, err := os.ReadFile(destination)
	if err != nil || code != 1 || string(content) != "untouched" || !json.Valid([]byte(diagnostic)) {
		t.Fatalf("overwrite protection: %d %q %q %v", code, content, diagnostic, err)
	}
}

func TestConvertPreservesJSONNumbers(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "workspace.json")
	const input = `{"session_name":"demo","windows":[{"window_index":2,"panes":[null]}],
		"x-id":9007199254740993,"x-prev":9007199254740991,"x-text":"9007199254740993",
		"x-nested":[18446744073709551615,{"negative":-9223372036854775807,"fraction":0.125,
		"unsigned_wide":18446744073709551617,"negative_wide":-9223372036854775809,
		"fraction_wide":9007199254740993.125,"exponent":1e400,"exponent_text":"1e400"}]}` + "\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, output string) {
		t.Helper()
		var got struct {
			ID      json.RawMessage   `json:"x-id"`
			Prev    json.RawMessage   `json:"x-prev"`
			Text    string            `json:"x-text"`
			Nested  []json.RawMessage `json:"x-nested"`
			Windows []struct {
				Index int `json:"window_index"`
			}
		}
		if err := json.Unmarshal([]byte(output), &got); err != nil {
			t.Fatal(err)
		}
		if string(got.ID) != "9007199254740993" {
			t.Errorf("x-id = %s, want 9007199254740993", got.ID)
		}
		if string(got.Prev) != "9007199254740991" || got.Text != "9007199254740993" {
			t.Errorf("controls: x-prev = %s, x-text = %q", got.Prev, got.Text)
		}
		if len(got.Windows) != 1 || got.Windows[0].Index != 2 {
			t.Errorf("windows = %+v, want window_index 2", got.Windows)
		}
		if len(got.Nested) != 2 {
			t.Fatalf("x-nested = %s, want two elements", got.Nested)
		}
		if got := string(got.Nested[0]); got != "18446744073709551615" {
			t.Errorf("x-nested[0] = %s, want 18446744073709551615", got)
		}
		var values map[string]json.RawMessage
		if err := json.Unmarshal(got.Nested[1], &values); err != nil {
			t.Fatal(err)
		}
		for _, field := range []struct{ name, want string }{
			{"negative", "-9223372036854775807"},
			{"fraction", "0.125"},
			{"unsigned_wide", "18446744073709551617"},
			{"negative_wide", "-9223372036854775809"},
			{"fraction_wide", "9007199254740993.125"},
			{"exponent", "1e400"},
			{"exponent_text", `"1e400"`},
		} {
			if got := string(values[field.name]); got != field.want {
				t.Errorf("%s = %s, want %s", field.name, got, field.want)
			}
		}
	}
	for _, format := range []string{"stdout", "json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			path := source
			if format != "stdout" {
				path = filepath.Join(dir, "saved."+format)
				code, out, diagnostic := invoke(t, "convert", source, "--json", "--workspace-format", format, "--save-to", path)
				if code != 0 || diagnostic != "" || !json.Valid([]byte(out)) {
					t.Fatalf("save %s: %d %q %q", format, code, out, diagnostic)
				}
			}
			if format == "json" {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				check(t, string(data))
				return
			}
			code, out, diagnostic := invoke(t, "convert", path, "--json")
			if code != 0 || diagnostic != "" {
				t.Fatalf("convert %s: %d %q %q", path, code, out, diagnostic)
			}
			check(t, out)
		})
	}
}

func TestConvertYAMLNumbersRespectAliasesAndMerges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.yaml")
	const input = `x-defaults: &defaults
  integer: 012
  fraction: &fraction 9007199254740993.125
  text: '9007199254740993.125'
x-merged:
  <<: *defaults
  integer: 0x10
  nested: [*fraction, *defaults]
`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "convert", path, "--json")
	var got map[string]json.RawMessage
	if code != 0 || diagnostic != "" || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("convert: %d %q %q", code, out, diagnostic)
	}
	const want = `{"fraction":9007199254740993.125,"integer":16,"nested":[9007199254740993.125,{"fraction":9007199254740993.125,"integer":10,"text":"9007199254740993.125"}],"text":"9007199254740993.125"}`
	if merged := string(got["x-merged"]); merged != want {
		t.Errorf("x-merged = %s, want %s", merged, want)
	}
}

func TestDocumentNumbersReachConvertAndList(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUXP_CONFIGDIR", dir)
	t.Chdir(dir)
	input := `x-values: [9_007_199_254_740_993.125, +9007199254740993.125, .9007199254740993125,
  18_446_744_073_709_551_617, 0x10000000000000001, 012, 0008., 1.e+04, 1e400, -0,
  ._123, ._5, 1e_400, 1_0e400, 0x_10000000000000001, .1_25, 1e_2,
  '0x10000000000000001', !!str 1e400, '_123']`
	const want = `[9007199254740993.125,9007199254740993.125,0.9007199254740993125,18446744073709551617,18446744073709551617,10,8.0,1.0e+04,1e400,-0,` +
		`"._123","._5","1e_400",10e400,18446744073709551617,0.125,1e2,"0x10000000000000001","1e400","_123"]`
	path := filepath.Join(dir, "digits.yaml")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, args ...string) {
		t.Helper()
		code, out, diagnostic := invoke(t, args...)
		if code != 0 || diagnostic != "" {
			t.Fatalf("%v: %d %s", args, code, diagnostic)
		}
		var doc struct {
			Values     json.RawMessage `json:"x-values"`
			Workspaces []struct {
				Config struct {
					Values json.RawMessage `json:"x-values"`
				} `json:"config"`
			} `json:"workspaces"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Workspaces) == 1 {
			doc.Values = doc.Workspaces[0].Config.Values
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, doc.Values); err != nil || compact.String() != want {
			t.Errorf("%v values = %s, want %s (error %v)", args, doc.Values, want, err)
		}
	}
	check(t, "convert", "--json", path)
	check(t, "ls", "--full", "--json")
	saved := filepath.Join(t.TempDir(), "saved.yaml")
	if code, _, diagnostic := invoke(t, "convert", path, "--json", "--workspace-format", "yaml", "--save-to", saved); code != 0 {
		t.Fatalf("save: %d %s", code, diagnostic)
	}
	check(t, "convert", "--json", saved)
}

func TestConvertClassifiesDestinationWriteFailures(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("LIBTMUX_TMUX_BIN", filepath.Join(dir, "missing-tmux"))
	source := filepath.Join(dir, "workspace.json")
	if err := os.WriteFile(source, []byte(`{"session_name":"demo","windows":[{"panes":[null]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	for _, test := range []struct {
		name, mode, path, want, failedPath string
		force                              bool
	}{
		{"missing parent", "--json", filepath.Join(dir, "missing", "out.yaml"), "output_failed", "missing", false},
		{"rename over directory", "--ndjson", directory, "output_failed", filepath.Base(directory), true},
		{"refused replacement", "--json", source, "destination_exists", filepath.Base(source), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := []string{"convert", test.mode, "--save-to", test.path, source}
			if test.force {
				args = append(args, "--force")
			}
			code, out, diagnostic := invoke(t, args...)
			var result failure
			if code != 1 || out != "" || json.Unmarshal([]byte(diagnostic), &result) != nil || result.Code != test.want {
				t.Fatalf("convert: %d %q %q, want %s", code, out, diagnostic, test.want)
			}
			if !strings.Contains(result.Message, test.failedPath) {
				t.Errorf("diagnostic omitted the failed path: %q", result.Message)
			}
		})
	}
	destination := filepath.Join(dir, "converted.yaml")
	code, out, diagnostic := invoke(t, "convert", "--json", "--save-to", destination, source)
	if code != 0 || !json.Valid([]byte(out)) || diagnostic != "" {
		t.Fatalf("save: %d %q %q", code, out, diagnostic)
	}
	if data, err := os.ReadFile(destination); err != nil || !strings.Contains(string(data), "session_name: demo") {
		t.Fatalf("saved document: %s, %v", data, err)
	}
}

func TestPublishedWorkspaceCarriesTheExpectedMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.yaml")
	if err := atomicWrite(path, []byte("session_name: first\n"), false); err != nil {
		t.Fatal(err)
	}
	want := os.FileMode(0o666) &^ processUmask()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != want {
		t.Fatalf("new workspace mode %v; want %v (%v)", info.Mode().Perm(), want, err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(path, []byte("session_name: second\n"), true); err != nil {
		t.Fatal(err)
	}
	if info, err = os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("replacement changed the mode to %v (%v)", info.Mode().Perm(), err)
	}
}

func TestHomeExpansionKeepsTrailingElements(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WORKSPACE_LEAF", "leaf")
	for _, test := range []struct{ value, want string }{
		{"~", home},
		{"~/", home},
		{"~/projects", filepath.Join(home, "projects")},
		{"~/projects/~", filepath.Join(home, "projects", "~")},
		{"~/~", filepath.Join(home, "~")},
		{"~/projects/$WORKSPACE_LEAF", filepath.Join(home, "projects", "leaf")},
		{"relative/~", "relative/~"},
	} {
		if got := expand(test.value); got != test.want {
			t.Errorf("expand(%q) = %q; want %q", test.value, got, test.want)
		}
	}
}

func TestPublishWorkspaceProtectsRacingDestination(t *testing.T) {
	dir := t.TempDir()
	temporary := filepath.Join(dir, "temporary")
	destination := filepath.Join(dir, "workspace.yaml")
	if err := os.WriteFile(temporary, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("winner"), 0o600); err != nil {
		t.Fatal(err)
	}
	var result *failure
	if err := publishWorkspace(temporary, destination, false); !errors.As(err, &result) || result.Code != "destination_exists" {
		t.Errorf("publish over a competing file: %v", err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "winner" {
		t.Fatalf("competing file changed: %q, %v", got, err)
	}
	if err := publishWorkspace(temporary, filepath.Join(dir, "available.yaml"), false); err != nil {
		t.Fatalf("publish to an available path: %v", err)
	}
}

func TestCaptureDestinationStaysInTheWorkspaceDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	directory := filepath.Join(home, ".tmuxp")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	capture := func(name string) error {
		r := &invocation{ctx: t.Context(), in: strings.NewReader(""), out: io.Discard, err: io.Discard}
		return r.documentResult(&options{yes: true, quiet: true}, document{"session_name": name}, "", "yaml", nil)
	}
	for _, name := range []string{"", ".", "..", "../../escape", "nested/name", `back\slash`, "title\x1b]2;x\a"} {
		var specific *failure
		if err := capture(name); !errors.As(err, &specific) || specific.Code != "usage" {
			t.Errorf("session name %q derived a destination: %v", name, err)
		}
	}
	if err := capture("$HOME"); err != nil {
		t.Fatal(err)
	}
	if !isFile(filepath.Join(directory, "$HOME.yaml")) {
		t.Error("a plain session name did not publish into the workspace directory")
	}
}

func TestDocumentRejectsTrailingYAML(t *testing.T) {
	_, _, err := decodeDocument([]byte("session_name: first\n---\nsession_name: second\n"))
	if err == nil {
		t.Fatal("accepted a silently discarded YAML document")
	}
}

func TestNormalizeShorthandAndCommandState(t *testing.T) {
	doc, _, err := decodeDocument([]byte("session_name: example\nshell_command_before: echo root\nwindows:\n- window_shell: /bin/sh\n  panes:\n  - pane\n  - [echo one, echo two]\n  - shell_command:\n    - {cmd: first, sleep_after: 0.2, enter: false}\n    - second\n    - {cmd: third, sleep_after: 0, enter: true}\n    - fourth\n"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := normalize(doc, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	panes := plan.Windows[0].Panes
	if len(panes[0].Commands) != 1 || len(panes[1].Commands) != 3 || panes[1].Shell != "/bin/sh" || !panes[1].SuppressHistory {
		t.Fatalf("bad shorthand/inheritance: %+v", panes)
	}
	commands := panes[2].Commands
	if commands[2].Enter || commands[2].SleepAfter == 0 || !commands[4].Enter || commands[4].SleepAfter != 0 {
		t.Fatalf("command state did not carry/reset: %+v", commands)
	}
}

func TestNormalizeExtensionSelection(t *testing.T) {
	for _, test := range []struct {
		name, field string
		bridge      bool
	}{
		{"ordinary", "", false},
		{"empty-plugins", "plugins: []", false},
		{"builder-paths", "workspace_builder_paths: ['.']", false},
		{"plugin", "plugins: [example.Plugin]", true},
		{"builder", "workspace_builder: example.Builder\nworkspace_builder_paths: ['.']", true},
		{"malformed-plugins", "plugins: invalid", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, _, err := decodeDocument([]byte("session_name: example\nbefore_script: /bin/echo native\nwindows: [{panes: [blank]}]\n" + test.field + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := normalize(doc, t.TempDir())
			if err != nil || plan.Bridge != test.bridge {
				t.Fatalf("bridge=%t want=%t: %v", plan.Bridge, test.bridge, err)
			}
			if !test.bridge && (len(plan.BeforeScript) != 2 || plan.BeforeScript[0] != "/bin/echo" || plan.BeforeScript[1] != "native") {
				t.Fatalf("native before_script was not normalized: %v", plan.BeforeScript)
			}
		})
	}
}

func TestMissingPanesCreatesBlankPane(t *testing.T) {
	plan, err := normalize(document{"session_name": "minimal", "windows": []any{document{"window_name": "shell"}}}, t.TempDir())
	if err != nil || len(plan.Windows) != 1 || len(plan.Windows[0].Panes) != 1 {
		t.Fatalf("missing panes: %+v %v", plan, err)
	}
}

// TestPaneReadinessTimeoutIsQuietByDefault covers the pane-readiness
// question: tmuxp's own _wait_for_pane_ready logs a missed deadline at debug
// level, never as a user-facing warning, because concurrent pane creation
// occasionally outrunning a 2-second shell-prompt wait is expected, not a
// misconfiguration. pane_readiness_timeout now matches that by requiring
// --log-level info or debug before it reaches NDJSON or stderr; an unrelated
// warning code stays visible at the default level.
func TestPaneReadinessTimeoutIsQuietByDefault(t *testing.T) {
	for _, test := range []struct {
		name, logLevel string
		wantRecord     bool
	}{
		{"default", "", false},
		{"warning", "warning", false},
		{"info", "info", true},
		{"debug", "debug", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			r := &invocation{ctx: t.Context(), out: &out, err: io.Discard, ndjson: true, command: "load", logLevel: test.logLevel}
			data := map[string]any{"code": "pane_readiness_timeout", "message": "pane prompt did not move the cursor within two seconds"}
			if err := r.event("warning", data); err != nil {
				t.Fatal(err)
			}
			if got := out.Len() > 0; got != test.wantRecord {
				t.Fatalf("logLevel=%q wrote a record=%v, want %v: %q", test.logLevel, got, test.wantRecord, out.String())
			}
		})
	}
	var out bytes.Buffer
	r := &invocation{ctx: t.Context(), out: &out, err: io.Discard, ndjson: true, command: "load"}
	data := map[string]any{"code": "some_other_condition", "message": "unrelated"}
	if err := r.event("warning", data); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("an unrelated warning must stay visible at the default log level")
	}
}

// errorCode decodes the {"code":...} envelope --json/--ndjson write to
// stderr on failure.
func errorCode(t *testing.T, diagnostic string) string {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal([]byte(diagnostic), &envelope); err != nil {
		t.Fatalf("invalid error envelope %q: %v", diagnostic, err)
	}
	code, _ := envelope["code"].(string)
	return code
}

// TestLoadErrorCodes checks the machine error codes that need no live tmux
// server; session_not_found is covered in the integration package.
func TestLoadErrorCodes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	tests := []struct {
		name, content, code string
		named               bool
	}{
		{"missing-file", "", "workspace_not_found", true},
		{"malformed-document", "a: [\n", "invalid_workspace", false},
		// The outer loop wraps normalize's error with the failing input's
		// path (privatePath(path)+": "+message); that prefix must survive
		// turning the inner error into a *failure, not just get replaced by
		// its bare, unprefixed message.
		{"unsupported-key", "session_name: x\nbogus: 1\nwindows:\n- panes: [null]\n", "unsupported_key", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(dir, test.name+".yaml")
			if test.content != "" {
				if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code, out, diagnostic := invoke(t, "load", "-d", "--json", path)
			if code != 1 || out != "" {
				t.Fatalf("%s: %d %q %q", test.name, code, out, diagnostic)
			}
			if got := errorCode(t, diagnostic); got != test.code {
				t.Fatalf("%s: code = %q, want %q (%s)", test.name, got, test.code, diagnostic)
			}
			if test.named && !strings.Contains(diagnostic, filepath.Base(path)) {
				t.Fatalf("%s: error dropped the path: %s", test.name, diagnostic)
			}
		})
	}
}

// TestErrorEnvelopeCarriesSchemaVersion: every stderr error record is
// {"schema_version":1,"code":...,"message":...}, not just
// {"code":...,"message":...}.
func TestErrorEnvelopeCarriesSchemaVersion(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, _, diagnostic := invoke(t, "load", "-d", "--json", filepath.Join(t.TempDir(), "missing.yaml"))
	var envelope map[string]any
	if err := json.Unmarshal([]byte(diagnostic), &envelope); err != nil {
		t.Fatalf("invalid error envelope %q: %v", diagnostic, err)
	}
	if version, ok := envelope["schema_version"].(float64); !ok || version != 1 {
		t.Fatalf("schema_version = %v, want 1 (%s)", envelope["schema_version"], diagnostic)
	}
}

// TestLoadReportsTmuxUnavailableWhenExecutableMissing: a missing tmux
// executable must report tmux_unavailable, not the generic code serverFor's
// raw "resolve tmux executable" error fell through to.
func TestLoadReportsTmuxUnavailableWhenExecutableMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "ok.yaml")
	if err := os.WriteFile(path, []byte("session_name: ok\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--yes", "--json", path)
	if code != 1 || out != "" {
		t.Fatalf("%d %q %q", code, out, diagnostic)
	}
	if got := errorCode(t, diagnostic); got != "tmux_unavailable" {
		t.Fatalf("code = %q, want tmux_unavailable (%s)", got, diagnostic)
	}
	for _, leaked := range []string{"resolve tmux executable", "exec:"} {
		if strings.Contains(diagnostic, leaked) {
			t.Fatalf("message carries implementation wording %q: %s", leaked, diagnostic)
		}
	}
}

// TestPromptClassifiesUnansweredInputAsUsage: a confirmation that is needed
// but impossible -- no terminal, no answer on stdin -- says the invocation
// asked for something it cannot get, same as any other invocation mistake.
// Every command that prompts routes through this one method, so it is
// tested directly rather than through a specific command.
func TestPromptClassifiesUnansweredInputAsUsage(t *testing.T) {
	var out bytes.Buffer
	r := &invocation{ctx: t.Context(), in: strings.NewReader(""), err: &out}
	_, err := r.prompt("Freeze session (y/n)", "n")
	var specific *failure
	if !errors.As(err, &specific) || specific.Code != "usage" || specific.Exit != 2 {
		t.Fatalf("prompt without input = %v, want usage exit 2", err)
	}
}

// TestLoadInvalidLayoutReportsInvalidWorkspace: an unusable layout name is a
// defect in the document, caught before any tmux call, so machine output
// classifies it with the rest of the document refusals rather than under a
// code of its own.
func TestLoadInvalidLayoutReportsInvalidWorkspace(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "layout.yaml")
	if err := os.WriteFile(path, []byte("session_name: layout\nwindows:\n- panes: [blank]\n- layout: definitely-not-a-layout\n  panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--yes", "--json", path)
	if code != 1 || out != "" {
		t.Fatalf("%d %q %q", code, out, diagnostic)
	}
	if got := errorCode(t, diagnostic); got != "invalid_workspace" {
		t.Fatalf("code = %q, want invalid_workspace (%s)", got, diagnostic)
	}
}

// TestLoadRefusalNamesTheLine: the position has to survive the wrap that adds
// the input's path and the classification the machine envelope carries, or
// only the parser's own tests ever see it.
func TestLoadRefusalNamesTheLine(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "layout.yaml")
	document := "session_name: layout\nwindows:\n  - window_name: one\n    panes: [blank]\n  - window_name: two\n    layout: definitely-not-a-layout\n    panes: [blank]\n"
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--yes", "--json", path)
	if code != 1 || out != "" {
		t.Fatalf("%d %q %q", code, out, diagnostic)
	}
	if !strings.Contains(diagnostic, "line 6:") {
		t.Fatalf("refusal does not name the line the layout is on: %s", diagnostic)
	}
}

// TestLoadRefusalReportsEveryWindow: several problems have to survive the
// classification the machine envelope carries. A consumer that reads the
// code and the message must see all of them, not the first.
func TestLoadRefusalReportsEveryWindow(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "broken.yaml")
	document := "session_name: broken\n" +
		"windows:\n" +
		"  - window_name: one\n" +
		"    layout: definitely-not-a-layout\n" +
		"    panes: [blank]\n" +
		"  - window_name: two\n" +
		"    shell_command_befor: oops\n" +
		"    panes: [blank]\n"
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--yes", "--json", path)
	if code != 1 || out != "" {
		t.Fatalf("%d %q %q", code, out, diagnostic)
	}
	for _, want := range []string{"line 4:", "line 7:"} {
		if !strings.Contains(diagnostic, want) {
			t.Fatalf("refusal does not carry %q: %s", want, diagnostic)
		}
	}
}

// TestPromptDefaultShowsTheDisplayHintNotTheBareFallback: a binary choice
// shows the default's case, "[Y/n]", naming both options, rather than a
// plain prompt's bracket repeating the bare default alone.
func TestPromptDefaultShowsTheDisplayHintNotTheBareFallback(t *testing.T) {
	var errOut bytes.Buffer
	r := &invocation{ctx: t.Context(), in: strings.NewReader("\n"), err: &errOut}
	answer, err := r.promptDefault("Attach?", "Y/n", "y")
	if err != nil || answer != "y" || !strings.Contains(errOut.String(), "[Y/n]") {
		t.Fatalf("promptDefault = %q, %v, prompt %q, want y and [Y/n] shown", answer, err, errOut.String())
	}
}

// fakeOldTmux puts a tmux 3.2a daemon on PATH, answering the version probe
// the way tmux does, and a Python that records every invocation, so a test can
// see whether a child ran.
func fakeOldTmux(t *testing.T) (pythonLog string) {
	t.Helper()
	directory := t.TempDir()
	tmuxScript := `#!/bin/sh
for argument in "$@"; do
  case $argument in
    -V) echo 'tmux 3.2a'; exit 0 ;;
    libtmux-version-*) probe=$argument ;;
  esac
done
if [ -n "$probe" ]; then
  marker=${probe%%'#{'*}
  case $probe in
    *'#{q:version}'*'#{q:pid}'*) record='3.2a|123|456|/tmp/fixture.sock=' ;;
    *) record='123|456|3.2a|/tmp/fixture.sock=' ;;
  esac
  echo "unknown command: ${marker}${record}" >&2
  exit 1
fi
echo 'the daemon must not be reached' >&2
exit 1
`
	pythonLog = filepath.Join(directory, "python.log")
	pythonScript := "#!/bin/sh\necho \"$@\" >> " + pythonLog + "\nexit 0\n"
	for name, script := range map[string]string{"tmux": tmuxScript, "python-fixture": pythonScript} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", directory)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("TMUX_WORKSPACE_PYTHON", filepath.Join(directory, "python-fixture"))
	return pythonLog
}

// The shell and the Python bridge run their own tmux, so a tmux below the
// floor is refused before either child starts.
func TestPythonChildrenAreNotStartedWithATmuxBelowTheFloor(t *testing.T) {
	bridge := filepath.Join(t.TempDir(), "bridge.json")
	if err := os.WriteFile(bridge, []byte(`{"session_name":"bridge","windows":[{"panes":[null]}],"plugins":["example.Plugin"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"shell":       {"shell", "--json"},
		"bridge load": {"load", "-d", "--yes", "--json", bridge},
	} {
		t.Run(name, func(t *testing.T) {
			pythonLog := fakeOldTmux(t)
			code, out, diagnostic := invoke(t, args...)
			if code != 1 || out != "" {
				t.Fatalf("%d %q %q, want a refusal", code, out, diagnostic)
			}
			if got := errorCode(t, diagnostic); got != "tmux_unsupported" {
				t.Fatalf("code = %q, want tmux_unsupported (%s)", got, diagnostic)
			}
			for _, want := range []string{"installed 3.2a", "upgrade tmux and restart its server"} {
				if !strings.Contains(diagnostic, want) {
					t.Fatalf("diagnostic %q lacks %q", diagnostic, want)
				}
			}
			if _, err := os.Stat(pythonLog); !os.IsNotExist(err) {
				contents, _ := os.ReadFile(pythonLog)
				t.Fatalf("a Python child started: %s", contents)
			}
		})
	}
}

// A refused tmux reaches the user as itself, with its remedy, from every
// command that reads or builds, in text and JSON output: not as a missing
// session or a generic tmux failure.
func TestRefusedTmuxIsNamedByEveryCommand(t *testing.T) {
	fakeOldTmux(t)
	path := filepath.Join(t.TempDir(), "w.yaml")
	if err := os.WriteFile(path, []byte("session_name: refused\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"load json":   {"load", "-d", "--yes", "--json", path},
		"load text":   {"load", "-d", "--yes", path},
		"freeze json": {"freeze", "--json", "any"},
		"freeze text": {"freeze", "--save-to", filepath.Join(t.TempDir(), "out.yaml"), "any"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, diagnostic := invoke(t, args...)
			text := out + diagnostic
			if code != 1 {
				t.Fatalf("exit %d: %s", code, text)
			}
			for _, want := range []string{"installed 3.2a", "require 3.3a", "upgrade tmux and restart its server"} {
				if !strings.Contains(text, want) {
					t.Fatalf("output lacks %q: %s", want, text)
				}
			}
			if strings.Contains(text, "session_not_found") || strings.Contains(text, "tmux_failed") {
				t.Fatalf("a refused tmux was reported as another failure: %s", text)
			}
			if strings.Contains(name, "json") && !strings.Contains(text, "tmux_unsupported") {
				t.Fatalf("JSON output lacks the tmux_unsupported code: %s", text)
			}
		})
	}
}

// A load against a refused tmux sent nothing, so it reports the refusal under
// its own code and the error status, never effects it did not create. The
// append path fails resolving the current session and the detached path
// fails checking for an existing one; both are covered.
func TestLoadAgainstARefusedTmuxIsANoEffectRefusal(t *testing.T) {
	fakeOldTmux(t)
	socket := filepath.Join(t.TempDir(), "fixture.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", socket+",123,0")
	t.Setenv("TMUX_PANE", "%0")
	path := filepath.Join(t.TempDir(), "w.yaml")
	if err := os.WriteFile(path, []byte("session_name: refused\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"append":   {"--json", "load", "--append", "-S", socket, path},
		"detached": {"--json", "load", "-d", "--yes", "-S", socket, path},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, diagnostic := invoke(t, args...)
			text := out + diagnostic
			if code != 1 {
				t.Fatalf("exit %d: %s", code, text)
			}
			if got := errorCode(t, diagnostic); got != "tmux_unsupported" {
				t.Fatalf("code = %q, want tmux_unsupported: %s", got, text)
			}
			var envelope struct {
				Result *struct {
					Status string `json:"status"`
				} `json:"result"`
			}
			if err := json.Unmarshal([]byte(diagnostic), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Result != nil && envelope.Result.Status != "error" {
				t.Fatalf("status = %q, want error: %s", envelope.Result.Status, text)
			}
			if name == "detached" && envelope.Result == nil {
				t.Fatalf("a load that reached the build loop reports no result: %s", text)
			}
			if strings.Contains(text, "retained") {
				t.Fatalf("a refusal that sent nothing reports retained effects: %s", text)
			}
			if !strings.Contains(text, "upgrade tmux and restart its server") {
				t.Fatalf("output lacks the remedy: %s", text)
			}
		})
	}
}

// fakeBrokenProbeTmux puts a tmux 3.3a on PATH whose version probe fails the
// way an aliased run-shell does: neither a report nor a refusal.
func fakeBrokenProbeTmux(t *testing.T) {
	t.Helper()
	directory := t.TempDir()
	script := `#!/bin/sh
for argument in "$@"; do
  case $argument in
    -V) echo 'tmux 3.3a'; exit 0 ;;
    libtmux-version-*) echo 'display-message: too many arguments' >&2; exit 1 ;;
  esac
done
echo 'the daemon must not be reached' >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(directory, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
}

// A version check that cannot finish sent nothing either, so the load reports
// the failure under the error status and creates, retains and removes nothing.
func TestLoadWhenTheVersionProbeFailsIsANoEffectFailure(t *testing.T) {
	fakeBrokenProbeTmux(t)
	path := filepath.Join(t.TempDir(), "w.yaml")
	if err := os.WriteFile(path, []byte("session_name: probe\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "--json", "load", "-d", "--yes", path)
	text := out + diagnostic
	if code != 1 {
		t.Fatalf("exit %d: %s", code, text)
	}
	var envelope struct {
		Code   string `json:"code"`
		Result *struct {
			Status string `json:"status"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(diagnostic), &envelope); err != nil {
		t.Fatalf("invalid envelope %q: %v", diagnostic, err)
	}
	if envelope.Code != "tmux_failed" || envelope.Result == nil || envelope.Result.Status != "error" {
		t.Fatalf("envelope = %+v, want tmux_failed under status error: %s", envelope, text)
	}
	if strings.Contains(text, "retained") || strings.Contains(text, "partial") {
		t.Fatalf("a probe that sent nothing reports effects: %s", text)
	}
}

// The refusal ends the text output once: the error line carries it, and a
// warning above would repeat the same sentence.
func TestTextLoadAgainstARefusedTmuxSaysTheRefusalOnce(t *testing.T) {
	fakeOldTmux(t)
	path := filepath.Join(t.TempDir(), "w.yaml")
	if err := os.WriteFile(path, []byte("session_name: refused\nwindows:\n- panes: [blank]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, diagnostic := invoke(t, "load", "-d", "--yes", path)
	if code != 1 {
		t.Fatalf("exit %d: %s%s", code, out, diagnostic)
	}
	if got := strings.Count(out+diagnostic, "upgrade tmux and restart its server"); got != 1 {
		t.Fatalf("the refusal appears %d times, want once: %s%s", got, out, diagnostic)
	}
}

// serverFor passes tmux the socket a flag names, else the one a variable names,
// and otherwise no socket at all, so tmux picks the server. The TMUX socket is
// not passed as -S: tmux follows TMUX itself when it is given no socket.
func TestServerForSelectsTheSocketByFlagThenVariableThenTmux(t *testing.T) {
	for _, test := range []struct {
		name           string
		flags          options
		environment    map[string]string
		wantServer     string
		wantSource     tmux.SocketSource
		wantBridge     []string
		wantPathIsTMUX bool
		// wantBridgeResolved expects -S with the path the selection resolved to.
		wantBridgeResolved bool
	}{
		{
			name:       "nothing selects tmux's own choice",
			wantServer: "Server(default)",
			wantSource: tmux.SocketSourceTmux,
		},
		{
			name:           "inside tmux the choice is left to tmux, which follows TMUX",
			environment:    map[string]string{"TMUX": "/run/current.sock,123,0"},
			wantServer:     "Server(default)",
			wantSource:     tmux.SocketSourceTmux,
			wantPathIsTMUX: true,
		},
		{
			name:               "the name variable",
			environment:        map[string]string{"LIBTMUX_SOCKET": "named"},
			wantServer:         "Server(socket_name=named)",
			wantSource:         tmux.SocketSourceEnvironmentName,
			wantBridgeResolved: true,
		},
		{
			name:        "the path variable beats TMUX",
			environment: map[string]string{"LIBTMUX_SOCKET_PATH": "/run/env.sock", "TMUX": "/run/current.sock,123,0"},
			wantServer:  "Server(socket_path=/run/env.sock)",
			wantSource:  tmux.SocketSourceEnvironmentPath,
			wantBridge:  []string{"-S", "/run/env.sock"},
		},
		{
			name:        "both variables, so the path wins",
			environment: map[string]string{"LIBTMUX_SOCKET": "named", "LIBTMUX_SOCKET_PATH": "/run/env.sock"},
			wantServer:  "Server(socket_path=/run/env.sock)",
			wantSource:  tmux.SocketSourceEnvironmentPath,
			wantBridge:  []string{"-S", "/run/env.sock"},
		},
		{
			name:        "--append names the TMUX socket, split from the right, whatever the variables say",
			flags:       options{append: true},
			environment: map[string]string{"LIBTMUX_SOCKET": "named", "TMUX": "/run/with,comma.sock,123,0"},
			wantServer:  "Server(socket_path=/run/with,comma.sock)",
			wantSource:  tmux.SocketSourceExplicit,
		},
		{
			name:        "-L beats the variables",
			flags:       options{socketName: "flagged"},
			environment: map[string]string{"LIBTMUX_SOCKET": "named", "LIBTMUX_SOCKET_PATH": "/run/env.sock"},
			wantServer:  "Server(socket_name=flagged)",
			wantSource:  tmux.SocketSourceExplicit,
			wantBridge:  []string{"-L", "flagged"},
		},
		{
			name:        "-S beats the variables",
			flags:       options{socketPath: "/run/flag.sock"},
			environment: map[string]string{"LIBTMUX_SOCKET": "named", "LIBTMUX_SOCKET_PATH": "/run/env.sock"},
			wantServer:  "Server(socket_path=/run/flag.sock)",
			wantSource:  tmux.SocketSourceExplicit,
			wantBridge:  []string{"-S", "/run/flag.sock"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, name := range []string{"TMUX", "LIBTMUX_SOCKET", "LIBTMUX_SOCKET_PATH"} {
				t.Setenv(name, test.environment[name])
			}
			server, err := serverFor(&test.flags)
			if err != nil {
				t.Fatal(err)
			}
			if got := server.String(); got != test.wantServer {
				t.Errorf("server = %s, want %s", got, test.wantServer)
			}
			selection, err := server.SocketSelection()
			if err != nil || selection.Source != test.wantSource {
				t.Fatalf("SocketSelection() = (%#v, %v), want source %q", selection, err, test.wantSource)
			}
			if test.wantPathIsTMUX && selection.Path != "/run/current.sock" {
				t.Errorf("selected path = %q, want the socket TMUX names", selection.Path)
			}
			want := test.wantBridge
			if test.wantBridgeResolved {
				// tmuxp reads neither variable, so a socket chosen by name
				// reaches it as the path tmux resolves that name to.
				want = []string{"-S", selection.Path}
			}
			if got := bridgeSocketArguments(server, &test.flags); !slices.Equal(got, want) {
				t.Errorf("bridge socket arguments = %q, want %q", got, want)
			}
		})
	}
}

func TestServerForIgnoresTestTmuxEnvironment(t *testing.T) {
	pathDir := t.TempDir()
	pathBinary := filepath.Join(pathDir, "tmux")
	if err := os.WriteFile(pathBinary, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(t.TempDir(), "test-only-tmux")
	if err := os.WriteFile(decoy, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir)
	t.Setenv("LIBTMUX_TEST_TMUX", decoy)
	t.Setenv("LIBTMUX_TMUX", decoy)

	server, err := serverFor(&options{})
	if err != nil {
		t.Fatalf("serverFor() error = %v", err)
	}
	if server.Executable() != filepath.Clean(pathBinary) {
		t.Fatalf("server.Executable() = %q, want %q from PATH", server.Executable(), pathBinary)
	}
}
