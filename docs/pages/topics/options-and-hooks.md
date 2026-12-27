---
port: go
route: topics/options-and-hooks
title: Options and hooks
description: Read and update tmux options, and register commands for tmux events.
sidebar:
  label: Options and hooks
  group: Topics
  order: 6
tableOfContents: true
---

Use options to change tmux behavior, such as `automatic-rename` or the
status-line format. Use hooks to run commands on events such as
`session-renamed` or `after-split-window`. Choose the scope supported by the
option or hook.

## Reading and writing options

Read, set, or unset an option at its supported scope. Distinguish a local
override from the effective value inherited from a parent scope.

`pane.Options(ctx)` returns a fresh typed snapshot, including inherited values.
Its accessors return an `OptionValue`; use `OptionValue.Get` to distinguish a
present value from an absent one. Check the read error before inspecting the snapshot.

Use the handle that owns the option's scope. For example, `automatic-rename`
belongs to a window: use `Window.SetOption` or `Window.UnsetOption`, then read
`Window.Options` again for an updated snapshot.

For a single raw value, `Pane.RawOption` returns the string, its presence, and an
error. Do not treat an error as an absent option.

### Examples

After a successful write completes, read the option to obtain its updated value.
The following examples set, read, and unset an option:

```go
if err := window.SetOption(ctx, "automatic-rename", "off", tmux.SetOptionOptions{}); err != nil {
    return fmt.Errorf("set automatic rename: %w", err)
}
options, err := window.Options(ctx)
if err != nil {
    return fmt.Errorf("read window options: %w", err)
}
value, present := options.AutomaticRename().Get()
fmt.Println("automatic rename:", value, "present:", present)
if err := window.UnsetOption(ctx, "automatic-rename", tmux.UnsetOptionOptions{}); err != nil {
    return fmt.Errorf("unset automatic rename: %w", err)
}
```

## Hooks

Use `session.SetHook` to register a command and `session.Hooks` to read the
session's typed hook values. `session.UnsetHook` removes a registration.
`Session.SetHooks` writes indexed entries when an event needs more than one command.

Use `server.GlobalSessionScope()` for hooks shared by sessions. Keep hook
registration at a scope supported by the tmux event.

### Examples

tmux stores hook commands in indexed arrays, such as `after-new-window[0]`.

`Session.SetHooks` accepts indexed hook entries. Pass a context and check errors from
both mutations and reads; a successful write does not refresh earlier snapshots.

Set and list a session hook. The next section explains window and pane scopes:

```go
if err := session.SetHook(ctx, "session-renamed", "display-message 'renamed'"); err != nil {
    return fmt.Errorf("set session hook: %w", err)
}
value, present, err := session.RawHook(ctx, "session-renamed")
if err != nil {
    return fmt.Errorf("read session hooks: %w", err)
}
fmt.Println("session-renamed:", value, "present:", present)
```

<a id="window-and-pane-hook-scopes-are-mostly-fiction"></a>

## Supported hook scopes

A tmux hook can be global. Otherwise, the event decides whether it belongs to a
session, a window or a pane:

| Event | Where its hooks live |
| --- | --- |
| `pane-` events, such as `pane-died` | A pane, or a window for all its panes |
| `window-` events, such as `window-renamed`, except the two below | A window |
| `window-linked`, `window-unlinked` and other built-in events, such as `session-renamed` | A session |

[`set-hook`](/tmux/latest/manual/set-hook/) and
[`show-hooks`](/tmux/latest/manual/show-hooks/) accept `-w` or `-p` for every
built-in event, and tmux ignores a flag that does not fit. A session event set
with `-p` is stored in the session, and `show-hooks -p` with that event's name
returns the session's hook. Without a name, `show-hooks -w` and `-p` list one
window's or pane's own hooks. The [hook catalog](/tmux/latest/catalog/hooks/)
lists the events of one tmux release with their scopes.

`Session`, `Window` and `Pane` each have `SetHook`, `UnsetHook`, `RawHook` and
`Hooks`. For global hooks, call the same methods on
`server.GlobalSessionScope()`, or on `server.GlobalWindowScope()` for window and
pane events.

```go
const command = "display-message 'pane died'"
if err := pane.SetHook(ctx, "pane-died", command); err != nil {
    return fmt.Errorf("set pane hook: %w", err)
}
value, present, err := pane.RawHook(ctx, "pane-died")
if err != nil {
    return fmt.Errorf("read pane hook: %w", err)
}
fmt.Println("pane-died:", value, "present:", present)
```

`pane.SetHook(ctx, "after-new-window", command)` returns an error that matches
`tmux.ErrInvalidOption`, and nothing reaches tmux. Reads do not check the scope:
`pane.RawHook(ctx, "after-new-window")` returns the session's hook.

Set a hook globally when its event ends the pane, window, session or client it
is about, such as `pane-exited`, `after-kill-pane`, `window-unlinked`,
`session-closed` or `client-detached`. tmux can look for the hook after that
object is gone, so a hook on one object can miss its own event and run for
another's. Do the same for `window-layout-changed` before tmux 3.8, and for
`after-swap-window` from tmux 3.8. In a global `pane-exited` hook,
`#{hook_pane}` holds the pane's ID.

A hook for a new object, such as `session-created`, also has to be global,
because that object has no hooks yet. When a server's last session ends, even a
global hook may not run. `pane-died` works on one pane: it runs when
`remain-on-exit` keeps the pane after its program ends.

## tmux version compatibility

Check the library's supported tmux versions before using a version-specific
option or hook.

<details>
<summary>tmux manual and source</summary>

The tmux manual defines [option scopes and inherited reads](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/tmux.1#L4725).
Unsetting a local value restores inheritance. Hook programs run in tmux when
their event occurs; see the [hook implementation](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/cmd-set-option.c).
The manual says that hooks can be
[global or belong to a session, window or pane](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/tmux.1#L6399-L6400).
tmux 3.2 [moved window and pane events](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/CHANGES#L1506-L1525)
out of the session table, and tmux 3.3
[returned `window-linked` and `window-unlinked`](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/options-table.c#L2028-L2042)
to it. tmux
[picks the table from the event's name](https://github.com/tmux/tmux/blob/94796f6b1182507efac8a272fc309a79e22e58a5/options.c#L1014).

</details>
