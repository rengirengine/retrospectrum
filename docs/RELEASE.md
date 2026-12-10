# Releases

The CI builds a release archive for each platform when you push a tag
such as `v0.9.0` to GitLab. The GitLab pipeline of the tag builds the
Linux archives. The release workflow in the GitHub mirror builds the
macOS and BSD archives (see [CI.md](CI.md)). Each job uploads its
archive to the package `retrospectrum` of version 0.9.0, in the package
registry of the GitLab project. You check the archives there. Then you
run the manual job `release`. This job creates the GitLab release with
the archives and their SHA-256 sums in `SHA256SUMS`.

## The archives

The archives are named `retrospectrum-VERSION-OS-ARCH.tar.gz`. Each one
contains a directory of the same name with the layout of an installation.
You extract it with `--strip-components 1` into a prefix such as
`~/.local` or `/usr/local`.

```
bin/retro
lib/retrospectrum/retrospectrumd               the daemon, with its own Erlang runtime
lib/retrospectrum/RetrospectrumNotifier.app    macOS only
share/retrospectrum/                           README, and the launchd and systemd files
```

`make release` builds the archive for the computer on which you run it and
writes it to `dist/` (see
[contrib/release/package.sh](../contrib/release/package.sh)). Each archive
job runs `make release`. Then it extracts the archive, as a user would, and
runs the end-to-end test against the extracted programs (see
[ci/archive.sh](../ci/archive.sh)).

## Where each archive is built

The daemon's release contains the Erlang runtime of the build machine.
The runtime requires the C library of the build machine or a newer one,
because it is a C program. Therefore, the macOS and Linux archives are built
for the oldest system that they should support.

| Platform | Where | Runs on |
|---|---|---|
| macOS arm64, amd64 | GitHub runners `macos-15` and `macos-15-intel`, with Erlang/OTP built from source for macOS 13 | macOS 13 or newer |
| Linux amd64, arm64 | Debian 11 container on the GitLab runners `saas-linux-small-amd64` and `saas-linux-small-arm64` | glibc 2.31 or newer, with `libtinfo.so.6` and `libstdc++.so.6` |
| FreeBSD, OpenBSD, NetBSD amd64, arm64 | virtual machines of [bsd.yml](../.github/workflows/bsd.yml) on GitHub | the major release of the virtual machine, as printed by `uname -a` at the start of the job |

Homebrew's Erlang does not start on macOS versions older than the runner's,
because Homebrew builds it for the runner's version. For this reason, the
job builds Erlang/OTP from source with `MACOSX_DEPLOYMENT_TARGET=13.0`, the
oldest macOS version that Go supports. The result is cached (see
[ci/macos-erlang.sh](../ci/macos-erlang.sh)). `package.sh` fails when a
program in the archive requires a newer macOS, because `MACOS_MINIMUM` is
set to 13.0.

The Linux container is the `hexpm/elixir` image for Debian 11. The job
installs make and curl from the Debian snapshot of the image's build
date, because the security updates of Debian 11 ended in August 2026.

The BSD archives for arm64 are built in emulated machines. Their build
takes hours. They are built for each tag, because the release requires
them.

## Signing and notarization on macOS

macOS marks a program as quarantined when you download it with a
browser. Gatekeeper blocks quarantined programs that Apple has not
notarized. The daemon would not start without notarization, because
Gatekeeper blocks its Erlang runtime as well.

Notarization requires a Developer ID Application certificate and an App
Store Connect API key. The macOS jobs run in GitHub Actions. Therefore, they
read the certificate and the key from secrets of the GitHub mirror, under
Settings, Secrets and variables, Actions.

| Secret | Content |
|---|---|
| `APPLE_DEVELOPER_ID_CERTIFICATE_P12_BASE64` | the certificate with its private key, exported from Keychain Access as a .p12 file, in base64 (`base64 -i certificate.p12`) |
| `APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD` | the password of the .p12 file |
| `APPLE_SIGNING_IDENTITY` | the name of the certificate, for example `Developer ID Application: Your Name (TEAMID)` |
| `APPLE_NOTARY_KEY_P8_BASE64` | the .p8 file of the API key, in base64 |
| `APPLE_NOTARY_KEY_ID` | the ID of the API key |
| `APPLE_NOTARY_ISSUER_ID` | the issuer ID of your team |

