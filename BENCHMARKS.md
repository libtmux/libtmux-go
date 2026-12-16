# What each execution path costs

Building one six-pane window through every path compatible with the running
tmux. Subprocess and chained rows run on every supported release; owned
connection rows require tmux 3.7. Regenerate with:

```console
$ go -C benchmarks run .
```

The `benchmarks` module is the source of these numbers and also the gate on
them. The command above prints the table; `go -C benchmarks test ./...` runs the
same measurement and fails if compatible paths answer differently, so a cost
comparison cannot quietly measure different work. CI runs both and publishes
what it printed, so these can be checked against another run.

The tables below combine current measurements on tmux 3.4 and tmux 3.8
(`unnamed processor, 16 threads, linux/arm64, go1.26.5`) with historical
captures from `12th Gen Intel(R) Core(TM) i7-12700H, 10 threads, linux,
go1.26.5`. The historical tables (`3.2a`, `3.3a`, `3.5`–`3.7c`) predate both the
command version check and the tmux 3.7 gate on owned-connection paths, so they
still include connection rows below 3.7 that the current benchmark omits;
`3.2a` predates the `3.3a` support floor.

## tmux 3.2a

Historical capture (predates the `3.3a` support floor, command version check,
and 3.7 owned-connection gate).

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   105ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 21ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              22ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    67ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        7ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.3a

Historical pre-version-gate capture. Current `go -C benchmarks run .` omits
owned-connection rows below tmux 3.7.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   105ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 17ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              23ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    49ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        8ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.4

Recorded on `unnamed processor, 16 threads, linux/arm64, go1.26.5`. Owned
connection rows require tmux 3.7 and are omitted on 3.4.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                    91ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
chained                    61ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.5

Historical pre-version-gate capture. Current `go -C benchmarks run .` omits
owned-connection rows below tmux 3.7.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   143ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 52ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              56ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    73ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        9ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.6

Historical pre-version-gate capture. Current `go -C benchmarks run .` omits
owned-connection rows below tmux 3.7.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   108ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 28ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              25ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    60ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection       18ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.7

Historical pre-version-gate capture.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   113ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 19ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              23ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    46ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        9ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.7a

Historical pre-version-gate capture.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   187ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 19ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              20ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    60ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection       10ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.7b

Historical pre-version-gate capture.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                    92ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 21ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              25ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    72ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        7ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.7c

Historical pre-version-gate capture.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                   102ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 18ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              21ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    48ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection        8ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## tmux 3.8

Recorded on `unnamed processor, 16 threads, linux/arm64, go1.26.5`.

```text
path                       wall   processes  clients  query answer
----------------------------------------------------------------------------------------
process                    60ms          17        0  7 panes on the server [0 0 1 2 3 4 5]
connection                 24ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
concurrent x4              25ms           0        4  7 panes on the server [0 0 1 2 3 4 5]
chained                    38ms          10        0  7 panes on the server [0 0 1 2 3 4 5]
chained + connection       12ms           0        1  7 panes on the server [0 0 1 2 3 4 5]
```

## What local `tmuxq` queries cost

Filtering 1,000 in-memory records with a 50% match rate on `linux/arm64`,
`go1.26.5` (`-16` runtime threads), reusing one non-retained scratch copy across
iterations:

```console
$ go test -run '^$' -bench . -benchmem ./tmuxq
```

| Benchmark | Time | Bytes | Allocations |
| --- | ---: | ---: | ---: |
| `BenchmarkWhere` | 9,570 ns/op | 32,802 B/op | 2 allocs/op |
| `BenchmarkMatching` | 9,574 ns/op | 32,801 B/op | 2 allocs/op |
| `BenchmarkWhereSeq` | 2,799 ns/op | 32 B/op | 1 allocs/op |
| `BenchmarkFirstMissAll` | 1,880 ns/op | 32 B/op | 1 allocs/op |

`Where` and `Matching` preallocate one backing slice for the worst-case match
count (`32,768` bytes for 1,000 32-byte records) plus one heap-escaped `candidate`
scratch variable (`32` bytes) shared across every call to the indirect
`func(*T) bool` predicate. `WhereSeq` and `First` do not return a slice, so
they perform only the single `32`-byte `candidate` heap allocation (`func literal`
does not escape).

## What one MCP call costs

The tables above measure the ways of reaching tmux. This measures the layer a
client talks to: one tool call, decoded and validated, against a real tmux.

```console
$ go -C mcp test -run '^$' -bench . -benchtime 60x -benchmem .
```

