package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A documented command that names a flag or an environment variable this
// command does not read fails for the reader who pastes it, and nothing else
// reads it. These tests hold every libtmux-mcp command in the repository's
// Markdown to what main.go declares and the module reads.

// declaredFlags returns the flags main.go registers with the flag package,
// each mapped to whether it takes a value.
func declaredFlags(t *testing.T) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := selector.X.(*ast.Ident); !ok || pkg.Name != "flag" {
			return true
		}
		name, ok := call.Args[0].(*ast.BasicLit)
		if !ok || name.Kind != token.STRING {
			return true
		}
		unquoted, err := strconv.Unquote(name.Value)
		if err != nil {
			t.Fatal(err)
		}
		flags[unquoted] = selector.Sel.Name != "Bool"
		return true
	})
	return flags
}

// flagProblems reports each argument after libtmux-mcp that is not a declared
// flag. The flag package takes -name and --name alike.
func flagProblems(declared map[string]bool, args []string) []string {
	var problems []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		takesValue, ok := declared[name]
		switch {
		case !ok:
			problems = append(problems, arg+" is not a flag of libtmux-mcp")
		case takesValue && !assigned:
			index++
		}
	}
	return problems
}

var (
	environmentName = regexp.MustCompile(`^(LIBTMUX_[A-Z0-9_]+)=`)
	shellAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// Keep quoted operands together, including the driver's binary lookup.
	consoleWord = regexp.MustCompile(`(?:'[^']*'|"(?:[^"\\]|\\.)*"|\\.|[^\s'"\\])+`)
)

func separatesCommands(word string) bool {
	return slices.Contains([]string{"|", "||", "&&", ";"}, word)
}

func redirectsCommand(word string) bool {
	return slices.Contains([]string{">", ">>", "<", "<<", "<<<"}, word)
}

func programName(word string) string {
	return filepath.Base(strings.Trim(word, `"'`))
}

func launcherSettings(args []string) []string {
	var settings []string
	for index, arg := range args {
		name, value, assigned := strings.Cut(arg, "=")
		if name != "-e" && name != "--env" && name != "-env" {
			continue
		}
		if assigned {
			settings = append(settings, value)
		} else if index+1 < len(args) {
			settings = append(settings, args[index+1])
		}
	}
	return settings
}

func clientSettings(command []string) []string {
	if len(command) < 5 || command[1] != "mcp" || command[2] != "add" {
		return nil
	}
	if separator := slices.Index(command, "--"); separator >= 0 {
		if separator+1 < len(command) && programName(command[separator+1]) == "libtmux-mcp" {
			return launcherSettings(command[3:separator])
		}
	} else if programName(command[0]) == "gemini" && programName(command[4]) == "libtmux-mcp" {
		return launcherSettings(command[5:])
	}
	return nil
}

func driverSettings(command []string) []string {
	if len(command) < 4 || command[1] != "run" ||
		filepath.Clean(command[2]) != "scripts/drive-mcp/drive_mcp.py" {
		return nil
	}
	args := command[3:]
	if args[0] == "--strict" {
		args = args[1:]
	}
	if len(args) != 0 && (programName(args[0]) == "libtmux-mcp" || args[0] == `"$(command -v libtmux-mcp)"`) {
		return args[1:]
	}
	return nil
}

func commandEnvironment(words []string) []string {
	first := slices.IndexFunc(words, func(word string) bool { return !shellAssignment.MatchString(word) })
	if first < 0 {
		return nil
	}
	command := words[first:]
	if len(command) >= 3 && command[0] == "go" && command[1] == "run" {
		command = command[2:]
	}
	switch programName(command[0]) {
	case "libtmux-mcp":
		return words[:first]
	case "claude", "codex", "gemini":
		return clientSettings(command)
	case "mcp-swap":
		if len(command) > 1 && command[1] == "use" {
			return launcherSettings(command[2:])
		}
	case "uv":
		return driverSettings(command)
	}
	return nil
}

