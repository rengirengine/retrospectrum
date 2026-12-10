defmodule Retrospectrumd.Status do
  @moduledoc """
  The status agent stores the latest rounds of the targets for
  `retro status`. The supervisor passes the start time of the daemon to
  the agent. Therefore, the start time stays the same when the agent
  restarts after an exit of the worker.
  """
  use Agent
  alias Retrospectrumd.{Clock, CompletedRound}
  alias Retrospectrumd.Protocol.{LoadedConfiguration, WorkerDescription}

  defmodule TargetStatus do
    @moduledoc false
    @enforce_keys [:host, :probe_name]
    defstruct [
      :host,
      :probe_name,
      last_round_unix_seconds: nil,
      median_round_trip_time_milliseconds: nil,
      packet_loss_percent: nil,
      probed_address: nil,
      error_message: nil
    ]

    @typedoc """
    The struct describes a configured target and its latest round. The
    fields of the round are nil before the first round.
    """
    @type t :: %__MODULE__{
            host: String.t(),
            probe_name: String.t(),
            last_round_unix_seconds: integer() | nil,
            median_round_trip_time_milliseconds: number() | nil,
            packet_loss_percent: number() | nil,
            probed_address: String.t() | nil,
            error_message: String.t() | nil
          }
  end

  defmodule State do
    @moduledoc false
    @enforce_keys [:started_at_unix_seconds, :configuration_path]
    defstruct [
      :started_at_unix_seconds,
      :configuration_path,
      metrics_address: nil,
      target_statuses: %{},
      target_identifiers_in_order: [],
      last_wake: nil
    ]

    @type t :: %__MODULE__{
            started_at_unix_seconds: integer(),
            configuration_path: String.t(),
            metrics_address: String.t() | nil,
            target_statuses: %{String.t() => TargetStatus.t()},
            target_identifiers_in_order: [String.t()],
            last_wake: %{woke_at_unix_seconds: integer(), slept_seconds: integer()} | nil
          }
  end

  @doc """
  Starts the status agent under the registered name `:name`. The name
  defaults to `Retrospectrumd.Status`. `:configuration_path` is the
  configuration path that GET /v1/status returns. `:metrics_address` is
  the TCP address of GET /metrics, or nil when the daemon serves
  GET /metrics only on its Unix socket. `:started_at_unix_seconds` is the
  start time of the daemon. It defaults to the current time.
  """
  @spec start_link(keyword()) :: Agent.on_start()
  def start_link(options) do
    initial_state = %State{
      started_at_unix_seconds: Keyword.get_lazy(options, :started_at_unix_seconds, &Clock.now_unix_seconds/0),
      configuration_path: Keyword.fetch!(options, :configuration_path),
      metrics_address: Keyword.get(options, :metrics_address)
    }

    Agent.start_link(fn -> initial_state end, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Sets the targets of a newly loaded configuration. The latest rounds of
  targets that were already configured do not change.
  """
  @spec configure(LoadedConfiguration.t(), Agent.agent()) :: :ok
  def configure(loaded_configuration, agent \\ __MODULE__) do
    Agent.update(agent, fn %State{} = state ->
      target_statuses =
        Map.new(loaded_configuration.targets, fn target ->
          target_status =
            case Map.fetch(state.target_statuses, target.target_identifier) do
              {:ok, %TargetStatus{} = known} -> %TargetStatus{known | host: target.host, probe_name: target.probe_name}
              :error -> %TargetStatus{host: target.host, probe_name: target.probe_name}
            end

          {target.target_identifier, target_status}
        end)

      target_identifiers_in_order = Enum.map(loaded_configuration.targets, fn target -> target.target_identifier end)
      %State{state | target_statuses: target_statuses, target_identifiers_in_order: target_identifiers_in_order}
    end)
  end

  @doc "Stores the results of a completed round for the targets that are still configured."
  @spec round_completed(CompletedRound.t(), Agent.agent()) :: :ok
  def round_completed(completed_round, agent \\ __MODULE__) do
    Agent.update(agent, fn %State{} = state ->
      target_statuses =
        Enum.reduce(completed_round.round.targets, state.target_statuses, fn target, target_statuses ->
          case Map.fetch(target_statuses, target.target_identifier) do
            {:ok, %TargetStatus{} = known} ->
              target_status = %TargetStatus{
                known
                | last_round_unix_seconds: completed_round.timestamp_unix_seconds,
                  median_round_trip_time_milliseconds: target.median_round_trip_time_milliseconds,
                  packet_loss_percent: target.packet_loss_percent,
                  probed_address: target.probed_address,
                  error_message: target.error_message
              }

              Map.put(target_statuses, target.target_identifier, target_status)

            :error ->
              target_statuses
          end
        end)

      %State{state | target_statuses: target_statuses}
    end)
  end

  @doc "Stores the time of the latest wake and the length of the preceding sleep."
  @spec computer_woke(integer(), integer(), Agent.agent()) :: :ok
  def computer_woke(at_unix_seconds, slept_seconds, agent \\ __MODULE__) do
    Agent.update(agent, fn %State{} = state ->
      %State{state | last_wake: %{woke_at_unix_seconds: at_unix_seconds, slept_seconds: slept_seconds}}
    end)
  end

  @doc """
  Returns the status document of GET /v1/status. `active_alerts` contains
  the active alerts by target identifier, as
  `Retrospectrumd.Alerts.active_alerts/1` returns them. `probes` contains
  the descriptions of the probe runners. `worker_description` describes
  the running worker.
  """
  @spec snapshot(
          %{String.t() => [%{alert_name: String.t(), raised_at_unix_seconds: integer() | nil}]},
          [map()],
          WorkerDescription.t(),
          Agent.agent()
        ) :: map()
  def snapshot(active_alerts, probes, %WorkerDescription{} = worker_description, agent \\ __MODULE__) do
    state = Agent.get(agent, fn state -> state end)

    targets =
      for target_identifier <- state.target_identifiers_in_order do
        target_status = Map.fetch!(state.target_statuses, target_identifier)

        target_alerts = Map.get(active_alerts, target_identifier, [])

        %{
          target_identifier: target_identifier,
          host: target_status.host,
          probe_name: target_status.probe_name,
          last_round_unix_seconds: target_status.last_round_unix_seconds,
          last_round_iso8601: optional_iso8601(target_status.last_round_unix_seconds),
          median_round_trip_time_milliseconds: target_status.median_round_trip_time_milliseconds,
          packet_loss_percent: target_status.packet_loss_percent,
          probed_address: target_status.probed_address,
          error_message: target_status.error_message,
          active_alert_names: Enum.map(target_alerts, fn active_alert -> active_alert.alert_name end),
          active_alerts:
            Enum.map(target_alerts, fn active_alert ->
              %{
                alert_name: active_alert.alert_name,
                raised_at_unix_seconds: active_alert.raised_at_unix_seconds,
                raised_at_iso8601: optional_iso8601(active_alert.raised_at_unix_seconds)
              }
            end)
        }
      end

    %{
      daemon_process_id: String.to_integer(System.pid()),
      daemon_version: daemon_version(),
      worker_version: worker_description.worker_version,
      started_at_unix_seconds: state.started_at_unix_seconds,
      started_at_iso8601: Clock.iso8601(state.started_at_unix_seconds),
      configuration_path: state.configuration_path,
      metrics_address: state.metrics_address,
      measured_target_count: length(targets),
      probes: probes,
      targets: targets,
      last_wake: state.last_wake
    }
  end

  @doc """
  Returns the version of the daemon. The version is the one that make
  stamped retro with, which rel/env.sh.eex sets in
  RETROSPECTRUM_BUILD_VERSION, or the application version in mix.exs for
  builds without make. The worker reports its own version. A daemon that
  was not restarted after an upgrade reports its old version.
  """
  @spec daemon_version() :: String.t()
  def daemon_version do
    build_version = System.get_env("RETROSPECTRUM_BUILD_VERSION")

    case {build_version, Application.spec(:retrospectrumd, :vsn)} do
      {build_version, _vsn} when build_version not in [nil, ""] -> build_version
      {_build_version, nil} -> "unknown"
      {_build_version, vsn} -> to_string(vsn)
    end
  end

  defp optional_iso8601(nil) do
    nil
  end

  defp optional_iso8601(unix_seconds) do
    Clock.iso8601(unix_seconds)
  end
end
