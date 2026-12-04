// Package cli implements the tmux-workspace process boundary.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
	"github.com/spf13/pflag"
)

const referenceVersion = "1.74.0"

// Version is tmux-workspace's own version, reported by --version. Installed
// binaries derive it from build metadata; source builds use fallbackVersion.
var Version = buildVersion()

const fallbackVersion = "0.1.3"

func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return fallbackVersion
	}
	// Go module versions always carry a leading v; the other ports print a
	// bare semantic version, and --version is read across the estate.
	return strings.TrimPrefix(info.Main.Version, "v")
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Exit    int    `json:"-"`
}

func (e *failure) Error() string { return e.Message }
func usage(format string, args ...any) error {
	return &failure{"usage", fmt.Sprintf(format, args...), 2}
}

// outputFailure names a failure to write this tool's own output -- JSON,
// NDJSON or progress text -- as output_failed, so it carries that
// classification through an ordinary "return err" and not only through
// commandFailure's fallback. Not tmux_failed: tmux did not fail. Applied at
// the boundary where invocation and tmux.go consume a *progressPresenter or
// an encoder, not inside those types themselves, so their own errors.Is
// contract on the underlying I/O error is unchanged for a caller that reads
// their return value directly.
func outputFailure(err error) error {
	if err == nil {
		return nil
	}
	return &failure{"output_failed", err.Error(), 1}
}

type invocation struct {
	ctx                      context.Context
	in                       io.Reader
	terminalInput            *os.File
	out, err                 io.Writer
	json, ndjson             bool
	color, logLevel, command string
	mu                       sync.Mutex
	sequence                 int
	writeErr                 error
	terminalRestoreErr       error
	log                      *diagnosticLog
	dispatched               bool
	progress                 *progressPresenter
	scripts                  []map[string]any
	loadResult               map[string]any
	// scriptInput names the input whose child is writing, so its output events
	// can be attributed when several workspaces load in one invocation.
	scriptInput *int
}

// Run executes one fresh command tree and returns its process exit status.
func Run(ctx context.Context, args []string, in io.Reader, out, diagnostic io.Writer) int {
	r := &invocation{ctx: ctx, in: in, out: out, err: diagnostic, color: "auto", logLevel: "warning"}
	defer r.closeLog()
	r.terminalInput, _ = in.(*os.File)
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, value, assigned := strings.Cut(arg, "=")
		if name == "--json" || name == "--ndjson" {
			enabled := true
			if assigned {
				var err error
				enabled, err = strconv.ParseBool(value)
				if err != nil {
					continue
				}
			}
			if name == "--json" {
				r.json = enabled
			} else {
				r.ndjson = enabled
			}
		}
	}
	requestedJSON, requestedNDJSON := r.json, r.ndjson
	cmd := r.tree()
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	if err != nil {
		r.json, r.ndjson = requestedJSON, requestedNDJSON
	}
	if err != nil && !r.dispatched {
		var specific *failure
		if !errors.As(err, &specific) {
			err = usage("%s", err)
		}
	}
	if ctx.Err() != nil {
		err = &failure{"interrupted", "operation interrupted", 130}
	}
	f := r.commandFailure(err)
	if f == nil {
		return 0
	}
	r.logEvent("command-failed", map[string]any{"code": f.Code, "message": f.Message})
	if r.machine() {
		value := struct {
			SchemaVersion int `json:"schema_version"`
			*failure
			Result map[string]any `json:"result,omitempty"`
		}{1, f, r.loadResult}
		if encodeErr := json.NewEncoder(diagnostic).Encode(value); encodeErr != nil {
			return f.Exit
		}
	} else {
		if _, err := fmt.Fprintln(diagnostic, r.style("error", "error:")+" "+f.Message); err != nil {
			return f.Exit
		}
		results, _ := r.loadResult["results"].([]map[string]any)
		for _, result := range results {
			if id := textValue(result["session_id"]); id != "" {
				if _, err := fmt.Fprintf(diagnostic, "workspace %s %s: %s\n", safeTerminal(textValue(result["session_name"])), safeTerminal(id), safeTerminal(textValue(result["stage"]))); err != nil {
					return f.Exit
				}
			}
		}
	}
	return f.Exit
}

