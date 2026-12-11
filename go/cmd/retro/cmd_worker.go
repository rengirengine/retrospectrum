package main

// This file contains the commands `retro worker` and `retro version`.

import (
	"context"
	"fmt"
	"os/signal"
	"runtime"
	"syscall"

	"retrospectrum/internal/worker"
)

const workerUsage = `usage: retro worker

Serve the worker protocol over standard input and output. Each message
begins with a 4-byte big-endian length followed by a JSON request or
response. The daemon starts its own worker. Run this command directly
when debugging the protocol described in docs/PROTOCOL.md.`

const versionUsage = "usage: retro version"

func runWorker(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printUsageProblem(invocation, workerUsage, newUsageProblem("worker does not take arguments"))
	}
	terminateContext, stopListeningForTerminate := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stopListeningForTerminate()
	server := worker.NewServer(invocation.stdin, invocation.stdout, invocation.stderr, version)
	err := server.Serve(terminateContext)
	if err != nil {
		return printFailure(invocation, "worker: %v", err)
	}
	return exitSuccess
}

// runVersion prints the version, the platform and the Go version.
func runVersion(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("version"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, versionUsage, problem)
	}
	fmt.Fprintf(invocation.stdout, "retro %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
	return exitSuccess
}
