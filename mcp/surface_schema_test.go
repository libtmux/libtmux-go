package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	tmuxmcp "github.com/libtmux/libtmux-go/mcp"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The manifest tests hold the surface a client is offered: names, toolsets,
// annotations, and the schemas each tool publishes. None of them calls a tool
// and reads what comes back, so a handler could answer with a shape its own
// output schema rejects and every gate would stay green. This sweep closes
// that: it calls every advertised tool against a real tmux server and holds
// each reply to the schema its tool published.

// surfaceFixture is what the sweep addresses, filled in as it goes.
type surfaceFixture struct {
	session, otherSession string
	window, otherWindow   string
	pane, otherPane       string
}

// surfaceStep is one tool called with arguments the fixture supplies.
type surfaceStep struct {
	tool    string
	minimum string
	// arguments are built rather than fixed, because most of them name an id
	// that only exists once the sweep has run.
	arguments func(*surfaceFixture) map[string]any
	// keep reads something out of the reply for a later step.
	keep func(*surfaceFixture, map[string]any)
	// mayFail marks a call whose failure is a legitimate answer here, and whose
	// reply is therefore not held to the output schema.
	mayFail bool
}

func TestEveryToolAnswersTheSchemaItPublishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	request := tmux.NewSessionRequest{Name: "sweep"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	advertised := map[string]*sdk.Tool{}
	for _, tool := range listed.Tools {
		advertised[tool.Name] = tool
	}

	held := &surfaceFixture{}
	called := map[string]bool{}
	for _, one := range surfaceSweep() {
		tool, offered := advertised[one.tool]
		if !offered {
			t.Errorf("the sweep calls %q, which is not advertised", one.tool)
			continue
		}
		called[one.tool] = true
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: one.tool, Arguments: one.arguments(held),
		})
		if one.minimum != "" {
			minimum, parseErr := tmux.ParseVersion(one.minimum)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			if errors.Is(target.RequireVersion(ctx, minimum), tmux.ErrVersionTooLow) {
				text := surfaceResultText(result)
				if err != nil {
					text = err.Error()
				}
				if (err == nil && !result.IsError) || !strings.Contains(text, "version too low") || !strings.Contains(text, one.minimum) {
					t.Fatalf("%s did not report its %s requirement: %s", one.tool, one.minimum, text)
				}
				continue
			}
		}
		if err != nil {
			if one.mayFail {
				continue
			}
			t.Fatalf("%s: %v", one.tool, err)
		}
		if result.IsError {
			if one.mayFail {
				continue
			}
			t.Fatalf("%s: %s", one.tool, surfaceResultText(result))
		}
		if one.keep != nil {
			encoded, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatalf("%s: encode reply: %v", one.tool, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("%s: decode reply: %v", one.tool, err)
			}
			one.keep(held, decoded)
		}
		if err := answersItsSchema(tool, result); err != nil {
			t.Errorf("%s: %v", one.tool, err)
		}
	}
	for name := range advertised {
		if !called[name] {
			t.Errorf("%s is advertised and the sweep never calls it", name)
		}
	}
}

