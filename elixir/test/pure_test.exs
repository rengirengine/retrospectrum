defmodule Retrospectrumd.JsonTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Json

  test "nil is JSON null in both directions" do
    assert Json.encode!(%{a: nil}) == ~s({"a":null})
    assert Json.decode(~s({"a":null,"b":[1,null,{"c":null}]})) == {:ok, %{"a" => nil, "b" => [1, nil, %{"c" => nil}]}}
  end

  test "atom keys and atom values become strings, booleans stay booleans" do
    assert {:ok, %{"kind" => "raised", "ok" => true, "no" => false}} =
             Json.decode(Json.encode!(%{"kind" => :raised, ok: true, no: false}))
  end

  test "numbers survive a round trip" do
    assert {:ok, %{"x" => 12.5, "n" => 300, "tiny" => 1.0e-6}} =
             Json.decode(Json.encode!(%{x: 12.5, n: 300, tiny: 1.0e-6}))
  end

  test "invalid JSON is an error value, not an exception" do
    assert {:error, "not valid JSON" <> _} = Json.decode("{")
    assert {:error, "not valid JSON" <> _} = Json.decode("")
  end

  test "structs are refused, so nothing is written implicitly" do
    assert_raise ArgumentError, ~r/convert it to a map/, fn -> Json.encode!(%{at: ~D[2024-01-01]}) end
  end
end

defmodule Retrospectrumd.ScheduleTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Schedule

  defp never(_step), do: flunk("random offset used for a percentage")

  test "offsets are a share of the step, or random within it" do
    assert Schedule.offset_seconds("50%", 300, &never/1) == 150
    assert Schedule.offset_seconds("0%", 300, &never/1) == 0
    assert Schedule.offset_seconds("100%", 300, &never/1) == 0
    assert Schedule.offset_seconds("33%", 60, &never/1) == 19
    assert Schedule.offset_seconds("random", 300, fn 300 -> 42 end) == 41

    assert_raise ArgumentError, ~r/neither "random" nor a percentage/, fn ->
      Schedule.offset_seconds("half", 300, &never/1)
    end

    assert_raise ArgumentError, fn -> Schedule.offset_seconds("150%", 300, &never/1) end
  end

  test "the next start is the first aligned moment at or after now" do
    assert Schedule.next_start(1000, 300, 150) == 1050
    assert Schedule.next_start(1050, 300, 150) == 1050
    assert Schedule.next_start(1051, 300, 150) == 1350
    assert Schedule.next_start(0, 300, 0) == 0
    assert Schedule.next_start(-1, 300, 0) == 0

    for now <- 0..1500, step <- [1, 7, 60, 300], offset <- Enum.uniq([0, div(step, 2), step - 1]) do
      start = Schedule.next_start(now, step, offset)
      assert start >= now and start < now + step and Integer.mod(start - offset, step) == 0
    end
  end

  test "a timer that fires late runs the round in the first half of its step and skips it after" do
    assert Schedule.decide(999, 1000, 300) == :wait
    assert Schedule.decide(1000, 1000, 300) == :run
    assert Schedule.decide(1150, 1000, 300) == :run
    assert Schedule.decide(1151, 1000, 300) == {:skip, 1, 1300}
    assert Schedule.decide(1700, 1000, 300) == {:skip, 3, 1900}
    assert Schedule.decide(1001, 1000, 1) == :run
    assert Schedule.decide(1002, 1000, 1) == {:skip, 2, 1002}
  end
end

