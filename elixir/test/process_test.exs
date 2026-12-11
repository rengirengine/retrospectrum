defmodule Retrospectrumd.EventsTest do
  use ExUnit.Case, async: false
  alias Retrospectrumd.{Events, Json}

  @moduletag :tmp_dir

  test "events are appended as JSON lines with their time, kind and description", %{tmp_dir: dir} do
    path = Path.join([dir, "state", "events.jsonl"])
    start_supervised!({Events, path: path, name: :events_under_test})

    first = Events.record("computer_woke", "The computer was asleep.", %{slept_seconds: 600}, :events_under_test)
    Events.record("alert_raised", "packetloss raised.", %{"target_identifier" => "A"}, :events_under_test)

    assert first["event_kind"] == "computer_woke" and first["slept_seconds"] == 600
    lines = path |> File.read!() |> String.split("\n", trim: true)
    assert length(lines) == 2
    [{:ok, one}, {:ok, two}] = Enum.map(lines, &Json.decode/1)
    assert %{"event_kind" => "computer_woke", "description" => "The computer was asleep.", "slept_seconds" => 600} = one
    assert %{"event_kind" => "alert_raised", "target_identifier" => "A"} = two
    assert is_integer(one["occurred_at_unix_seconds"]) and one["occurred_at_iso8601"] =~ ~r/^\d{4}-\d\d-\d\dT.*Z$/
  end

  test "a full log is renamed to events.jsonl.1 and a new one is started", %{tmp_dir: dir} do
    path = Path.join(dir, "events.jsonl")
    start_supervised!({Events, path: path, name: :events_under_test, maximum_bytes: 1_000})

    for number <- 1..20 do
      Events.record("test_event", "Event number #{number}.", %{}, :events_under_test)
    end

    current = read_events(path)
    previous = read_events(Events.rotated_path(path))
    assert File.stat!(path).size <= 1_000 and File.stat!(Events.rotated_path(path)).size <= 1_000

    # The rotation does not lose any events. The newest event is in the
    # current log.
    assert List.last(current)["description"] == "Event number 20."
    numbers = Enum.map(previous ++ current, fn event -> event["description"] end)
    assert numbers == Enum.map((21 - length(numbers))..20, fn number -> "Event number #{number}." end)
  end

  test "when the log cannot be written, the daemon keeps going and counts what was lost", %{tmp_dir: dir} do
    directory = Path.join(dir, "state")
    path = Path.join(directory, "events.jsonl")
    pid = start_supervised!({Events, path: path, name: :events_under_test})
    Events.record("before", "Written.", %{}, :events_under_test)

    # All writes fail with a file in place of the directory, as on a full
    # disk. Removing the write permission from the directory would not
    # suffice, because the tests run as root on the BSDs.
    File.rm_rf!(directory)
    File.write!(directory, "")
    event = Events.record("during", "Not written.", %{slept_seconds: 5}, :events_under_test)
    Events.record("during", "Not written either.", %{}, :events_under_test)
    assert event["event_kind"] == "during" and event["slept_seconds"] == 5
    assert Process.alive?(pid)

    File.rm!(directory)
    File.mkdir!(directory)
    Events.record("after", "Written again.", %{}, :events_under_test)
    [note, after_event] = read_events(path)
    assert note["event_kind"] == "events_not_written" and note["unwritten_event_count"] == 2
    assert note["description"] =~ "The daemon log contains 2 events from that time."
    assert after_event["event_kind"] == "after"
  end

  test "counts in descriptions have the singular noun for one and the plural noun otherwise" do
    assert Events.describe_count(0, "probe", "probes") == "0 probes"
    assert Events.describe_count(1, "probe", "probes") == "1 probe"
    assert Events.describe_count(2, "probe", "probes") == "2 probes"
  end

  test "recording without an event log never stops the caller" do
    event = Events.record("orphan", "Nobody listens.", %{}, :no_such_event_log)
    assert event["event_kind"] == "orphan" and event["description"] == "Nobody listens."
  end

  defp read_events(path) do
    path
    |> File.read!()
    |> String.split("\n", trim: true)
    |> Enum.map(fn line ->
      {:ok, event} = Json.decode(line)
      event
    end)
  end
end

defmodule Retrospectrumd.DaemonLogTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.DaemonLog

  @moduletag :tmp_dir

  test "a full log is copied and truncated, and the daemon's append-mode output continues in it",
       %{tmp_dir: dir} do
    path = Path.join(dir, "retrospectrumd.log")
    # This file is the standard output of the daemon, which retro start
    # opens in append mode.
    {:ok, standard_output} = File.open(path, [:append, :binary])
    IO.binwrite(standard_output, String.duplicate("old line\n", 200))

    assert DaemonLog.rotate_when_full(path, 10_000) == :not_full
    assert DaemonLog.rotate_when_full(path, 1_000) == :rotated
    IO.binwrite(standard_output, "new line\n")
    File.close(standard_output)

    assert File.read!(DaemonLog.rotated_path(path)) == String.duplicate("old line\n", 200)
    # The line would follow a hole of NUL bytes without append mode.
    assert File.read!(path) == "new line\n"
  end

  test "the process checks the size on its own", %{tmp_dir: dir} do
    path = Path.join(dir, "retrospectrumd.log")
    File.write!(path, String.duplicate("x", 2_000))
    start_supervised!({DaemonLog, path: path, name: nil, maximum_bytes: 1_000, check_interval_milliseconds: 20})
    assert wait_until(fn -> File.stat!(path).size == 0 end)
    assert File.read!(DaemonLog.rotated_path(path)) == String.duplicate("x", 2_000)
  end

  test "a missing log is reported instead of crashing", %{tmp_dir: dir} do
    assert {:error, message} = DaemonLog.rotate_when_full(Path.join(dir, "missing.log"), 1_000)
    assert message =~ "cannot read the size of"
  end

  defp wait_until(check, attempts \\ 100) do
    cond do
      check.() ->
        true

      attempts == 0 ->
        false

      true ->
        Process.sleep(20)
        wait_until(check, attempts - 1)
    end
  end