// A tool answering its own schema does not prove it acted: tmux accepts a
// server-scoped write of a session option without complaint and changes
// nothing, so a setter aimed at the wrong scope can report success and leave
// the option alone. libtmux-go refuses that write before tmux runs, which is
// what makes it loud here; this reads the value back through the surface so a
// setter that stops taking effect fails even if the refusal is ever relaxed.
func TestSettersChangeWhatTheyReport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	request := tmux.NewSessionRequest{Name: "effect"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	sessions, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "list_sessions"})
	if err != nil || sessions.IsError {
		t.Fatalf("list_sessions = (%v, %v)", surfaceResultText(sessions), err)
	}
	sessionID := firstListedID(t, sessions, "sessions")
	windows, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "list_windows"})
	if err != nil || windows.IsError {
		t.Fatalf("list_windows = (%v, %v)", surfaceResultText(windows), err)
	}
	windowID := firstListedID(t, windows, "windows")

	for _, effect := range []struct {
		name      string
		set       string
		arguments map[string]any
		option    string
		scope     string
		target    string
		want      string
	}{
		{
			name: "mouse on", set: "set_mouse_enabled",
			arguments: map[string]any{"enabled": true},
			option:    "mouse", scope: "session", target: sessionID, want: "on",
		},
		{
			name: "mouse off", set: "set_mouse_enabled",
			arguments: map[string]any{"enabled": false},
			option:    "mouse", scope: "session", target: sessionID, want: "off",
		},
		{
			name: "history limit", set: "set_history_limit",
			arguments: map[string]any{"session_id": sessionID, "lines": 4321},
			option:    "history-limit", scope: "session", target: sessionID,
			want: "4321",
		},
		{
			name: "synchronize panes", set: "set_synchronize_panes",
			arguments: map[string]any{"window_id": windowID, "enabled": true},
			option:    "synchronize-panes", scope: "window", target: windowID,
			want: "on",
		},
	} {
		t.Run(effect.name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &sdk.CallToolParams{
				Name: effect.set, Arguments: effect.arguments,
			})
			if err != nil {
				t.Fatalf("%s: %v", effect.set, err)
			}
			if result.IsError {
				t.Fatalf("%s: %s", effect.set, surfaceResultText(result))
			}
			read, err := session.CallTool(ctx, &sdk.CallToolParams{
				Name: "show_option",
				Arguments: map[string]any{
					// mouse is written as the global session option, which a
					// session reads by inheritance rather than as its own.
					"name": effect.option, "scope": effect.scope,
					"target": effect.target, "effective": true,
				},
			})
			if err != nil || read.IsError {
				t.Fatalf("show_option %s: (%v, %v)",
					effect.option, surfaceResultText(read), err)
			}
			structured, ok := read.StructuredContent.(map[string]any)
			if !ok {
				t.Fatalf("show_option %s answered no object", effect.option)
			}
			if value, _ := structured["value"].(string); value != effect.want {
				t.Errorf("%s reported success but %s reads %q, want %q",
					effect.set, effect.option, value, effect.want)
			}
		})
	}
}

// answersItsSchema holds one reply to the schema its tool published.
func answersItsSchema(tool *sdk.Tool, result *sdk.CallToolResult) error {
	if tool.OutputSchema == nil {
		return nil
	}
	encoded, err := json.Marshal(tool.OutputSchema)
	if err != nil {
		return err
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(encoded, &schema); err != nil {
		return err
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return err
	}
	// Through JSON, because that is how a client receives it: a Go value that
	// marshals to something the schema rejects is the failure being looked for.
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(structured, &value); err != nil {
		return err
	}
	if err := resolved.Validate(value); err != nil {
		return fmt.Errorf("reply does not answer its own output schema: %w", err)
	}
	return nil
}

func surfaceResultText(result *sdk.CallToolResult) string {
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			return text.Text
		}
	}
	return ""
}

