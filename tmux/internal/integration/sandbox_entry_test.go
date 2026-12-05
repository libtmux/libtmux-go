package integration

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	exampleAdapterPath = "examples/internal/exampletest"
	tmuxtestImport     = tmuxModulePath + "/tmux/tmuxtest"
)

// startsTmuxImports are the packages a package imports to reach a tmux
// server: the client, the harness, and the two programs built on them.
var startsTmuxImports = []string{
	tmuxModulePath + "/tmux",
	tmuxtestImport,
	tmuxModulePath + "/mcp",
	tmuxModulePath + "/workspace",
}

// A test process that starts tmux without tmuxtest.Main keeps the TMUX,
// TMUX_PANE and LIBTMUX_SOCKET* its caller had and the caller's TMUX_TMPDIR,
// so a command that names no socket reaches the caller's own server. This
// holds every package that can start tmux to the one entry that prevents it.
func TestEveryPackageThatStartsTmuxEntersTheSandbox(t *testing.T) {
	t.Parallel()

	for _, finding := range sandboxEntryFindings(t, repositoryRoot(t), modules) {
		t.Error(finding)
	}
}

// The scan has to be able to fail, so it also runs over trees built to be
// wrong.
func TestTheSandboxEntryScanFlagsAPackageWithoutTheEntry(t *testing.T) {
	t.Parallel()

	const module = "module example.test/m\n\ngo 1.26\n"
	adapterFile := exampleAdapterPath + "/exampletest.go"
	adapter, err := os.ReadFile(filepath.Join(repositoryRoot(t), filepath.FromSlash(adapterFile)))
	if err != nil {
		t.Fatal(err)
	}
	bypass := strings.Replace(string(adapter), "return tmuxtest.Main(m)", "return m.Run()", 1)
	if bypass == string(adapter) {
		t.Fatal("the bypass control did not remove the adapter's sandbox call")
	}
	const (
		withEntry    = "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"github.com/libtmux/libtmux-go/tmux/tmuxtest\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(tmuxtest.Main(m)) }\n"
		withoutEntry = "package p\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n"
		importsTmux  = "package p\n\nimport (\n\t\"testing\"\n\n\t_ \"github.com/libtmux/libtmux-go/tmux\"\n)\n\nfunc TestX(t *testing.T) {}\n"
		execsTmux    = "package p\n\nimport (\n\t\"os/exec\"\n\t\"testing\"\n)\n\nfunc TestX(t *testing.T) { _ = exec.CommandContext(t.Context(), \"tmux\", \"-V\") }\n"
		execsOther   = "package p\n\nimport (\n\t\"os/exec\"\n\t\"testing\"\n)\n\nfunc TestX(t *testing.T) { _ = exec.Command(\"go\", \"tmux\") }\n"
		// A TestMain that never calls Main is no entry.
		wrongMain = "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t_ \"github.com/libtmux/libtmux-go/tmux\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n"
		// Main called from a function that is not TestMain is no entry either.
		mainElsewhere = "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"github.com/libtmux/libtmux-go/tmux/tmuxtest\"\n)\n\nfunc helper(m *testing.M) int { return tmuxtest.Main(m) }\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n"
		// The client in a source file and the test in another, as in an example.
		clientInSource = "package main\n\nimport _ \"github.com/libtmux/libtmux-go/tmux\"\n"
		plainTest      = "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n"
		throughAdapter = "package p\n\nimport (\"os\"; \"testing\"; _ \"github.com/libtmux/libtmux-go/tmux\"; arena \"github.com/libtmux/libtmux-go/examples/internal/exampletest\")\n\n" +
			"func TestMain(m *testing.M) { os.Exit(arena.Main(m, \"go-probe\")) }\n"
	)
	for _, test := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"a TestMain through tmuxtest.Main", map[string]string{"p/p_test.go": withEntry, "p/p.go": "package p\n"}, nil},
		{"a package that never reaches tmux", map[string]string{"p/p_test.go": withoutEntry}, nil},
		{"an exec of something else", map[string]string{"p/p_test.go": execsOther}, nil},
		{"an import of the client", map[string]string{"p/p_test.go": importsTmux}, []string{"p"}},
		{"an exec of tmux", map[string]string{"p/p_test.go": execsTmux}, []string{"p"}},
		{"a TestMain that skips Main", map[string]string{"p/p_test.go": wrongMain}, []string{"p"}},
		{"Main called outside TestMain", map[string]string{"p/p_test.go": mainElsewhere}, []string{"p"}},
		{
			"the aliased example adapter forwards to tmuxtest.Main",
			map[string]string{"p/p_test.go": throughAdapter, adapterFile: string(adapter)},
			nil,
		},
		{
			"the example adapter bypasses tmuxtest.Main",
			map[string]string{"p/p_test.go": throughAdapter, adapterFile: bypass},
			[]string{"p"},
		},
		{
			"TestMain bypasses the example adapter",
			map[string]string{
				"p/p_test.go": strings.Replace(throughAdapter, "os.Exit(arena.Main(m, \"go-probe\"))",
					"if false { os.Exit(arena.Main(m, \"go-probe\")) }; os.Exit(m.Run())", 1),
				adapterFile: string(adapter),
			},
			[]string{"p"},
		},
		{
			"an unrelated package also named exampletest",
			map[string]string{
				"p/p_test.go": strings.Replace(throughAdapter, tmuxModulePath+"/"+exampleAdapterPath,
					"example.test/m/exampletest", 1),
				adapterFile: string(adapter),
			},
			[]string{"p"},
		},
		{
			"a client in source and a test in another file",
			map[string]string{"p/main.go": clientInSource, "p/main_test.go": plainTest},
			[]string{"p"},
		},
		{"a client with no test", map[string]string{"p/main.go": clientInSource}, nil},
		{
			"a nested module is its own scan",
			map[string]string{"p/q/go.mod": "module example.test/q\n", "p/q/q_test.go": importsTmux},
			nil,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(module), 0o600); err != nil {
				t.Fatal(err)
			}
			for name, content := range test.files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var got []string
			for _, finding := range sandboxEntryFindings(t, root, []string{"."}) {
				got = append(got, strings.SplitN(finding, ":", 2)[0])
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("sandboxEntryFindings() flagged %q, want %q", got, test.want)
			}
		})
	}
}

