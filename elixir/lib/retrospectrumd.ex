defmodule Retrospectrumd do
  @moduledoc """
  retrospectrumd is the measuring daemon. It runs the rounds of the probes
  on schedule, tracks the state of the alerts, sends notifications and
  responds to the `retro` command on a local Unix socket.

  The Go worker, `retro worker`, runs as an Erlang port. It performs all
  operations on data. It reads the configuration, probes the targets,
  stores the rounds in the round-robin files and matches the alert
  patterns. retrospectrumd determines when the rounds run and which rounds
  are skipped while the computer sleeps. It also supervises the worker.

  Users start the daemon with `retro start` and read the events that it
  recorded with `retro events`.
  """
end