defmodule Retrospectrumd.HistoryTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.History

  test "keeps the newest rounds, oldest first, and knows when it lost the start" do
    history = History.new(3) |> History.push(0, 10.0, 100) |> History.push(5.0, nil, 110) |> History.push(0, 12.0, 120)
    assert History.values(history, "loss") == [0, 5.0, 0]
    assert History.values(history, "rtt") == [10.0, nil, 12.0]
    assert history.complete_since_start and history.last_round_unix_seconds == 120

    history = History.push(history, 100.0, nil, 130)
    assert History.values(history, "loss") == [5.0, 0, 100.0]
    assert History.values(history, "rtt") == [nil, 12.0, nil]
    refute history.complete_since_start
  end

  test "after a gap it starts over, no longer complete since start" do
    history = History.new(5) |> History.push(0, 1.0, 100) |> History.restart_after_gap()
    assert History.size(history) == 0
    refute history.complete_since_start
  end

  test "a reload with another capacity keeps the newest rounds" do
    history = Enum.reduce(1..4, History.new(4), fn n, h -> History.push(h, n * 1.0, n * 10.0, n) end)
    bigger = History.with_capacity(history, 10)
    assert History.values(bigger, "loss") == [1.0, 2.0, 3.0, 4.0] and bigger.complete_since_start
    smaller = History.with_capacity(history, 2)
    assert History.values(smaller, "rtt") == [30.0, 40.0]
    refute smaller.complete_since_start
  end

  test "earlier rounds are unknown after a gap until the history is full again" do
    fresh = History.new(3)
    refute History.earlier_rounds_unknown?(fresh)
    refute History.earlier_rounds_unknown?(History.push(fresh, 0, 1.0, 1))

    after_gap = fresh |> History.push(0, 1.0, 1) |> History.restart_after_gap()
    assert History.earlier_rounds_unknown?(after_gap)
    assert History.earlier_rounds_unknown?(after_gap |> History.push(0, 1.0, 2) |> History.push(0, 1.0, 3))
    refute History.earlier_rounds_unknown?(Enum.reduce(4..6, after_gap, fn n, h -> History.push(h, 0, 1.0, n) end))

    # The rounds that a full history dropped are unknown again when its
    # capacity grows after a reload.
    full = Enum.reduce(1..4, fresh, fn n, h -> History.push(h, 0, 1.0, n) end)
    refute History.earlier_rounds_unknown?(full)
    assert History.earlier_rounds_unknown?(History.with_capacity(full, 5))
  end
end

defmodule Retrospectrumd.AlertStateTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.AlertState

  test "edge-triggered alerts notify when raised and when cleared, nothing in between" do
    assert AlertState.evaluate(false, :matches, true) == {true, [:raised]}
    assert AlertState.evaluate(true, :matches, true) == {true, []}
    assert AlertState.evaluate(true, :does_not_match, true) == {false, [:cleared]}
    assert AlertState.evaluate(false, :does_not_match, true) == {false, []}
  end

  test "other alerts notify on every matching round, as in SmokePing" do
    assert AlertState.evaluate(false, :matches, false) == {true, [:matched]}
    assert AlertState.evaluate(true, :matches, false) == {true, [:matched]}
    assert AlertState.evaluate(true, :does_not_match, false) == {false, []}
    assert AlertState.evaluate(false, :does_not_match, false) == {false, []}
  end

  test "an undecided evaluation after a gap leaves every alert as it is" do
    for was_active <- [true, false], edge_triggered <- [true, false] do
      assert AlertState.evaluate(was_active, :undecided, edge_triggered) == {was_active, []}
    end
  end

  test "the worker's two answers give the outcome" do
    assert AlertState.pattern_outcome(true, true) == :matches
    assert AlertState.pattern_outcome(false, true) == :undecided
    assert AlertState.pattern_outcome(false, false) == :does_not_match
  end
end