[contrib/release/sign-macos.sh](../contrib/release/sign-macos.sh) signs all
programs with the hardened runtime and a secure timestamp, as notarization
requires. `beam.smp`, the Erlang runtime, is also signed with the
entitlements in
[contrib/release/beam.entitlements](../contrib/release/beam.entitlements).
The JIT compiler of Erlang writes machine code while the daemon runs. The
hardened runtime permits this only with these entitlements. Otherwise,
`beam.smp` stops immediately with "Failed to allocate
executable+writable memory".

Then [contrib/release/notarize-macos.sh](../contrib/release/notarize-macos.sh)
sends the programs to Apple with `notarytool` and staples the ticket to the
notifier app. Programs outside an app bundle cannot contain a stapled
ticket. Therefore, Gatekeeper retrieves the tickets of `retro` and of the
Erlang runtime online when they run for the first time.

The job prints a warning and signs the programs ad hoc when the secrets
are not set. You can use such an archive after you remove the quarantine
attribute from the installed files yourself. Archives downloaded with curl
do not need this step, because curl does not quarantine files. The example
uses the prefix `~/.local`.

```sh
xattr -dr com.apple.quarantine ~/.local/bin/retro ~/.local/lib/retrospectrum
```

`make release` also signs ad hoc with the hardened runtime on your Mac,
so that missing entitlements are detected before a release. It signs with
your certificate when `SIGNING_IDENTITY` is set. It also notarizes the
programs when `NOTARY_KEY_PATH`, `NOTARY_KEY_ID` and `NOTARY_ISSUER_ID`
are set.

## The package and the release job

GitLab releases do not have drafts. Instead, the archives of a tag wait in
the package `retrospectrum` of the version until you publish them. You find
the package under Deploy, Package registry in the GitLab project. GitLab
marks the pipeline of the tag as blocked until you run the job `release`.

The job `release` checks that the package contains the archives of all ten
platforms. The job fails if any archive is missing. It then lists the
missing archives. Run the job again after the GitHub jobs in the stage
`external` have finished. The job writes `SHA256SUMS` and adds the file
to the package when all archives are present. Then it creates the
release with links to the files of the package (see
[ci/gitlab.sh](../ci/gitlab.sh)). The job writes the release notes from
the subjects of the commits since the previous tag. The notes begin with
the message of the tag if the tag is annotated.

Each link also has a permanent address under the release, for example
`https://gitlab.com/rengarenk/retrospectrum/-/releases/v0.9.0/downloads/SHA256SUMS`.

An archive job uploads its archive again when it runs again. The package
then contains two files with the same name. GitLab returns the newer file
for downloads.

Anyone can download the files of the package in a public project before
you publish the release. The files do not appear on the Releases page
before the release is published.

## Making a release

First, check that the pipeline of the commit has passed, including the
jobs in the stage `external`. Then tag the commit and push the tag to
GitLab.

```sh
git tag v0.9.0
git push origin v0.9.0
```

You can also write a message with `git tag -a v0.9.0`. The message then
begins the release notes.

Wait until the archive jobs of the tag have finished, including the GitHub
jobs in the stage `external`. Then download the archive for your computer
from the package and try it, for example with `retro doctor`. Finally, run
the job `release` in the pipeline of the tag.

Push a tag for a release candidate, such as `v0.9.0-rc.1`, to try the
archive jobs without a release. Do not run the job `release` in its
pipeline. You can delete the tag and the package `retrospectrum` of
version 0.9.0-rc.1 afterward.

## Alpha releases

Alpha tags, such as `v0.1.0-alpha.1`, are released without the manual
step. The release workflow in the mirror ends with the job `publish`
for these tags. The job runs after all macOS and BSD archive jobs have
succeeded. It checks that the package contains all ten archives. Then it
starts the job `release` in the GitLab pipeline of the tag (see
`publish` in [ci/gitlab.sh](../ci/gitlab.sh)).

