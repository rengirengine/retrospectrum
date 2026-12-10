defmodule Retrospectrumd.IntegrationTest do
  # These tests run the whole daemon with the real Go worker. The daemon
  # measures TCP connections to a local service, which is always available,
  # and to a closed port, which is never available.
  use ExUnit.Case, async: false
  alias Retrospectrumd.Json

  @moduletag :integration
  @moduletag :tmp_dir
  @moduletag timeout: 120_000

  setup %{tmp_dir: dir} do
    {:ok, listener} = :gen_tcp.listen(0, [:binary, active: false, reuseaddr: true])
    {:ok, open_port} = :inet.port(listener)
    spawn_link(fn -> accept_forever(listener) end)

    {:ok, closing} = :gen_tcp.listen(0, [])
    {:ok, closed_port} = :inet.port(closing)
    :gen_tcp.close(closing)

    # The daemon serves GET /metrics on a port that was free a moment ago.
    {:ok, metrics_listener} = :gen_tcp.listen(0, ip: {127, 0, 0, 1})
    {:ok, metrics_port} = :inet.port(metrics_listener)
    :gen_tcp.close(metrics_listener)

    # The alert program is outside tmp_dir, because `to` is a
    # comma-separated list of recipients. ExUnit names tmp_dir after the
    # test, whose name contains commas. Therefore, the path of a program in
    # tmp_dir would be split into several recipients.
    hook = Path.join(System.tmp_dir!(), "retrospectrumd-alert-hook-#{System.unique_integer([:positive])}")
    on_exit(fn -> File.rm(hook) end)
    alerts_file = Path.join(dir, "alerts.txt")
    # The hook writes the line of an alert in one write, because the hooks
    # of two rounds can run at the same time on a busy computer. The line
    # of a test notification ends with "test|".
    File.write!(
      hook,
      "#!/bin/sh\nline=$(printf '%s|' \"$@\")${RETROSPECTRUM_ALERT_TEST:+test|}\necho \"$line\" >> \"#{alerts_file}\"\n"
    )

    File.chmod!(hook, 0o755)

    configuration_path = Path.join(dir, "config")
    File.write!(configuration_path, configuration(dir, hook, open_port, closed_port))

    settings = %Retrospectrumd.Settings{
      configuration_path: configuration_path,
      default_data_directory: Path.join(dir, "default-data"),
      daemon_socket_path: "/tmp/retro-it-#{System.unique_integer([:positive])}.sock",
      event_log_path: Path.join(dir, "events.jsonl"),
      state_directory: dir,
      worker_program: System.fetch_env!("RETROSPECTRUM_TEST_WORKER_PROGRAM"),
      metrics_address: "127.0.0.1:#{metrics_port}"
    }

    %{
      settings: settings,
      alerts_file: alerts_file,
      dir: dir,
      open_port: open_port,
      closed_port: closed_port,
      metrics_port: metrics_port,
      hook: hook
    }
  end

  defp configuration(dir, hook, open_port, closed_port) do
    """
    *** General ***
    datadir = #{dir}/data

    *** Database ***
    step = 2
    pings = 2

    *** Probes ***
    + TCPPing
    hostinterval = 0.1
    timeout = 1

    *** Alerts ***
    to = |#{hook}
    + down
    type = loss
    pattern = >50%
    comment = everything lost

    *** Targets ***
    probe = TCPPing
    alerts = down
    + Local
    ++ Up
    host = 127.0.0.1
    port = #{open_port}
    ++ Down
    host = 127.0.0.1
    port = #{closed_port}
    """
  end

  test "measures, stores, alerts, answers, reloads and stops", context do
    %{settings: settings, alerts_file: alerts_file, dir: dir} = context
    start_supervised!({Retrospectrumd.Supervisor, settings})

    # The alert program runs, because all pings to the closed port are lost.
    line =
      eventually(fn ->
        File.exists?(alerts_file) && alerts_file |> File.read!() |> String.split("\n", trim: true) |> List.first()
      end)

    assert line == "down|Local.Down|loss: 100%|rtt: U|127.0.0.1|"

    {200, status} = request(settings.daemon_socket_path, "GET", "/v1/status")
    assert status["measured_target_count"] == 2
    assert status["configuration_path"] == settings.configuration_path
    [up, down] = status["targets"]
    # The JSON encoder of Go writes 0.0 and 100.0 as 0 and 100. The pattern
    # 0.0 does not match 0 in Elixir. Therefore, the test compares the
    # numbers with `==`.
    assert up["target_identifier"] == "Local.Up" and up["packet_loss_percent"] == 0 and up["active_alert_names"] == []
    assert is_number(up["median_round_trip_time_milliseconds"]) and is_integer(up["last_round_unix_seconds"])
    assert down["target_identifier"] == "Local.Down" and down["packet_loss_percent"] == 100
    assert down["median_round_trip_time_milliseconds"] == nil and down["active_alert_names"] == ["down"]
    assert [%{"probe_name" => "TCPPing", "step_seconds" => 2, "offset_seconds" => 1}] = status["probes"]
    assert is_binary(status["daemon_version"]) and is_binary(status["worker_version"])

    assert [%{"alert_name" => "down", "raised_at_unix_seconds" => raised_at, "raised_at_iso8601" => raised_at_iso8601}] =
             down["active_alerts"]

    assert is_integer(raised_at) and is_binary(raised_at_iso8601)

    {200, metrics} = request_text(settings.daemon_socket_path, "GET", "/metrics")
    assert metrics =~ ~s(retrospectrum_packet_loss_ratio{target="Local.Up"} 0.0\n)
    assert metrics =~ ~s(retrospectrum_packet_loss_ratio{target="Local.Down"} 1.0\n)
    assert metrics =~ ~s(retrospectrum_median_round_trip_time_seconds{target="Local.Up"} )
    refute metrics =~ ~s(retrospectrum_median_round_trip_time_seconds{target="Local.Down"})
    assert metrics =~ ~s(retrospectrum_alert_active{target="Local.Down",alert="down"} 1\n)
    refute metrics =~ ~s(retrospectrum_alert_active{target="Local.Up")

    # A test delivery runs the alert program with RETROSPECTRUM_ALERT_TEST=1
    # for the first target that uses the alert.
    {200, tested} = request(settings.daemon_socket_path, "POST", "/v1/alerts/test", ~s({"alert_name": "down"}))
    hook_recipient = "|" <> context.hook

    assert [
             %{
               "alert_name" => "down",
               "target_identifier" => "Local.Up",
               "recipient" => ^hook_recipient,
               "recipient_kind" => "program",
               "succeeded" => true,
               "error_message" => nil
             }
           ] = tested["deliveries"]

    assert alerts_file |> File.read!() |> String.split("\n") |> Enum.any?(&String.starts_with?(&1, "down|Local.Up|"))
    assert File.read!(alerts_file) =~ "|127.0.0.1|test|\n"

    {404, unknown} = request(settings.daemon_socket_path, "POST", "/v1/alerts/test", ~s({"alert_name": "dwn"}))
    assert unknown["error_message"] == ~s[unknown alert "dwn" (did you mean "down"?)]

    # The daemon serves the same metrics on the metrics address, and nothing
    # else.
    assert status["metrics_address"] == settings.metrics_address
    {200, metrics_over_tcp} = send_request({127, 0, 0, 1}, context.metrics_port, "GET", "/metrics")
    assert metrics_over_tcp =~ ~s(retrospectrum_packet_loss_ratio{target="Local.Down"} 1.0\n)
    {404, _refusal} = send_request({127, 0, 0, 1}, context.metrics_port, "POST", "/v1/stop")

    assert File.exists?(Path.join([dir, "data", "Local", "Up.sprrd"]))
    assert File.exists?(Path.join([dir, "data", "Local", "Down.sprrd"]))

    kinds = events(settings.event_log_path) |> Enum.map(& &1["event_kind"])
    assert "daemon_started" in kinds and "data_file_created" in kinds and "alert_matched" in kinds

    # Measuring continues with the previous configuration when a reload
    # fails because the configuration is invalid.
    File.write!(settings.configuration_path, "*** Targets ***\nprobe = Nope\n+ A\nhost = a\n")
    {422, refusal} = request(settings.daemon_socket_path, "POST", "/v1/reload")
    assert refusal["error_message"] =~ "Nope"
    assert refusal["error_message"] =~ "previous configuration"
    rounds_before = status["probes"] |> hd() |> Map.fetch!("rounds_completed")

    eventually(fn ->
      {200, later} = request(settings.daemon_socket_path, "GET", "/v1/status")
      hd(later["probes"])["rounds_completed"] > rounds_before
    end)

    # The daemon accepts a valid configuration.
    File.write!(
      settings.configuration_path,
      configuration(dir, context.hook, context.open_port, context.closed_port) <>
        "++ Again\nhost = 127.0.0.1\nport = #{context.open_port}\n"
    )

    {200, reloaded} = request(settings.daemon_socket_path, "POST", "/v1/reload")
    assert reloaded["measured_target_count"] == 3
    assert reloaded["added_target_identifiers"] == ["Local.Again"]
    assert reloaded["removed_target_identifiers"] == []

    stop_supervised!(Retrospectrumd.Supervisor)
    refute File.exists?(settings.daemon_socket_path)
    assert "daemon_stopped" in (events(settings.event_log_path) |> Enum.map(& &1["event_kind"]))
  end

  test "when the worker crashes, an active edge-triggered alert is neither forgotten nor raised again", context do
    %{settings: settings, alerts_file: alerts_file, dir: dir} = context

    edge_triggered_configuration =
      context.dir
      |> configuration(context.hook, context.open_port, context.closed_port)
      |> String.replace("pattern = >50%\n", "pattern = >50%\nedgetrigger = yes\n")

    File.write!(settings.configuration_path, edge_triggered_configuration)
    start_supervised!({Retrospectrumd.Supervisor, settings})

    eventually(fn -> File.exists?(alerts_file) end)
    assert File.read!(alerts_file) == "down|Local.Down|loss: 100%|rtt: U|127.0.0.1|1|\n"
    assert File.exists?(Path.join(dir, "alerts.json"))
    {200, status_before_crash} = request(settings.daemon_socket_path, "GET", "/v1/status")
    # The daemon closes this connection before the client does. Therefore,
    # the metrics port stays in TIME_WAIT while the processes restart below.
    {200, _metrics} = send_request({127, 0, 0, 1}, context.metrics_port, "GET", "/metrics")

    # The test kills the Go worker as a crash would. The supervisor
    # restarts the worker and all processes after it, including the alerts.
    worker_port = :sys.get_state(Retrospectrumd.Worker).port
    {:os_pid, worker_os_pid} = Port.info(worker_port, :os_pid)
    System.cmd("kill", ["-KILL", Integer.to_string(worker_os_pid)])

    eventually(fn ->
      events(settings.event_log_path) |> Enum.count(fn event -> event["event_kind"] == "daemon_started" end) == 2
    end)

    rounds_after_restart =
      eventually(fn ->
        {200, status} = request(settings.daemon_socket_path, "GET", "/v1/status")
        rounds_completed = hd(status["probes"])["rounds_completed"]
        rounds_completed >= 3 && status
      end)

    [_up, down] = rounds_after_restart["targets"]
    assert down["active_alert_names"] == ["down"]
    # The status keeps the start time of the daemon. The event log records
    # the exit of the worker.
    assert rounds_after_restart["started_at_unix_seconds"] == status_before_crash["started_at_unix_seconds"]
    logged_events = events(settings.event_log_path)
    assert Enum.any?(logged_events, fn event -> event["event_kind"] == "worker_exited" end)

    assert Enum.any?(logged_events, fn event ->
             event["event_kind"] == "daemon_stopped" and event["reason"] == "worker_exited"
           end)

    {200, _metrics} = send_request({127, 0, 0, 1}, context.metrics_port, "GET", "/metrics")
    # The alert program ran once for the alert, before the crash.
    assert File.read!(alerts_file) == "down|Local.Down|loss: 100%|rtt: U|127.0.0.1|1|\n"
  end

  test "refuses to start when the worker program is missing", %{settings: settings} do
    settings = %{settings | worker_program: "/nonexistent/retro"}
    assert {:error, _} = start_supervised({Retrospectrumd.Supervisor, settings})
  end

  # ------------------------------------------------------------ helpers

  defp accept_forever(listener) do
    case :gen_tcp.accept(listener) do
      {:ok, socket} ->
        :gen_tcp.close(socket)
        accept_forever(listener)

      {:error, _} ->
        :ok
    end
  end

  defp request(socket_path, method, target, request_body \\ "") do
    {status, body} = send_request({:local, String.to_charlist(socket_path)}, 0, method, target, request_body)
    {:ok, decoded} = Json.decode(body)
    {status, decoded}
  end

  defp request_text(socket_path, method, target) do
    send_request({:local, String.to_charlist(socket_path)}, 0, method, target)
  end

  defp send_request(address, port, method, target, request_body \\ "") do
    {:ok, socket} = :gen_tcp.connect(address, port, [:binary, active: false], 5_000)

    :ok =
      :gen_tcp.send(
        socket,
        "#{method} #{target} HTTP/1.1\r\nHost: retrospectrumd\r\nContent-Length: #{byte_size(request_body)}\r\n\r\n" <>
          request_body
      )

    response = read_all(socket, "")
    [head, body] = String.split(response, "\r\n\r\n", parts: 2)
    ["HTTP/1.1", status | _] = String.split(head, " ")
    {String.to_integer(status), body}
  end

  defp read_all(socket, acc) do
    case :gen_tcp.recv(socket, 0, 30_000) do
      {:ok, data} -> read_all(socket, acc <> data)
      {:error, :closed} -> acc
    end
  end

  defp events(path) do
    path
    |> File.read!()
    |> String.split("\n", trim: true)
    |> Enum.map(fn line ->
      {:ok, event} = Json.decode(line)
      event
    end)
  end

  defp eventually(check, timeout_milliseconds \\ 20_000) do
    deadline = System.monotonic_time(:millisecond) + timeout_milliseconds
    wait_for(check, deadline)
  end

  defp wait_for(check, deadline) do
    case check.() do
      result when result not in [nil, false] ->
        result

      _ ->
        if System.monotonic_time(:millisecond) > deadline, do: flunk("gave up waiting")
        Process.sleep(100)
        wait_for(check, deadline)
    end
  end
end
