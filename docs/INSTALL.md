# Installation

## Release archives

Download a release archive from
[GitLab releases](https://gitlab.com/rengarenk/retrospectrum/-/releases)
to install retrospectrum.
Archives are available for macOS 13 or newer, Linux, FreeBSD, OpenBSD and
NetBSD, each on arm64 and amd64. The Linux archives require glibc 2.31 or
newer, with `libtinfo.so.6` and `libstdc++.so.6`.

The release includes its own Erlang runtime. You do not need to install
Go, Elixir, Perl, CPAN, rrdtool or a web server. Only the FPing and
FPing6 probes need the fping program. The ICMP probe is part of retro.

Create the prefix if it does not exist. Extract the archive there,
removing its top-level directory. This example installs the arm64 archive
for macOS in `~/.local`. Use the name of the archive you downloaded.

```sh
mkdir -p ~/.local
tar -xzf retrospectrum-0.1.0-alpha.1-darwin-arm64.tar.gz -C ~/.local --strip-components 1
```

Continue with [Shell setup](#shell-setup).

## Building from source

Building retrospectrum yourself requires Go 1.22 or newer, and Elixir
1.17 or newer on Erlang/OTP 27 or newer. The installed programs run
without them.

Install the build tools for your system. Check the versions supplied by
your distribution with `go version` and `elixir --version`. The latter
also prints the version of Erlang/OTP.

| System | Command |
|---|---|
| macOS | `brew install go elixir` |
| Debian and Ubuntu | `sudo apt install make golang-go elixir` |
| OpenBSD | `doas pkg_add go elixir` |
| FreeBSD | `pkg install go erlang-runtime28` as root, then install Elixir as described below |
| NetBSD | `pkgin install go elixir` as root |

If the packaged versions are too old, see the installation instructions
for [Go](https://go.dev/doc/install) and [Elixir](https://elixir-lang.org/install.html).

On FreeBSD, [ci/bsd.sh](../ci/bsd.sh) uses the precompiled Elixir for
OTP 28. Put the `bin` directory of that Elixir and
`/usr/local/lib/erlang28/bin` in your PATH. On OpenBSD, if Elixir
cannot find `erl`, add the installed Erlang runtime's `bin` directory
under `/usr/local/lib`. On NetBSD, pkgsrc installs Go in a versioned
directory, such as `/usr/pkg/go124/bin`. Add it if the shell cannot
find `go`.

Run this command from the root of a clone of this repository. It builds
the CLI and the daemon, then installs them under `~/.local`.

```sh
make install PREFIX="$HOME/.local"
```

On macOS, `xcode-select --install` installs Xcode's command line tools.
If the tools are installed when you build, `make` also builds the
notifier app. `make install` copies the app into `lib/retrospectrum`.

## Shell setup

The shell finds `retro` only if `~/.local/bin` is in your PATH. Add it in
`~/.zshrc` or `~/.bashrc` if the shell reports that `retro` is not found.

```sh
export PATH="$HOME/.local/bin:$PATH"
```

`retro completion` prints a script that completes the commands, options
and target names in bash, zsh and fish. Add the line for your shell to
its startup file. It loads the script when you open a shell.

| Shell | Startup file | Line to add |
|---|---|---|
| zsh | `~/.zshrc` | `eval "$(retro completion zsh)"` |
| bash | `~/.bashrc` | `eval "$(retro completion bash)"` |

For fish, create its completions directory and save the script there.
Fish loads it when you complete a retro command.

```sh
mkdir -p ~/.config/fish/completions
retro completion fish > ~/.config/fish/completions/retro.fish
```

## ICMP permissions

* ICMP datagram sockets are available on macOS without configuration.
  Apple silicon is the primary platform. Intel Macs are supported as
  well.
* ICMP datagram sockets are available on Linux when your group is in the
  range of `net.ipv4.ping_group_range`. Otherwise, retrospectrum uses raw
  sockets. These sockets require CAP_NET_RAW.
* Raw ICMP sockets require root access on OpenBSD. Otherwise, use the
  FPing probe. Install fping with `pkg_add fping`.
* Raw ICMP sockets require root access on FreeBSD and, in jails, the
  `allow.raw_sockets` parameter. Otherwise, use the FPing probe.
  Install fping with `pkg install fping`.
* Raw ICMP sockets also require root access on NetBSD. Otherwise, use the
  FPing probe. Install fping with `pkgin install fping`.

Continue with [First measurements](USAGE.md) to test the probes on your computer.

## Upgrading

Install the new version in the same way as the old one. Then restart the
daemon, because it keeps running the programs that it started with.
`retro status` and `retro doctor` report a daemon that runs an older
version.

```sh
retro stop   # stops the daemon that is running the old programs
retro start  # starts the daemon with the new programs
```

## Uninstalling

If you installed a login service on macOS or Linux, run
`retro service uninstall` to stop it and remove the service file. If you
started the daemon yourself, stop it with `retro stop`. On a BSD,
also remove its entry from your login script if you added one.

Remove the programs from the prefix into which you installed them. The
example uses `~/.local`.

```sh
rm -r ~/.local/bin/retro ~/.local/lib/retrospectrum
```

The archive also installs its README, docs and service files under
`share/retrospectrum/` in the prefix. With `~/.local` as the prefix,
this is also the default measurement directory. Remove just the archive's
files there to keep your history. See [File locations](CONFIGURATION.md#file-locations)
for the configuration, measurements and state.

[Documentation](README.md)
