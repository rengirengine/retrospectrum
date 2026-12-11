# First measurements

Ping a few hosts to test the probes on your computer before you
configure anything.

```sh
retro ping 1.1.1.1 8.8.8.8
```

This command prints the results and exits. If the hosts do not reply,
see [All pings fail](TROUBLESHOOTING.md#all-pings-fail).

## Starting the daemon

Continuous measurement requires a configuration and the running daemon.
The starter configuration contains ICMP targets for the default gateway
and for the public DNS resolvers of Cloudflare, Google and Quad9. Its
Curl target measures the time to fetch www.apple.com over HTTPS. If you
already use SmokePing, see [Moving from SmokePing](SMOKEPING.md) to use
your configuration and history.

```sh
retro config init     # writes the starter configuration
retro config check    # lists the problems with their files and lines
retro start           # starts the daemon, which measures in the background
```

## Reading the first round

A probe with no data files starts its first round immediately. Once the
round finishes, the daemon can report the result for each target,
including the packet loss, the median round-trip time and any active
alerts.

```sh
retro status
```

Draw the last three hours of measurements for the Cloudflare target.

```sh
retro show Cloudflare --last 3h
```

The chart contains a step only after the first round that follows the
end of the step. Allow two steps (about 10 minutes with the starter
configuration) for the first chart. While the first step is incomplete,
`retro show` and `retro report` print the time at which it ends. You can also use `retro show` while the
daemon is stopped, because it reads the data files directly.

## Reports and exports

The report summarizes the recorded rounds of every target. By default
the targets with the highest packet loss come first. Use the same
time window for the report and the chart when you compare them.

```sh
retro report --last 3h
```

Write the Cloudflare measurements from the same three hours to a CSV
file. The file extension selects the format.

```sh
retro export Cloudflare --last 3h --output cloudflare.csv
```

See [Configuration](CONFIGURATION.md#targets-and-probes) to add a target
and [Running the daemon](DAEMON.md) to start measuring at login.

[Documentation](README.md)
