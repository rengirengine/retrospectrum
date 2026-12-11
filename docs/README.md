# retrospectrum documentation

## Getting started

Install retro and its daemon, then measure the first round and draw its
chart. If you already have SmokePing data, import it before you start
the daemon.

* [Installation](INSTALL.md) covers release archives, building from
  source, shell setup, upgrades and removal.
* [First measurements](USAGE.md) starts with a single round of pings and
  continues with a chart, a report and a CSV export.
* [Moving from SmokePing](SMOKEPING.md) covers existing configurations
  and importing a target's history.
* [Running in Docker](DOCKER.md) covers the image, its volume, the
  metrics port and the network on macOS.

## Configuration and operation

* [Configuration](CONFIGURATION.md) describes file locations, target
  groups, probe settings and how to check changes.
* [Alerts](ALERTS.md) covers patterns, recipients, desktop notifications
  and notifications on your phone.
* [Running the daemon](DAEMON.md) describes how to start at login and
  how to have Prometheus scrape the measurements.
* [Troubleshooting](TROUBLESHOOTING.md) covers missing measurements,
  startup problems and alert delivery.

## Reference

* [Commands](COMMANDS.md) lists the commands by task, with their
  arguments and exit status.
* [The local API](API.md) describes the HTTP endpoints and the
  [event log](API.md#events).
* [The worker protocol](PROTOCOL.md) specifies how the daemon and the
  Go worker communicate.

## Development

* [Design](DESIGN.md) describes scheduling, sleep detection, alert state
  and storage.
* [Contributing](CONTRIBUTING.md) describes how to test changes.
  The [style guide](STYLE.md) contains the rules for writing the code.
* [Continuous integration](CI.md) lists the tests that run on each
  platform and describes how to request a BSD run on arm64.
* [Releases](RELEASE.md) describes how to build, sign and publish the
  archives.
