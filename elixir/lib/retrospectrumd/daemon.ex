defmodule Retrospectrumd.Daemon do
  @moduledoc """
  The daemon process applies the configuration. It starts a probe runner
  for each probe that has targets and configures the `Retrospectrumd.Alerts`
  and `Retrospectrumd.Status` processes. It reloads the configuration on
  request. The daemon continues to use the previous configuration if the
  new one is invalid. It plans the rounds of all probes again after the
  computer wakes. It also notifies the alerts and the status of the wake.

  The probe runners are children of the dynamic supervisor
  `Retrospectrumd.ProbeRunners`, which starts before the daemon process.
  The daemon process reads the runners from that supervisor instead of
  keeping their process ids. Therefore, a runner that restarts after a
  crash stays known. The daemon process also stops all runners before
  it starts new ones. Therefore, a restart of the daemon process never
  leaves two runners for the same probe.
  """
  use GenServer
  require Logger
  alias Retrospectrumd.{Alerts, Clock, Events, ProbeRunner, SleepWatch, Status, Worker}

  @wake_grace_seconds 60
  @probe_runners Retrospectrumd.ProbeRunners

  defmodule State do
    @moduledoc false
    defstruct target_identifiers: []

    @typedoc """
    `target_identifiers` contains the measured targets of the applied
    configuration. A reload compares them with the targets of the new
    configuration.
    """
    @type t :: %__MODULE__{target_identifiers: [String.t()]}
  end

  @doc """
  Starts the daemon. The daemon requests the loaded configuration from
  the worker during its start and passes it to the alerts and the
  status. Therefore, the supervisor starts the daemon after these
  processes.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(_options) do
    GenServer.start_link(__MODULE__, :no_arguments, name: __MODULE__)
  end

  @doc "Reloads the configuration file through the worker and restarts the probe runners with the new configuration."
  @spec reload() :: {:ok, map()} | {:error, String.t()}
  def reload do
    GenServer.call(__MODULE__, :reload, 180_000)
  end

  @doc "Returns the document of GET /v1/status."
  @spec status() :: map()
  def status do
    GenServer.call(__MODULE__, :status, 30_000)
  end

  @doc """
  Records the wake in the event log and plans the rounds of all probes
  again, with a grace period for alerts. The daemon also notifies the
  alerts and the status. `Retrospectrumd.SleepWatch` calls this function
  when the computer wakes.
  """
  @spec computer_woke(integer(), integer()) :: :ok
  def computer_woke(woke_at_unix_seconds, slept_seconds) do
    GenServer.cast(__MODULE__, {:computer_woke, woke_at_unix_seconds, slept_seconds})
  end

  @impl true
  def init(:no_arguments) do
    Process.flag(:trap_exit, true)
    configuration = Worker.loaded_configuration()
    {state, probe_count} = start_probe_runners(%State{}, configuration)
    description = Worker.description()

    Events.record(
      "daemon_started",
      "retrospectrumd #{Status.daemon_version()} started as process #{System.pid()} " <>
        "with the configuration #{Events.describe_path(configuration.configuration_path)}. " <>
        "It measures #{describe_targets_and_probes(length(configuration.targets), probe_count)}. " <>
        "The worker is version #{description.worker_version} " <>
        "for #{description.operating_system} on #{description.architecture}.",
      %{
        configuration_path: configuration.configuration_path,
        warnings: configuration.warnings,
        monotonic_clock: SleepWatch.monotonic_clock()
      }
    )

    for warning <- configuration.warnings do
      Events.record("configuration_warning", warning)
    end

    {:ok, state}
  end

  @impl true
  def handle_call(:reload, _from, %State{} = state) do
    case Worker.reload() do
      {:ok, configuration} ->
        previous_target_identifiers = state.target_identifiers
        {state, probe_count} = start_probe_runners(state, configuration)
        {:reply, {:ok, record_reload(configuration, probe_count, previous_target_identifiers, state)}, state}

      {:error, %{message: message}} ->
        Events.record(
          "configuration_reload_failed",
          "The configuration was not reloaded: #{message}. " <>
            "The daemon continues to measure with the previous configuration."
        )

        {:reply, {:error, message <> " (the daemon continues to measure with the previous configuration)"}, state}
    end
  end

  def handle_call(:status, _from, %State{} = state) do
    probe_descriptions =
      probe_runners()
      |> Enum.flat_map(&describe_probe_runner/1)
      |> Enum.sort_by(fn probe_description -> probe_description.probe_name end)

    {:reply, Status.snapshot(Alerts.active_alerts(), probe_descriptions, Worker.description()), state}
  end

  @impl true
  def handle_cast({:computer_woke, woke_at_unix_seconds, slept_seconds}, %State{} = state) do
    Events.record(
      "computer_woke",
      "The computer was asleep for about #{Clock.describe_duration(slept_seconds)}, " <>
        "unless its clock was set forward or the daemon could not run. " <>
        "The rounds of that time were not measured. The daemon empties the alert histories. " <>
        "The rounds that start in the next #{@wake_grace_seconds} s are not used for alerts.",
      %{slept_seconds: slept_seconds}
    )

    for runner <- probe_runners() do
      ProbeRunner.replan(runner, woke_at_unix_seconds + @wake_grace_seconds)
    end

    Alerts.computer_woke()
    Status.computer_woke(woke_at_unix_seconds, slept_seconds)
    {:noreply, state}
  end

  # The supervisor also stops the daemon process when it restarts the
  # processes after an exit of the worker. The event then names that
  # reason, so that the `daemon_started` event that follows is
  # understandable.
  @impl true
  def terminate(reason, _state) do
    {description, stop_reason} = describe_stop(reason, :init.get_status(), Process.whereis(Worker))
    Events.record("daemon_stopped", description, %{reason: stop_reason})
  catch
    :exit, _reason -> :ok
  end

  # ------------------------------------------------------------ internals

  # Returns the description and the reason of the `daemon_stopped` event.
  # The Erlang runtime is stopping when the daemon was asked to stop, by
  # `retro stop` or by a signal of the service manager.
  defp describe_stop(_reason, {:stopping, _provided_status}, _worker) do
    {"retrospectrumd stopped.", "stopped"}
  end

  defp describe_stop(_reason, _init_status, nil) do
    {"retrospectrumd stopped its probes, because the worker exited. " <>
       "The supervisor starts them again with a new worker.", "worker_exited"}
  end

  defp describe_stop(reason, _init_status, _worker) when reason == :shutdown or elem(reason, 0) == :shutdown do
    {"retrospectrumd stopped its probes, because another of its processes stopped. " <>
       "The supervisor starts them again. The daemon log contains the details.", "process_restarted"}
  end

  defp describe_stop(reason, _init_status, _worker) do
    Logger.error("The daemon process stopped: #{inspect(reason)}")

    {"retrospectrumd stopped its probes after an internal error. " <>
       "The supervisor starts them again. The daemon log contains the details.", "internal_error"}
  end

  # Returns the state with the targets of the configuration, and the number
  # of probes that have targets.
  defp start_probe_runners(%State{} = state, configuration) do
    # A reload replaces the runners of the previous configuration. Runners
    # of an earlier daemon process also remain when the daemon process
    # restarts without the dynamic supervisor.
    stop_probe_runners()
    :ok = Alerts.configure(configuration)
    :ok = Status.configure(configuration)

    probes_with_targets = Enum.filter(configuration.probes, fn probe -> probe.target_identifiers != [] end)

    for probe <- probes_with_targets do
      {:ok, _runner} =
        DynamicSupervisor.start_child(
          @probe_runners,
          {ProbeRunner, probe: probe, on_round: &round_completed/2, on_failed_round: &round_failed/1}
        )
    end

    target_identifiers = Enum.map(configuration.targets, fn target -> target.target_identifier end)
    {%State{state | target_identifiers: target_identifiers}, length(probes_with_targets)}
  end

  defp stop_probe_runners do
    for runner <- probe_runners() do
      DynamicSupervisor.terminate_child(@probe_runners, runner)
    end
  end

  defp probe_runners do
    for {_id, runner, _type, _modules} <- DynamicSupervisor.which_children(@probe_runners), is_pid(runner) do
      runner
    end
  end

  # A runner can stop between the listing and the call. The status then
  # omits it.
  defp describe_probe_runner(runner) do
    [ProbeRunner.describe(runner)]
  catch
    :exit, _reason -> []
  end

  defp round_completed(completed_round, in_grace_period) do
    Status.round_completed(completed_round)
    Alerts.round_completed(completed_round, in_grace_period)
  end

  defp round_failed(probe) do
    Alerts.round_failed(probe.target_identifiers)
  end

  # Records the reload and its warnings, and returns the answer of
  # POST /v1/reload.
  defp record_reload(configuration, probe_count, previous_target_identifiers, %State{} = state) do
    added_target_identifiers = Enum.sort(state.target_identifiers -- previous_target_identifiers)
    removed_target_identifiers = Enum.sort(previous_target_identifiers -- state.target_identifiers)

    summary = %{
      reloaded: true,
      configuration_path: configuration.configuration_path,
      measured_target_count: length(configuration.targets),
      probe_count: probe_count,
      warnings: configuration.warnings,
      added_target_identifiers: added_target_identifiers,
      removed_target_identifiers: removed_target_identifiers
    }

    Events.record(
      "configuration_reloaded",
      "The configuration #{Events.describe_path(configuration.configuration_path)} was reloaded. " <>
        "The daemon now measures #{describe_targets_and_probes(summary.measured_target_count, probe_count)}." <>
        describe_added_targets(added_target_identifiers) <> describe_removed_targets(removed_target_identifiers),
      summary
    )

    for warning <- configuration.warnings do
      Events.record("configuration_warning", warning)
    end

    summary
  end

  # Returns a sentence about the new targets of a reload, preceded by a
  # space, or an empty string.
  defp describe_added_targets([]) do
    ""
  end

  defp describe_added_targets([target_identifier]) do
    " The new target is #{target_identifier}."
  end

  defp describe_added_targets(target_identifiers) do
    " The new targets are #{join_with_and(target_identifiers)}."
  end

  defp describe_removed_targets([]) do
    ""
  end

  defp describe_removed_targets([target_identifier]) do
    " The target #{target_identifier} was removed."
  end

  defp describe_removed_targets(target_identifiers) do
    " The targets #{join_with_and(target_identifiers)} were removed."
  end

  defp join_with_and(words) do
    Enum.join(Enum.drop(words, -1), ", ") <> " and " <> List.last(words)
  end

  # Describes the measured targets and the probes that measure them for an
  # event, as in "3 targets with 1 probe".
  defp describe_targets_and_probes(target_count, probe_count) do
    Events.describe_count(target_count, "target", "targets") <>
      " with " <> Events.describe_count(probe_count, "probe", "probes")
  end
end