// surfaceSweep orders the calls so that every id one step names was created by
// an earlier one, and so that the teardown toolset runs last against objects
// the sweep made rather than the ones it is still using.
func surfaceSweep() []surfaceStep {
	none := func(*surfaceFixture) map[string]any { return map[string]any{} }
	firstID := func(rows any) string {
		list, ok := rows.([]any)
		if !ok || len(list) == 0 {
			return ""
		}
		row, ok := list[0].(map[string]any)
		if !ok {
			return ""
		}
		id, _ := row["id"].(string)
		return id
	}
	return []surfaceStep{
		{tool: "list_sessions", arguments: none, keep: func(f *surfaceFixture, r map[string]any) {
			f.session = firstID(r["sessions"])
		}},
		{tool: "list_windows", arguments: none, keep: func(f *surfaceFixture, r map[string]any) {
			f.window = firstID(r["windows"])
		}},
		{tool: "list_panes", arguments: none, keep: func(f *surfaceFixture, r map[string]any) {
			f.pane = firstID(r["panes"])
		}},
		{tool: "get_server_info", arguments: none},
		{tool: "get_session_info", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"session_id": f.session}
		}},
		{tool: "get_window_info", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window}
		}},
		{tool: "get_pane_info", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane}
		}},
		{tool: "capture_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane}
		}},
		{tool: "capture_since", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane}
		}},
		{tool: "snapshot_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane}
		}},
		{tool: "search_panes", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"pattern": "tmuxtest"}
		}},
		{tool: "find_pane_by_position", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window, "position": "top-left"}
		}},
		{tool: "wait_for_text", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{
				"pane_id": f.pane, "patterns": []any{"tmuxtest"}, "timeout": 5,
			}
		}},
		{tool: "get_tmux_variables", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"names": []any{"pid"}}
		}},
		{tool: "show_option", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"name": "history-limit"}
		}},
		{tool: "show_environment", arguments: none},
		{tool: "show_hooks", arguments: none},
		{tool: "call_read_tools_batch", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"operations": []any{
				map[string]any{"tool": "list_panes", "arguments": map[string]any{}},
			}}
		}},

		{tool: "create_session", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"session_name": "swept"}
		}, keep: func(f *surfaceFixture, r map[string]any) {
			f.otherSession, _ = r["sessionId"].(string)
		}},
		{tool: "create_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"session_id": f.otherSession, "window_name": "made"}
		}, keep: func(f *surfaceFixture, r map[string]any) {
			f.otherWindow, _ = r["windowId"].(string)
		}},
		{tool: "split_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "direction": "below"}
		}, keep: func(f *surfaceFixture, r map[string]any) {
			f.otherPane, _ = r["paneId"].(string)
		}},
		{tool: "respawn_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.otherPane}
		}},
		{tool: "run_shell_command", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "command": "true", "timeout": 10}
		}},
		{tool: "send_keys", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "keys": []any{"Escape"}}
		}},
		{tool: "send_keys_batch", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"operations": []any{
				map[string]any{"pane_id": f.pane, "keys": []any{"Escape"}},
			}}
		}},
		{tool: "paste_text", minimum: "3.4", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "text": "swept"}
		}},
		{tool: "set_synchronize_panes", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window, "enabled": false}
		}},

		{tool: "rename_session", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"session_id": f.session, "new_name": "swept-session"}
		}},
		{tool: "rename_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window, "new_name": "swept-window"}
		}},
		{tool: "select_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window}
		}},
		{tool: "select_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane}
		}},
		{tool: "select_layout", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window, "layout": "even-vertical"}
		}},
		{tool: "resize_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.window, "width": 100, "height": 30}
		}},
		{tool: "resize_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "height": 12}
		}},
		{tool: "move_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{
				"window_id": f.otherWindow, "session_id": f.otherSession, "index": 9,
			}
		}},
		{tool: "swap_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "other_pane_id": f.otherPane}
		}},
		{tool: "move_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.otherPane, "target_window_id": f.otherWindow, "direction": "right"}
		}},
		{tool: "break_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.otherPane, "name": "broke"}
		}},
		{tool: "set_pane_title", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.pane, "title": "swept"}
		}},
		{tool: "signal_channel", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"channel": "sweep"}
		}},
		{tool: "wait_for_channel", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"channel": "sweep", "timeout": 5}
		}},
		{tool: "set_mouse_enabled", arguments: func(*surfaceFixture) map[string]any {
			return map[string]any{"enabled": false}
		}},
		{tool: "set_history_limit", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"session_id": f.session, "lines": 5000}
		}},

		// Teardown last, and only against what the sweep made itself.
		{tool: "clear_pane_scrollback", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.otherPane}
		}},
		{tool: "kill_pane", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"pane_id": f.otherPane}
		}},
		{tool: "kill_window", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"window_id": f.otherWindow}
		}},
		{tool: "kill_session", arguments: func(f *surfaceFixture) map[string]any {
			return map[string]any{"session_id": f.otherSession}
		}},
	}
}

