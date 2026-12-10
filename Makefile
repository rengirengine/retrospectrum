# This file defines the make targets for building and testing retrospectrum.
#
#   make              builds bin/retro (Go) and the retrospectrumd release (Elixir). It links the release
#                     at lib/retrospectrum/retrospectrumd, where bin/retro finds it as in an installation.
#                     It also builds the notifier app in lib/retrospectrum/RetrospectrumNotifier.app on
#                     macOS with Xcode's command line tools.
#   make test         runs the Go tests first and the Elixir tests second
#   make test-go      runs go vet and the Go tests, which include the seeds of the fuzz targets and the
#                     tests of the CLI against a fake daemon
#   make test-elixir  builds bin/retro and runs the Elixir tests, whose integration tests use it as the worker
#   make test-race    runs the Go tests with the race detector
#   make fuzz         runs each Go fuzz target for FUZZTIME (10s by default)
#   make cross        builds retro in dist/ for darwin, linux, openbsd, freebsd and netbsd on arm64 and
#                     amd64. It also compiles the tests of all packages and runs go vet for each platform.
#   make e2e          tests the built programs together, from retro config init to retro stop
#   make all-tests    runs test, test-race, fuzz, cross and e2e
#   make install      installs bin/retro, lib/retrospectrum/retrospectrumd and, on macOS, the notifier app
#                     under $(PREFIX)
#   make uninstall    removes bin/retro and lib/retrospectrum from $(PREFIX)
#   make release      builds the release archive of this platform in dist/ (see docs/RELEASE.md)
#   make clean        removes bin, lib, dist, elixir/_build and elixir/tmp

GO       ?= go
MIX      ?= mix
PREFIX   ?= /usr/local
DESTDIR  ?=
# An empty VERSION stands for the output of git describe, or for 0.9.0-dev
# outside a git clone. git describe runs in the recipes, because BSD make
# does not support $(shell ...).
VERSION  ?=
FUZZTIME ?= 10s

RELEASE  := elixir/_build/prod/rel/retrospectrumd
HINT_GO  := Go is not installed. Install it with brew install go on macOS, or see https://go.dev/doc/install on other systems.
HINT_MIX := Elixir is not installed. Install it with brew install elixir on macOS, or see https://elixir-lang.org/install.html on other systems. The build requires Erlang/OTP 27 or newer.

.PHONY: all build build-go build-elixir build-notifier test test-go test-elixir test-race fuzz cross e2e \
        all-tests install uninstall release clean

all: build

build: build-go build-elixir build-notifier

build-go:
	@command -v $(GO) >/dev/null || { echo "$(HINT_GO)"; exit 1; }
	version='$(VERSION)'; [ -n "$$version" ] || version=$$(git describe --tags --always 2>/dev/null || echo 0.9.0-dev); \
	cd go && CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$$version" -o ../bin/retro ./cmd/retro

build-elixir:
	@command -v $(MIX) >/dev/null || { echo "$(HINT_MIX)"; exit 1; }
	version='$(VERSION)'; [ -n "$$version" ] || version=$$(git describe --tags --always 2>/dev/null || echo 0.9.0-dev); \
	cd elixir && MIX_ENV=prod RETROSPECTRUM_VERSION="$$version" $(MIX) release --overwrite --quiet
	@mkdir -p lib/retrospectrum
	@ln -sfn ../../$(RELEASE) lib/retrospectrum/retrospectrumd

# Notifications posted with osascript appear as Script Editor's, while those
# of the notifier app appear as retrospectrum's. The app is optional. The
# build skips it when Swift is missing. The daemon then posts
# notifications with osascript.
build-notifier:
	@if [ "$$(uname -s)" != Darwin ]; then exit 0; fi; \
	if ! xcrun --find swiftc >/dev/null 2>&1; then \
		echo "note: Swift is not installed (xcode-select --install). The daemon posts the desktop notifications with osascript instead of the notifier app."; \
		exit 0; \
	fi; \
	version='$(VERSION)'; [ -n "$$version" ] || version=$$(git describe --tags --always 2>/dev/null || echo 0.9.0-dev); \
	sh contrib/macos/notifier/build.sh lib/retrospectrum "$$version" >/dev/null

test: test-go test-elixir

test-go:
	cd go && $(GO) vet ./... && $(GO) test -count=1 ./...

test-elixir: build-go
	@command -v $(MIX) >/dev/null || { echo "$(HINT_MIX)"; exit 1; }
	worker_program="$$(pwd)/bin/retro"; cd elixir && RETROSPECTRUM_TEST_WORKER_PROGRAM="$$worker_program" $(MIX) test

test-race:
	cd go && CGO_ENABLED=1 $(GO) test -race -count=1 ./...

fuzz:
	FUZZTIME=$(FUZZTIME) bash tests/fuzz.sh

cross:
	bash tests/cross/check.sh dist

e2e: build
	bash tests/e2e/run.sh bin/retro

all-tests: test test-race fuzz cross e2e

install: build
	install -d $(DESTDIR)$(PREFIX)/bin $(DESTDIR)$(PREFIX)/lib/retrospectrum
	install -m 0755 bin/retro $(DESTDIR)$(PREFIX)/bin/retro
	rm -rf $(DESTDIR)$(PREFIX)/lib/retrospectrum/retrospectrumd
	cp -R $(RELEASE) $(DESTDIR)$(PREFIX)/lib/retrospectrum/retrospectrumd
	rm -rf $(DESTDIR)$(PREFIX)/lib/retrospectrum/RetrospectrumNotifier.app
	if [ -d lib/retrospectrum/RetrospectrumNotifier.app ]; then \
		cp -R lib/retrospectrum/RetrospectrumNotifier.app $(DESTDIR)$(PREFIX)/lib/retrospectrum/; \
	fi
	@echo "retrospectrum is installed. Next, run retro config init && retro config check && retro start"

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/retro
	rm -rf $(DESTDIR)$(PREFIX)/lib/retrospectrum

release: build
	version='$(VERSION)'; [ -n "$$version" ] || version=$$(git describe --tags --always 2>/dev/null || echo 0.9.0-dev); \
	VERSION="$$version" sh contrib/release/package.sh dist

clean:
	rm -rf bin lib dist elixir/_build elixir/tmp
