# retrospectrum

retrospectrum is a rewrite of SmokePing that is designed for use on
MacBooks. It measures latency with SmokePing's methods
and reads SmokePing's configuration files. The project consists of a
command-line tool written in Go and a supervised background service
written in Elixir. Both run on macOS, Linux, OpenBSD, FreeBSD and NetBSD.
Explicitness and refactorability are the main principles of its design.

```
$ retro show Google --last 24h
Internet.Google
Round-trip times to 8.8.8.8 in ms, Fri Dec 4 18:20 to Sat Dec 5 18:20 UTC

  40 ┈┈┈┈┈┈░▒░▒▒░░┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈░▒▒░▒░░┈┈┈┈┈┈┈┈┈
     ░    ░ ░░▒░▒░░  ░    ░    ░           ░           ░     ░░░▒░▒░
           ▒▒▒▒▒▒░░               ░ ░       ░    ░        ░  ░▒▒▒▒▒░░░      ░
  30 ┈┈┈┈┈░▒━━━━━▒░░┈░┈┈┈┈░░┈┈┈┈┈┈┈┈░┈┈┈┈┈┈┈┈┈░┈░┈┈░┈┈┈┈░┈┈░░▒━━━━━░▒┈░░┈░┈┈░
     ░░░ ░▓━▓▓▓▓▓━▒░  ░░ ░░░░░░░░ ░░ ░░░░░░ ░░░     ░░░ ░ ░░░━▓▒▒▓▒━▒   ░  ░
     ━▓▓▓━━▓▒▒▒▒▒▒━▓▒━━━▓━━━━▓▓▓▓▓━▓▓▓▓━▓━━━━━━▓▒▒▒▓▓▓▓━━━━━━▓▒▒▒░▒▓━▓▓▓▓▒▒▒▒
  20 ▓━━━▓▒░░░░░┈░▒━━▓▓▓━▓▒▓▓━━━━━▓━━━━▓━▓▓▓▓█▓━━━━━━━━▓▓█▓▓▓░░░░░░░▒━━━━━━━━ 20.6 ms
        ░  ░  ░░  ░ ░   ░   ░░     ░░░░░ ░  ░ ░░░░░░░░     ░    ░    ░░░░░░░░

  10 ┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈


   0 ────────┬────────┬────────┬────────┬────────┬────────┬────────┬─────────
           21:00    Sat 5    03:00    06:00    09:00    12:00    15:00
lost    11 2221 2111      1       1 1111  1    1  12  11  1 1 21111 11 11  1

The line is the median round-trip time. It averaged 23.1 ms, with a
standard deviation of 3.20 ms. It ranged from 19.6 ms at 09:35 to
33.9 ms at 14:10 on Saturday. The smoke around it is the spread of all
pings, darker where more pings had similar times.

1.0% of all pings were lost. Each digit below the times is the most
pings that one round lost near that time, out of 20. The probe sends 20
ICMP pings every 5 minutes. All 288 rounds were measured.
```

Each column of this chart covers twenty minutes of the last day. The
shading is called smoke, as in SmokePing. The heavy line is the median,
in colors that depend on the number of lost pings. The median was
between 20 and 25 ms for most of this day. It rose to about 30 ms during
two periods, with taller smoke.

## Philosophy

### Explicitness

* Quantities are written with their units, both in time windows such as
  `--last 90m` and in JSON field names such as
  `median_round_trip_time_milliseconds`. Numbers without units are easy
  to misread.
* Resolved settings, paths, socket kinds and errors are printed by the
  commands and returned by the API, so that you do not have to guess what
  the tool does.
* Error messages contain what failed and where. The message also
  contains the fix when it is known. Typos are reported as errors or as
  warnings, usually with a suggestion such as
  `unknown command "confg" (did you mean "config"?)`.

### Refactorability

* Go is used for measuring and storing data. Elixir and OTP are used for
  scheduling and supervision, as described in
  [docs/DESIGN.md](docs/DESIGN.md).
* The daemon and the Go worker communicate through
  [the worker protocol](docs/PROTOCOL.md). Users and their scripts
  communicate with the daemon through [the local API](docs/API.md).
* [docs/STYLE.md](docs/STYLE.md) contains the rules for writing the code.
  Each construct has a single accepted form under these rules, with names
  written in full.

### The same numbers as SmokePing