func (r *invocation) commandFailure(err error) *failure {
	// The primary error, when there is one, came from a tmux command and is
	// tmux_failed unless it already names its own code. Falling back to the
	// output writer or the terminal restore is this tool's own machinery,
	// not tmux, so an unclassified one of those is output_failed instead --
	// tmux did not fail, and saying it did sends a reader to the wrong place.
	code := "tmux_failed"
	if err == nil {
		err = r.writeErr
		code = "output_failed"
	}
	if err == nil {
		err = r.terminalRestoreErr
		r.terminalRestoreErr = nil
		code = "output_failed"
	}
	if err == nil {
		return nil
	}
	if unsupportedTmux(err) {
		code = "tmux_unsupported"
	}
	f := &failure{code, err.Error(), 1}
	var specific *failure
	if errors.As(err, &specific) {
		f = specific
	}
	if r.terminalRestoreErr != nil {
		f = &failure{f.Code, f.Message + "; terminal restoration also failed: " + r.terminalRestoreErr.Error(), f.Exit}
	}
	return f
}

func (r *invocation) machine() bool { return r.json || r.ndjson }
func (r *invocation) encode(value any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	err := json.NewEncoder(r.out).Encode(value)
	if flusher, ok := r.out.(interface{ Flush() error }); ok && err == nil {
		err = flusher.Flush()
	}
	r.writeErr = outputFailure(err)
	return r.writeErr
}

