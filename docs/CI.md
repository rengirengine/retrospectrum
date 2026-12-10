# Continuous integration

The pipeline in [.gitlab-ci.yml](../.gitlab-ci.yml) runs the tests on Linux after each push. GitHub Actions runs the macOS and BSD jobs in a mirror of the
repository, at
[github.com/rengirengine/retrospectrum](https://github.com/rengirengine/retrospectrum).
These jobs report their results to GitLab. GitLab lists them in the
pipeline of the commit.

Push your changes to GitLab. GitLab overwrites changes that someone pushes
to the mirror directly.

## Push triggers

| Platform | Where | What runs |
|---|---|---|
| Linux amd64 | GitLab runner `saas-linux-small-amd64` | `make test`, `make e2e` |
| Linux arm64 | GitLab runner `saas-linux-small-arm64` | `make test`, `make e2e` |
| Linux amd64 | GitLab runner `saas-linux-small-amd64` | the formatting checks and the rest of `make all-tests` |
| macOS arm64 | GitHub runner `macos-15` | `make test`, `make e2e` |
| macOS amd64 | GitHub runner `macos-15-intel` | `make test`, `make e2e` |
| FreeBSD, OpenBSD, NetBSD amd64 | virtual machine on the GitHub runner `ubuntu-24.04` | `make test`, `make e2e` |

The job `checks` runs once, because its results do not depend on the
platform. It consists of gofmt, `mix format`,
`mix compile --warnings-as-errors`, `make test-race`, `make fuzz` (5
seconds for each target) and `make cross`.

The Linux jobs run in the official Elixir image `elixir:1.19-otp-28`. It
contains Erlang/OTP 28 and Elixir 1.19, like the release archives for
Linux, macOS and FreeBSD.
[ci/install-go.sh](../ci/install-go.sh) installs the latest stable
release of Go at the start of each job, because the image does not
contain Go. Set the CI/CD variable `GO_VERSION` to pin a release, such as
`go1.27.5`.

GitLab cancels the pipeline of the previous push when you push to the
same branch again. This requires the project setting Auto-cancel
redundant pipelines. The setting is on by default. GitHub cancels the run
of the previous push in the mirror as well.

## Reports from GitHub

GitLab pushes each branch and tag to the mirror within five minutes of
your push. GitHub runs [test.yml](../.github/workflows/test.yml) in the
mirror for a branch, and [release.yml](../.github/workflows/release.yml)
for a tag.

[ci/gitlab.sh](../ci/gitlab.sh) sends the state of each job to the API
for commit statuses of GitLab at the start and at the end of the job.
GitLab adds the job to the pipeline of the commit and its branch or tag,
in a stage named `external`. The entry contains a link to the run in
GitHub Actions. A failed GitHub job fails the pipeline in the same way as
a failed GitLab job. GitLab cannot run these jobs again. Use Re-run jobs
on the page of a job in GitHub to run it again.

The result of a test does not depend on GitLab. Therefore, a job prints a
warning and continues when GitLab does not accept its state. The tests
also run without the secret `GITLAB_TOKEN`. However, GitLab does not
list them. In contrast, an archive job of a release fails when it cannot
upload its archive, because the release requires the archive.

## Setting up the mirror

You set up the mirror once.

1. Create the empty repository `rengirengine/retrospectrum` on GitHub.
   Keep it public, because GitHub Actions is free of charge for public
   repositories (see [Cost](#cost)).
2. Create a fine-grained personal access token on GitHub for this
   repository only. Give it read and write access to Contents and to
   Workflows. GitHub accepts pushes to `.github/workflows` only from
   tokens with access to Workflows.
3. Open Settings, Repository, Mirroring repositories in the GitLab
   project. Add `https://github.com/rengirengine/retrospectrum.git`
   with the direction Push, your GitHub user name and the token as the
   password. Leave Keep divergent refs off.
4. Create a personal access token in GitLab with the scope `api` and an
   expiry date. GitLab.com offers project access tokens only on the
   Premium and Ultimate tiers. A personal access token has access to all
   your projects. You can limit it to this project. Create it for a
   separate GitLab account that is a Developer of this project
   only. Replace the token before it expires.
5. Add this token to the mirror as the secret `GITLAB_TOKEN`, under
   Settings, Secrets and variables, Actions.
6. Add the Apple secrets to the mirror as well for signed macOS archives
   (see [RELEASE.md](RELEASE.md#signing-and-notarization-on-macos)).

## BSD on arm64

GitHub does not provide BSD runners either. Therefore, the BSD tests run
in virtual machines from [vmactions](https://github.com/vmactions). These
machines use QEMU. The runs take minutes on amd64, because QEMU uses
hardware virtualization there. They take hours on arm64, because QEMU
emulates the processor there. Timing-sensitive tests also fail more
often on these machines. For this reason, the BSD tests run on arm64
only when you request it.

Most problems should already appear on amd64, because the BSD-specific
code, such as the raw socket fallback and the Makefile, does not depend on
the architecture.

Request a run on arm64 with `[bsd]` in the message of a commit in the
push.

```sh
git commit -m "icmp: fix the raw socket fallback [bsd]"
```

Alternatively, start a run by hand with Run workflow on the page of the
test workflow in the Actions tab of the mirror. The box for the BSDs on
arm64 is ticked by default in that form. GitLab adds these jobs to the
newest pipeline of the commit and its branch.

## Virtual machines

The workflow in [.github/workflows/bsd.yml](../.github/workflows/bsd.yml)
starts the virtual machines and runs [ci/bsd.sh](../ci/bsd.sh) in each of
them. The script installs Go, Erlang, Elixir and bash. Then it runs the
tests with the system's own make, so that incompatibilities of the
Makefile with BSD make are detected.

The script installs these tools from the packages of the system on
OpenBSD and NetBSD. The default Erlang package of FreeBSD is OTP 26.
However, the daemon requires OTP 27 or newer for `:json`. Therefore, the
script installs `erlang-runtime28` and the official precompiled Elixir
for OTP 28 on FreeBSD. It does not use the `elixir` package, because
that package depends on the default Erlang.

## ICMP

The ICMP tests and the end-to-end test are skipped when they cannot open an
ICMP socket. They can open one on all platforms in the CI.

* The GitLab jobs run the tests as root in a Docker container. Docker
  permits ICMP datagram sockets for all groups in a container.
* Unprivileged ICMP sockets are available on macOS without configuration.
* The tests run as root in the BSD virtual machines and use raw sockets,
  as retrospectrum does on the BSDs.

## Cost

The Free tier of GitLab.com includes 400 compute minutes per month for
each namespace, as of December 9, 2026. A job on a small Linux runner uses
one compute minute for each minute that it runs, on amd64 and on arm64.
The minutes can be used up. GitLab then stops running jobs on its
runners until the next month. Jobs on your own runners do not use
compute minutes. Replace the runner tags in `.gitlab-ci.yml` to use your
own runners.

GitHub Actions is free of charge for public repositories, including the
macOS runners, as of December 8, 2026.

## Releases

The GitLab pipeline of a tag such as `v0.9.0` builds the Linux archives.
The release workflow in the mirror builds the macOS and BSD archives. All
jobs upload their archives to the package registry of the GitLab
project. You can check them there. Then you publish the release with the
manual job `release`. The release workflow starts this job itself for
alpha tags, such as `v0.1.0-alpha.1`. See [RELEASE.md](RELEASE.md) for the
details.
