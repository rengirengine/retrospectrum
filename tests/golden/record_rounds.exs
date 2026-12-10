# This script stores a fixed, known history of rounds through the worker
# protocol. It requires Erlang/OTP 27 or newer, because it uses the :json
# module.
#
#   elixir tests/golden/record_rounds.exs BINARY CONFIGURATION DATA_DIRECTORY
#
# For the golden comparison of capture.sh, all values of the measurements
# must be known in advance, so that `show`, `report`, `export` and `dump`
# print the same bytes in each run. Therefore, the script starts
# `BINARY worker` and sends it requests of the worker protocol
# (docs/PROTOCOL.md). The worker loads CONFIGURATION and stores the rounds
# of Internet.Cloudflare and Internet.Google.
#
# The script sends one request at a time and waits for its answer, because
# the worker runs requests concurrently, while the rounds must be stored in
# chronological order.
#
# The history consists of 48 rounds of 20 pings and includes the cases that
# the commands must print correctly. Two pings are lost in each round whose
# index leaves a remainder of 3 when divided by 7. In round 20, all pings
# are lost. Because round 30 is missing, 47 rounds are stored.
#
# The script exits with status 1 at the first error, for example a failed
# request or a round that was not stored.

defmodule RecordRounds do
  @moduledoc "This module stores the rounds of the golden comparison through `BINARY worker`."

  @probe_name "ICMP"
  @first_round_unix_seconds 1_764_950_400
  @step_seconds 300
  @round_count 48
  @pings_per_round 20
  @round_with_every_ping_lost 20
  @missing_round 30
  @answer_timeout_milliseconds 60_000

  @doc "Runs the script with its command-line arguments."
  def main([binary, configuration_path, data_directory]) do
    worker = start_worker(binary)

    call(worker, 1, "configuration.load", %{
      "configuration_path" => configuration_path,
      "default_data_directory" => data_directory
    })

    round_indexes = Enum.reject(0..(@round_count - 1), fn round_index -> round_index == @missing_round end)

    round_indexes
    |> Enum.with_index(2)
    |> Enum.each(fn {round_index, request_id} -> record_round(worker, request_id, round_index) end)

    # The worker exits by itself when the port is closed, because its input
    # ends. Since the worker does not keep files open between requests, data
    # is not lost.
    Port.close(worker)
  end

  def main(_arguments) do
    fail("usage: record_rounds.exs BINARY CONFIGURATION DATA_DIRECTORY")
  end

  # ------------------------------------------------------------ internals

  defp cloudflare_round_trip_time_seconds(round_index, ping_index) do
    0.010 + 0.001 * rem(round_index, 5) + 0.0002 * ping_index
  end

  defp google_round_trip_time_seconds(round_index, ping_index) do
    0.020 + 0.002 * rem(round_index, 3) + 0.0003 * ping_index
  end

  defp lost?(round_index, ping_index) do
    cond do
      round_index == @round_with_every_ping_lost -> true
      rem(round_index, 7) == 3 and ping_index in [0, 1] -> true
      true -> false
    end
  end

  # Lost pings are null in JSON. The :json module writes null for the atom
  # :null.
  defp round_trip_times_seconds(round_index, round_trip_time_seconds) do
    for ping_index <- 0..(@pings_per_round - 1) do
      if lost?(round_index, ping_index) do
        :null
      else
        round_trip_time_seconds.(round_index, ping_index)
      end
    end
  end

  defp record_round(worker, request_id, round_index) do
    timestamp_unix_seconds = @first_round_unix_seconds + @step_seconds * round_index + div(@step_seconds, 2)

    arguments = %{
      "probe_name" => @probe_name,
      "timestamp_unix_seconds" => timestamp_unix_seconds,
      "targets" => [
        %{
          "target_identifier" => "Internet.Cloudflare",
          "round_trip_times_seconds" =>
            round_trip_times_seconds(round_index, fn round, ping -> cloudflare_round_trip_time_seconds(round, ping) end)
        },
        %{
          "target_identifier" => "Internet.Google",
          "round_trip_times_seconds" =>
            round_trip_times_seconds(round_index, fn round, ping -> google_round_trip_time_seconds(round, ping) end)
        }
      ]
    }

    result = call(worker, request_id, "storage.record_round", arguments)

    for target <- Map.fetch!(result, "targets") do
      if Map.fetch!(target, "error_message") != "" or Map.fetch!(target, "stored") != true do
        fail(
          "round #{round_index}: #{Map.fetch!(target, "target_identifier")} was not stored: " <>
            Map.fetch!(target, "error_message")
        )
      end
    end
  end

  # The port adds the 4-byte big-endian length to each outgoing message and
  # removes it from each incoming one.
  defp start_worker(binary) do
    Port.open({:spawn_executable, binary}, [:binary, {:packet, 4}, :exit_status, {:args, ["worker"]}])
  end

  defp call(worker, request_id, operation, arguments) do
    request = %{"request_id" => request_id, "operation" => operation, "arguments" => arguments}
    Port.command(worker, :json.encode(request))

    receive do
      {^worker, {:data, payload}} ->
        response = :json.decode(payload)

        cond do
          Map.get(response, "request_id") != request_id ->
            fail("#{operation}: expected the answer to request #{request_id}, got #{inspect(response)}")

          Map.get(response, "succeeded") != true ->
            fail("#{operation} failed: #{inspect(Map.get(response, "error"))}")

          true ->
            Map.fetch!(response, "result")
        end

      {^worker, {:exit_status, exit_status}} ->
        fail("the worker exited with status #{exit_status} before answering #{operation}")
    after
      @answer_timeout_milliseconds ->
        fail("the worker did not answer #{operation} within #{div(@answer_timeout_milliseconds, 1000)} s")
    end
  end

  defp fail(message) do
    IO.puts(:stderr, "record_rounds.exs: #{message}")
    System.halt(1)
  end
end

RecordRounds.main(System.argv())
