defmodule Retrospectrumd.Clock do
  @moduledoc """
  This module reads the clocks of the daemon and formats times and
  durations. Wall-clock time is the time of the operating system
  (`System.os_time/1`). It advances while the computer sleeps and may jump
  when NTP corrects it. The daemon measures durations with the monotonic
  clock. This clock never jumps. The monotonic clock of macOS and Linux
  does not advance while the computer sleeps.
  """

  @doc "Returns the wall-clock time in Unix seconds."
  @spec now_unix_seconds() :: integer()
  def now_unix_seconds do
    System.os_time(:second)
  end

  @doc "Returns the wall-clock time in Unix milliseconds."
  @spec now_unix_milliseconds() :: integer()
  def now_unix_milliseconds do
    System.os_time(:millisecond)
  end

  @doc "Returns the monotonic clock in milliseconds. Only the difference between two readings is meaningful."
  @spec monotonic_milliseconds() :: integer()
  def monotonic_milliseconds do
    System.monotonic_time(:millisecond)
  end

  @doc "Formats a Unix time in seconds as ISO 8601, for example \"2026-12-05T18:20:00Z\"."
  @spec iso8601(number()) :: String.t()
  def iso8601(unix_seconds) when is_float(unix_seconds) do
    iso8601(trunc(unix_seconds))
  end

  def iso8601(unix_seconds) when is_integer(unix_seconds) do
    unix_seconds |> DateTime.from_unix!() |> DateTime.to_iso8601()
  end

  @doc """
  Formats a Unix time in seconds as local time with the offset from UTC,
  for example "2026-12-09 16:27:39 +03:00". Event descriptions, log lines
  and mail use this form, because people compare these times with their
  own clock. The JSON fields of the events keep ISO 8601 in UTC.
  """
  @spec local_time(number()) :: String.t()
  def local_time(unix_seconds) when is_float(unix_seconds) do
    local_time(trunc(unix_seconds))
  end

  def local_time(unix_seconds) when is_integer(unix_seconds) do
    # The function of the calendar module uses the time zone of the
    # operating system. It returns a text such as
    # "2026-12-09T16:27:39+03:00".
    rfc3339 = to_string(:calendar.system_time_to_rfc3339(unix_seconds, unit: :second))
    {date_and_time, offset} = String.split_at(rfc3339, -6)
    String.replace(date_and_time, "T", " ") <> " " <> offset
  end

  @doc "Formats a duration in seconds for people to read, for example \"3 min 20 s\" or \"1 h 12 min\"."
  @spec describe_duration(integer()) :: String.t()
  def describe_duration(seconds) when seconds < 60 do
    "#{seconds} s"
  end

  def describe_duration(seconds) when seconds < 3600 do
    join(div(seconds, 60), "min", rem(seconds, 60), "s")
  end

  def describe_duration(seconds) do
    join(div(seconds, 3600), "h", div(rem(seconds, 3600), 60), "min")
  end

  # ------------------------------------------------------------ internals

  defp join(major, major_unit, 0, _minor_unit) do
    "#{major} #{major_unit}"
  end

  defp join(major, major_unit, minor, minor_unit) do
    "#{major} #{major_unit} #{minor} #{minor_unit}"
  end
end