defmodule Retrospectrumd.SleepWatchTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.SleepWatch

  test "a gap between the wall clock and the monotonic clock is time asleep" do
    assert SleepWatch.compare({1_000_000, 50}, {1_005_000, 5_050}, 5_000, 15_000) == :awake
    assert SleepWatch.compare({1_000_000, 50}, {1_020_000, 5_050}, 5_000, 15_000) == :awake
    assert SleepWatch.compare({1_000_000, 50}, {4_605_000, 5_050}, 5_000, 15_000) == {:slept, 3_600_000}
    # Setting the wall clock back does not count as a sleep.
    assert SleepWatch.compare({1_000_000, 50}, {900_000, 5_050}, 5_000, 15_000) == :awake
  end

  test "a monotonic clock that counts during sleep is detected by the late reading" do
    # Both clocks advanced by the hour of the sleep, because this
    # monotonic clock did not stop. Comparing the clocks alone would not
    # detect the sleep.
    assert SleepWatch.compare({1_000_000, 50}, {4_605_000, 3_605_050}, 5_000, 15_000) == {:slept, 3_600_000}
    # Readings that are a few seconds late do not count as sleeps.
    assert SleepWatch.compare({1_000_000, 50}, {1_012_000, 12_050}, 5_000, 15_000) == :awake
  end

  # Probe runners compare the readings around their timers and rounds,
  # because the sleep watch notices a wake only within 5 s.
  test "a sleep between two readings is noticed whichever monotonic clock the system has" do
    # The monotonic clock stopped for the minute of the sleep.
    assert SleepWatch.slept_between?({0, 0}, {61_000, 1_000}, 1_000)
    # The reading came late, because the monotonic clock counted during the sleep.
    assert SleepWatch.slept_between?({0, 0}, {61_000, 61_000}, 1_000)
    refute SleepWatch.slept_between?({0, 0}, {1_050, 1_050}, 1_000)
    refute SleepWatch.slept_between?({0, 0}, {300_000, 300_000}, 300_000)
  end

  test "the monotonic clock of ERTS is reported by name" do
    clock = SleepWatch.monotonic_clock()
    assert is_binary(clock) and clock != "unknown"

    if :os.type() == {:unix, :darwin} do
      # This clock stops during sleep on macOS, whereas CLOCK_MONOTONIC
      # would continue to count.
      assert clock == "CLOCK_UPTIME_RAW"
    end
  end
end

defmodule Retrospectrumd.ClockTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Clock

  test "durations read like people write them" do
    assert Clock.describe_duration(45) == "45 s"
    assert Clock.describe_duration(60) == "1 min"
    assert Clock.describe_duration(200) == "3 min 20 s"
    assert Clock.describe_duration(3600) == "1 h"
    assert Clock.describe_duration(4320) == "1 h 12 min"
  end

  test "ISO 8601 in UTC, from integer or float seconds" do
    assert Clock.iso8601(1_700_000_100) == "2023-11-14T22:15:00Z"
    assert Clock.iso8601(1_700_000_100.9) == "2023-11-14T22:15:00Z"
  end

  # The time zone of the test computer is unknown. Therefore, the test
  # checks the form and reads the time back.
  test "local time for people, with the offset from UTC" do
    local_time = Clock.local_time(1_700_000_100)
    assert local_time =~ ~r/^\d{4}-\d\d-\d\d \d\d:\d\d:00 [+-]\d\d:\d\d$/
    [date, time, offset] = String.split(local_time, " ")
    {:ok, parsed, _offset_seconds} = DateTime.from_iso8601("#{date}T#{time}#{offset}")
    assert DateTime.to_unix(parsed) == 1_700_000_100
    assert Clock.local_time(1_700_000_100.9) == local_time
  end
end

defmodule Retrospectrumd.DescribePathTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Events

  test "paths in the home directory start with ~ in descriptions" do
    assert Events.describe_path("/Users/ana/.config/retrospectrum/config", "/Users/ana") ==
             "~/.config/retrospectrum/config"

    assert Events.describe_path("/Users/ana/x", "/Users/ana/") == "~/x"
    assert Events.describe_path("/Users/anabel/x", "/Users/ana") == "/Users/anabel/x"
    assert Events.describe_path("/var/db/x", "/Users/ana") == "/var/db/x"
    assert Events.describe_path("/x", "/") == "/x"
    assert Events.describe_path("/x", nil) == "/x"
  end
end

