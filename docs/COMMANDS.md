# Commands

`retro help` lists the commands. Use `retro help COMMAND` for the
arguments and options of one command, or `retro help config check` for
those of a subcommand.

## Measurements

| Command | What it does |
|---|---|
| `retro ping HOST...` | Measures one round now for each host, without a configuration. The output shows the packet loss and round-trip times. |
| `retro show TARGET` | Draws the smoke chart of one target in the terminal. The default window is the last three hours. |
| `retro report` | Summarizes all targets over the last day, highest average loss first. Use `--sort` to change the order or `--json` to read the summary in a script. |
| `retro export TARGET --output FILE` | Writes the measurements to a .csv or .json file, or draws a SmokePing-style chart in a .svg file. Use `--format csv`, `--format json` or `--format svg` to write to standard output. |
| `retro dump TARGET` | Writes the target's database as rrdtool XML to standard output. Use `--exact` to keep the full precision of the numbers. |
| `retro import-rrdtool DUMP.xml --target TARGET` | Imports a target's history from an XML dump. See [Moving from SmokePing](SMOKEPING.md#importing-the-history-of-a-target). |

Give a target's identifier (`Internet.Cloudflare`), its path
(`/Internet/Cloudflare`) or its section name (`Cloudflare`) if that name
is unambiguous.

For `show`, `report` and `export`, `--last 90m` selects the last 90
minutes. Use `--since` and `--until` to set the ends of the window. They
accept dates such as `2024-12-05`, times of day such as `14:00`,
`today`, `yesterday` and spans before now such as `2d`. Times without a
time zone are local. `--since` overrides `--last`. With only `--until`, the default span ends
at the time you give.

## Configuration and probes

| Command | What it does |
|---|---|
| `retro config init` | Writes a starter configuration with comments on its settings. The destination must be a new file. |
| `retro config check` | Lists problems with their files and line numbers. Use `--strict` to treat unknown variables as errors. |
| `retro config explain [TARGET...]` | Prints the effective settings of each named target and where each value came from. Omit the names to see all targets. |
| `retro config paths` | Prints paths derived from the environment, whether they exist and why retro chose them. |
| `retro probes [TYPE]` | Lists the probe types. Give one type to see its settings, where to set them, their units and defaults. |

## Alerts

| Command | What it does |
|---|---|
| `retro alerts list` | Lists configured alerts, the conditions that trigger them, their recipients and the targets that use them. |
| `retro alerts explain PATTERN` | Translates the pattern into plain English. You can also give the name of a configured alert. Quote a pattern so the shell passes it to retro as written. |
| `retro alerts test --pattern P --history H` | Checks whether the pattern matches the history you enter, oldest round first. Use `U` for an unknown value. See [Patterns](ALERTS.md#patterns) for an example. |
| `retro alerts send-test [ALERT]` | Asks the running daemon to send a test message to the recipients of one alert, or of all alerts used by targets if you omit the name. Prints the result of each delivery. |

## Daemon and login service

| Command | What it does |
|---|---|
| `retro start` | Starts the measuring daemon in the background. Use `--foreground` to keep it attached to the terminal and read its log there. |
| `retro status` | Prints each probe's schedule and each target's latest round and active alerts. Use `--json` for the response from the daemon. |
| `retro reload` | Asks the daemon to reread the configuration. If the file contains errors, the daemon keeps its previous settings. |
| `retro stop` | Asks the daemon to stop and waits for it to exit. |
| `retro events` | Lists recorded events, oldest first. Use `--target TARGET` for one target, `--kind alert` for alert events or `--follow` to wait for new events. |
| `retro service install` | Registers and starts the login service with launchd on macOS or systemd on Linux. See [Starting at login](DAEMON.md#starting-at-login). |
| `retro service uninstall` | Stops and removes the login service. Use `--dry-run` with either service command to preview the changes. |
| `retro worker` | Serves the [worker protocol](PROTOCOL.md) on standard input and output. The daemon starts this command itself. |

## Diagnostics and shell completion

| Command | What it does |
|---|---|
| `retro doctor` | Checks the platform, paths, configuration, ICMP sockets, fping, alert delivery and daemon. Prints a fix when one is known. |
| `retro version` | Prints the version of retro, its operating system and architecture, and the Go version it was built with. |
| `retro completion SHELL` | Prints a completion script for bash, zsh or fish. See [Shell setup](INSTALL.md#shell-setup) to load it. |
| `retro completion targets` | Prints the identifiers of configured targets, one per line. The completion scripts use them to complete target names. |

## Exit status

The commands exit with status 0 when they succeed, 1 when they fail, and
2 when the command line is invalid. Commands also fail when a target is
not in the configuration or when an alert pattern is invalid. `retro ping`
exits with status 1 when a host did not answer any ping. `retro doctor`
exits with status 1 when it found a problem that must be fixed.
`retro alerts test` exits with status 0 for a valid pattern and history
whether they match or not. Read the result in its output.

[Documentation](README.md)
