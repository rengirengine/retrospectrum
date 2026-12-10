defmodule Retrospectrumd.Events do
  @moduledoc """
  This process writes the event log, a file with one JSON object per line.
  The daemon appends events when something happens, for example when an
  alert is raised or when the computer wakes. `retro events` can print the
  events while the daemon is stopped because it reads the file directly.

  Each event has the fields `occurred_at_unix_seconds`,
  `occurred_at_iso8601`, `event_kind` (in snake_case) and `description`
  (a sentence for people to read). The other fields depend on the kind of
  the event.

  The process renames the log to `events.jsonl.1` and starts a new log
  when the next event would make the log larger than 4 MiB. The renamed
  log replaces the previous copy. `retro events` reads both files.

  The daemon must not stop because of its event log. All processes
  started after the event log would restart with it. Therefore, the
  process only logs an event that it cannot write, for example because
  the disk is full. It writes an event that counts the lost events as
  soon as writing succeeds again.
  """
  use GenServer
  require Logger
  alias Retrospectrumd.{Clock, Json}

  @maximum_bytes 4 * 1024 * 1024

  defmodule State do
    @moduledoc false
    @enforce_keys [:event_log_path, :maximum_bytes, :size_bytes]
    defstruct @enforce_keys ++ [unwritten_event_count: 0, first_unwritten_at_unix_seconds: nil, write_error: nil]

    @typedoc """
    `size_bytes` is the size of the log as written by this process.
    `unwritten_event_count` is the number of events that could not be
    written since `first_unwritten_at_unix_seconds`. `write_error` is the
    reason for the latest failure.
    """
    @type t :: %__MODULE__{
            event_log_path: String.t(),
            maximum_bytes: pos_integer(),
            size_bytes: non_neg_integer(),
            unwritten_event_count: non_neg_integer(),
            first_unwritten_at_unix_seconds: integer() | nil,
            write_error: term()
          }
  end

  @doc """
  Starts the event log process. The process appends events to the file
  at `:path`. It is registered under `:name`. The name defaults to
  `Retrospectrumd.Events`. Tests set `:maximum_bytes`, the size at which
  the process rotates the log (4 MiB by default).
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Appends an event to the event log and returns it. The kind and the
  description of the event are also logged at the info level. The
  function only logs the event when the event log process is not
  available. Recording an event must never stop the caller.
  """
  @spec record(String.t(), String.t(), map(), GenServer.server()) :: map()
  def record(event_kind, description, details \\ %{}, server \\ __MODULE__) do
    GenServer.call(server, {:record, event_kind, description, details})
  catch
    :exit, reason ->
      Logger.error(
        "#{event_kind}: #{description} This event is not in the event log. " <>
          "The event log process is not available (#{inspect(reason)})."
      )

      build_event(event_kind, description, details, Clock.now_unix_seconds())
  end

  @doc "Returns the path of the previous event log. The process renames the full log to this path."
  @spec rotated_path(String.t()) :: String.t()
  def rotated_path(event_log_path) do
    event_log_path <> ".1"
  end

  @doc """
  Formats a count and its noun for an event description, with the singular
  noun for one and the plural noun otherwise, as in "1 probe" and
  "2 probes".
  """
  @spec describe_count(non_neg_integer(), String.t(), String.t()) :: String.t()
  def describe_count(1, singular_noun, _plural_noun) do
    "1 #{singular_noun}"
  end

  def describe_count(count, _singular_noun, plural_noun) do
    "#{count} #{plural_noun}"
  end

  @doc """
  Formats a path for an event description or a log line. Paths inside the
  home directory start with "~", as in "~/.config/retrospectrum/config".
  These shorter paths keep the lines readable in a terminal. The JSON
  fields of the events keep the full paths.
  """
  @spec describe_path(String.t()) :: String.t()
  def describe_path(path) do
    describe_path(path, System.user_home())
  end

  @doc "Formats a path as `describe_path/1` does, with `home_directory` as the home directory."
  @spec describe_path(String.t(), String.t() | nil) :: String.t()
  def describe_path(path, home_directory) when home_directory in [nil, "", "/"] do
    path
  end

  def describe_path(path, home_directory) do
    home_prefix = String.trim_trailing(home_directory, "/") <> "/"

    if String.starts_with?(path, home_prefix) do
      "~/" <> String.replace_prefix(path, home_prefix, "")
    else
      path
    end
  end

  @impl true
  def init(options) do
    event_log_path = Keyword.fetch!(options, :path)

    case File.mkdir_p(Path.dirname(event_log_path)) do
      :ok ->
        :ok

      {:error, reason} ->
        Logger.error(
          "The directory of the event log #{describe_path(event_log_path)} could not be created (#{:file.format_error(reason)})."
        )
    end

    size_bytes =
      case File.stat(event_log_path) do
        {:ok, %File.Stat{size: size_bytes}} -> size_bytes
        {:error, _reason} -> 0
      end

    state = %State{
      event_log_path: event_log_path,
      maximum_bytes: Keyword.get(options, :maximum_bytes, @maximum_bytes),
      size_bytes: size_bytes
    }

    {:ok, state}
  end

  @impl true
  def handle_call({:record, event_kind, description, details}, _from, %State{} = state) do
    now_unix_seconds = Clock.now_unix_seconds()
    event = build_event(event_kind, description, details, now_unix_seconds)
    Logger.info("#{event_kind}: #{description}")
    {:reply, event, append(state, event, now_unix_seconds)}
  end

  # ------------------------------------------------------------ internals

  defp build_event(event_kind, description, details, now_unix_seconds) do
    details
    |> Map.new(fn {key, value} -> {to_string(key), value} end)
    |> Map.merge(%{
      "occurred_at_unix_seconds" => now_unix_seconds,
      "occurred_at_iso8601" => Clock.iso8601(now_unix_seconds),
      "event_kind" => event_kind,
      "description" => description
    })
  end

  # Appends the event, preceded by the note about lost events when there
  # is one.
  defp append(%State{} = state, event, now_unix_seconds) do
    with {:ok, %State{} = state} <- append_note_about_unwritten_events(state, now_unix_seconds),
         {:ok, %State{} = state} <- append_line(state, event) do
      state
    else
      {:error, reason, %State{} = state} -> remember_unwritten_event(state, reason, now_unix_seconds)
    end
  end

  defp append_note_about_unwritten_events(%State{unwritten_event_count: 0} = state, _now_unix_seconds) do
    {:ok, state}
  end

  defp append_note_about_unwritten_events(%State{} = state, now_unix_seconds) do
    note =
      build_event(
        "events_not_written",
        "The event log could not be written from #{Clock.local_time(state.first_unwritten_at_unix_seconds)} " <>
          "until now (#{:file.format_error(state.write_error)}). " <>
          "The daemon log contains #{describe_count(state.unwritten_event_count, "event", "events")} from that time.",
        %{unwritten_event_count: state.unwritten_event_count},
        now_unix_seconds
      )

    with {:ok, %State{} = state} <- append_line(state, note) do
      Logger.info("The event log #{describe_path(state.event_log_path)} can be written again.")
      {:ok, %State{state | unwritten_event_count: 0, first_unwritten_at_unix_seconds: nil, write_error: nil}}
    end
  end

  defp append_line(%State{} = state, event) do
    line = [Json.encode!(event), "\n"]
    line_bytes = IO.iodata_length(line)
    state = rotate_when_full(state, line_bytes)

    case File.write(state.event_log_path, line, [:append]) do
      :ok -> {:ok, %State{state | size_bytes: state.size_bytes + line_bytes}}
      {:error, reason} -> {:error, reason, state}
    end
  end

  # Renames a full log to the rotated path. The process continues to
  # append to the log when the rename fails. A large log is better than
  # lost events.
  defp rotate_when_full(%State{} = state, line_bytes) do
    if state.size_bytes > 0 and state.size_bytes + line_bytes > state.maximum_bytes do
      case File.rename(state.event_log_path, rotated_path(state.event_log_path)) do
        :ok ->
          %State{state | size_bytes: 0}

        {:error, reason} ->
          Logger.warning(
            "The event log #{describe_path(state.event_log_path)} could not be rotated (#{:file.format_error(reason)})."
          )

          state
      end
    else
      state
    end
  end

  defp remember_unwritten_event(%State{unwritten_event_count: 0} = state, reason, now_unix_seconds) do
    Logger.error(
      "The event log #{describe_path(state.event_log_path)} could not be written (#{:file.format_error(reason)}). " <>
        "Events are written only to the daemon log until the file can be written again."
    )

    %State{state | unwritten_event_count: 1, first_unwritten_at_unix_seconds: now_unix_seconds, write_error: reason}
  end

  defp remember_unwritten_event(%State{} = state, reason, _now_unix_seconds) do
    %State{state | unwritten_event_count: state.unwritten_event_count + 1, write_error: reason}
  end
end