func (r *invocation) event(event string, data map[string]any) error {
	r.logEvent(event, data)
	// A load-stage failure is a mandatory result, not an optional
	// diagnostic: --log-level must never hide it, whichever of the several
	// build-failure codes it carries.
	if event == "warning" && data["stage"] != "load" && r.diagnosticLevel() > warningLevel(textValue(data["code"])) {
		return nil
	}
	if !r.ndjson {
		if !r.machine() {
			if r.progress != nil {
				return outputFailure(r.progress.event(event, data))
			}
			if event == "warning" {
				_, err := fmt.Fprintln(r.err, r.style("warning", "warning:")+" "+safeTerminal(textValue(data["message"])))
				return outputFailure(err)
			}
		}
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	r.sequence++
	// The caller keeps its record: a load reports the same maps again inside
	// the final summary, where envelope fields would read as nested events.
	record := make(map[string]any, len(data)+4)
	maps.Copy(record, data)
	record["schema_version"], record["command"], record["event"], record["sequence"] = 1, r.command, event, r.sequence
	err := json.NewEncoder(r.out).Encode(record)
	if f, ok := r.out.(interface{ Flush() error }); ok && err == nil {
		err = f.Flush()
	}
	r.writeErr = outputFailure(err)
	return r.writeErr
}

func (r *invocation) result(value map[string]any) error {
	value["schema_version"], value["command"] = 1, r.command
	return r.encode(value)
}

func (r *invocation) style(role, value string) string { return r.styleFor(r.out, role, value) }

// styleCodes is fixed at compile time, so every call to styleFor shares it
// rather than allocating its own copy.
var styleCodes = map[string]string{"heading": "1;96", "subject": "1;35", "info": "36", "success": "32", "warning": "33", "error": "31", "secondary": "2"}

func (r *invocation) styleFor(writer io.Writer, role, value string) string {
	if r.machine() || os.Getenv("NO_COLOR") != "" || r.color == "never" {
		return value
	}
	force := r.color == "always" || os.Getenv("FORCE_COLOR") != "" || (os.Getenv("CLICOLOR_FORCE") != "" && os.Getenv("CLICOLOR_FORCE") != "0")
	if !force && (os.Getenv("CLICOLOR") == "0" || !terminal(writer)) {
		return value
	}
	return "\x1b[" + styleCodes[role] + "m" + value + "\x1b[0m"
}

func terminal(w any) bool {
	f, ok := w.(*os.File)
	return ok && f != nil && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}

type options struct {
	socketName, socketPath, tmuxConfig, session     string
	yes, detached, append, colors256, colors88      bool
	logFile, progressFormat                         string
	progressLines                                   int
	noProgress                                      bool
	tree, full                                      bool
	fields                                          []string
	regexEngine                                     string
	ignoreCase, smartCase, fixed, word, invert, any bool
	format, saveTo                                  string
	quiet, force                                    bool
	code, backend                                   string
	pythonrc, vi                                    bool
}

func (r *invocation) tree() *cobra.Command {
	var version, metadata bool
	var completion, documentation string
	root := &cobra.Command{Use: "tmux-workspace", Short: "manage tmuxp workspaces with native Go services", SilenceErrors: true, SilenceUsage: true, CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true}}
	root.SetIn(r.in)
	root.SetOut(r.out)
	root.SetErr(r.err)
	root.SetHelpCommand(&cobra.Command{Use: "help", Hidden: true})
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usage("%s", err) })
	root.PersistentFlags().BoolVar(&r.json, "json", false, "emit JSON; machine mode never prompts (default false)")
	root.PersistentFlags().BoolVar(&r.ndjson, "ndjson", false, "emit flushed NDJSON; takes precedence over --json (default false)")
	root.PersistentFlags().StringVar(&r.color, "color", "auto", "color policy: auto, always, never (default auto)")
	root.PersistentFlags().StringVar(&r.logLevel, "log-level", "warning", "diagnostic level: debug, info, warning, error, critical (default warning)")
	root.Flags().BoolVarP(&version, "version", "V", false, "show native and compatibility versions")
	root.Flags().BoolVar(&metadata, "command-tree", false, "export the command metadata tree as JSON")
	root.Flags().StringVar(&completion, "generate-completion", "", "write bash, zsh, fish or powershell completion (default empty: disabled)")
	root.Flags().StringVar(&documentation, "generate-docs", "", "write markdown, man or yaml command reference (default empty: disabled)")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		r.dispatched = true
		r.command = strings.TrimPrefix(cmd.CommandPath(), "tmux-workspace ")
		if !slices.Contains([]string{"auto", "always", "never"}, r.color) {
			return usage("invalid color policy %q", r.color)
		}
		if !slices.Contains([]string{"debug", "info", "warning", "error", "critical"}, r.logLevel) {
			return usage("invalid log level %q", r.logLevel)
		}
		return nil
	}
	root.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return usage("unknown command %q", args[0])
		}
		if version {
			if r.machine() {
				return r.encode(map[string]any{"program": "tmux-workspace", "port": "go", "version": Version, "tmuxp_compatibility": referenceVersion})
			}
			if _, err := fmt.Fprintln(r.out, "tmux-workspace "+Version); err != nil {
				return err
			}
			_, err := fmt.Fprintln(r.out, "tmuxp compatibility "+referenceVersion)
			return err
		}
		if metadata {
			return r.encode(commandMetadata(root))
		}
		if documentation != "" {
			var rendered strings.Builder
			if err := generateDocs(root, documentation, &rendered); err != nil {
				return err
			}
			if r.machine() {
				return r.encode(map[string]any{"format": documentation, "content": rendered.String()})
			}
			_, err := io.WriteString(r.out, rendered.String())
			return err
		}
		var rendered strings.Builder
		var err error
		switch completion {
		case "":
			if r.machine() {
				return usage("supply a command or an explicit root action")
			}
			return cmd.Help()
		case "bash":
			err = root.GenBashCompletionV2(&rendered, true)
		case "zsh":
			err = root.GenZshCompletion(&rendered)
		case "fish":
			err = root.GenFishCompletion(&rendered, true)
		case "powershell":
			err = root.GenPowerShellCompletionWithDesc(&rendered)
		default:
			return usage("invalid completion shell %q", completion)
		}
		if err != nil {
			return err
		}
		if r.machine() {
			return r.encode(map[string]any{"shell": completion, "content": rendered.String()})
		}
		_, err = io.WriteString(r.out, rendered.String())
		return err
	}
	add := func(name, synopsis, description string, minimumArgs, maximumArgs int, action func(*cobra.Command, *options, []string) error) (*cobra.Command, *options) {
		o := &options{progressLines: 3}
		cmd := &cobra.Command{Use: name + synopsis, Short: description, Args: func(_ *cobra.Command, args []string) error {
			if len(args) < minimumArgs || (maximumArgs >= 0 && len(args) > maximumArgs) {
				return usage("%s expects %d..%s operands", name, minimumArgs, maximum(maximumArgs))
			}
			return nil
		}}
		cmd.Annotations = map[string]string{"positional_min": strconv.Itoa(minimumArgs), "positional_max": strconv.Itoa(maximumArgs)}
		cmd.RunE = func(cmd *cobra.Command, args []string) error { return action(cmd, o, args) }
		root.AddCommand(cmd)
		return cmd, o
	}
	load, l := add("load", " workspace-file...", "create, reuse or append a workspace", 1, -1, r.load)
	sockets(load, l)
	f := load.Flags()
	f.StringVarP(&l.tmuxConfig, "tmux-config", "f", "", "tmux configuration file (default empty: tmux default)")
	f.StringVarP(&l.session, "session-name", "s", "", "override the final workspace's session name (default empty: document name)")
	f.BoolVarP(&l.yes, "yes", "y", false, "answer yes to yes/no prompts")
	f.BoolVarP(&l.detached, "detached", "d", false, "load without attaching")
	f.BoolVarP(&l.append, "append", "a", false, "append windows to the current session")
	f.BoolVarP(&l.colors256, "256-colors", "2", false, "request 256 terminal colors")
	f.BoolVarP(&l.colors88, "88-colors", "8", false, "legacy 88-color request; unsupported by tmux 3.3a+ (default false)")
	f.StringVar(&l.logFile, "log-file", "", "append JSON diagnostics: info lifecycle, debug script output (default empty: disabled)")
	f.StringVar(&l.progressFormat, "progress-format", "", "progress preset or token format; TMUXP_PROGRESS_FORMAT (default default)")
	f.IntVar(&l.progressLines, "progress-lines", 3, "script panel lines; 0 direct output, -1 terminal height; TMUXP_PROGRESS_LINES (default 3)")
	f.BoolVar(&l.noProgress, "no-progress", false, "disable animation; TMUXP_PROGRESS=0")
	ls, list := add("ls", "", "list local and global workspace files", 0, 0, r.list)
	ls.Flags().BoolVar(&list.tree, "tree", false, "show workspaces grouped by directory")
	ls.Flags().BoolVar(&list.full, "full", false, "include complete configuration documents")
	search, s := add("search", " [query-term...]", "search workspace fields with native regular expressions", 0, -1, r.search)
	f = search.Flags()
	f.StringVar(&s.regexEngine, "regex-engine", "go", "expression engine: go or explicit python compatibility")
	f.StringArrayVarP(&s.fields, "field", "f", nil, "repeat field: name/n, session/s, path/p, window/w, pane (default all)")
	f.BoolVarP(&s.ignoreCase, "ignore-case", "i", false, "ignore case")
	f.BoolVarP(&s.smartCase, "smart-case", "S", false, "ignore case unless the pattern contains uppercase")
	f.BoolVarP(&s.fixed, "fixed-strings", "F", false, "treat patterns as literal strings")
	f.BoolVarP(&s.word, "word-regexp", "w", false, "match whole words, grouping alternatives")
	f.BoolVarP(&s.invert, "invert-match", "v", false, "select workspaces that do not match")
	f.BoolVar(&s.any, "any", false, "match any query term (default all)")
	add("edit", " workspace-file", "open a workspace with EDITOR", 1, 1, r.edit)
	freeze, fr := add("freeze", " [session-name]", "capture a live session; machine mode returns the document", 0, 1, r.freeze)
	sockets(freeze, fr)
	writeFlags(freeze, fr, true)
	freeze.Flags().BoolVarP(&fr.yes, "yes", "y", false, "answer yes to yes/no prompts; does not authorize overwrite")
	freeze.Flags().BoolVarP(&fr.quiet, "quiet", "q", false, "suppress status text; does not suppress prompts")
	convert, co := add("convert", " workspace-file", "convert a complete YAML or JSON document", 1, 1, r.convert)
	writeFlags(convert, co, false)
	convert.Flags().BoolVarP(&co.yes, "yes", "y", false, "answer yes to conversion prompts")
	add("validate", " workspace-file", "check a workspace document without starting tmux", 1, 1, r.validate)
	imp := &cobra.Command{Use: "import", Short: "import teamocil or tmuxinator documents", Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		return usage("import requires teamocil or tmuxinator and a source file")
	}}
	root.AddCommand(imp)
	for _, kind := range []string{"teamocil", "tmuxinator"} {
		o := &options{}
		child := &cobra.Command{Use: kind + " source-file", Short: "import a " + kind + " document", Annotations: map[string]string{"positional_min": "1", "positional_max": "1"}, Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usage("import requires one source file")
			}
			return nil
		}}
		writeFlags(child, o, false)
		child.RunE = func(cmd *cobra.Command, args []string) error { return r.importDocument(cmd, o, args, kind) }
		imp.AddCommand(child)
	}
	shell, sh := add("shell", " [session-name] [window-name]", "open the version-checked Python tmuxp shell", 0, 2, r.shell)
	shell.Long = shell.Short + "\n\n" +
		"TMUX_WORKSPACE_PYTHON selects the interpreter that hosts the tmuxp " +
		"bridge; unset or empty uses python3 from PATH."
	sockets(shell, sh)
	shell.Flags().StringVarP(&sh.code, "python-code", "c", "", "execute Python code (default empty: interactive shell)")
	sh.backend = "best"
	for _, backend := range []string{"best", "pdb", "code", "ptipython", "ptpython", "ipython", "bpython"} {
		shell.Flags().Var(&constantValue{target: &sh.backend, value: backend}, backend, "select "+backend+" Python shell (mutually exclusive; default best)")
		shell.Flags().Lookup(backend).NoOptDefVal = "true"
	}
	pair(shell, "use-pythonrc", "no-startup", &sh.pythonrc, "load Python startup file (last occurrence wins; default disabled)")
	pair(shell, "use-vi-mode", "no-vi-mode", &sh.vi, "enable vi editing (last occurrence wins; default disabled)")
	add("debug-info", "", "show redacted runtime and tmux diagnostics", 0, 0, r.debugInfo)
	annotateTree(root)
	return root
}

