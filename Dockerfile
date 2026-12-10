# docker build creates an image with retro and the daemon from this file.
# The daemon runs in the foreground. Therefore, its log is available with
# `docker logs`. The configuration, the data and the state are stored in
# the volume at /home/retro. The section "Running in Docker" of the README
# contains the instructions.

FROM golang:1.27-alpine AS go
ARG VERSION=0.9.0-dev
WORKDIR /src/go
COPY go/ .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/retro ./cmd/retro

# The release includes the Erlang runtime, which is linked against the
# Debian release of this image. For this reason, the final image is based on
# the same Debian release.
FROM elixir:1.20-otp-29-slim AS elixir
ARG VERSION=0.9.0-dev
WORKDIR /src/elixir
COPY elixir/ .
RUN MIX_ENV=prod RETROSPECTRUM_VERSION="$VERSION" mix release --overwrite --quiet

FROM debian:trixie-slim
# The Curl probe requires the CA certificates for HTTPS. libsctp1 is
# installed only because the Erlang runtime prints a warning at startup
# without it.
RUN apt-get update \
	&& apt-get install --yes --no-install-recommends ca-certificates libsctp1 \
	&& rm -rf /var/lib/apt/lists/*
# Erlang interprets file names as Latin-1 without a UTF-8 locale. Elixir
# reports this interpretation with a warning.
ENV LANG=C.UTF-8
# retro finds the daemon at PREFIX/lib/retrospectrum/retrospectrumd, as in
# an installation with make install.
COPY --from=go /out/retro /usr/local/bin/retro
COPY --from=elixir /src/elixir/_build/prod/rel/retrospectrumd /usr/local/lib/retrospectrum/retrospectrumd
COPY contrib/docker/entrypoint.sh /usr/local/bin/retrospectrum-entrypoint
RUN useradd --create-home retro
USER retro
VOLUME /home/retro
CMD ["retrospectrum-entrypoint"]
