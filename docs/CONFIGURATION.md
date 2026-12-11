# Configuration

## File locations

retrospectrum uses XDG paths on all platforms. Run `retro config paths`
to see the paths it derives from the environment. It prints the default
data directory even when the configuration sets `datadir`. Use
`retro config explain TARGET` to see the actual data file of a target.

| Files | Default location | Setting |
|---|---|---|
| Configuration | `~/.config/retrospectrum/config` | `--config FILE` on commands that accept it, then `RETROSPECTRUM_CONFIG`, then `$XDG_CONFIG_HOME/retrospectrum/config` |
| Measurements | `~/.local/share/retrospectrum` | `datadir` in `*** General ***`, then `$XDG_DATA_HOME/retrospectrum` |
| State (socket, logs, events and active alerts) | `~/.local/state/retrospectrum` | `$XDG_STATE_HOME/retrospectrum` |

## Targets and probes

Only `*** Targets ***` is required. The following is a complete
configuration for measuring a router and a public resolver.

```
*** Targets ***
probe = ICMP

+ Local
++ Gateway
host = _gateway

+ Internet
++ Cloudflare
host = 1.1.1.1
```

Each `+` starts a group here. Each `++` starts a target inside that
group. Both targets inherit `probe = ICMP` from the root. Their
identifiers are `Local.Gateway` and `Internet.Cloudflare`. To add a
resolver, put another `++` section with its own `host` under
`+ Internet`.

Configurations can be split into several files with `@include`, as in
SmokePing. A relative path is resolved from the file that includes it.

By default, a probe sends 20 pings to each target every 300 seconds.
Set `pings` and `step` in `*** Database ***` to change these defaults.
The round-robin archives store `loss`, `median` and the sorted
round-trip times (the smoke). The archives are consolidated with
rrdtool's rules.

The probe types ICMP, ICMPv6, FPing, FPing6, TCPPing, DNS and Curl are
available. For example, `retro probes Curl` lists the HTTP probe's
settings with their defaults, units and the sections that accept them.

The probe determines the IPv4 address of `_gateway` in each round, so
the target follows your router when you change networks. Loss at the
gateway as well as at an Internet target can help you find a problem in
your own network. See [The default gateway](DESIGN.md#the-default-gateway)
for how the probe selects a route when a VPN is in use.

## Checking changes

It is difficult to determine which values apply to a target with several
levels of inheritance. Check the configuration after you edit it. Then
look up the effective settings of a target and their origins.

```sh
retro config check               # lists problems with their files and lines
retro config explain Cloudflare  # prints the values for Cloudflare and where each came from
```

Unknown variables in `*** General ***`, `*** Database ***`,
`*** Alerts ***` and `*** Targets ***` cause warnings, because real
configurations contain variables of plugins that retrospectrum does not
implement. `retro config check --strict` reports them as errors. Unknown
settings in `*** Probes ***` are always errors.

Run `retro reload` to load the changes into the running daemon. A target
added to a probe with data is measured in the next round of that probe,
within one step. If the file contains errors, the daemon continues with
its previous configuration.

See [Alerts](ALERTS.md) to select the patterns and recipients of a target.

[Documentation](README.md)
