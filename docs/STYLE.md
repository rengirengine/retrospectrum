# Style guide

Here is an opinionated view on a good style:

* Modifying the code is straightforward, as in OCaml.
* Names are verbose, as in Java.
* Data formats are well defined, as in Elm.
* There is only one way to do something, as in Go.
* Abstraction is consistent, as in Rust.
* Everything happens explicitly, as in Elixir.

C is an enjoyable language. Notice that it does not appear in this list.

Elixir's idioms, such as pattern-matching function heads and pipes,
should be conformed to Go, e.g. `if err := f(); err != nil`. Clever shortcuts in Elixir are undesirable in this sense.

## Go

### Names

* Write words in full, such as `configuration`, `target`, `builder`,
  `description` and `server`. Short names are allowed for loop indices
  (`index`, or `i` and `j` in arithmetic), for the common `err`, `ok` and
  `ctx`, and for `t` and `b` as `*testing.T` and `*testing.B`.
* Name receivers after their type, as in
  `func (builder *configurationBuilder) buildGeneral()`.
* Include the unit in the names of quantities, as in `timeoutSeconds`,
  `stepSeconds`, `roundTripTimesMilliseconds` and
  `startedAtUnixSeconds`.
* Do not abbreviate exported names.
* Write established acronyms in capitals, such as ICMP, DNS, TCP, HTTP
  and JSON.
* Go fields that are written as JSON have the CamelCase form of their
  JSON name. For instance, the field
  `MedianRoundTripTimeMillisecondsAverage` is written as
  `median_round_trip_time_milliseconds_average`.

### Statements

* Name the fields in struct literals. Write one field per line when a
  literal has more than three fields, or when its line would be longer
  than 120 columns. Tables are the exception.
* Write one assignment per statement. Assign several values at once only
  when you decompose the results of a function call.
* Start function bodies on a new line, with one statement per line.
* Do not name results in signatures. Write the returned values in every
  `return` statement.
* The forms `if err := f(); err != nil` and `if value, ok := m[key]; ok`
  are allowed.
* The post statement of a `for` loop only advances the loop. Put waiting
  and other work in the body.
* Dispatch on a value with `switch`. Do not use a map of closures for
  this purpose.
* Do not store named functions in local variables. Closures are for
  passing behavior, for example to a sort function or to a goroutine.

### Data

* Read and write JSON with a known shape through structs with `json`
  tags. Use `map[string]any` only for free-form data.
* NaN and infinite numbers are written as `null` in JSON. Convert them
  with the `jsonnumber` package (`jsonnumber.NullWhenNotFinite`). Do not
  write local helpers for this conversion.
* Make "did you mean ...?" suggestions with the `suggest` package, so that
  the suggestion for a given typo is the same everywhere.
* Declare a named type with constants for values with a fixed set of
  meanings.

### Errors

* Return every error with context
  (`fmt.Errorf("reading %s: %w", path, err)`). Write a comment on why it
  is safe to ignore an error that you discard with `_`.
* Recognize errors only with `errors.Is` and `errors.As`.
* Error messages contain what is wrong and where. They also contain what
  the user can do about it.
* Use `panic` only for broken invariants. Broken invariants are bugs.
  Name the invariant in the panic message.

### Structure

* Do not write `init()` functions. Set package state in its declaration
  with a named function, as in
  `var probeTypesByName = indexProbeTypesByName(allProbeTypes())`.
  Likewise, write registries as explicit lists in one place.
* Use `sync.Mutex` for mutual exclusion and channels for communication.
* Each function should do one thing at one level of detail and should not
  be much longer than 60 lines.
* Split files at about 500 lines.
* Every command in `cmd/retro` has the same structure. First, it reads the
  command line into an `xxxOptions` struct (`parseXxxOptions`). Then it
  performs its task and stores the outcome in a result value. It prints
  this value as text or JSON at the end. Commands without options check
  their arguments directly.

### Before and after

Use the names of the quantities in a report. A round has data when its
packet loss is known, even when it lost every ping.

```go
// before
l := summary.PacketLossPercent
line.RoundsInWindow, line.RoundsWithData = summary.RoundsInWindow, l.CountOfNumbers

// after
line.RoundsInWindow = summary.RoundsInWindow
line.RoundsWithData = summary.PacketLossPercent.CountOfNumbers
```

Name the fields of an archive so that the step count and the row count
can be read at the point where they are set.

```go
// before
archive := Archive{"AVERAGE", 0.5, 1, 1008, Position{}}

// after
archive := Archive{
	ConsolidationFunction: "AVERAGE",
	XFilesFactor:          0.5,
	StepsPerRow:           1,
	Rows:                  1008,
}
```

### rrdtool's algorithm as an exception

`internal/rrd` exports explicit names, such as `ConsolidationFunction` and
`DataSource`. The update algorithm inside the package is written with the
names of rrdtool's C source code in camelCase, such as `pdpPrep` for
`pdp_prep` and `procPdpSt` for `proc_pdp_st`. These names are explained in
a glossary at the top of `rrd.go`. We use
them because we verify the algorithm by reading it side by side with
`rrd_update.c`. Do not reformat its arithmetic. Every product is rounded
before it is added, so that arm64 and amd64 store the same bits.

## Elixir

### Names

* Write words in full, as in `target_identifier` and `configuration`. Do
  not abbreviate them to `id` or `config`. Names of quantities contain the
  unit, as in `@longest_timer_milliseconds` and `slept_seconds`.

### Data

* Convert data from outside the daemon, such as the results of the worker
  and JSON files, to structs where you decode it. Access the fields
  elsewhere as in `probe.step_seconds`, never as in
  `probe["step_seconds"]`.
* Give every struct `@enforce_keys` for the keys without a sensible
  default, as well as a `@type t`.
* Process state with a known shape is a struct. Update it with
  `%State{state | field: value}`. The compiler then reports field names
  that the struct does not define.
* JSON documents that the daemon sends or writes are maps with the field
  names of [API.md](API.md).

### Functions

* Write function bodies with `do ... end`, including one-line bodies.
* Write anonymous functions as `fn argument -> ... end`. Reserve the
  capture operator for named functions, as in `&Events.record/3`.
* Do not use `if(condition, do: ..., else: ...)` inside expressions.
* `with` chains contain only `<-` clauses. Bind other values before the
  chain or in its body.
* Do not branch on boolean tricks such as
  `case list != [] && f.() do false -> ...`.
* Start pipes from a value and call named functions in them.
* Document public functions with `@doc` and `@spec`.

### Structure

* GenServer modules have their parts in a fixed order. They start with the
  moduledoc, `use`, the aliases, the attributes and the state struct. Then
  come the client API, with `start_link` first, and the callbacks (`init`,
  `handle_call`, `handle_cast`, `handle_info`, `terminate`). The private
  functions follow under `# ---- internals`.
* Some tests replace a collaborator through an option, such as
  `:record_event` and `:evaluate`. Document these options in the `@doc`
  of `start_link`.

[Documentation](README.md)