// A mistyped filter or argument name must say what was wrong and what would
// have been right, because the caller is an agent that cannot see the schema
// it already read.
func TestMistakesNameTheirRemedy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	request := tmux.NewSessionRequest{Name: "mistakes"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	for _, test := range []struct {
		name      string
		tool      string
		arguments map[string]any
		want      []string
	}{
		{
			"unknown session filter", "list_windows",
			map[string]any{"session": "nope"},
			[]string{"nope", "list_sessions"},
		},
		{
			"wrong argument name", "create_session",
			map[string]any{"name": "x"},
			[]string{"name", "session_name"},
		},
		// A batch offers one shape per tool it can call. A member that fits
		// none must still be named, with what is wrong with it.
		{
			"batch member calls a tool a batch cannot", "call_read_tools_batch",
			map[string]any{"operations": []any{
				map[string]any{"tool": "list_sessions"},
				map[string]any{"tool": "kill_pane", "arguments": map[string]any{"pane_id": "%0"}},
			}},
			[]string{"operation 1", "kill_pane", "capture_pane"},
		},
		{
			"batch member misspells an argument", "call_read_tools_batch",
			map[string]any{"operations": []any{
				map[string]any{"tool": "get_pane_info", "arguments": map[string]any{"pane": "%0"}},
			}},
			[]string{"operation 0", "get_pane_info", "pane_id"},
		},
		{
			"pane id without its sign", "get_pane_info",
			map[string]any{"pane_id": "1"},
			[]string{`"1"`, "%3", "list_panes"},
		},
		// A required id sent blank used to mean the active pane, which in a
		// shared terminal can be the person's.
		{
			"blank pane id on input", "send_keys",
			map[string]any{"pane_id": "", "keys": []any{"x"}},
			[]string{"pane_id is empty", "%3", "list_panes"},
		},
		{
			"whitespace pane id on input", "paste_text",
			map[string]any{"pane_id": " ", "text": "x"},
			[]string{"pane_id is empty"},
		},
		// The same guard applies where a batch schema requires the id.
		{
			"blank pane id in a key batch", "send_keys_batch",
			map[string]any{"operations": []any{
				map[string]any{"pane_id": "", "keys": []any{"x"}},
			}},
			[]string{"operations[0].pane_id is empty", "%3", "list_panes"},
		},
		{
			"blank pane id in a read batch", "call_read_tools_batch",
			map[string]any{"operations": []any{
				map[string]any{"tool": "list_sessions"},
				map[string]any{"tool": "get_pane_info", "arguments": map[string]any{"pane_id": " "}},
			}},
			[]string{"operations[1].arguments.pane_id is empty", "%3", "list_panes"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.CallTool(ctx, &sdk.CallToolParams{
				Name: test.tool, Arguments: test.arguments,
			})
			if err != nil {
				t.Fatal(err)
			}
			text := surfaceResultText(result)
			if !result.IsError {
				t.Fatalf("%s %v answered %q, want an error", test.tool, test.arguments, text)
			}
			for _, want := range test.want {
				if !strings.Contains(text, want) {
					t.Errorf("error %q does not mention %q", text, want)
				}
			}
		})
	}
}

// A tool the server was not started with is unknown to the client, which then
// has no way to learn that a setting would grant it.
func TestAnUngrantedToolNamesItsToolset(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	t.Setenv(tmuxmcp.ToolsetsEnvironmentVariable, "inspect,manage,execute")
	request := tmux.NewSessionRequest{Name: "ungranted"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	_, err = session.CallTool(ctx, &sdk.CallToolParams{
		Name: "kill_pane", Arguments: map[string]any{"pane_id": "%0"},
	})
	if err == nil || !strings.Contains(err.Error(), "teardown toolset") ||
		!strings.Contains(err.Error(), tmuxmcp.ToolsetsEnvironmentVariable) {
		t.Fatalf("kill_pane without teardown = %v, want the toolset that grants it", err)
	}
	_, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "kill_everything"})
	if err == nil || strings.Contains(err.Error(), "toolset") {
		t.Fatalf("a tool that does not exist = %v, want a plain unknown tool", err)
	}
}