// environmentProblems reports unknown LIBTMUX_ variables passed to libtmux-mcp
// directly or by a documented launcher.
func environmentProblems(source string, words []string) []string {
	var problems []string
	for len(words) != 0 {
		next := slices.IndexFunc(words, separatesCommands)
		if next < 0 {
			next = len(words)
		}
		command := words[:next]
		if end := slices.IndexFunc(command, redirectsCommand); end >= 0 {
			command = command[:end]
		}
		for _, assignment := range commandEnvironment(command) {
			if match := environmentName.FindStringSubmatch(strings.TrimLeft(assignment, `"'`)); match != nil &&
				!strings.Contains(source, `"`+match[1]+`"`) {
				problems = append(problems, match[1]+" is not read by the mcp module")
			}
		}
		if next == len(words) {
			break
		}
		words = words[next+1:]
	}
	return problems
}

// commandAfter returns what follows the first word equal to program, up to
// the first shell operator.
func commandAfter(words []string, program string) ([]string, bool) {
	start := slices.Index(words, program)
	if start < 0 {
		return nil, false
	}
	args := words[start+1:]
	for index, word := range args {
		if separatesCommands(word) || redirectsCommand(word) {
			return args[:index], true
		}
	}
	return args, true
}

// consoleCommands returns the words of every command a ```console block shows.
// A command starts at a "$ " line and runs over lines ending in a backslash.
func consoleCommands(markdown string) [][]string {
	var (
		commands [][]string
		inside   bool
		pending  string
	)
	for line := range strings.SplitSeq(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			inside = trimmed == "```console"
			pending = ""
		case !inside:
		case pending != "":
			pending += " " + trimmed
		case strings.HasPrefix(trimmed, "$ "):
			pending = strings.TrimPrefix(trimmed, "$ ")
		}
		if pending == "" {
			continue
		}
		if strings.HasSuffix(pending, `\`) {
			pending = strings.TrimSuffix(pending, `\`)
			continue
		}
		commands = append(commands, consoleWord.FindAllString(pending, -1))
		pending = ""
	}
	return commands
}

func TestDocumentedFlagsAreDeclared(t *testing.T) {
	declared := map[string]bool{"socket-name": true, "doctor": false, "tools": false}
	for _, test := range []struct {
		name    string
		command string
		want    []string
	}{
		{"a flag with a value", "-doctor -socket-name my-application", nil},
		{"a double dash and an assignment", "--socket-name=x --tools", nil},
		{"a value that looks like a flag name", "-socket-name tools", nil},
		{"an undeclared flag", "-doctor -socket-nam x", []string{"-socket-nam is not a flag of libtmux-mcp"}},
		{"a boolean given a value", "-tools x -verbose", []string{"-verbose is not a flag of libtmux-mcp"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := flagProblems(declared, strings.Fields(test.command))
			if !slices.Equal(got, test.want) {
				t.Errorf("flagProblems(%q) = %q, want %q", test.command, got, test.want)
			}
		})
	}
}

func TestDocumentedEnvironmentIsRead(t *testing.T) {
	source := `const toolsets = "LIBTMUX_TOOLSETS"`
	unknown := []string{"LIBTMUX_TOOLSET is not read by the mcp module"}
	for _, test := range []struct {
		name    string
		command string
		want    []string
	}{
		{"declared direct setting", "LIBTMUX_TOOLSETS=inspect libtmux-mcp -tools", nil},
		{"unknown direct setting", "LIBTMUX_TOOLSET=inspect libtmux-mcp -tools", unknown},
		{"quoted direct assignment", `LIBTMUX_TOOLSET="inspect manage" "/tmp/qa binaries/libtmux-mcp" -tools`, unknown},
		{"declared client setting", `claude mcp add tmux \
    -e LIBTMUX_TOOLSETS=inspect \
    -- libtmux-mcp -socket-name project`, nil},
		{"unknown client setting", `claude mcp add tmux \
    -e LIBTMUX_TOOLSET=inspect \
    -- libtmux-mcp -socket-name project`, unknown},
		{"client launching another server", "claude mcp add other -e LIBTMUX_TOOLSET=inspect -- other-mcp libtmux-mcp", nil},
		{"unknown swapper setting", `go run ./internal/tools/mcp-swap use \
    --env LIBTMUX_TOOLSET=inspect`, unknown},
		{"declared swapper setting", `go run ./internal/tools/mcp-swap use \
    --env LIBTMUX_TOOLSETS=inspect,manage,execute`, nil},
		{"matrix recipe", `LIBTMUX_TMUX_MATRIX="${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}/installs/tmux" \
    LIBTMUX_MATRIX_REQUIRED=1 LIBTMUX_MATRIX_VERSIONS="3.3a 3.8" \
    LIBTMUX_MATRIX_MODULES=benchmarks uv run scripts/matrix/matrix.py`, nil},
		{"core integration test", `LIBTMUX_TEST_TMUX=/usr/bin/tmux go test -count=30 -v \
    -run '^TestCommandWaitRecordsRetainedPaneStatus$' ./tmux/internal/integration`, nil},
		{"driver recipe", `uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v libtmux-mcp)" \
    TMUX_TMPDIR=/tmp/libtmux-go-probe \
    <<< '[{"method":"tools/call","params":{"name":"list_panes","arguments":{}}}]'`, nil},
		{"declared driver setting", `uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v libtmux-mcp)" \
    TMUX_TMPDIR=/tmp/libtmux-go-probe LIBTMUX_TOOLSETS=inspect \
    <<< '[{"method":"tools/call","params":{"name":"list_panes","arguments":{}}}]'`, nil},
		{"unknown driver setting", `uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v libtmux-mcp)" \
    TMUX_TMPDIR=/tmp/libtmux-go-probe LIBTMUX_TOOLSET=inspect \
    <<< '[{"method":"tools/call","params":{"name":"list_panes","arguments":{}}}]'`, unknown},
		{"unknown driver setting with explicit binary", `uv run scripts/drive-mcp/drive_mcp.py --strict \
    /tmp/libtmux-mcp LIBTMUX_TOOLSET=inspect`, unknown},
		{"driver launching another server", `uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v another-server)" LIBTMUX_TOOLSET=inspect \
    <<< '[{"method":"tools/call","params":{"name":"libtmux-mcp"}}]'`, nil},
		{"driver binary name in another server's settings", "uv run scripts/drive-mcp/drive_mcp.py other-mcp LIBTMUX_TOOLSET=inspect libtmux-mcp", nil},
		{"launcher does not inherit outer settings", `LIBTMUX_TOOLSET=inspect uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v libtmux-mcp)" TMUX_TMPDIR=/tmp/libtmux-go-probe`, nil},
		{"driver reads plan data separately", `uv run scripts/drive-mcp/drive_mcp.py \
    "$(command -v libtmux-mcp)" <<< '[{"method":"example", "params":{"command":"LIBTMUX_TOOLSET=inspect libtmux-mcp"}}]'`, nil},
		{"independent commands", "LIBTMUX_MATRIX_REQUIRED=1 uv run scripts/matrix/matrix.py && LIBTMUX_TOOLSET=inspect libtmux-mcp -tools", unknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			commands := consoleCommands("```console\n$ " + test.command + "\n```\n")
			if len(commands) != 1 {
				t.Fatalf("parsed %d console commands from %q, want 1", len(commands), test.command)
			}
			got := environmentProblems(source, commands[0])
			if !slices.Equal(got, test.want) {
				t.Errorf("environmentProblems(%q) = %q, want %q", test.command, got, test.want)
			}
		})
	}
}

// TestDocumentedCommandsExist holds every libtmux-mcp command in the
// repository's Markdown to a flag and an environment variable that exist.
func TestDocumentedCommandsExist(t *testing.T) {
	declared := declaredFlags(t)
	if _, ok := declared["doctor"]; !ok || !declared["socket-name"] {
		t.Fatalf("declaredFlags() = %v, want socket-name taking a value and doctor a boolean", declared)
	}
	module := filepath.Join("..", "..")
	var source strings.Builder
	sources, err := filepath.Glob(filepath.Join(module, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range sources {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		content, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(content)
	}

	root := filepath.Join(module, "..")
	checked := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != root &&
				(strings.HasPrefix(name, ".") || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, words := range consoleCommands(string(content)) {
			problems := environmentProblems(source.String(), words)
			if args, ok := commandAfter(words, "libtmux-mcp"); ok {
				checked++
				problems = append(problems, flagProblems(declared, args)...)
			}
			for _, problem := range problems {
				t.Errorf("%s shows %q: %s", filepath.ToSlash(path), strings.Join(words, " "), problem)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 10 {
		t.Fatalf("checked %d documented commands, want at least 10; the scan is broken", checked)
	}
}