Only the allocation counts are recorded, and deliberately. Talking to tmux
dominates the wall clock of every call here, and the clock moves with whatever
else the machine is running -- the same six calls span 15ms to 44ms between
runs on an idle laptop and a busy one, while their allocation counts move far
less. Publishing the times per release would be recording the load rather than
the server. Compare one revision against another on one machine, and watch the
allocations.

The table is a 60-iteration run on `unnamed processor, 16 threads, linux/arm64`,
`go1.26.5`, and `tmux 3.8`. These calls reuse MCP's provenance-bound control
connection instead of starting a tmux process for each command. The control
protocol allocates more Go objects than the older subprocess-backed MCP path;
the execution-path tables above show the process reduction that trade buys.

| Call | allocs/op |
| --- | --- |
| `get_tmux_variables` | 456 |
| `get_pane_info` | 1,578 |
| `capture_pane` | 2,209 |
| `list_sessions` | 2,793 |
| `get_server_info` | 2,944 |
| `list_panes` | 3,141 |

Two of these measure a claim rather than a cost.

**A batch saves framing, not server work.** Three listings batched and the same
three sent one at a time run the same tmux commands. The batch allocates 1.59MB
(10,937 allocs) against 1.49MB (8,676 allocs) and, over a real pipe rather than
the in-memory transport these run on, spends one round trip rather than three.
Its reason to exist is the caller's turn, not the server's CPU.

**`capture_since` has a break-even.** It reads the pane and then fingerprints
the rows to mint a cursor, so it costs more than a plain capture and returns a
cursor in every reply. On an 80x24 pane of short lines that is about 371 bytes
against 172, and `capture_pane` wins on both counts. It earns its place on a
wide pane holding full lines, read repeatedly -- which is what it is for, and
is worth knowing is not every pane.

## What moving bytes costs

A payload going into tmux and a scrollback coming out, measured on
`unnamed processor, 16 threads, linux/arm64, go1.26.5` against `tmux 3.8`, 20
iterations per size:

```console
$ go test ./tmux/ \
    -run '^$' \
    -bench 'Benchmark(LoadBufferFrom|SaveBufferTo|CaptureScrollback)' \
    -benchtime 20x \
    -benchmem
```

| Payload | `LoadBufferFrom` | `SaveBufferTo` |
| --- | ---: | ---: |
| 8 KiB | 58,764 B/op, 175 allocs | 63,478 B/op, 174 allocs |
| 1 MiB | 58,188 B/op, 173 allocs | 58,619 B/op, 172 allocs |
| 8 MiB | 63,817 B/op, 174 allocs | 63,222 B/op, 174 allocs |

**The point of the table is the column that does not move.** A thousandfold
payload costs the same allocations, because the bytes cross a pipe in 32 KiB
steps and never land in Go's heap. Throughput does move with size, from
3.1MB/s at 8 KiB to 263MB/s–282MB/s at 8 MiB, because a fixed subprocess spawn
of roughly 2–3ms is most of a small transfer and little of a large one.

**Above 16 KiB there is nothing to compare against.** `Server.SetBuffer`
carries its payload in the command itself, and tmux refuses a command over
`MAX_IMSGSIZE`, 16384 bytes, with `command too long`. Measured on 3.2a and
3.7c, the largest payload it accepts is about 16.3 KB, and any payload holding
a NUL is refused at any size.

Reading a 1500-line scrollback shows the same trade in the other direction:

| Call | Cost |
| --- | ---: |
| `Pane.CaptureTo` | 2.1ms, 30,909 B/op, 92 allocs |
| `Pane.CaptureBytes` | 2.4ms, 257,653 B/op, 112 allocs |

`CaptureBytes` returns the screen, so it allocates it; `CaptureTo` writes it,
so it does not. On fast pipes that streaming write avoids allocating the
full screen buffer on the Go heap, which stops growing where the returned slice
keeps going.

## What waiting for a pane costs

Waiting for a pane to print something, both ways, against the same output:
`tmux.Poll` re-reading the screen every 10ms, and `PaneObservation.WaitFor`
woken by tmux. Ten waits each, for output 150ms away, on `tmux 3.8` (`unnamed
processor, 16 threads, linux/arm64, go1.26.5`). `go -C benchmarks run .` prints
this table too, and `TestWaitingEventDrivenCostsFewerProcesses` gates the
comparison.

```text
path                       wall   processes  clients  measurement
----------------------------------------------------------------------------------------
polled capture            160ms          18        0  10 waits for output 150ms away
event-driven              158ms           2        1  10 waits for output 150ms away
```