// A call refused for a blank required id is still a call, and the audit
// record must show it as refused.
func TestABlankIDRefusalIsAudited(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(tmuxmcp.AuditEnvironmentVariable, auditPath)
	request := tmux.NewSessionRequest{Name: "audited"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	result, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name: "send_keys", Arguments: map[string]any{"pane_id": "", "keys": []any{"x"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("send_keys with a blank pane_id answered %q, want an error", surfaceResultText(result))
	}
	record, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(record), `"tool":"send_keys"`) ||
		!strings.Contains(string(record), `"outcome":"refused"`) {
		t.Fatalf("audit record = %q, want send_keys refused", record)
	}
}

func decodeStructuredMap(t *testing.T, result *sdk.CallToolResult) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("encode reply: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	return decoded
}

func TestCreateSessionReturnsInitialWindowAndPaneIDs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	request := tmux.NewSessionRequest{Name: "seed"}
	target := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	session, closeSession, err := connectExampleClient(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	created, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "create_session",
		Arguments: map[string]any{"session_name": "alpha"},
	})
	if err != nil || created.IsError {
		t.Fatalf("create_session = (%q, %v)", surfaceResultText(created), err)
	}
	fields := decodeStructuredMap(t, created)
	windowID, _ := fields["windowId"].(string)
	paneID, _ := fields["paneId"].(string)
	if !strings.HasPrefix(windowID, "@") || !strings.HasPrefix(paneID, "%") {
		t.Fatalf("create_session ids = %#v, want windowId (@...) and paneId (%%...)", fields)
	}
	paneInfo, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "get_pane_info",
		Arguments: map[string]any{"pane_id": paneID},
	})
	if err != nil || paneInfo.IsError {
		t.Fatalf("get_pane_info(%s) = (%q, %v)", paneID, surfaceResultText(paneInfo), err)
	}
}

