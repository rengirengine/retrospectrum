# Troubleshooting

`retro doctor` checks the platform, the paths, the configuration, the
ICMP sockets, fping, the delivery of alerts and the daemon. It prints a
fix for each problem that it knows a fix for.

## All pings fail

Read the ICMP socket check in the output of `retro doctor`. See
[ICMP permissions](INSTALL.md#icmp-permissions) for the permissions that
your system requires.

## A target does not have data

First check `retro status`. If it shows a round but the chart is still
empty, see [Reading the first round](USAGE.md#reading-the-first-round).
A target whose name cannot be resolved has an error in its latest
round. `retro config explain Cloudflare`, for example, shows which host,
probe and data file the daemon should use for Cloudflare.

To find a gap that affected several targets, read the events for the
whole probe or daemon. A target filter would hide events such as a
sleep or a failed probe round. This command lists both kinds of event
from the last day.

```sh
retro events --last 24h --kind computer_woke --kind round_failed
```

## The daemon does not start

`retro config paths` shows where retro expects the daemon program, its
socket and its log. Read the daemon log for a standalone daemon or a
launchd service. For a systemd user service, read its journal.

```sh
journalctl --user -u retrospectrum.service
```

## The socket path is too long

If `retro start` reports this error, set `XDG_STATE_HOME` to a shorter
directory. Unix socket paths may have at most 103 bytes on macOS and the
BSDs, and 107 bytes on Linux.

## Notifications do not appear on macOS

macOS shows them only after you allow them in System Settings >
Notifications > Retrospectrum. The setting is under Script Editor when
the notifier app is not installed.
With the starter configuration, `retro alerts send-test packetloss`
tests delivery to that alert's recipients. See [Recipients](ALERTS.md#recipients)
to check where the daemon sends it.

## Alert mail does not arrive on macOS

`/usr/sbin/sendmail` on macOS keeps mail in a local queue unless
Postfix has a relay host. Set
`sendmail` in `*** General ***` to the full path of a program such as
msmtp, which delivers the mail through your provider.

[Documentation](README.md)