The wall clock is the same because the output is what both are waiting for:
150ms of it, which no way of asking makes shorter. What differs is the asking.
Polling spends a tmux process per read, so the count tracks how long the wait
lasts and how often it looks; being woken spends the two the keystroke itself
costs, however long the wait runs. The price is the attached client the
observation holds, which `list-clients` shows and `session_attached` counts.

## What waiting and watching cost

The claims this server makes about not spending a caller's turn, measured
rather than asserted. Reproduce with `scripts/drive-mcp` or the probe in the
testing skill; historical capture on `12th Gen Intel(R) Core(TM) i7-12700H,
10 threads, linux, go1.26.5` against tmux 3.7b.

| Question | Measured |
| --- | --- |
| Does a long wait block anything else? | a `list_sessions` costs **3.0ms** on a quiet server and **5.7ms** with eight 20-second waits in flight |
| How fast does a pane change reach a subscriber? | **23ms** median from the write to the `notifications/resources/updated` |
| Is a burst coalesced? | 500 lines written in 2.0s produced **1 notification**, not 500 |
| What do twenty more subscribers cost? | **no additional control-mode client** while they watch panes of one session: one connection serves them all, and it closes when the last subscriber goes |
| What does watching across sessions cost? | **one control-mode client per session holding a watched pane**, however many panes that is: tmux reports a pane's output only to a client attached to its session. Six sessions with a watched pane each cost six; four panes in one session cost one |
| Can a call in flight be taken back? | `notifications/cancelled` is answered in **1ms** median, 2ms worst |
| How many calls can be in flight at once? | **64 fired, 64 answered in 0.21s**, every id matched |

The first row is the one to keep an eye on. These tools await throughout, so a
wait holds no connection and blocks no other call; if that number ever starts
tracking the number of waits open, something has started blocking that did not
before.

## Reading it

**The answer column checks equivalence.** Every row builds the same six-pane
topology and runs the same `SearchPanes` query. Only the execution path changes.

**Count invocations, not milliseconds.** Wall clock moves with the machine, the
tmux version, and what else is running. The process column does not: every
version reports 17 for direct subprocess operations in the measured build and
10 for the plan; connection rows report zero. Compare those counts against CI
before comparing wall time.

**Part of the process-to-chained gap is work, not batching.** The direct build
materializes a record after each mutation, because that is what its methods
return. A plan reports IDs and statuses instead. A caller who needs a record per
step is choosing the direct API knowingly, and the 17 includes what that costs.

**A control connection is a tmux client.** That is the clients column, and it is
why `Session.OpenControl` is explicit rather than the default: a configuration
keyed on `session_attached` sees it. On tmux before 3.6, destroying the attached
session follows that session's `detach-on-destroy` policy and may end the
connection. That lifecycle difference does not change the control protocol or
the rows measured here.

**Chaining pays on processes, less on a connection.** Grouping removes a process
per command, which is the whole win over a tmux process. Over a connection there
is no process to remove and tmux still answers each command in a list
separately, so what a plan is worth there is the forward reference and one round
of results rather than speed.

**Streaming is not a row.** The rows compare ways to perform the same build.
`Session.OpenNotifications` performs no build; it owns one observation client
and reads what tmux says while something else does the work.

**`chained` is one planner of two.** A plan groups its commands through a
`Planner`, and the row above uses the default, which folds every run of
commands that neither answer nor create something. `Sequential` folds nothing,
which is how a failure that grouping made ambiguous gets isolated. Both
produce the same successful results and differ only in invocations;
`TestPlannersAgreeOnResultsAndDifferOnCost` is where that is measured.

**Concurrency is a size, not a speed.** `concurrent x4` uses one owned
`Connection` with four lanes, so four commands can be in flight. The build is a
sequence with little to overlap, so the row moves with machine load. The stable
change is `clients`: every lane is one attached tmux client. Add lanes for
parallel readers, not for a serial workload.

## What parsing a workspace document costs

No tmux and no disk: decoding YAML into the document map and normalizing it
into a build plan, on a fixed six-window, three-pane-each document.

```console
$ go -C workspace test ./internal/cli/ \
    -run '^$' \
    -bench 'BenchmarkDecodeDocument|BenchmarkNormalize' \
    -benchmem
```

| Call | Cost |
| --- | ---: |
| `decodeDocument` | 112,576 B/op, 1,703 allocs |
| `normalizeSource` | 15,307 B/op, 401 allocs |

Recorded on `unnamed processor, 16 threads, linux/arm64, go1.26.5`. Watch
allocations, not wall time, for the reason given above; `decodeDocument` costs
more than `normalizeSource` because it walks the YAML node tree twice, once to
decode into the document map and once to record source lines.