func generateDocs(cmd *cobra.Command, format string, out io.Writer) error {
	cmd.DisableAutoGenTag = true
	var err error
	switch format {
	case "markdown":
		err = doc.GenMarkdownCustom(cmd, out, func(link string) string { return "#" + strings.ReplaceAll(strings.TrimSuffix(link, ".md"), "_", "-") })
	case "man":
		err = doc.GenMan(cmd, &doc.GenManHeader{Title: "TMUX-WORKSPACE", Section: "1"}, out)
	case "yaml":
		err = doc.GenYaml(cmd, out)
	default:
		return usage("invalid documentation format %q", format)
	}
	if err != nil {
		return err
	}
	for _, child := range cmd.Commands() {
		if child.Hidden {
			continue
		}
		if format == "yaml" {
			if _, err := fmt.Fprintln(out, "---"); err != nil {
				return err
			}
		}
		if err := generateDocs(child, format, out); err != nil {
			return err
		}
	}
	return nil
}

func annotateTree(root *cobra.Command) {
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			flag.Annotations = map[string][]string{}
			if flag.Value.Type() == "bool" && !strings.Contains(flag.Usage, "default") {
				flag.Usage += " (default " + flag.DefValue + ")"
			}
			switch flag.Name {
			case "workspace-format":
				flag.Annotations["choices"] = []string{"yaml", "json"}
			case "progress-format":
				flag.Annotations["environment"] = []string{"TMUXP_PROGRESS_FORMAT"}
			case "progress-lines":
				flag.Annotations["environment"] = []string{"TMUXP_PROGRESS_LINES"}
			case "no-progress":
				flag.Annotations["environment"] = []string{"TMUXP_PROGRESS"}
			case "256-colors", "88-colors":
				flag.Annotations["exclusive_group"] = []string{"terminal-colors"}
			case "best", "pdb", "code", "ptipython", "ptpython", "ipython", "bpython":
				flag.Annotations["exclusive_group"] = []string{"python-shell"}
				flag.Annotations["store_constant"] = []string{flag.Name}
			case "use-pythonrc", "no-startup":
				flag.Annotations["repeat_behavior"] = []string{"last occurrence across Python startup toggles wins"}
			case "use-vi-mode", "no-vi-mode":
				flag.Annotations["repeat_behavior"] = []string{"last occurrence across vi mode toggles wins"}
			case "field":
				flag.Annotations["repeat_behavior"] = []string{"append"}
			}
		})
		for _, child := range cmd.Commands() {
			visit(child)
		}
	}
	visit(root)
	root.PersistentFlags().Lookup("color").Annotations = map[string][]string{"choices": {"auto", "always", "never"}, "environment": {"NO_COLOR", "FORCE_COLOR", "CLICOLOR_FORCE", "CLICOLOR"}}
	root.PersistentFlags().Lookup("log-level").Annotations = map[string][]string{"choices": {"debug", "info", "warning", "error", "critical"}}
}