defmodule Retrospectrumd.SuggestTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Suggest

  # The Go package internal/suggest applies the same rule.
  test "suggests the closest name, as retro does" do
    names = ["packetloss", "latency", "down"]
    assert Suggest.did_you_mean("packetlos", names) == ~s[ (did you mean "packetloss"?)]
    assert Suggest.did_you_mean("PacketLoss", names) == ~s[ (did you mean "packetloss"?)]
    assert Suggest.did_you_mean("latnecy", names) == ~s[ (did you mean "latency"?)]
    assert Suggest.did_you_mean("dwn", names) == ~s[ (did you mean "down"?)]
    assert Suggest.did_you_mean("up", names) == ""
    assert Suggest.did_you_mean("x", ["y"]) == ""
    assert Suggest.did_you_mean("anything", []) == ""
  end

  test "the edit distance counts a swap of neighbors as one edit" do
    assert Suggest.edit_distance("ab", "ba") == 1
    assert Suggest.edit_distance("kitten", "sitting") == 3
    assert Suggest.edit_distance("", "abc") == 3
    assert Suggest.edit_distance("same", "same") == 0
  end
end

defmodule Retrospectrumd.HttpTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Http

  test "routes every endpoint and describes wrong methods and unknown paths" do
    every_action = Http.all_actions()
    assert every_action == [:status, :stop, :reload, :test_alerts, :metrics]
    assert Http.route("GET", "/v1/status", every_action) == {:ok, :status}
    assert Http.route("POST", "/v1/stop", every_action) == {:ok, :stop}
    assert Http.route("POST", "/v1/reload", every_action) == {:ok, :reload}
    assert Http.route("POST", "/v1/alerts/test", every_action) == {:ok, :test_alerts}
    assert Http.route("GET", "/metrics", every_action) == {:ok, :metrics}

    assert Http.route("GET", "/v1/stop", every_action) ==
             {:error, 405, "GET is not allowed for /v1/stop (use POST)", [{"Allow", "POST"}]}

    assert {:error, 404, message, []} = Http.route("GET", "/v2/status", every_action)

    assert message =~
             "the endpoints are GET /v1/status, POST /v1/stop, POST /v1/reload, POST /v1/alerts/test and GET /metrics"
  end

  test "an address that serves GET /metrics alone does not serve any other endpoint" do
    assert Http.route("GET", "/metrics", [:metrics]) == {:ok, :metrics}

    assert Http.route("POST", "/metrics", [:metrics]) ==
             {:error, 405, "POST is not allowed for /metrics (use GET)", [{"Allow", "GET"}]}

    assert {:error, 404, "unknown endpoint POST /v1/stop (the only endpoint is GET /metrics)", []} =
             Http.route("POST", "/v1/stop", [:metrics])
  end

  test "a response carries additional headers before the connection header" do
    text = IO.iodata_to_binary(Http.response(405, %{error_message: "x"}, [{"Allow", "GET"}]))
    assert text =~ "\r\nAllow: GET\r\nConnection: close\r\n\r\n"
    assert String.starts_with?(text, "HTTP/1.1 405 Method Not Allowed\r\n")
  end

  test "responses carry their JSON length and close the connection" do
    text = IO.iodata_to_binary(Http.response(200, %{ok: true}))

    assert text ==
             "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\nConnection: close\r\n\r\n{\"ok\":true}"
  end

  test "a text response has the content type of Prometheus" do
    text = IO.iodata_to_binary(Http.response(200, "up 1\n"))

    assert text ==
             "HTTP/1.1 200 OK\r\nContent-Type: text/plain; version=0.0.4; charset=utf-8\r\n" <>
               "Content-Length: 5\r\nConnection: close\r\n\r\nup 1\n"
  end
end