// sandboxEntryFindings returns one line for each package under the module
// directories of root that can start tmux and has a test but no TestMain calling
// tmuxtest.Main. A package can start tmux when any of its files imports one of
// [startsTmuxImports] or is one, or when a test file runs an executable named
// tmux. The scan reads source, so a program named by a variable is not seen.
func sandboxEntryFindings(t *testing.T, root string, moduleDirectories []string) []string {
	t.Helper()

	adapterForwards := exampleAdapterForwards(t, root)
	var findings []string
	for _, module := range moduleDirectories {
		moduleDirectory := filepath.Join(root, filepath.FromSlash(module))
		modulePath := declaredModule(t, moduleDirectory)
		err := filepath.WalkDir(moduleDirectory, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if path != moduleDirectory {
				if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
					name == "testdata" || name == "vendor" {
					return filepath.SkipDir
				}
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			relative, err := filepath.Rel(moduleDirectory, path)
			if err != nil {
				return err
			}
			packagePath := modulePath
			if relative != "." {
				packagePath += "/" + filepath.ToSlash(relative)
			}
			if reason := entryProblem(t, path, packagePath, adapterForwards); reason != "" {
				where, _ := filepath.Rel(root, path)
				findings = append(findings, filepath.ToSlash(where)+": "+reason)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return findings
}

// declaredModule reads the module path from the go.mod in directory.
func declaredModule(t *testing.T, directory string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(directory, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(content)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(path)
		}
	}
	t.Fatalf("no module line in %s/go.mod", directory)
	return ""
}

// entryProblem explains why the package in directory, whose import path is
// packagePath, needs tmuxtest.Main and lacks it, or returns "".
func entryProblem(t *testing.T, directory, packagePath string, adapterForwards bool) string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	startsTmux := slices.Contains(startsTmuxImports, packagePath)
	reason := ""
	if startsTmux {
		reason = "is a package that starts tmux"
	}
	hasTest, hasEntry := false, false
	fileSet := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fileSet, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		isTest := strings.HasSuffix(file, "_test.go")
		hasTest = hasTest || isTest
		for _, imported := range parsed.Imports {
			path, _ := strconv.Unquote(imported.Path.Value)
			if slices.Contains(startsTmuxImports, path) && !startsTmux {
				startsTmux, reason = true, "imports "+path[len(tmuxModulePath)+1:]
			}
		}
		if !isTest {
			continue
		}
		if !startsTmux && runsTmux(parsed) {
			startsTmux, reason = true, "runs tmux"
		}
		hasEntry = hasEntry || callsTmuxtestMain(parsed) || (adapterForwards && callsExampleAdapter(parsed))
	}
	if !hasTest || !startsTmux || hasEntry {
		return ""
	}
	return reason + ", but no TestMain calls tmuxtest.Main"
}

// The examples adapter is trusted only while its final return enters the
// sandbox. An error can return earlier without running tests.
func exampleAdapterForwards(t *testing.T, root string) bool {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(exampleAdapterPath), "exampletest.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	last, ok := lastFunctionStatement(file, "Main").(*ast.ReturnStmt)
	return ok && len(last.Results) == 1 && callsPackageFunction(last.Results[0], importedName(file, tmuxtestImport), "Main")
}

func callsExampleAdapter(file *ast.File) bool {
	last, ok := lastFunctionStatement(file, "TestMain").(*ast.ExprStmt)
	if !ok || !callsPackageFunction(last.X, importedName(file, "os"), "Exit") {
		return false
	}
	exit := last.X.(*ast.CallExpr)
	return len(exit.Args) == 1 &&
		callsPackageFunction(exit.Args[0], importedName(file, tmuxModulePath+"/"+exampleAdapterPath), "Main")
}

func lastFunctionStatement(file *ast.File, name string) ast.Stmt {
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if ok && function.Recv == nil && function.Name.Name == name && function.Body != nil && len(function.Body.List) != 0 {
			return function.Body.List[len(function.Body.List)-1]
		}
	}
	return nil
}

