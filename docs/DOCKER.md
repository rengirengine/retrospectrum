# Running in Docker

You can build an image that contains retro and the daemon from the
[Dockerfile](../Dockerfile). The container writes the starter
configuration into the volume on its first start.

## Starting the container

Build the image from the root of this repository.

```sh
docker build -t retrospectrum .
```

Start the daemon in the background. The named volume keeps the
configuration, the data and the state under `/home/retro`. Docker restarts
the container unless you stop it. Choose the options for your own
configuration or for Prometheus below when you create the container.

```sh
docker run -d --name retrospectrum --restart unless-stopped -v retrospectrum:/home/retro retrospectrum
```

`docker logs retrospectrum` prints the daemon's log, because the daemon
runs in the foreground in the container. Run the other retro commands
inside the container. Use a terminal for the chart.

```sh
# Print the latest rounds and active alerts.
docker exec retrospectrum retro status
# Draw the last three hours of measurements for Cloudflare.
docker exec -it retrospectrum retro show Cloudflare --last 3h
```

## Using your own configuration

If your configuration is in `./retrospectrum/config` on the host,
mount its directory read-only inside the volume. This keeps included
files beside the configuration and lets the daemon see a file that
your editor replaces. The directory and files must be readable by the
container's `retro` user. Use this command in place of the first
`docker run`.

```sh
docker run -d --name retrospectrum --restart unless-stopped \
  -v retrospectrum:/home/retro \
  --mount "type=bind,source=$PWD/retrospectrum,target=/home/retro/.config/retrospectrum,readonly" \
  retrospectrum
```

Run `docker exec retrospectrum retro reload` to load a change. If the
configuration sets `datadir`, use a writable directory in the volume
to keep the measurements when you replace the container.

## Prometheus

For a Prometheus server on the Docker host, publish the port on the
host's loopback address. Run this command in place of the first
`docker run`. The start script listens on all IPv4 interfaces inside
the container so that Docker can forward the connections.

```sh
docker run -d --name retrospectrum --restart unless-stopped \
  -v retrospectrum:/home/retro -p 127.0.0.1:9375:9375 \
  retrospectrum retrospectrum-entrypoint --metrics-address 0.0.0.0:9375
```

See [Prometheus](DAEMON.md#prometheus) for the scrape configuration.

## ICMP and Docker on macOS

ICMP probes run without root privileges when the container's
`net.ipv4.ping_group_range` includes the group of the retro user.
Desktop notifications and the FPing probe are not available in the image.

Docker runs in a Linux virtual machine on a Mac. Colima's default
network can lose pings in the virtual machine when several hosts are
pinged at once. You can also see the loss with the `ping` command.
Start Colima with its own network address, then compare the round-trip
times with those measured on macOS itself.

```sh
colima stop  # stops the running virtual machine
colima start --network-address --network-preferred-route
```

[Documentation](README.md)