```sh
git tag v0.1.0-alpha.1
git push origin v0.1.0-alpha.1
```

The release appears a few hours after the push, because the BSD archives
for arm64 take the longest. The job `publish` prints a warning and leaves
the release to you in two cases. The first is an archive that is missing
from the package. The second is a job `release` that GitLab cannot start
yet, for example because a Linux archive job is still running. Run the
job `release` yourself in these cases. GitHub runs the job `publish` again
when you run a failed archive job again with Re-run failed jobs.

The job `publish` starts the job `release` with `GITLAB_TOKEN`. The
account of this token must be allowed to run jobs for the tag. It must be
a Maintainer when the tags `v*` are protected in the GitLab project and
only Maintainers may create them.

## Building the archives without the CI

You can build the archives of a version yourself, for example
`retrospectrum-0.1.0-alpha.1-darwin-arm64.tar.gz`. VERSION is the version
without the tag's leading v. The archives cannot be cross-compiled, because
each one contains the Erlang runtime of the machine that builds it. Go
cross-compiles `retro` alone. You therefore need a machine with the system
and the architecture of each archive. The commands run in the root of the
repository and write the archive to `dist/`.

`make cross` builds `retro` for all ten platforms in `dist/`, for example
`dist/retro-darwin-arm64`. These binaries do not contain the daemon. They
are useful for a quick test of the CLI on another system.

### macOS

Build Erlang/OTP and Elixir for macOS 13 once. The build takes about ten
minutes and requires Homebrew's `openssl@3`.

```sh
sh ci/macos-erlang.sh "$HOME/erlang"
```

Then build the archive with this Erlang. `MACOS_MINIMUM` makes
`package.sh` fail when a program requires a newer macOS than 13.0.

```sh
PATH="$HOME/erlang/bin:$HOME/erlang/elixir/bin:$PATH" \
  MACOS_MINIMUM=13.0 VERSION=0.1.0-alpha.1 sh ci/archive.sh
```

`ci/archive.sh` runs `make release` and the end-to-end test against the
extracted archive. Macs with Apple silicon build the archive for arm64.
Intel Macs build the archive for amd64. The programs are signed ad hoc
unless you set the variables of the section "Signing and notarization on
macOS".

### Linux

Build the Linux archives in the Debian 11 image of the CI, so that they run
on glibc 2.31 or newer. The container works on a copy of the repository.
Therefore, it does not overwrite `bin/` and `elixir/_build` of your
computer. Docker runs the image of the other architecture in emulation.
This build takes longer.

```sh
for arch in amd64 arm64; do
  docker run --rm --platform linux/$arch \
    -v "$PWD":/src:ro -v "$PWD/dist":/out -e VERSION=0.1.0-alpha.1 \
    hexpm/elixir:1.19.6-erlang-28.5.0.6-debian-bullseye-20260824-slim sh -ec '
      sed -i -e "s|^deb |# deb |" -e "s|^# deb http://snapshot|deb http://snapshot|" /etc/apt/sources.list
      apt-get -o Acquire::Check-Valid-Until=false update
      apt-get install -y --no-install-recommends make curl ca-certificates
      sh /src/ci/install-go.sh
      export PATH=/usr/local/go/bin:$PATH
      cp -R /src /build && cd /build && make clean
      sh ci/archive.sh
      cp dist/retrospectrum-*.tar.gz /out/'
done
```

### FreeBSD, OpenBSD and NetBSD

Build each BSD archive in a new virtual machine of that system and
architecture. `ci/bsd.sh` installs Go, Erlang, Elixir and bash with the
system's packages. Therefore, it must run as root.

```sh
VERSION=0.1.0-alpha.1 sh ci/bsd.sh archive
```

The virtual machines of [bsd.yml](../.github/workflows/bsd.yml) run the
same command. The archive runs on the major release of the machine that
built it.

### Checksums

Write the SHA-256 sums of the archives when all ten are in `dist/`.

```sh
cd dist && shasum -a 256 retrospectrum-0.1.0-alpha.1-*.tar.gz > SHA256SUMS
```