func maximum(value int) string {
	if value < 0 {
		return "many"
	}
	return strconv.Itoa(value)
}

func sockets(cmd *cobra.Command, o *options) {
	cmd.Flags().StringVarP(&o.socketName, "socket-name", "L", "", "tmux socket name; with neither -L nor -S, LIBTMUX_SOCKET_PATH then LIBTMUX_SOCKET select the socket, else tmux picks the server")
	cmd.Flags().StringVarP(&o.socketPath, "socket-path", "S", "", "tmux socket path, which takes precedence over -L; empty applies the default described for -L")
}

func writeFlags(cmd *cobra.Command, o *options, freeze bool) {
	if freeze {
		cmd.Flags().StringVarP(&o.format, "workspace-format", "f", "", "document format: yaml or json (default yaml)")
		cmd.Flags().StringVarP(&o.saveTo, "save-to", "o", "", "destination; required unless --json or --ndjson prints the document")
	} else {
		cmd.Flags().StringVar(&o.format, "workspace-format", "", "document format: yaml or json (default opposite source for convert, yaml for import)")
		cmd.Flags().StringVar(&o.saveTo, "save-to", "", "destination (default empty: machine stdout or human prompt)")
	}
	cmd.Flags().BoolVar(&o.force, "force", false, "authorize replacing an existing destination")
}

