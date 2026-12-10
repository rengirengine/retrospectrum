defmodule Retrospectrumd.DaemonLog do
  @moduledoc """
  This process rotates the daemon log to limit its size.

  `retro start` opens the daemon log in append mode and passes it to the
  daemon as its standard output and standard error. The daemon and the
  Erlang runtime write all their output to this file, including the
  message of a crash of the runtime. The daemon cannot open its standard
  output again under a new name. Therefore, the process rotates the log in
  the way of logrotate's copytruncate. It copies the log to
  `retrospectrumd.log.1` and then truncates the log. The new copy replaces
  the previous one. The next line starts at the beginning of the empty
  file because the descriptor is in append mode. Lines written between the
  copy and the truncation are lost. This loss is rare, because copying a
  few MiB takes milliseconds.

  The process checks the size of the log once per minute.
  """
  use GenServer
  require Logger

  @check_interval_milliseconds 60_000
  @maximum_bytes 4 * 1024 * 1024

  defmodule State do
    @moduledoc false
    @enforce_keys [:daemon_log_path, :maximum_bytes, :check_interval_milliseconds]
    defstruct @enforce_keys

    @type t :: %__MODULE__{
            daemon_log_path: String.t(),
            maximum_bytes: pos_integer(),
            check_interval_milliseconds: pos_integer()
          }
  end

  @doc """
  Starts the rotation of the log at `:path`. The process is registered
  under `:name`. The name defaults to `Retrospectrumd.DaemonLog`. Tests set
  `:maximum_bytes` (4 MiB by default) and `:check_interval_milliseconds`
  (one minute by default).
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc "Returns the path of the previous daemon log. The process copies the full log to this path."
  @spec rotated_path(String.t()) :: String.t()
  def rotated_path(daemon_log_path) do
    daemon_log_path <> ".1"
  end

  @doc """
  Copies the log to the rotated path and truncates it when the log is
  larger than `maximum_bytes`.
  """
  @spec rotate_when_full(String.t(), pos_integer()) :: :rotated | :not_full | {:error, String.t()}
  def rotate_when_full(daemon_log_path, maximum_bytes) do
    case File.stat(daemon_log_path) do
      {:ok, %File.Stat{size: size_bytes}} when size_bytes > maximum_bytes ->
        copy_and_truncate(daemon_log_path)

      {:ok, %File.Stat{}} ->
        :not_full

      {:error, reason} ->
        {:error,
         "cannot read the size of #{Retrospectrumd.Events.describe_path(daemon_log_path)}: #{:file.format_error(reason)}"}
    end
  end

  @impl true
  def init(options) do
    state = %State{
      daemon_log_path: Keyword.fetch!(options, :path),
      maximum_bytes: Keyword.get(options, :maximum_bytes, @maximum_bytes),
      check_interval_milliseconds: Keyword.get(options, :check_interval_milliseconds, @check_interval_milliseconds)
    }

    send(self(), :check)
    {:ok, state}
  end

  @impl true
  def handle_info(:check, %State{} = state) do
    case rotate_when_full(state.daemon_log_path, state.maximum_bytes) do
      :rotated ->
        Logger.info(
          "The daemon log was rotated. Its previous lines are in " <>
            "#{Retrospectrumd.Events.describe_path(rotated_path(state.daemon_log_path))}."
        )

      :not_full ->
        :ok

      {:error, message} ->
        Logger.warning("The daemon log was not rotated: #{message}.")
    end

    Process.send_after(self(), :check, state.check_interval_milliseconds)
    {:noreply, state}
  end

  # ------------------------------------------------------------ internals

  defp copy_and_truncate(daemon_log_path) do
    rotated_path = rotated_path(daemon_log_path)

    # File.write/2 opens the file with :write alone. This mode truncates
    # the file but keeps its inode. The standard output of the daemon still
    # refers to that inode.
    with {:ok, _copied_bytes} <- File.copy(daemon_log_path, rotated_path),
         :ok <- File.write(daemon_log_path, "") do
      :rotated
    else
      {:error, reason} ->
        {:error,
         "cannot copy and truncate #{Retrospectrumd.Events.describe_path(daemon_log_path)}: #{:file.format_error(reason)}"}
    end
  end
end
