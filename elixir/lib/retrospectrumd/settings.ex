defmodule Retrospectrumd.Settings do
  @moduledoc """
  The struct contains the settings of the daemon. `retro start` passes
  them in environment variables.

  `daemon_log_path` is the file to which the daemon writes its output.
  The daemon rotates this file when it grows too large. The field is nil
  when the output goes to a terminal or to journald. The daemon does not
  rotate that output. `notifier_program` is the program of the macOS
  notifier app, or nil when the app is not installed. `metrics_address`
  is the TCP address of `retro start --metrics-address`, such as
  "127.0.0.1:9375", or nil when GET /metrics is served only on the Unix
  socket.
  """

  @enforce_keys [
    :configuration_path,
    :default_data_directory,
    :daemon_socket_path,
    :event_log_path,
    :state_directory,
    :worker_program
  ]
  defstruct @enforce_keys ++ [daemon_log_path: nil, notifier_program: nil, metrics_address: nil]

  @type t :: %__MODULE__{
          configuration_path: String.t(),
          default_data_directory: String.t(),
          daemon_socket_path: String.t(),
          event_log_path: String.t(),
          state_directory: String.t(),
          worker_program: String.t(),
          daemon_log_path: String.t() | nil,
          notifier_program: String.t() | nil,
          metrics_address: String.t() | nil
        }

  @required_variables [
    configuration_path: "RETROSPECTRUM_CONFIG",
    default_data_directory: "RETROSPECTRUM_DEFAULT_DATA_DIRECTORY",
    daemon_socket_path: "RETROSPECTRUM_DAEMON_SOCKET",
    event_log_path: "RETROSPECTRUM_EVENT_LOG",
    state_directory: "RETROSPECTRUM_STATE_DIRECTORY",
    worker_program: "RETROSPECTRUM_WORKER_PROGRAM"
  ]

  @optional_variables [
    daemon_log_path: "RETROSPECTRUM_DAEMON_LOG",
    notifier_program: "RETROSPECTRUM_NOTIFIER_PROGRAM",
    metrics_address: "RETROSPECTRUM_METRICS_ADDRESS"
  ]

  @doc "Reads the settings from environment variables (a map such as `System.get_env()`)."
  @spec from_environment(%{String.t() => String.t()}) :: {:ok, t()} | {:error, String.t()}
  def from_environment(environment) do
    missing_variables =
      for {_field, variable} <- @required_variables, Map.get(environment, variable, "") == "" do
        variable
      end

    if missing_variables == [] do
      required_fields =
        for {field, variable} <- @required_variables do
          {field, Map.fetch!(environment, variable)}
        end

      optional_fields =
        for {field, variable} <- @optional_variables, Map.get(environment, variable, "") != "" do
          {field, Map.fetch!(environment, variable)}
        end

      {:ok, struct!(__MODULE__, required_fields ++ optional_fields)}
    else
      {:error, describe_missing_variables(missing_variables)}
    end
  end

  # ------------------------------------------------------------ internals

  defp describe_missing_variables([missing_variable]) do
    "the environment variable #{missing_variable} is not set " <>
      "(start the daemon with `retro start` to set it, or set it yourself)"
  end

  defp describe_missing_variables(missing_variables) do
    listed_variables = Enum.join(Enum.drop(missing_variables, -1), ", ") <> " and " <> List.last(missing_variables)

    "the environment variables #{listed_variables} are not set " <>
      "(start the daemon with `retro start` to set them, or set them yourself)"
  end
end