type constantValue struct {
	target *string
	value  string
}

func (v *constantValue) String() string { return "false" }
func (v *constantValue) Type() string   { return "bool" }
func (v *constantValue) Set(s string) error {
	b, e := strconv.ParseBool(s)
	if e == nil && b {
		*v.target = v.value
	}
	return e
}

type toggleValue struct {
	target   *bool
	positive bool
}

func (v *toggleValue) String() string { return strconv.FormatBool(*v.target == v.positive) }
func (v *toggleValue) Type() string   { return "bool" }
func (v *toggleValue) Set(s string) error {
	b, e := strconv.ParseBool(s)
	if e == nil {
		*v.target = b == v.positive
	}
	return e
}

func pair(cmd *cobra.Command, positive, negative string, target *bool, help string) {
	for _, entry := range []struct {
		name     string
		positive bool
	}{{positive, true}, {negative, false}} {
		cmd.Flags().Var(&toggleValue{target, entry.positive}, entry.name, help)
		cmd.Flags().Lookup(entry.name).NoOptDefVal = "true"
	}
}

func commandMetadata(cmd *cobra.Command) map[string]any {
	flags := []map[string]any{}
	cmd.InitDefaultHelpFlag()
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		flags = append(flags, map[string]any{"name": f.Name, "shorthand": f.Shorthand, "type": f.Value.Type(), "default": f.DefValue, "description": f.Usage, "no_option_value": f.NoOptDefVal, "annotations": f.Annotations})
	})
	inherited := []map[string]any{}
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		inherited = append(inherited, map[string]any{"name": f.Name, "type": f.Value.Type(), "default": f.DefValue})
	})
	children := []map[string]any{}
	for _, child := range cmd.Commands() {
		if child.Hidden {
			continue
		}
		children = append(children, commandMetadata(child))
	}
	return map[string]any{"name": cmd.Name(), "path": cmd.CommandPath(), "usage": cmd.Use, "description": cmd.Short, "aliases": cmd.Aliases, "positionals": cmd.Annotations, "flags": flags, "inherited_flags": inherited, "children": children}
}

// unsupportedTmux reports a refusal of the tmux in use: older than the floor,
// or a version that names no release. Its message carries the remedy, so the
// caller keeps the message and only the code names the cause.
func unsupportedTmux(err error) bool {
	var refused *tmux.VersionTooLowError
	return errors.As(err, &refused) && refused.Feature == ""
}
