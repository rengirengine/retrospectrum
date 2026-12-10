defmodule Retrospectrumd.AlertStateFile do
  @moduledoc """
  This module reads and writes the alert state that the daemon keeps
  across restarts. The state is in `alerts.json` in the state directory.
  A restart of the worker restarts the alerts process too. The file keeps
  the active alerts across a restart of the daemon or of the worker.
  Otherwise, alerts that still match would be raised a second time.
  Alerts that ended while the daemon was stopped would never be cleared.

  The file contains the active alerts with the times at which they were
  raised, and the histories of the targets with alerts, including the
  time of the newest round. Files of earlier versions do not contain the
  times of the alerts. Their alerts are restored with an unknown time.
  The module writes the state to a temporary file and then renames that
  file. Therefore, a crash during the write cannot damage the file.
  """
  alias Retrospectrumd.{Events, History, Json}

  @format_version 1

  defmodule Saved do
    @moduledoc false
    defstruct active_alerts: %{}, histories: %{}

    @typedoc """
    `active_alerts` maps the active alerts, as {target identifier, alert
    name} pairs, to the Unix time at which they were raised. The time is
    nil when it is unknown. `histories` contains the histories of the
    targets with alerts, by target identifier.
    """
    @type t :: %__MODULE__{
            active_alerts: %{{String.t(), String.t()} => integer() | nil},
            histories: %{String.t() => Retrospectrumd.History.t()}
          }
  end

  @doc "Returns the path of the file in the state directory."
  @spec path(String.t()) :: String.t()
  def path(state_directory) do
    Path.join(state_directory, "alerts.json")
  end

  @doc """
  Writes the active alerts and the histories to the file at `path`.
  `active_alerts` maps {target identifier, alert name} pairs to the Unix
  time at which the alerts were raised, or to nil.
  """
  @spec save(String.t(), %{{String.t(), String.t()} => integer() | nil}, %{String.t() => History.t()}) ::
          :ok | {:error, String.t()}
  def save(path, active_alerts, histories) do
    document = %{
      format_version: @format_version,
      active_alerts:
        active_alerts
        |> Enum.sort()
        |> Enum.map(fn {{target_identifier, alert_name}, raised_at_unix_seconds} ->
          %{
            target_identifier: target_identifier,
            alert_name: alert_name,
            raised_at_unix_seconds: raised_at_unix_seconds
          }
        end),
      histories:
        histories
        |> Enum.sort()
        |> Enum.map(fn {target_identifier, history} -> history_to_json(target_identifier, history) end)
    }

    temporary_path = path <> ".new"

    with :ok <- File.mkdir_p(Path.dirname(path)),
         :ok <- File.write(temporary_path, Json.encode!(document)),
         :ok <- File.rename(temporary_path, path) do
      :ok
    else
      {:error, reason} ->
        File.rm(temporary_path)
        {:error, "cannot write #{Events.describe_path(path)}: #{:file.format_error(reason)}"}
    end
  end

  @doc """
  Reads the file at `path`. The function returns an empty state when the
  file does not exist. This is the case at the first start of the daemon.
  """
  @spec load(String.t()) :: {:ok, Saved.t()} | {:error, String.t()}
  def load(path) do
    case File.read(path) do
      {:ok, text} -> decode(path, text)
      {:error, :enoent} -> {:ok, %Saved{}}
      {:error, reason} -> {:error, "cannot read #{Events.describe_path(path)}: #{:file.format_error(reason)}"}
    end
  end

  # ------------------------------------------------------------ internals

  defp history_to_json(target_identifier, %History{} = history) do
    %{
      target_identifier: target_identifier,
      capacity: history.capacity,
      loss_percent: history.loss_percent,
      median_milliseconds: history.median_milliseconds,
      complete_since_start: history.complete_since_start,
      last_round_unix_seconds: history.last_round_unix_seconds
    }
  end

  defp decode(path, text) do
    with {:ok, document} <- Json.decode(text),
         {:ok, saved} <- from_json(document) do
      {:ok, saved}
    else
      {:error, message} -> {:error, "#{Events.describe_path(path)} is not a saved alert state: #{message}"}
    end
  end

  defp from_json(%{"format_version" => @format_version, "active_alerts" => active_alerts, "histories" => histories})
       when is_list(active_alerts) and is_list(histories) do
    saved = %Saved{
      active_alerts: Map.new(active_alerts, &active_alert_from_json/1),
      histories: Map.new(histories, &history_from_json/1)
    }

    {:ok, saved}
  rescue
    error in ArgumentError -> {:error, Exception.message(error)}
  end

  defp from_json(%{"format_version" => format_version}) when format_version != @format_version do
    {:error, "the format version is #{inspect(format_version)} instead of #{@format_version}"}
  end

  defp from_json(_document) do
    {:error, "format_version, active_alerts or histories is missing or has the wrong type"}
  end

  # Files of earlier versions do not contain raised_at_unix_seconds.
  defp active_alert_from_json(%{"target_identifier" => target_identifier, "alert_name" => alert_name} = json)
       when is_binary(target_identifier) and is_binary(alert_name) do
    case Map.get(json, "raised_at_unix_seconds") do
      raised_at_unix_seconds when is_integer(raised_at_unix_seconds) or is_nil(raised_at_unix_seconds) ->
        {{target_identifier, alert_name}, raised_at_unix_seconds}

      other ->
        raise ArgumentError,
              "the active alert #{alert_name} of #{target_identifier} has a raised_at_unix_seconds " <>
                "that is not a whole number: #{inspect(other, limit: 5)}"
    end
  end

  defp active_alert_from_json(other) do
    raise ArgumentError,
          "the active alerts contain an entry without the strings target_identifier and alert_name: " <>
            inspect(other, limit: 5)
  end

  defp history_from_json(
         %{
           "target_identifier" => target_identifier,
           "capacity" => capacity,
           "loss_percent" => loss_percent,
           "median_milliseconds" => median_milliseconds,
           "complete_since_start" => complete_since_start,
           "last_round_unix_seconds" => last_round_unix_seconds
         } = json
       )
       when is_binary(target_identifier) and is_integer(capacity) and capacity >= 1 and is_list(loss_percent) and
              is_list(median_milliseconds) and length(loss_percent) == length(median_milliseconds) and
              length(loss_percent) <= capacity and is_boolean(complete_since_start) and
              (is_integer(last_round_unix_seconds) or is_nil(last_round_unix_seconds)) do
    if not Enum.all?(loss_percent ++ median_milliseconds, fn value -> is_number(value) or is_nil(value) end) do
      raise ArgumentError, "the history of #{target_identifier} has a value that is not a number: #{inspect(json)}"
    end

    history = %History{
      capacity: capacity,
      loss_percent: loss_percent,
      median_milliseconds: median_milliseconds,
      complete_since_start: complete_since_start,
      last_round_unix_seconds: last_round_unix_seconds
    }

    {target_identifier, history}
  end

  defp history_from_json(other) do
    raise ArgumentError, "the histories contain a malformed entry: #{inspect(other, limit: 8)}"
  end
end