func callsPackageFunction(expression ast.Expr, alias, function string) bool {
	call, ok := expression.(*ast.CallExpr)
	if !ok || alias == "" {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == alias && selector.Sel.Name == function
}

func importedName(file *ast.File, path string) string {
	for _, imported := range file.Imports {
		if actual, _ := strconv.Unquote(imported.Path.Value); actual == path {
			if imported.Name != nil {
				return imported.Name.Name
			}
			return filepath.Base(path)
		}
	}
	return ""
}

// runsTmux reports whether file runs an executable named tmux: exec.Command or
// exec.CommandContext with that literal as the program to run. A literal
// further along is an argument to some other program.
func runsTmux(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := selector.X.(*ast.Ident); !ok || pkg.Name != "exec" {
			return true
		}
		program := -1
		switch selector.Sel.Name {
		case "Command":
			program = 0
		case "CommandContext":
			program = 1
		}
		if program < 0 || program >= len(call.Args) {
			return true
		}
		if literal, ok := call.Args[program].(*ast.BasicLit); ok && literal.Kind == token.STRING {
			if value, err := strconv.Unquote(literal.Value); err == nil && value == "tmux" {
				found = true
			}
		}
		return true
	})
	return found
}

// callsTmuxtestMain reports whether file declares TestMain and that function
// calls Main on the tmuxtest package, under whatever name file imports it.
func callsTmuxtestMain(file *ast.File) bool {
	name := importedName(file, tmuxtestImport)
	if name == "" {
		return false
	}
	found := false
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Recv != nil || function.Name.Name != "TestMain" || function.Body == nil {
			continue
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			if expression, ok := node.(ast.Expr); ok && callsPackageFunction(expression, name, "Main") {
				found = true
			}
			return true
		})
	}
	return found
}