func TestScopedLookupsAndFiltersAvoidFullSnapshots(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	request := tmux.NewSessionRequest{Name: "alpha"}
	base := tmuxtest.NewServerWithOptions(ctx, t, tmuxtest.ServerOptions{
		FixedShell: true, InitialSession: &request,
	})
	if _, err := base.NewSession(ctx, tmux.NewSessionRequest{Name: "beta"}); err != nil {
		t.Fatal(err)
	}
	var snapshotListings atomic.Int32
	observed, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath:         base.SocketPath(),
		ConfigFile:         base.ConfigFile(),
		ProcessEnvironment: base.ProcessEnvironment(),
		CommandObserver: func(trace tmux.CommandTrace) {
			if trace.Subcommand == "list-clients" {
				snapshotListings.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, closeSession, err := connectExampleClient(ctx, observed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)

	listedSessions, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "list_sessions",
		Arguments: map[string]any{"name": "beta"},
	})
	if err != nil || listedSessions.IsError {
		t.Fatalf("list_sessions(name) = (%q, %v)", surfaceResultText(listedSessions), err)
	}
	rows, _ := decodeStructuredMap(t, listedSessions)["sessions"].([]any)
	if len(rows) != 1 {
		t.Fatalf("list_sessions(name=beta) = %#v, want only beta", rows)
	}
	firstRow, ok := rows[0].(map[string]any)
	if !ok || firstRow["name"] != "beta" {
		t.Fatalf("list_sessions(name=beta) = %#v, want only beta", rows)
	}
	alphaSession, err := base.SessionByName(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	betaSession, err := base.SessionByName(ctx, "beta")
	if err != nil {
		t.Fatal(err)
	}
	alphaWindow, err := alphaSession.ResolveActiveWindow(ctx)
	if err != nil {
		t.Fatal(err)
	}

	snapshotListings.Store(0)
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"get_session_info", map[string]any{"session_id": alphaSession.ID().String()}},
		{"list_windows", map[string]any{"session_id": alphaSession.ID().String()}},
		{"list_panes", map[string]any{"session_id": alphaSession.ID().String()}},
		{"list_panes", map[string]any{"window_id": alphaWindow.ID().String()}},
		{"show_environment", map[string]any{"session_id": alphaSession.ID().String()}},
		{"rename_session", map[string]any{"session_id": betaSession.ID().String(), "new_name": "gamma"}},
	} {
		result, callErr := session.CallTool(ctx, &sdk.CallToolParams{Name: call.name, Arguments: call.args})
		if callErr != nil || result.IsError {
			t.Fatalf("%s(%#v) = (%q, %v)", call.name, call.args, surfaceResultText(result), callErr)
		}
	}
	if got := snapshotListings.Load(); got != 0 {
		t.Fatalf("scoped session/window operations triggered %d list-clients full snapshots, want 0", got)
	}

	alphaPane, err := alphaWindow.ResolveActivePane(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Verify fractional sub-second wait timeout rounds up via math.Ceil on wire calls.
	subSecondWait, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name: "wait_for_text",
		Arguments: map[string]any{
			"pane_id": alphaPane.ID().String(),
			"patterns": []string{
				"NEVER_MATCH_SUBSECOND_CEILING",
			},
			"timeout": 0.1,
		},
	})
	if err != nil || subSecondWait.IsError {
		t.Fatalf("wait_for_text(0.1s) = (%q, %v)", surfaceResultText(subSecondWait), err)
	}
	if effective, _ := decodeStructuredMap(t, subSecondWait)["effectiveTimeoutSeconds"].(float64); effective != 1 {
		t.Fatalf("wait_for_text(0.1s) effectiveTimeoutSeconds = %v, want 1", effective)
	}

	// tmux.Session.NewWindow runs one refreshCreatedWindow snapshot inside the
	// core module; confirm MCP adds no extra resolveSession full snapshot.
	snapshotListings.Store(0)
	createdWindow, callErr := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "create_window",
		Arguments: map[string]any{"session_id": alphaSession.ID().String(), "window_name": "extra"},
	})
	if callErr != nil || createdWindow.IsError {
		t.Fatalf("create_window = (%q, %v)", surfaceResultText(createdWindow), callErr)
	}
	if got := snapshotListings.Load(); got > 1 {
		t.Fatalf("create_window triggered %d list-clients full snapshots, want at most 1", got)
	}

	// Conflicting selectors, retired parameters, nonexistent targets, and malformed IDs.
	for _, invalid := range []struct {
		name string
		args map[string]any
	}{
		{"list_windows", map[string]any{"session": "alpha", "session_id": alphaSession.ID().String()}},
		{"show_environment", map[string]any{"session": "alpha", "session_id": alphaSession.ID().String()}},
		{"list_panes", map[string]any{"session_id": alphaSession.ID().String(), "window_id": alphaWindow.ID().String()}},
		{"wait_for_channel", map[string]any{"channel": "c", "drain_first": true}},
		{"get_session_info", map[string]any{"session_id": "$999"}},
		{"list_windows", map[string]any{"session_id": "$999"}},
		{"list_panes", map[string]any{"session_id": "$999"}},
		{"list_panes", map[string]any{"window_id": "@999"}},
		{"show_environment", map[string]any{"session_id": "$999"}},
		{"rename_session", map[string]any{"session_id": "$999", "new_name": "delta"}},
		{"move_window", map[string]any{"window_id": alphaWindow.ID().String(), "session_id": "$999"}},
		{"create_window", map[string]any{"session_id": "$999"}},
		{"kill_session", map[string]any{"session_id": "$999"}},
		{"list_panes", map[string]any{"window_id": "not-a-window-id"}},
		{"list_windows", map[string]any{"session_id": "not-a-session-id"}},
	} {
		result, callErr := session.CallTool(ctx, &sdk.CallToolParams{Name: invalid.name, Arguments: invalid.args})
		if callErr == nil && !result.IsError {
			t.Errorf("%s(%#v) succeeded, want rejection", invalid.name, invalid.args)
		}
	}
}
