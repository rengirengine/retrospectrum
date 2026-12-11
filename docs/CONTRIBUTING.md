# Contributing

Read [STYLE.md](STYLE.md) and [DESIGN.md](DESIGN.md) before you write
code.

## Before a change

Run `make test` before and after a change. The Go part runs
`go vet ./...` to check the packages for mistakes, then
`go test -count=1 ./...` to run the tests without reusing cached
results. The CLI tests use a fake daemon. The Elixir tests use the newly
built `bin/retro` as their worker.

Run `make e2e` as well if you change the daemon or the commands that
communicate with it. This test runs the CLI against a real daemon.

Also check the formatting and the compiler warnings. From the root of
the repository, run each check in the directory of its language.

```sh
# Print differences from Go's standard formatting.
(cd go && gofmt -d .)
# Check the formatting of the Elixir files.
(cd elixir && mix format --check-formatted)
# Compile the daemon and fail if the compiler prints a warning.
(cd elixir && mix compile --warnings-as-errors)
```

## Tests

`make all-tests` runs the following checks as well as `make test` and
`make e2e`. Run the individual targets from the root of the repository.

| Command | What it checks |
|---|---|
| `make test-race` | Runs the Go tests with the race detector. |
| `make fuzz` | Runs each Go fuzz target for ten seconds. Set `FUZZTIME` to change the duration. |
| `make cross` | Builds the CLI and compiles the tests for all ten platforms. It also runs go vet for each platform. |

Many tests compare the results of retrospectrum with an independent
source of truth, because it must store the same numbers as SmokePing.

* rrdtool's update and consolidation rules are checked against a separate
  implementation in Elixir, and against a simplified model that is built
  without any of rrdtool's internals.
* The configuration parser is tested on SmokePing's own sample
  configuration.
* The results of the alert pattern matcher are compared with those of a
  brute-force matcher.

See [Continuous integration](CI.md#push-triggers) for the tests that
run after a push and [BSD on arm64](CI.md#bsd-on-arm64) to request
those jobs.

[Documentation](README.md)
