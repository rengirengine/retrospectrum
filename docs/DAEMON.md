# Running the daemon

## Starting at login

Register the daemon with launchd on macOS, or with systemd on Linux.
The service manager then starts it at login and restarts it after an
unexpected exit. The command stops a daemon that is already running
before it starts the service.

```sh
retro service install
```

`retro start` and `retro stop` keep working with the service.
`retro start` asks the service manager to start the daemon, unless you give
`--config`, `--metrics-address` or `--foreground`. The service manager
starts the daemon again at the next login after `retro stop`.

The service uses the absolute paths of retro and the configuration. It
also receives the PATH and XDG settings of the shell that installed it,
so that the daemon finds its files, fping and the programs that your
alert scripts call. Run `retro service install` again after you change
these paths. Add `--dry-run` to see the service file and commands before
installing it.

Start the daemon on the BSDs with `retro start` from a script that runs
at login. The `contrib/` directory contains a LaunchAgent and a systemd
unit for setups that manage service files by hand. Release archives
contain them in `share/retrospectrum/`.

## Prometheus

To let Prometheus on the same computer scrape the latest round of each
target, give the daemon a TCP address. If you use the login service,
install it with the address. This also starts it with the new setting.

```sh
retro service install --metrics-address 127.0.0.1:9375
```

If you start the daemon yourself, stop the running daemon with
`retro stop`, then start it with the address.

```sh
retro start --metrics-address 127.0.0.1:9375
```

`retro status` prints the address. A reload keeps it, because the
address is an option of the program. If you manage a service file by
hand, add the option to its `retro start` command.

Add retrospectrum to the Prometheus scrape configuration. If the file
already has a `scrape_configs` list, append the job to it. When
Prometheus runs on another computer, use an address of the daemon's
computer in both the start command and the job.

```yaml
scrape_configs:
  - job_name: retrospectrum
    static_configs:
      - targets: ["127.0.0.1:9375"]
```

Only [GET /metrics](API.md#get-metrics) is available on TCP. The rest
of the API uses the Unix socket. See [Running in Docker](DOCKER.md#prometheus)
to publish the port of a container.

[Documentation](README.md)