end

defmodule Retrospectrumd.ApiTest do
  use ExUnit.Case, async: false
  alias Retrospectrumd.{Api, Json}

  # The tests create the sockets in /tmp, because Unix socket paths have at
  # most 103 bytes on macOS and the BSDs.
  defp socket_path, do: "/tmp/retro-test-#{System.unique_integer([:positive])}.sock"

  defp request(path, method, target) do
    {status_line, body} = request_text({:local, String.to_charlist(path)}, 0, method, target)
    {status_line, Json.decode(body)}
  end

  defp request_text(address, port, method, target) do
    {:ok, socket} = :gen_tcp.connect(address, port, [:binary, active: false], 2_000)
    :ok = :gen_tcp.send(socket, "#{method} #{target} HTTP/1.1\r\nHost: retrospectrumd\r\nContent-Length: 0\r\n\r\n")
    response = read_all(socket, "")
    [head, body] = String.split(response, "\r\n\r\n", parts: 2)
    [status_line | _headers] = String.split(head, "\r\n")
    {status_line, body}
  end

  defp read_all(socket, acc) do
    case :gen_tcp.recv(socket, 0, 2_000) do
      {:ok, data} -> read_all(socket, acc <> data)
      {:error, :closed} -> acc
    end
  end

  # Sends a request with a body and returns the head and the decoded body
  # of the response. The head announces `content_length` bytes, or the
  # length of the body when `content_length` is nil.
  defp request_with_body(path, method, target, body, content_length \\ nil) do
    {:ok, socket} = :gen_tcp.connect({:local, String.to_charlist(path)}, 0, [:binary, active: false], 2_000)

    :ok =
      :gen_tcp.send(
        socket,
        "#{method} #{target} HTTP/1.1\r\nHost: retrospectrumd\r\nContent-Type: application/json\r\n" <>
          "Content-Length: #{content_length || byte_size(body)}\r\n\r\n#{body}"
      )

    [head, response_body] = String.split(read_all(socket, ""), "\r\n\r\n", parts: 2)
    {head, Json.decode(response_body)}
  end

  defp handlers(test) do
    %{
      status: fn -> {200, %{measured_target_count: 2}} end,
      stop: fn -> {202, %{stopping: true}, fn -> send(test, :stop_requested) end} end,
      reload: fn -> {422, %{error_message: "line 3: no such probe"}} end
    }
  end

  test "answers on its socket, which only its user may open" do
    path = socket_path()
    start_supervised!({Api, listen_on: {:unix_socket, path}, handlers: handlers(self()), name: :api_under_test})

    assert {"HTTP/1.1 200 OK", {:ok, %{"measured_target_count" => 2}}} = request(path, "GET", "/v1/status?verbose=1")

    assert {"HTTP/1.1 422 Unprocessable Entity", {:ok, %{"error_message" => "line 3: no such probe"}}} =
             request(path, "POST", "/v1/reload")

    assert {"HTTP/1.1 405 Method Not Allowed",
            {:ok, %{"error_message" => "GET is not allowed for /v1/stop (use POST)"}}} =
             request(path, "GET", "/v1/stop")

    assert {"HTTP/1.1 404 Not Found", {:ok, %{"error_message" => message}}} = request(path, "GET", "/nope")
    assert message =~ "the endpoints are"

    assert {"HTTP/1.1 202 Accepted", {:ok, %{"stopping" => true}}} = request(path, "POST", "/v1/stop")
    assert_receive :stop_requested

    assert Bitwise.band(File.stat!(path).mode, 0o777) == 0o600
  end

  test "a request body reaches the handler, and a wrong method is answered with Allow" do
    path = socket_path()
    test = self()

    handlers = %{
      test_alerts: fn body ->
        send(test, {:body, body})
        {200, %{deliveries: []}}
      end
    }

    start_supervised!({Api, listen_on: {:unix_socket, path}, handlers: handlers, name: :api_under_test})

    body = ~s({"alert_name": "packetloss"})
    assert {head, {:ok, %{"deliveries" => []}}} = request_with_body(path, "POST", "/v1/alerts/test", body)
    assert head =~ "HTTP/1.1 200 OK"
    assert_receive {:body, ^body}

    assert {_head, {:ok, %{"deliveries" => []}}} = request_with_body(path, "POST", "/v1/alerts/test", "")
    assert_receive {:body, ""}

    assert {head, {:ok, %{"error_message" => "GET is not allowed for /v1/alerts/test (use POST)"}}} =
             request_with_body(path, "GET", "/v1/alerts/test", "")

    assert head =~ "HTTP/1.1 405 Method Not Allowed\r\n"
    assert head =~ "\r\nAllow: POST\r\n"

    # The request announces a body that is too large but does not send it.
    # The daemon answers on the Content-Length header alone. A body that the
    # daemon does not read could reset the connection before the test reads
    # the answer.
    assert {head, {:ok, %{"error_message" => message}}} =
             request_with_body(path, "POST", "/v1/alerts/test", "", 65_537)

    assert head =~ "HTTP/1.1 413 Content Too Large"
    assert message == "the request body is larger than 65536 bytes"
  end

  test "a daemon that is busy or restarting is explained in a sentence" do
    path = socket_path()

    handlers = %{
      status: fn -> exit({:timeout, {GenServer, :call, [Retrospectrumd.Daemon, :status, 30_000]}}) end,
      reload: fn -> exit({:noproc, {GenServer, :call, [Retrospectrumd.Daemon, :reload, 180_000]}}) end,
      metrics: fn -> raise ArgumentError, "unexpected" end
    }

    start_supervised!({Api, listen_on: {:unix_socket, path}, handlers: handlers, name: :api_under_test})

    assert {"HTTP/1.1 503 Service Unavailable", {:ok, %{"error_message" => busy}}} =
             request(path, "GET", "/v1/status")

    assert busy =~ "the daemon did not answer in time"
    refute busy =~ "GenServer"

    assert {"HTTP/1.1 503 Service Unavailable", {:ok, %{"error_message" => restarting}}} =
             request(path, "POST", "/v1/reload")

    assert restarting =~ "the daemon is restarting its probes"

    ExUnit.CaptureLog.capture_log(fn ->
      assert {"HTTP/1.1 500 Internal Server Error", {:ok, %{"error_message" => internal}}} =
               request(path, "GET", "/metrics")

      assert internal ==
               "the daemon could not answer because of an internal error (the daemon log contains the details)"
    end)
  end

  test "the body of an alert test selects one alert or all of them" do
    assert Api.alert_name_to_test("") == {:ok, nil}
    assert Api.alert_name_to_test("{}") == {:ok, nil}
    assert Api.alert_name_to_test(~s({"alert_name": "down"})) == {:ok, "down"}
    assert {:error, :invalid_body, message} = Api.alert_name_to_test(~s({"alert_name": 3}))
    assert message =~ ~s(the request body must be {} or {"alert_name": "NAME"})
    assert {:error, :invalid_body, "the request body is not valid JSON (" <> _} = Api.alert_name_to_test("{")
  end

  test "removes a stale socket file, refuses to run twice, and cleans up when stopped" do
    path = socket_path()
    File.write!(path, "left behind by a crashed daemon")
    start_supervised!({Api, listen_on: {:unix_socket, path}, handlers: handlers(self()), name: :api_under_test})
    assert {"HTTP/1.1 200 OK", _} = request(path, "GET", "/v1/status")

    assert {:error, {{:shutdown, message}, _child}} =
             start_supervised({Api, listen_on: {:unix_socket, path}, handlers: handlers(self()), name: :second_api},
               id: :second
             )

    assert message =~ "another retrospectrumd is already running"

    stop_supervised!(Api)
    refute File.exists?(path)
  end

  test "a socket path that is too long is explained" do
    path = "/tmp/" <> String.duplicate("x", 120) <> ".sock"

    assert {:error, {{:shutdown, message}, _}} =
             start_supervised({Api, listen_on: {:unix_socket, path}, handlers: %{}, name: :api_long})

    assert message =~ "too long" or message =~ "cannot listen"
  end

  test "a TCP address serves GET /metrics alone, so that nobody can stop the daemon through it" do
    every_handler = Map.put(handlers(self()), :metrics, fn -> {200, "retrospectrum_up 1\n"} end)
    # The system chooses a free port for port 0.
    start_supervised!({Api, listen_on: {:tcp, "127.0.0.1:0"}, handlers: every_handler, name: :metrics_api_under_test})
    {:ok, port} = :inet.port(:sys.get_state(:metrics_api_under_test).listener)

    assert {"HTTP/1.1 200 OK", "retrospectrum_up 1\n"} = request_text({127, 0, 0, 1}, port, "GET", "/metrics")

    assert {"HTTP/1.1 404 Not Found", body} = request_text({127, 0, 0, 1}, port, "POST", "/v1/stop")

    assert {:ok, %{"error_message" => "unknown endpoint POST /v1/stop (the only endpoint is GET /metrics)"}} =
             Json.decode(body)

    assert {"HTTP/1.1 404 Not Found", _body} = request_text({127, 0, 0, 1}, port, "GET", "/v1/status")
    refute_received :stop_requested
  end

  test "a TCP address that is not an IP address with a port, or is in use, is explained" do
    assert {:error, {{:shutdown, message}, _}} =
             start_supervised({Api, listen_on: {:tcp, "localhost:9375"}, handlers: %{}, name: :metrics_api_by_name})

    assert message ==
             "cannot serve GET /metrics on localhost:9375: it is not an IP address with a port, such as 127.0.0.1:9375"

    {:ok, occupying_listener} = :gen_tcp.listen(0, ip: {127, 0, 0, 1})
    {:ok, port} = :inet.port(occupying_listener)

    assert {:error, {{:shutdown, message}, _}} =
             start_supervised({Api, listen_on: {:tcp, "127.0.0.1:#{port}"}, handlers: %{}, name: :metrics_api_in_use})

    assert message == "cannot listen on 127.0.0.1:#{port} (from --metrics-address): address already in use"
  end
