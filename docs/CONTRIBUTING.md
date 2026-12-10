# Contributing

Read [STYLE.md](STYLE.md) and [DESIGN.md](DESIGN.md) before you write
code.

## Tests

`make test` runs the Go tests and then the Elixir tests. The tests of the
CLI use a fake daemon. The Elixir tests use the newly built `bin/retro` as
their worker. Therefore, the daemon is tested against the real Go code.

`make all-tests` also runs the race detector, fuzzing, builds and go vet
for ten platforms, and an end-to-end test of the built programs. The
header of the [Makefile](../Makefile) describes the targets.

Many tests compare the results of retrospectrum with an independent
source of truth, because it must store the same numbers as SmokePing.

* rrdtool's update and consolidation rules are checked against a separate
  implementation in Elixir, and against a simplified model that is built
  without any of rrdtool's internals.
* The configuration parser is tested on SmokePing's own sample
  configuration.
* The results of the alert pattern matcher are compared with those of a
  brute-force matcher.

## Before a change

Run `make test` before and after a change. Run `make e2e` as well if you
change the daemon or the commands that communicate with it. The
end-to-end test is the only test that runs the CLI against a real daemon.
The other tests check each side separately.

Also check the formatting and the compiler warnings.

```sh
(cd go && gofmt -d . && go vet ./... && go test -count=1 ./...)
(cd elixir && mix format --check-formatted && mix compile --warnings-as-errors)
```

## CI

The GitLab pipeline runs `make test` and `make e2e` on Linux for amd64
and arm64 after each push to GitLab. The other targets of
`make all-tests` run once, on Linux. GitHub Actions runs the same tests in
the GitHub mirror, on macOS for amd64 and arm64, and on FreeBSD, OpenBSD
and NetBSD for amd64. GitLab lists these jobs in the pipeline of the
commit as well. See [CI.md](CI.md) for the details.

The BSD jobs on arm64 run after a push only when a commit message of the
push contains `[bsd]`, as in this example. They also run when you start
the test workflow by hand (see [CI.md](CI.md)). Runs on these emulated
machines take hours.

```sh
git commit -m "icmp: fix the raw socket fallback [bsd]"
```
