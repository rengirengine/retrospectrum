defmodule Retrospectrumd.Supervisor do
  @moduledoc """
  The supervisor starts the processes of the daemon in the order of the
  list in `init/1`. The supervisor restarts a failed process together
  with all processes that started after it (rest_for_one). For example,
  the probe runners restart with the worker. The event log keeps running.

  The daemon listens on the TCP address for GET /metrics before it listens
  on its Unix socket. Therefore, `retro start` does not receive an answer
  when the daemon cannot serve its metrics. The rotation of the daemon log
  starts last, because the other processes do not depend on it.
  """
  use Supervisor

  @doc "Starts the daemon's processes with the settings from `retro start`."
  @spec start_link(Retrospectrumd.Settings.t()) :: Supervisor.on_start()
  def start_link(%Retrospectrumd.Settings{} = settings) do
    Supervisor.start_link(__MODULE__, settings, name: __MODULE__)
  end

  @impl true
  def init(settings) do
    # The status reports this time as the start of the daemon. The
    # supervisor passes it to the status process. Therefore, a restart of
    # the processes after an exit of the worker does not change it.
    started_at_unix_seconds = Retrospectrumd.Clock.now_unix_seconds()

    children = [
      {Retrospectrumd.Events, path: settings.event_log_path},
      {Task.Supervisor, name: Retrospectrumd.TaskSupervisor},
      {Retrospectrumd.Worker,
       program: settings.worker_program,
       configuration_path: settings.configuration_path,
       default_data_directory: settings.default_data_directory},
      {Retrospectrumd.Status,
       configuration_path: settings.configuration_path,
       metrics_address: settings.metrics_address,
       started_at_unix_seconds: started_at_unix_seconds},
      {Retrospectrumd.Alerts, state_directory: settings.state_directory, notifier_program: settings.notifier_program},
      {DynamicSupervisor, name: Retrospectrumd.ProbeRunners, strategy: :one_for_one},
      Retrospectrumd.Daemon,
      Retrospectrumd.SleepWatch
    ]

    apis =
      metrics_api(settings.metrics_address) ++
        [{Retrospectrumd.Api, listen_on: {:unix_socket, settings.daemon_socket_path}}]

    Supervisor.init(children ++ apis ++ daemon_log_rotation(settings.daemon_log_path), strategy: :rest_for_one)
  end

  # The daemon serves GET /metrics only on the Unix socket when
  # --metrics-address is not set.
  defp metrics_api(nil) do
    []
  end

  defp metrics_api(metrics_address) do
    api = {Retrospectrumd.Api, listen_on: {:tcp, metrics_address}, name: Retrospectrumd.MetricsApi}
    [Supervisor.child_spec(api, id: Retrospectrumd.MetricsApi)]
  end

  # The output goes to a terminal or to journald when the daemon does not
  # have a log file. The daemon does not rotate that output.
  defp daemon_log_rotation(nil) do
    []
  end

  defp daemon_log_rotation(daemon_log_path) do
    [{Retrospectrumd.DaemonLog, path: daemon_log_path}]
  end
end
