defmodule Retrospectrumd.ProtocolTest do
  use ExUnit.Case, async: true

  alias Retrospectrumd.Json
  alias Retrospectrumd.Protocol

  alias Retrospectrumd.Protocol.{
    Alert,
    AlertEvaluation,
    AlertEvaluations,
    LoadedConfiguration,
    MailSettings,
    Probe,
    Recipient,
    RecordResult,
    RoundResult,
    StoredTarget,
    Target,
    TargetRoundResult,
    WorkerDescription
  }

  # The results below are in the form that the Go worker writes
  # (go/internal/worker/results.go).

  @worker_description_json """
  {
    "worker_version": "1.4.0",
    "operating_system": "darwin",
    "architecture": "arm64"
  }
  """

  @loaded_configuration_json """
  {
    "configuration_path": "/etc/smokeping/config",
    "warnings": [],
    "probes": [
      {
        "probe_name": "FPing",
        "probe_type": "FPing",
        "step_seconds": 300,
        "pings_per_round": 20,
        "offset": "50%",
        "target_identifiers": ["Local.Router"],
        "measured_before": false
      }
    ],
    "targets": [
      {
        "target_identifier": "Local.Router",
        "host": "192.0.2.1",
        "probe_name": "FPing",
        "alert_names": ["someloss"],
        "additional_recipients": [
          {"recipient_kind": "email", "email_address": "oncall@example.org", "program_path": ""}
        ]
      }
    ],
    "alerts": [
      {
        "alert_name": "someloss",
        "alert_type": "loss",
        "pattern": ">0%,>0%",
        "pattern_explanation": "The pattern matches when the 2 most recent rounds have packet loss above 0%.",
        "history_rounds_needed": 2,
        "recipient_list": [{"recipient_kind": "program", "email_address": "", "program_path": "/bin/true"}],
        "edge_triggered": true,
        "comment": "loss twice in a row"
      }
    ],
    "mail": {
      "sender": "retrospectrum@example.org",
      "sendmail_program": "/usr/sbin/sendmail"
    }
  }
  """

  @round_result_json """
  {
    "probe_name": "FPing",
    "probe_type": "FPing",
    "round_started_at_unix_seconds": 1700000000.25,
    "round_finished_at_unix_seconds": 1700000003.5,
    "notes": [],
    "targets": [
      {
        "target_identifier": "Local.Router",
        "probed_address": "192.0.2.1",
        "pings_sent": 2,
        "pings_lost": 2,
        "packet_loss_percent": 100,
        "median_round_trip_time_milliseconds": null,
        "round_trip_times_seconds": [null, null],
        "error_message": ""
      }
    ]
  }
  """

  @record_result_json """
  {
    "timestamp_unix_seconds": 1700000003,
    "targets": [
      {
        "target_identifier": "Local.Router",
        "data_file_path": "/var/lib/smokeping/Local/Router.sprrd",
        "created_new_file": true,
        "stored": true,
        "pings_lost": 2,
        "packet_loss_percent": 100,
        "median_round_trip_time_milliseconds": null,
        "error_message": ""
      }
    ]
  }
  """

  test "a configuration.load result decodes into structs" do
    loaded = LoadedConfiguration.from_json(decode!(@loaded_configuration_json))

    assert %LoadedConfiguration{configuration_path: "/etc/smokeping/config", warnings: []} = loaded

    assert [
             %Probe{
               probe_name: "FPing",
               step_seconds: 300,
               offset: "50%",
               target_identifiers: ["Local.Router"],
               measured_before: false
             }
           ] =
             loaded.probes

    assert [%Target{target_identifier: "Local.Router", alert_names: ["someloss"]} = target] = loaded.targets
    assert [%Recipient{recipient_kind: :email, email_address: "oncall@example.org"}] = target.additional_recipients
    assert [%Alert{alert_name: "someloss", history_rounds_needed: 2, edge_triggered: true} = alert] = loaded.alerts
    assert [%Recipient{recipient_kind: :program, program_path: "/bin/true"}] = alert.recipient_list
    assert %MailSettings{sender: "retrospectrum@example.org", sendmail_program: "/usr/sbin/sendmail"} = loaded.mail
  end

  test "a probe.run_round result decodes, with nil where a value is unknown" do
    round = RoundResult.from_json(decode!(@round_result_json))

    assert %RoundResult{probe_name: "FPing", round_finished_at_unix_seconds: 1_700_000_003.5} = round
    assert [%TargetRoundResult{} = target] = round.targets
    assert target.packet_loss_percent == 100
    assert target.median_round_trip_time_milliseconds == nil
    assert target.round_trip_times_seconds == [nil, nil]
  end

  test "a result without a field raises an ArgumentError that names it" do
    json = Map.delete(decode!(@loaded_configuration_json), "probes")

    assert_raise ArgumentError, ~r/"probes"/, fn -> LoadedConfiguration.from_json(json) end
  end

  test "a field of the wrong shape raises an ArgumentError that names it" do
    json = decode!(@loaded_configuration_json)

    assert_raise ArgumentError, ~r/"probes" .* is not a list/, fn ->
      LoadedConfiguration.from_json(%{json | "probes" => "FPing"})
    end

    assert_raise ArgumentError, ~r/MailSettings is not a JSON object/, fn ->
      LoadedConfiguration.from_json(%{json | "mail" => "none"})
    end
  end

  test "a list the worker writes as null decodes as an empty list" do
    # The JSON encoder of Go writes slices that were never appended to as
    # null. In this test, these slices are the probes and targets of a
    # configuration without measured targets.
    json = %{decode!(@loaded_configuration_json) | "probes" => nil, "targets" => nil}

    assert %LoadedConfiguration{probes: [], targets: []} = LoadedConfiguration.from_json(json)
  end

  test "an unknown recipient kind raises an ArgumentError that names it" do
    json = %{"recipient_kind" => "pager", "email_address" => "", "program_path" => ""}

    assert_raise ArgumentError, ~r/"pager"/, fn -> Recipient.from_json(json) end
  end

  test "a worker.describe result decodes" do
    description = WorkerDescription.from_json(decode!(@worker_description_json))

    assert %WorkerDescription{worker_version: "1.4.0", operating_system: "darwin", architecture: "arm64"} = description
  end

  test "a storage.record_round result decodes" do
    recorded = RecordResult.from_json(decode!(@record_result_json))

    assert %RecordResult{timestamp_unix_seconds: 1_700_000_003} = recorded

    assert [%StoredTarget{target_identifier: "Local.Router", created_new_file: true} = stored] = recorded.targets
    assert stored.median_round_trip_time_milliseconds == nil
  end

  test "an alerts.evaluate result decodes, and null decodes as an empty list" do
    json =
      decode!(
        ~s({"evaluations": [{"alert_name": "someloss", "pattern_matches": true, "pattern_could_match_with_earlier_rounds": true}]})
      )

    assert %AlertEvaluations{
             evaluations: [
               %AlertEvaluation{
                 alert_name: "someloss",
                 pattern_matches: true,
                 pattern_could_match_with_earlier_rounds: true
               }
             ]
           } = AlertEvaluations.from_json(json)

    assert %AlertEvaluations{evaluations: []} = AlertEvaluations.from_json(%{"evaluations" => nil})
  end

  test "decode_result turns a malformed result into an error naming the operation and the field" do
    json = Map.delete(decode!(@round_result_json), "targets")

    assert {:error, %{kind: "malformed_result", message: message}} =
             Protocol.decode_result({:ok, json}, "probe.run_round", &RoundResult.from_json/1)

    assert message =~ "probe.run_round"
    assert message =~ ~s("targets")
  end

  test "decode_result passes the worker's errors through" do
    error = %{kind: "invalid_arguments", message: ~s(the loaded configuration does not contain a probe "Nope")}

    assert Protocol.decode_result({:error, error}, "probe.run_round", &RoundResult.from_json/1) == {:error, error}
  end

  defp decode!(text) do
    {:ok, json} = Json.decode(text)
    json
  end
end
