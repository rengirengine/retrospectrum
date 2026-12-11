# retrospectrum

retrospectrum is a rewrite of SmokePing that is designed for use on
MacBooks. It measures latency with SmokePing's methods
and reads SmokePing's configuration files. The project consists of a
command-line tool written in Go and a supervised background service
written in Elixir. Both run on macOS, Linux, OpenBSD, FreeBSD and NetBSD.
Explicitness and refactorability are the main principles of its design.

See [Installation](docs/INSTALL.md) to install retro and its daemon, and
[First measurements](docs/USAGE.md) to draw the first chart. The
[documentation](docs/README.md) contains the rest of the guides and the
command reference.

The following command draws the last day of measurements for the Google
target in the terminal.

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

The line represents the median round-trip time. The recorded medians
averaged 23.1 ms, with a standard deviation of 3.20 ms. The minimum was
19.6 ms at 09:35 and the maximum was 33.9 ms at 14:10 on Saturday. The
smoke around the line shows the spread of ping times. Darker areas
indicate more pings with similar times.

Packet loss was 1.0%. Each digit below the time axis shows the maximum
number of pings lost in a single round near that time (out of 20). The
probe sends 20 ICMP pings every 5 minutes. The chart has data for all
288 rounds.
```

Each column of this chart covers twenty minutes of the last day. The median was
between 20 and 25 ms for most of this day. It rose to about 30 ms during
two periods, with taller smoke.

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