retrospectrum stores the same numbers as SmokePing for the same pings.
Therefore, you can import the history of an old SmokePing target and
continue it with new data. We verify this property with tests against
independent sources of truth, as described in
[docs/CONTRIBUTING.md](docs/CONTRIBUTING.md).

## Compared with SmokePing

### SmokePing-like features

* Targets are organized in a tree (`+ Group`, `++ Target`). Each target
  has a `host` and a `probe`. Settings are inherited from the groups
  above the target. Configurations can be split into several files with
  `@include`, as in SmokePing.
* retrospectrum sends `pings` pings to each target every `step` seconds.
  The results of such a round are stored as `loss`, `median` and the
  sorted round-trip times (the smoke).
* Measurements are stored in round-robin archives (`*** Database ***`).
  The archives are consolidated with rrdtool's rules.
* Alert definitions have SmokePing's syntax, including patterns such as
  `>0%,*12*,>0%` with `*N*` and `==S`, edge triggering and `to =`
  destinations. Alerts can be sent by mail or to a `|program`, as in
  SmokePing. The program is called with the same arguments. retrospectrum
  kills programs and sendmail processes that run longer than 60 s,
  together with all processes they started. SmokePing does not kill them.
* The probe types ICMP, ICMPv6, FPing, FPing6, TCPPing, DNS and Curl are
  available.

### New features for laptops

* You do not need to install Perl, CPAN, rrdtool or a web server. Both
  programs depend only on the standard libraries of Go, Elixir and
  Erlang. Erlang itself is not required either, because the daemon's
  release includes its own Erlang runtime. The fping program is required
  only for the FPing and FPing6 probes, because the ICMP probe is part of
  retro.
* The daemon records each sleep of the laptop as an event. It skips the
  rounds that were due during the sleep. It also empties the alert
  histories afterward, so that patterns are never matched against rounds
  from both sides of the sleep. Rounds measured in the first 60 s
  after waking are not used for alerts either, because the network is
  often unavailable at that time.
* Desktop notifications are available as an alert destination
  (`to = notification`), for example in the macOS Notification Center or
  through `notify-send` on Linux. For this reason, the daemon runs as your
  user in your login session. A small app in retrospectrum posts the
  notifications on macOS, so that they appear as retrospectrum's. The
  osascript command posts them as notifications of Script Editor when the
  app is missing.
* The daemon stores the active alerts and the recent rounds of the
  targets in the state directory. It does not raise the active alerts a
  second time after a restart. It clears a restored alert when the rounds
  after the restart show that the alert's pattern cannot match.