end

defmodule Retrospectrumd.AlertsTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.{Alerts, CompletedRound, Json}

  alias Retrospectrumd.Protocol.{
    Alert,
    LoadedConfiguration,
    MailSettings,
    Probe,
    Recipient,
    RecordResult,
    RoundResult,
    Target,
    TargetRoundResult
  }

  @desktop_recipient %Recipient{recipient_kind: :desktop_notification, email_address: "", program_path: ""}
  @oncall_recipient %Recipient{recipient_kind: :email, email_address: "oncall@example.org", program_path: ""}

  @mail_settings %MailSettings{sender: "retrospectrum@test", sendmail_program: ""}

  defp configuration(edge_triggered, lossy_rounds \\ 1) do
    alert = %Alert{
      alert_name: "anyloss",
      alert_type: "loss",
      pattern: Enum.map_join(1..lossy_rounds, ",", fn _round -> ">0%" end),
      pattern_explanation: pattern_explanation(lossy_rounds),
      history_rounds_needed: max(lossy_rounds, 3),
      recipient_list: [@desktop_recipient],
      edge_triggered: edge_triggered,
      comment: ""
    }

    probe = %Probe{
      probe_name: "ICMP",
      probe_type: "FPing",
      step_seconds: 300,
      pings_per_round: 20,
      offset: "50%",
      target_identifiers: ["A", "B"],
      measured_before: true
    }

    %LoadedConfiguration{
      configuration_path: "/test/config",
      warnings: [],
      probes: [probe],
      targets: [target("A", "a.example", ["anyloss"], [@oncall_recipient]), target("B", "b.example", [], [])],
      alerts: [alert],
      mail: @mail_settings
    }
  end

  # Returns the explanation that the Go worker gives for the pattern of
  # `configuration/2`.
  defp pattern_explanation(1) do
    "The pattern matches when the latest round has packet loss above 0%."
  end

  defp pattern_explanation(lossy_rounds) do
    "The pattern matches when the #{lossy_rounds} most recent rounds have packet loss above 0%."
  end

  defp target(target_identifier, host, alert_names, additional_recipients) do
    %Target{
      target_identifier: target_identifier,
      host: host,
      probe_name: "ICMP",
      alert_names: alert_names,
      additional_recipients: additional_recipients
    }
  end

  # Returns the outcome that the Go worker would return for a pattern of
  # `lossy_rounds` times `>0%`. The pattern matches when the newest rounds
  # all have loss. The outcome is undecided when the history is too short
  # after a gap and all of its rounds so far have loss.
  defp fake_pattern_outcome(evaluation, lossy_rounds) do
    newest_values = Enum.take(evaluation.values, -lossy_rounds)
    all_lossy = Enum.all?(newest_values, fn value -> value != nil and value > 0 end)

    cond do
      all_lossy and length(newest_values) == lossy_rounds -> :matches
      all_lossy and evaluation.earlier_rounds_unknown -> :undecided
      true -> :does_not_match
    end
  end

  # Returns a map from target identifiers to the names of their active
  # alerts.
  defp active_alert_names(alerts) do
    alerts
    |> Alerts.active_alerts()
    |> Map.new(fn {target_identifier, active_alerts} ->
      {target_identifier, Enum.map(active_alerts, fn active_alert -> active_alert.alert_name end)}
    end)
  end

  # Starts the alerts with fakes that send what they receive to the test
  # process. The fake matcher uses `fake_pattern_outcome/2`. The process
  # saves its state in `:state_directory` when the options set it.
  defp start_alerts(edge_triggered, options \\ []) do
    test = self()
    lossy_rounds = Keyword.get(options, :lossy_rounds, 1)

    evaluate = fn evaluations ->
      send(test, {:evaluated, evaluations})
      {:ok, Enum.map(evaluations, fn evaluation -> fake_pattern_outcome(evaluation, lossy_rounds) end)}
    end

    pid =
      start_supervised!(
        {Alerts,
         name: nil,
         state_directory: Keyword.get(options, :state_directory),
         evaluate: evaluate,
         deliver: fn notification, recipients, mail -> send(test, {:delivered, notification, recipients, mail}) end,
         record_event: fn kind, description, details -> send(test, {:event, kind, description, details}) end}
      )

    :ok = Alerts.configure(configuration(edge_triggered, lossy_rounds), pid)
    pid
  end

  defp complete_round(pid, losses, in_grace \\ false) do
    targets =
      for {id, loss} <- losses do
        target_round_result(id, loss)
      end

    now_unix_seconds = System.os_time(:second)

    round = %RoundResult{
      probe_name: "ICMP",
      probe_type: "FPing",
      round_started_at_unix_seconds: now_unix_seconds - 10,
      round_finished_at_unix_seconds: now_unix_seconds,
      notes: [],
      targets: targets
    }

    completed_round = %CompletedRound{
      probe_name: "ICMP",
      round: round,
      recorded: %RecordResult{timestamp_unix_seconds: now_unix_seconds, targets: []},
      timestamp_unix_seconds: now_unix_seconds
    }

    Alerts.round_completed(completed_round, in_grace, pid)
  end

  # Returns one target in the result of a round, with `loss_percent` packet
  # loss of 20 pings. The median is 12 ms when at least one reply arrived.
  defp target_round_result(target_identifier, loss_percent) do
    median_round_trip_time_milliseconds =
      if loss_percent < 100 do
        12.0
      else
        nil
      end

    %TargetRoundResult{
      target_identifier: target_identifier,
      probed_address: "192.0.2.1",
      pings_sent: 20,
      pings_lost: round(20 * loss_percent / 100),
      packet_loss_percent: loss_percent,
      median_round_trip_time_milliseconds: median_round_trip_time_milliseconds,
      round_trip_times_seconds: [],
      error_message: ""
    }
  end

  test "edge-triggered: raised once, quiet while it lasts, cleared once" do
    alerts = start_alerts(true)

    complete_round(alerts, [{"A", 0.0}, {"B", 50.0}])
    assert_receive {:evaluated, [%{alert_name: "anyloss", values: first_values, complete_since_start: true}]}
    assert first_values == [0.0]
    refute_receive {:delivered, _, _, _}, 50

    complete_round(alerts, [{"A", 20.0}])
    assert_receive {:delivered, notification, recipients, %MailSettings{sender: "retrospectrum@test"}}
    assert notification.transition == :raised and notification.loss_percent_history == [0.0, 20.0]
    assert recipients == [@desktop_recipient, @oncall_recipient]

    assert_receive {:event, "alert_raised", "anyloss triggered on A. 20% packet loss to a.example.",
                    %{recipient_count: 2, recipients: ["notification", "oncall@example.org"]}}

    assert active_alert_names(alerts) == %{"A" => ["anyloss"]}
    assert %{"A" => [%{alert_name: "anyloss", raised_at_unix_seconds: raised_at}]} = Alerts.active_alerts(alerts)
    assert_in_delta raised_at, System.os_time(:second), 5

    complete_round(alerts, [{"A", 40.0}])
    refute_receive {:delivered, _, _, _}, 50

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :cleared, active_since_unix_seconds: ^raised_at}, _, _}
    assert active_alert_names(alerts) == %{}
  end

  test "not edge-triggered: every matching round notifies" do
    alerts = start_alerts(false)
    for _ <- 1..3, do: complete_round(alerts, [{"A", 10.0}])
    for _ <- 1..3, do: assert_receive({:delivered, %{transition: :matched}, _, _})
  end

  test "the history keeps the configured number of rounds and then is no longer complete since start" do
    alerts = start_alerts(false)
    for loss <- [0.0, 0.0, 0.0, 0.0], do: complete_round(alerts, [{"A", loss}])
    assert_receive {:evaluated, [%{values: values_after_round_1, complete_since_start: true}]}
    assert values_after_round_1 == [0.0]
    assert_receive {:evaluated, [%{values: values_after_round_2}]}
    assert values_after_round_2 == [0.0, 0.0]
    assert_receive {:evaluated, [%{values: values_after_round_3, complete_since_start: true}]}
    assert values_after_round_3 == [0.0, 0.0, 0.0]
    assert_receive {:evaluated, [%{values: values_after_round_4, complete_since_start: false}]}
    assert values_after_round_4 == [0.0, 0.0, 0.0]
  end

  test "rounds right after waking are not used, and waking starts the history over" do
    alerts = start_alerts(true)
    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:evaluated, _}

    Alerts.computer_woke(alerts)
    complete_round(alerts, [{"A", 100.0}], true)
    assert_receive {:event, "round_not_used_for_alerts", _, %{probe_name: "ICMP"}}
    refute_receive {:evaluated, _}, 50

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:evaluated, [%{values: values_after_waking, complete_since_start: false}]}
    assert values_after_waking == [0.0]
  end

  test "a reload keeps the history and the active alerts of targets that remain" do
    alerts = start_alerts(true)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}

    :ok = Alerts.configure(configuration(true), alerts)
    complete_round(alerts, [{"A", 60.0}])
    assert_receive {:evaluated, [%{values: [50.0, 60.0]}]}
    refute_receive {:delivered, _, _, _}, 50
  end

  test "a reload that removes an active alert clears it and notifies its recipients" do
    alerts = start_alerts(true)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}

    without_alert = %LoadedConfiguration{
      configuration(true)
      | targets: [target("A", "a.example", [], []), target("B", "b.example", [], [])]
    }

    :ok = Alerts.configure(without_alert, alerts)

    assert_receive {:event, "alert_cleared", description,
                    %{
                      reason: "removed_from_configuration",
                      target_identifier: "A",
                      alert_name: "anyloss",
                      recipients: ["notification", "oncall@example.org"]
                    }}

    assert description =~ "anyloss cleared on A. The configuration no longer uses this alert for a.example."

    # The recipients of the previous configuration receive the notification,
    # so that alert programs that track raised alerts receive 0.
    assert_receive {:delivered, %{transition: :cleared, removed_from_configuration: true}, recipients, _}
    assert recipients == [@desktop_recipient, @oncall_recipient]
    assert Alerts.active_alerts(alerts) == %{}
  end

  test "a failed round starts the histories of its targets over" do
    alerts = start_alerts(true)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:evaluated, [%{values: [50.0]}]}

    Alerts.round_failed(["A", "Unknown"], alerts)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:evaluated, [%{values: [50.0], earlier_rounds_unknown: true}]}
  end

  test "notifications carry the address that the latest round measured" do
    alerts = start_alerts(true)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{probed_address: "192.0.2.1"}, _, _}
  end

  describe "test deliveries" do
    defp start_tested_alerts(configuration, deliver_test) do
      test = self()

      alerts =
        start_supervised!(
          {Alerts,
           name: nil,
           evaluate: fn _evaluations -> {:ok, []} end,
           deliver: fn _, _, _ -> send(test, :unexpected_delivery) end,
           deliver_test: deliver_test,
           record_event: fn kind, description, details -> send(test, {:event, kind, description, details}) end}
        )

      :ok = Alerts.configure(configuration, alerts)
      alerts
    end

    test "each recipient receives one test notification, and failures carry their message" do
      test = self()

      alerts =
        start_tested_alerts(configuration(true), fn notification, recipient, mail_settings ->
          send(test, {:tested, notification, recipient, mail_settings})

          case recipient.recipient_kind do
            :desktop_notification -> :ok
            :email -> {:error, "/usr/sbin/sendmail exited with status 1"}
          end
        end)

      assert {:ok, [desktop, email]} = Alerts.test(nil, alerts)

      assert %{
               alert_name: "anyloss",
               target_identifier: "A",
               recipient: "notification",
               recipient_kind: "desktop_notification",
               succeeded: true,
               error_message: nil
             } = desktop

      assert %{recipient: "oncall@example.org", recipient_kind: "email", succeeded: false} = email
      assert email.error_message == "/usr/sbin/sendmail exited with status 1"
      assert is_integer(email.duration_milliseconds)

      assert_receive {:tested, %{test: true, target_identifier: "A"}, @desktop_recipient, @mail_settings}
      assert_receive {:tested, _, @oncall_recipient, _}

      assert_receive {:event, "alert_tested", delivered, %{recipient: "notification", succeeded: true}}
      assert delivered == "Sent anyloss test for A to the desktop."

      assert_receive {:event, "alert_tested", failed, %{recipient: "oncall@example.org", succeeded: false}}

      assert failed ==
               "Couldn't send anyloss test for A to oncall@example.org: " <>
                 "/usr/sbin/sendmail exited with status 1."

      assert {:ok, [_desktop, _email]} = Alerts.test("anyloss", alerts)
      refute_received :unexpected_delivery
    end

    test "a recipient in both lists receives one notification" do
      both = %LoadedConfiguration{
        configuration(true)
        | targets: [
            target("A", "a.example", ["anyloss"], [@desktop_recipient]),
            target("B", "b.example", ["anyloss"], [@oncall_recipient])
          ]
      }

      alerts = start_tested_alerts(both, fn _notification, _recipient, _mail_settings -> :ok end)
      assert {:ok, deliveries} = Alerts.test(nil, alerts)

      assert Enum.map(deliveries, fn delivery -> {delivery.recipient, delivery.target_identifier} end) ==
               [{"notification", "A"}, {"oncall@example.org", "B"}]
    end

    test "unknown and unused alerts are explained" do
      alerts = start_tested_alerts(configuration(true), fn _notification, _recipient, _mail_settings -> :ok end)

      assert Alerts.test("anylos", alerts) ==
               {:error, :unknown_alert, ~s[unknown alert "anylos" (did you mean "anyloss"?)]}

      unused = %LoadedConfiguration{
        configuration(true)
        | targets: [target("A", "a.example", [], []), target("B", "b.example", [], [])]
      }

      :ok = Alerts.configure(unused, alerts)
      assert {:error, :unused_alert, message} = Alerts.test("anyloss", alerts)
      assert message =~ ~s[the alert "anyloss" is not used by any target]
      assert Alerts.test(nil, alerts) == {:ok, []}
    end
  end

  @tag :tmp_dir
  test "a restart keeps the time at which an alert was raised", %{tmp_dir: dir} do
    alerts = start_alerts(true, state_directory: dir)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}
    before_restart = Alerts.active_alerts(alerts)
    assert %{"A" => [%{raised_at_unix_seconds: raised_at}]} = before_restart
    assert is_integer(raised_at)

    stop_supervised!(Alerts)
    alerts = start_alerts(true, state_directory: dir)
    assert Alerts.active_alerts(alerts) == before_restart
  end

  @tag :tmp_dir
  test "a state file of an earlier version restores its alerts with an unknown time", %{tmp_dir: dir} do
    alerts = start_alerts(true, state_directory: dir)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}
    stop_supervised!(Alerts)

    path = Path.join(dir, "alerts.json")
    {:ok, document} = Json.decode(File.read!(path))

    earlier_active_alerts =
      Enum.map(document["active_alerts"], fn active_alert -> Map.delete(active_alert, "raised_at_unix_seconds") end)

    File.write!(path, Json.encode!(%{document | "active_alerts" => earlier_active_alerts}))

    alerts = start_alerts(true, state_directory: dir)
    assert Alerts.active_alerts(alerts) == %{"A" => [%{alert_name: "anyloss", raised_at_unix_seconds: nil}]}

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :cleared, active_since_unix_seconds: nil}, _, _}
  end

  @tag :tmp_dir
  test "after a restart, a problem that lasts is not raised again and is cleared once it ends", %{tmp_dir: dir} do
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)
    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}
    assert File.exists?(Path.join(dir, "alerts.json"))

    # The test restarts the alerts process, as a crash of the worker would.
    stop_supervised!(Alerts)
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)
    assert active_alert_names(alerts) == %{"A" => ["anyloss"]}

    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:evaluated, [%{values: [50.0, 50.0, 50.0], earlier_rounds_unknown: false}]}
    refute_receive {:delivered, _, _, _}, 50

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :cleared}, _, _}
    assert active_alert_names(alerts) == %{}
  end

  @tag :tmp_dir
  test "an alert that ended while the daemon was stopped is cleared after the restart", %{tmp_dir: dir} do
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)
    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}

    stop_supervised!(Alerts)
    age_saved_rounds(dir, 2 * 3600)
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)

    # The saved history is two hours old. It starts over as after a sleep.
    # Rounds without loss cannot be part of a match, whatever came before
    # them. Therefore, the alert is cleared immediately.
    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:evaluated, [%{values: values, earlier_rounds_unknown: true}]}
    assert values == [0.0]
    assert_receive {:delivered, %{transition: :cleared}, _, _}
  end

  @tag :tmp_dir
  test "after a long stop, a lasting problem is neither cleared nor raised again while the history is short",
       %{tmp_dir: dir} do
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)
    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}

    stop_supervised!(Alerts)
    age_saved_rounds(dir, 2 * 3600)
    alerts = start_alerts(true, lossy_rounds: 2, state_directory: dir)

    # One lossy round is too few for the pattern. The evaluation is
    # undecided, because the round before it is unknown.
    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 50.0}])
    refute_receive {:delivered, _, _, _}, 50
    assert active_alert_names(alerts) == %{"A" => ["anyloss"]}

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :cleared}, _, _}
    refute_receive {:delivered, _, _, _}, 50
  end

  test "after a sleep, an active alert is not cleared only because its history is short" do
    alerts = start_alerts(true, lossy_rounds: 2)
    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}

    Alerts.computer_woke(alerts)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:evaluated, [%{values: [50.0], earlier_rounds_unknown: true}]}
    complete_round(alerts, [{"A", 50.0}])
    refute_receive {:delivered, _, _, _}, 50

    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :cleared}, _, _}
  end

  @tag :tmp_dir
  test "a damaged state file is reported and the alerts start without it", %{tmp_dir: dir} do
    File.write!(Path.join(dir, "alerts.json"), "{not json")
    alerts = start_alerts(true, state_directory: dir)
    assert_receive {:event, "alert_state_not_restored", description, _}
    assert description =~ "alerts.json is not a saved alert state"
    assert active_alert_names(alerts) == %{}

    # The process replaces the damaged file at the next save.
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}
    assert {:ok, %{"format_version" => 1}} = Json.decode(File.read!(Path.join(dir, "alerts.json")))
  end

  @tag :tmp_dir
  test "a state that cannot be saved is reported once, and alerts keep working", %{tmp_dir: dir} do
    # All writes fail with a file in place of the state directory.
    not_a_directory = Path.join(dir, "state")
    File.write!(not_a_directory, "")
    alerts = start_alerts(true, state_directory: not_a_directory)
    assert_receive {:event, "alert_state_not_saved", description, _}
    assert description =~ "They are lost if the daemon restarts before they can be saved again."

    complete_round(alerts, [{"A", 50.0}])
    complete_round(alerts, [{"A", 0.0}])
    assert_receive {:delivered, %{transition: :raised}, _, _}
    assert_receive {:delivered, %{transition: :cleared}, _, _}
    refute_received {:event, "alert_state_not_saved", _, _}
  end

  # Moves all saved rounds `seconds` into the past, as if the daemon had
  # been stopped for that long.
  defp age_saved_rounds(state_directory, seconds) do
    path = Path.join(state_directory, "alerts.json")
    {:ok, document} = Json.decode(File.read!(path))

    histories =
      Enum.map(document["histories"], fn history ->
        Map.update!(history, "last_round_unix_seconds", fn unix_seconds -> unix_seconds - seconds end)
      end)

    File.write!(path, Json.encode!(%{document | "histories" => histories}))
  end

  test "a failed evaluation is recorded instead of crashing" do
    test = self()

    alerts =
      start_supervised!(
        {Alerts,
         name: nil,
         evaluate: fn _ -> {:error, "worker restarting"} end,
         deliver: fn _, _, _ -> send(test, :unexpected_delivery) end,
         record_event: fn kind, description, _ -> send(test, {:event, kind, description}) end}
      )

    :ok = Alerts.configure(configuration(true), alerts)
    complete_round(alerts, [{"A", 50.0}])
    assert_receive {:event, "alerts_not_evaluated", description}
    assert description =~ "worker restarting"
    refute_received :unexpected_delivery
  end