defmodule Retrospectrumd.MetricsTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Metrics

  test "the latest rounds are gauges in seconds and ratios, without samples for unknown numbers" do
    # The JSON encoder of Go writes 5.0 as 5. Therefore, numbers in the
    # status document can be integers.
    targets = [
      %{
        target_identifier: "Internet.Cloudflare",
        median_round_trip_time_milliseconds: 12.5,
        packet_loss_percent: 5,
        last_round_unix_seconds: 1_700_000_170,
        active_alert_names: []
      },
      %{
        target_identifier: "Local.Gateway",
        median_round_trip_time_milliseconds: nil,
        packet_loss_percent: 100,
        last_round_unix_seconds: 1_700_000_170,
        active_alert_names: ["down", ~s(quote"and\\backslash)]
      },
      %{
        target_identifier: "Web.Apple",
        median_round_trip_time_milliseconds: nil,
        packet_loss_percent: nil,
        last_round_unix_seconds: nil,
        active_alert_names: []
      }
    ]

    assert Metrics.render(targets) == """
           # HELP retrospectrum_median_round_trip_time_seconds Median round-trip time in the latest round of the target.
           # TYPE retrospectrum_median_round_trip_time_seconds gauge
           retrospectrum_median_round_trip_time_seconds{target="Internet.Cloudflare"} 0.0125
           # HELP retrospectrum_packet_loss_ratio Share of the pings that did not receive a reply in the latest round of the target.
           # TYPE retrospectrum_packet_loss_ratio gauge
           retrospectrum_packet_loss_ratio{target="Internet.Cloudflare"} 0.05
           retrospectrum_packet_loss_ratio{target="Local.Gateway"} 1.0
           # HELP retrospectrum_last_round_timestamp_seconds Unix time of the latest round of the target.
           # TYPE retrospectrum_last_round_timestamp_seconds gauge
           retrospectrum_last_round_timestamp_seconds{target="Internet.Cloudflare"} 1700000170
           retrospectrum_last_round_timestamp_seconds{target="Local.Gateway"} 1700000170
           # HELP retrospectrum_alert_active The value is 1 while the alert of the target is active.
           # TYPE retrospectrum_alert_active gauge
           retrospectrum_alert_active{target="Local.Gateway",alert="down"} 1
           retrospectrum_alert_active{target="Local.Gateway",alert="quote\\"and\\\\backslash"} 1
           """
  end
end

defmodule Retrospectrumd.SettingsTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.Settings

  @complete %{
    "RETROSPECTRUM_CONFIG" => "/c",
    "RETROSPECTRUM_DEFAULT_DATA_DIRECTORY" => "/d",
    "RETROSPECTRUM_DAEMON_SOCKET" => "/s",
    "RETROSPECTRUM_EVENT_LOG" => "/e",
    "RETROSPECTRUM_STATE_DIRECTORY" => "/state",
    "RETROSPECTRUM_WORKER_PROGRAM" => "/w"
  }

  test "every setting comes from its named variable" do
    assert {:ok, %Settings{configuration_path: "/c", worker_program: "/w", daemon_socket_path: "/s"} = settings} =
             Settings.from_environment(@complete)

    assert settings.state_directory == "/state"
    assert settings.daemon_log_path == nil and settings.notifier_program == nil and settings.metrics_address == nil
  end

  test "the daemon log, the notifier app and the metrics address are optional" do
    environment =
      Map.merge(@complete, %{
        "RETROSPECTRUM_DAEMON_LOG" => "/state/retrospectrumd.log",
        "RETROSPECTRUM_NOTIFIER_PROGRAM" => "",
        "RETROSPECTRUM_METRICS_ADDRESS" => "127.0.0.1:9375"
      })

    assert {:ok,
            %Settings{
              daemon_log_path: "/state/retrospectrumd.log",
              notifier_program: nil,
              metrics_address: "127.0.0.1:9375"
            }} = Settings.from_environment(environment)
  end

  test "missing variables are named, with how to start the daemon properly" do
    assert {:error, message} =
             Settings.from_environment(Map.drop(@complete, ["RETROSPECTRUM_CONFIG", "RETROSPECTRUM_EVENT_LOG"]))

    assert message =~ "the environment variables RETROSPECTRUM_CONFIG and RETROSPECTRUM_EVENT_LOG are not set"
    assert message =~ "retro start"

    assert {:error, "the environment variable RETROSPECTRUM_CONFIG is not set" <> _} =
             Settings.from_environment(Map.put(@complete, "RETROSPECTRUM_CONFIG", ""))
  end
end