* Targets with `host = _gateway` measure the default gateway. This is
  usually your Wi-Fi router. These targets measure the router of your
  current network, because retrospectrum determines the gateway's address
  in each round. They also measure it behind VPNs that add a default
  route without a gateway, because retrospectrum skips such routes. The
  problem is in your own network and not at your provider when pings to
  the gateway are lost as well. The starter configuration contains such a
  target. Only IPv4 gateways are supported, as described in
  [docs/DESIGN.md](docs/DESIGN.md#the-default-gateway).

### Quality of life improvements

* `retro ping HOST...` measures one round immediately, without a
  configuration.
* `retro config check` lists the problems in the configuration with their
  file and line.
* It is difficult to determine which values apply to a target with
  several levels of inheritance. `retro config explain` prints the
  effective settings of all targets, with the `file:line` of each value.
* `retro alerts explain` translates alert patterns into plain English.
  `retro alerts test` matches patterns against histories that you type.
* retrospectrum checks the alert recipients when it loads the
  configuration. For example, `to = notifcation` is reported as an error
  with a suggestion. Such alerts would not be delivered without this
  check.
* `retro probes [TYPE]` lists the probe types, or all settings of one type
  with their defaults and units.
* Run `retro doctor` to diagnose problems.
* `retro status` prints the latest round and the active alerts of all
  targets, as well as the next rounds of the probes. `retro events` prints
  the events that the daemon recorded, such as sleeps and alerts.

### In the terminal instead of a web page

retrospectrum does not have a web interface. Instead, `retro show` draws
the smoke chart of one target in the terminal. `retro report` summarizes
all targets over a time window. `retro report --json` prints the summary
as JSON. `retro export` writes CSV and JSON files, or SVG charts in
SmokePing's style. Start the daemon with
`retro start --metrics-address 127.0.0.1:9375` if you already use
Prometheus and Grafana. Prometheus can scrape the latest rounds of the
targets from that address, as described in
[docs/API.md](docs/API.md#get-metrics).

### What is left out

* retrospectrum ignores `*** Slaves ***`, because it does not implement
  SmokePing's master-slave mode.
* Settings for the web interface, such as `*** Presentation ***`, `menu`
  and `remark`, are ignored with a warning.
* Alert mail is sent only through the sendmail program. The settings
  `mailhost`, `mailuser` and `mailpass` are ignored with a warning. Set
  `sendmail` to the full path of a program such as msmtp for mail
  providers that require authentication.
* SmokePing's other probe types, such as EchoPingHttp, are not available.
  The error message for such a type contains the list of known types.

## Compared with other tools

`ping` and `mtr` display the current state of the connection. mtr also
displays the hops of the path, so that you can find where packets are
lost. Neither program stores a history. gping draws a live graph of ping
times in the terminal. The graph disappears when gping exits.

smokeping_prober exports SmokePing-like latency histograms to Prometheus.
It is suited to setups that already run Prometheus and Grafana, because
it depends on both of them to store and display the data.

Uptime monitors such as Uptime Kuma check that a service responds and
store one response time per check. Jitter is not visible in them,
because they do not record the spread of many pings.

retrospectrum is meant for the case between these tools. It keeps a long
history of the smoke on your own computer, without a server stack.

## Getting started

### Installation

Download a release archive from
[GitLab releases](https://gitlab.com/rengarenk/retrospectrum/-/releases)
to install retrospectrum.
Archives are available for macOS 13 or newer, Linux, FreeBSD, OpenBSD and
NetBSD, each on arm64 and amd64. The Linux archives require glibc 2.31 or
newer, as in Ubuntu 20.04 or RHEL 9.

Extract the archive into a prefix such as `~/.local`.
```sh
tar -xzf retrospectrum-0.9.0-darwin-arm64.tar.gz --strip-components 1 -C ~/.local
```

The shell finds `retro` only if `~/.local/bin` is in your PATH. Add it in
`~/.zshrc` or `~/.bashrc` if the shell reports that `retro` is not found.
```sh
export PATH="$HOME/.local/bin:$PATH"
```

`retro completion` prints a script that completes the commands, options
and target names in bash, zsh and fish. Add the bash or zsh line to the
shell's startup file, or run the fish line once.
```sh
eval "$(retro completion zsh)"     # in ~/.zshrc
eval "$(retro completion bash)"    # in ~/.bashrc
retro completion fish > ~/.config/fish/completions/retro.fish
```

Building retrospectrum yourself requires Go 1.22 or newer, and Elixir
1.17 or newer on Erlang/OTP 27 or newer. The installed programs run
without them.

Install Go and Elixir.
```sh
brew install go elixir           # macOS
sudo apt install golang elixir   # Debian and Ubuntu, if their versions are recent enough
doas pkg_add go elixir           # OpenBSD
sudo pkg install go              # FreeBSD, with Erlang and Elixir as described below
sudo pkgin install go elixir     # NetBSD
# On other systems, see https://go.dev/doc/install and https://elixir-lang.org/install.html
```

The `elixir` package of FreeBSD depends on Erlang/OTP 26. Therefore,
install the package `erlang-runtime28` and the precompiled Elixir for
OTP 28 on FreeBSD, as [ci/bsd.sh](ci/bsd.sh) does. Put
`/usr/local/lib/erlang28/bin` and the `bin` directory of that Elixir in
your PATH before you run `make`.

pkgsrc installs Go on NetBSD in a directory of its version, such as
`/usr/pkg/go124/bin`. Put that directory in your PATH if the shell does
not find `go`.

Then build and install from a clone of this repository.
```sh
make && make install PREFIX=~/.local  # installs bin/retro and lib/retrospectrum
```

The `make` command also builds the notifier app on macOS when Xcode's
command line tools are installed (`xcode-select --install`).
`make install` copies the app into `lib/retrospectrum`.

### Platforms

* ICMP datagram sockets are available on macOS without configuration.
  Apple silicon is the primary platform. Intel Macs are supported as
  well.
* ICMP datagram sockets are available on Linux when your group is in the
  range of `net.ipv4.ping_group_range`. Otherwise, retrospectrum uses raw
  sockets. These sockets require CAP_NET_RAW.
* Raw ICMP sockets require root access on OpenBSD. Otherwise, use the
  FPing probe (`pkg_add fping`).
* Raw ICMP sockets require root access on FreeBSD and, in jails, the
  `allow.raw_sockets` parameter. Otherwise, use the FPing probe
  (`pkg install fping`).
* Raw ICMP sockets also require root access on NetBSD. Otherwise, use the
  FPing probe (`pkgin install fping`).

### First measurements

Ping a few hosts to test the probes on your computer before you
configure anything.
```sh
retro ping 1.1.1.1 8.8.8.8
```

Run `retro doctor` to find the cause if the pings fail.

Continuous measurement requires a configuration and the running daemon.
`retro config init` writes a starter configuration with comments on its
settings. It contains ICMP targets for the default gateway and for the
public DNS resolvers of Cloudflare, Google and Quad9. Its Curl target
measures the time to fetch www.apple.com over HTTPS.

```sh
retro config init     # writes the starter configuration
retro config check    # lists the problems with their files and lines
retro start           # starts the daemon, which measures in the background
```

The daemon measures the first round of a probe's targets immediately when
the probe does not have data yet, as after `retro start` with a new
configuration. A target that `retro reload` adds to a probe with data is
measured in the next round of that probe, within one step. `retro status`
prints the latest rounds and the active alerts. `retro show` draws the
history of one target as a chart. The chart contains a step only after
the first round that follows the end of the step. This takes up to two
steps (10 minutes with the starter configuration). Until then,
`retro show` and `retro report` print the time at which the step ends.
You can also use `retro show` while the daemon is stopped, because it
reads the data files directly.

```sh
retro status
retro show Cloudflare --last 3h
```

### Starting at login

`retro service install` registers the daemon with launchd on macOS, or
with systemd on Linux. The service manager then starts the daemon at login
and restarts it when it stops unexpectedly. A daemon that already runs is
stopped first, so that the service manager can run it.

```sh
retro service install
```

`retro start` and `retro stop` keep working with the service. `retro
start` asks the service manager to start the daemon, unless you give
`--config`, `--metrics-address` or `--foreground`. The service manager
starts the daemon again at the next login after `retro stop`.

The service runs the same retro program as the command, with the
absolute path of your configuration. It also receives your PATH, so that
the daemon finds fping, notify-send and the programs that your alert
scripts call. Run
`retro service install` again after you move retro. Add `--dry-run` to
see the service file without installing it. `retro service uninstall`
removes the service.

Start the daemon on the BSDs with `retro start` from a script that runs
at login. The `contrib/` directory contains a LaunchAgent and a systemd
unit for setups that manage service files by hand. Release archives
contain them in `share/retrospectrum/`.

### Alerts on your phone with ntfy

[ntfy](https://ntfy.sh) delivers push notifications to phones and
desktops. Programs publish messages to a topic with an HTTP request. The
ntfy app displays the messages of the topics that you subscribe to.
Choose a name that is hard to guess, because anyone who knows the name
of a topic on ntfy.sh can read it.

Save this script as `/usr/local/bin/retro-ntfy` and make it executable.
Alert programs receive the arguments of SmokePing. Edge-triggered alerts,
such as `packetloss` in the starter configuration, also receive a sixth
argument. It is 1 when the alert is raised and 0 when it is cleared.
```sh
#!/bin/sh
# $1 alert, $2 target, $3 loss history, $4 rtt history, $5 host, $6 1 (raised) or 0 (cleared)
state="raised"
[ "$6" = 0 ] && state="cleared"
[ "$RETROSPECTRUM_ALERT_TEST" = 1 ] && state="tested"
curl -fsS -H "Title: $1 $state on $2" -d "$3, $4" https://ntfy.sh/your-secret-topic
```

Add the script to the recipients in `*** Alerts ***`. Then load the
configuration again with `retro reload`. `retro alerts send-test` sends a
test message to all recipients.
```
*** Alerts ***
to = notification, |/usr/local/bin/retro-ntfy
```

### Running in Docker

You can build an image that contains retro and the daemon from the
`Dockerfile`. `docker logs` prints the daemon's log, because the daemon
runs in the foreground in the container. The container writes the
starter configuration into the volume on its first start.

Build the image and start the daemon.
```sh
docker build -t retrospectrum .
docker run -d --name retrospectrum --restart unless-stopped -v retrospectrum:/home/retro retrospectrum
```

The configuration, the data and the state are in the volume, under
`/home/retro`. Run the other retro commands with `docker exec`.
```sh
docker exec retrospectrum retro status
docker exec -it retrospectrum retro show Cloudflare --last 3h
```

You can mount your own configuration, such as one from SmokePing, in
place of the starter configuration. `retro reload` loads it again after
you change it.
```sh
docker run -d --name retrospectrum -v retrospectrum:/home/retro \
  -v ./config:/home/retro/.config/retrospectrum/config:ro retrospectrum
```

Publish the port and pass `--metrics-address` to the start script so
that Prometheus can scrape the metrics.
```sh
docker run -d --name retrospectrum -v retrospectrum:/home/retro -p 9375:9375 \
  retrospectrum retrospectrum-entrypoint --metrics-address 0.0.0.0:9375
```

ICMP probes run without root privileges, because Docker allows all groups
in a container to open ICMP datagram sockets. Desktop notifications and
the FPing probe are not available in the image.

Docker runs in a Linux virtual machine on a Mac. Colima's default
network loses most pings in the virtual machine when several hosts are
pinged at once. This happens even with the `ping` command. Start Colima
with its own network address to avoid this. The round-trip times then
match those measured on macOS itself.
```sh
colima stop
colima start --network-address --network-preferred-route
```

### Commands

| command | what it does |
|---|---|
| `ping HOST...` | measures one round now, without a configuration |
| `show TARGET` | draws the smoke chart of one target (`--last 3h`, `--since yesterday`, `--until 14:00`) |
| `report` | summarizes all targets over a time window, worst first (`--sort`, `--json`) |
| `export TARGET --output FILE.csv\|.json\|.svg` | writes the measurements, or an SVG chart in SmokePing's style |
| `config check\|explain\|paths\|init` | checks the configuration, prints the origin of each setting, prints the file locations with their reasons, or writes a starter configuration |
| `probes [TYPE]` | lists the probe types, or the settings of one type |
| `alerts list\|explain\|test\|send-test` | prints the alerts in plain English, tests a pattern against a history that you type, or sends a test message to each recipient |
| `start`, `status`, `reload`, `stop` | control the daemon |
| `events` | lists the recorded events (`--target`, `--kind alert`, `--follow`) |
| `service install\|uninstall` | starts the daemon at login with launchd or systemd, or stops doing so |
| `doctor` | checks which features are available on this computer, and what is missing |
| `import-rrdtool`, `dump` | import the history of a SmokePing target, or write a target as rrdtool XML |
| `completion bash\|zsh\|fish` | prints a script that completes commands, options and targets |

`retro help COMMAND` lists all options of a command. The `--since` and
`--until` options accept dates such as `2024-12-05`, times of day such as
`14:00`, `today`, `yesterday` and spans before now such as `2d`.

All commands exit with status 0 when they succeed, 1 when they fail, and 2
when the command line is invalid. Commands also fail when a target is not
in the configuration or when an alert pattern is invalid. `retro ping`
exits with status 1 when a host did not answer any ping. `retro doctor`
exits with status 1 when it found a problem that must be fixed.

### Upgrading and uninstalling

Install the new version in the same way as the old one. Then restart the
daemon, because it keeps running the programs that it started with.
`retro status` and `retro doctor` report a daemon that runs an older
version.
```sh
retro stop
retro start
```

Stop the daemon, remove the service and delete the programs to uninstall
retrospectrum. The configuration, the measurements and the state remain
in the directories that `retro config paths` prints. Delete them as well
if you do not need them.
```sh
retro stop
retro service uninstall
rm -r ~/.local/bin/retro ~/.local/lib/retrospectrum
```

### Troubleshooting

`retro doctor` checks the platform, the paths, the configuration, the
ICMP sockets, fping, the delivery of alerts and the daemon. It prints a
fix for each problem that it knows a fix for.

* **Notifications do not appear on macOS.** macOS shows them only after
  you allow them in System Settings > Notifications > Retrospectrum. The
  setting is under Script Editor when the notifier app is not installed.
  `retro alerts send-test` sends a test notification.
* **Alert mail does not arrive on macOS.** `/usr/sbin/sendmail` on macOS
  keeps mail in a local queue unless Postfix has a relay host. Set
  `sendmail` in `*** General ***` to the full path of a program such as
  msmtp, which delivers the mail through your provider.
* **`retro start` reports that the socket path is too long.** Unix socket
  paths may have at most 103 bytes on macOS and the BSDs, and 107 bytes on
  Linux. Set `XDG_STATE_HOME` to a shorter directory.
* **All pings fail.** `retro doctor` reports whether ICMP sockets can be
  opened. The [platform notes](#platforms) describe the permissions that
  each system requires.
* **A target does not have data.** `retro status` and `retro report`
  show the errors of the latest rounds, such as host names that cannot
  be resolved. `retro events --target TARGET` lists the target's
  events.

## Moving from SmokePing

retrospectrum reads your SmokePing configuration without changes. Check
it first in its current location.
```sh
retro config check --config /etc/smokeping/config
```

Then copy it to `~/.config/retrospectrum/config`, or set
`RETROSPECTRUM_CONFIG` to its path. A `datadir` line in
`*** General ***` sets the directory of the data files. Remove the line
if you want them in `~/.local/share/retrospectrum` instead. Settings for
SmokePing's web pages and its master-slave mode can remain in the file,
because retrospectrum ignores them.

The history of a target can be moved as well. Dump its RRD file on the
old computer and import the dump under the target's name.

```sh
rrdtool dump /var/lib/smokeping/Group/Target.rrd > Target.xml   # on the old computer
retro import-rrdtool Target.xml --target Group.Target
```

The target's `step` and `pings` must remain the same as in SmokePing,
because the layout of the archives depends on the step and the number of
pings. The import stops with an error if either value differs.

The Curl probe fetches the URL with Go's HTTP client. `binary` and
`extraargs` are errors in a Curl section, because the probe does not run
the curl program. Curl options such as `--interface` or `--resolve` do
not have an equivalent. `urlformat`, `expect`, `follow_redirects`, `insecure_ssl` and
`agent` have the same meaning as in SmokePing. `retro probes Curl` lists
them with their defaults.

### Decisions that are open to change

* The median is defined as in SmokePing (the upper median for an even
  count), so that graphs do not jump where new data follows imported
  data.
* Paths are XDG paths on all platforms. The configuration is in
  `~/.config/retrospectrum/config`, the data in
  `~/.local/share/retrospectrum`, and the state (socket, logs, events) in
  `~/.local/state/retrospectrum`. `retro config paths` prints them with
  their reasons.
* Data files have the extension `.sprrd`, so that they can be in the same
  directory as the old rrdtool files during a migration.
* Unknown variables in `*** General ***`, `*** Database ***`,
  `*** Alerts ***` and `*** Targets ***` cause warnings, because real
  configurations contain variables of plugins that retrospectrum does not
  implement. `retro config check --strict` reports them as errors.
  Unknown settings in `*** Probes ***` are always errors.
* The daemon log and `events.jsonl` are rotated when they reach 4 MiB. The
  previous file is kept with `.1` appended. `retro events` reads both
  files. The daemon that systemd starts writes its log to the journal
  instead of the daemon log.
* The alert histories of the targets start empty after a sleep and after
  a failed round of their probe. They also start empty when the daemon
  starts more than two steps and one minute after the latest round in
  them. Active alerts are then cleared only when their patterns cannot
  match, whatever the missing rounds were. This rule applies until the
  histories are full again.

## Documentation

* [DESIGN.md](docs/DESIGN.md) is about the responsibilities of the parts,
  the source layout, the sleep detection and the storage.
* [PROTOCOL.md](docs/PROTOCOL.md) is the specification of the protocol
  between the daemon and the Go worker.
* [API.md](docs/API.md) is about the daemon's local HTTP API. Scripts and
  Prometheus can read the information of `retro status` from it.
* [STYLE.md](docs/STYLE.md) contains the rules for writing the code.
* [CONTRIBUTING.md](docs/CONTRIBUTING.md) is about testing changes.
* [CI.md](docs/CI.md) is about the tests that GitLab CI and GitHub Actions
  run after each push, and the platforms they run on.
* [RELEASE.md](docs/RELEASE.md) is about building and signing the release
  archives, and about the job that publishes them.