end

defmodule Retrospectrumd.ProbeRunnerTest do
  use ExUnit.Case, async: false
  alias Retrospectrumd.{CompletedRound, ProbeRunner}
  alias Retrospectrumd.Protocol.{Probe, RecordResult, RoundResult, StoredTarget}

  setup do
    start_supervised!({Task.Supervisor, name: :runner_tasks})
    :ok
  end

  defp probe(step, measured_before) do
    %Probe{
      probe_name: "Fast",
      probe_type: "TCPPing",
      step_seconds: step,
      pings_per_round: 1,
      offset: "0%",
      target_identifiers: ["A"],
      measured_before: measured_before
    }
  end

  defp start_runner(step, execute_round, measured_before \\ true) do
    test = self()

    start_supervised!(
      {ProbeRunner,
       probe: probe(step, measured_before),
       execute_round: execute_round,
       on_round: fn outcome, in_grace -> send(test, {:round, outcome, in_grace}) end,
       on_failed_round: fn probe -> send(test, {:failed_round, probe.probe_name}) end,
       record_event: fn kind, description, _details -> send(test, {:event, kind, description}) end,
       task_supervisor: :runner_tasks}
    )
  end

  # Returns a completed round of `probe` without measured targets. Its
  # stored result contains `stored_targets`.
  defp completed_round(probe, stored_targets) do
    round = %RoundResult{
      probe_name: probe.probe_name,
      probe_type: probe.probe_type,
      round_started_at_unix_seconds: 0,
      round_finished_at_unix_seconds: 1,
      notes: [],
      targets: []
    }

    %CompletedRound{
      probe_name: probe.probe_name,
      round: round,
      recorded: %RecordResult{timestamp_unix_seconds: 1, targets: stored_targets},
      timestamp_unix_seconds: 1
    }
  end

  test "rounds start on step boundaries and their outcomes are passed on" do
    test = self()

    runner =
      start_runner(1, fn probe ->
        send(test, {:started, System.os_time(:millisecond)})
        {:ok, completed_round(probe, [])}
      end)

    # The first round starts immediately, at any point in the second in
    # which the runner started. The rounds after it start on whole seconds,
    # one step apart.
    assert_receive {:started, _first}, 2_500
    assert_receive {:round, %CompletedRound{probe_name: "Fast"}, false}, 1_000
    assert_receive {:started, second}, 2_500
    assert_receive {:started, third}, 2_500
    assert_in_delta third - second, 1_000, 300
    assert rem(second, 1_000) < 300
    assert rem(third, 1_000) < 300

    description = ProbeRunner.describe(runner)
    assert description.step_seconds == 1 and description.offset_seconds == 0 and description.rounds_completed >= 1
  end

  test "a probe that was never measured starts its first round immediately and then follows its offset" do
    test = self()
    started_at = System.os_time(:second)

    runner =
      start_runner(
        300,
        fn probe ->
          send(test, :started)
          {:ok, completed_round(probe, [])}
        end,
        false
      )

    assert_receive :started, 1_500
    assert_receive {:round, %CompletedRound{probe_name: "Fast"}, false}, 1_000

    # The next round starts on the next boundary of the 300-second step,
    # because the offset is 0%.
    description = ProbeRunner.describe(runner)
    assert rem(description.next_round_unix_seconds, 300) == 0
    assert description.next_round_unix_seconds > started_at
    assert description.rounds_completed == 1
  end

  test "a probe that was measured before waits for its offset in the step" do
    # Inspect the first plan before the runner can process its timer. A
    # round is due immediately if the clock is already on the boundary.
    for {offset, seconds} <- [{"0%", 0}, {"50%", 150}] do
      probe = %{probe(300, true) | offset: offset}
      earliest = Retrospectrumd.Clock.now_unix_seconds()
      {:ok, state} = ProbeRunner.init(probe: probe)
      Process.cancel_timer(state.timer_reference)
      latest = Retrospectrumd.Clock.now_unix_seconds()

      assert rem(state.planned_unix_seconds, 300) == seconds
      assert state.planned_unix_seconds >= earliest
      assert state.planned_unix_seconds < latest + 300
    end
  end

  test "a failed round is recorded and the next round still comes" do
    test = self()

    start_runner(1, fn _probe ->
      send(test, :attempt)
      {:error, "no route to host"}
    end)

    assert_receive :attempt, 2_500
    assert_receive {:event, "round_failed", description}, 2_500
    assert description =~ "no route to host"
    assert description =~ "The alert histories of its targets start over"
    assert_receive {:failed_round, "Fast"}
    assert_receive :attempt, 2_500
  end

  test "after waking, rounds run in the grace period are marked" do
    runner =
      start_runner(1, fn probe ->
        {:ok, completed_round(probe, [])}
      end)

    ProbeRunner.replan(runner, System.os_time(:second) + 60)
    assert_receive {:round, _, true}, 2_500
  end

  # The computer can wake while a round runs. The round then measured
  # partly before the sleep and partly in the unstable network after it.
  test "a wake during a running round keeps that round from the alerts" do
    test = self()
    started_rounds = start_supervised!({Agent, fn -> 0 end})

    runner =
      start_runner(1, fn probe ->
        if Agent.get_and_update(started_rounds, fn count -> {count, count + 1} end) == 0 do
          send(test, {:running, self()})

          receive do
            :finish -> :ok
          end
        end

        {:ok, completed_round(probe, [])}
      end)

    assert_receive {:running, round_task}, 2_500
    # The grace period has already ended. Only the running round is affected.
    ProbeRunner.replan(runner, System.os_time(:second) - 1)
    send(round_task, :finish)
    assert_receive {:round, _, true}, 1_000
    assert_receive {:round, _, false}, 2_500
  end

  test "new data files are reported as events" do
    start_runner(1, fn probe ->
      stored_target = %StoredTarget{
        target_identifier: "A",
        data_file_path: "/d/A.sprrd",
        created_new_file: true,
        stored: true,
        pings_lost: 0,
        packet_loss_percent: 0,
        median_round_trip_time_milliseconds: 12.0,
        error_message: ""
      }

      {:ok, completed_round(probe, [stored_target])}
    end)

    assert_receive {:event, "data_file_created", "The data file /d/A.sprrd was created for A."}, 2_500
  end
end
