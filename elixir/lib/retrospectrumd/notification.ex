defmodule Retrospectrumd.Notification do
  @moduledoc """
  The struct describes one alert notification. The functions of this
  module format it for the different kinds of recipients.

  `probed_address` is the address or URL that the latest round measured.
  It is nil or empty when it is unknown. The texts contain it for targets
  whose host is `_gateway`, because the address of the router changes
  from network to network. `active_since_unix_seconds` is the time at
  which a cleared alert was raised, or nil when it is unknown.
  `removed_from_configuration` is true for an alert that was cleared
  because a reload removed it from the target. `test` is true for the
  test notifications of POST /v1/alerts/test.
  """
  alias Retrospectrumd.{AlertState, Clock}

  @enforce_keys [
    :alert_name,
    :alert_type,
    :transition,
    :target_identifier,
    :host,
    :pattern,
    :pattern_explanation,
    :loss_percent_history,
    :median_milliseconds_history,
    :occurred_at_unix_seconds,
    :edge_triggered
  ]
  defstruct @enforce_keys ++
              [
                comment: "",
                probed_address: nil,
                active_since_unix_seconds: nil,
                removed_from_configuration: false,
                test: false
              ]

  @type t :: %__MODULE__{
          alert_name: String.t(),
          alert_type: String.t(),
          transition: AlertState.transition(),
          target_identifier: String.t(),
          host: String.t(),
          pattern: String.t(),
          pattern_explanation: String.t(),
          loss_percent_history: [number() | nil],
          median_milliseconds_history: [number() | nil],
          occurred_at_unix_seconds: integer(),
          edge_triggered: boolean(),
          comment: String.t(),
          probed_address: String.t() | nil,
          active_since_unix_seconds: integer() | nil,
          removed_from_configuration: boolean(),
          test: boolean()
        }

  @doc """
  Returns the title, for example "packetloss triggered on Internet.Cloudflare".
  """
  @spec title(t()) :: String.t()
  def title(%__MODULE__{test: true} = notification) do
    "Delivery test for #{notification.alert_name} on #{notification.target_identifier}"
  end

  def title(%__MODULE__{transition: :raised} = notification) do
    "#{notification.alert_name} triggered on #{notification.target_identifier}"
  end

  def title(%__MODULE__{} = notification) do
    "#{notification.alert_name} #{notification.transition} on #{notification.target_identifier}"
  end

  @doc "Returns one line of text for a desktop notification."
  @spec short_text(t()) :: String.t()
  def short_text(%__MODULE__{test: true} = notification) do
    "This test leaves alerts for #{describe_host(notification)} unchanged."
  end

  def short_text(%__MODULE__{removed_from_configuration: true} = notification) do
    "The configuration no longer uses this alert for #{describe_host(notification)}." <>
      describe_active_time(notification)
  end

  def short_text(%__MODULE__{} = notification) do
    describe_latest_round(notification, describe_host(notification)) <> describe_active_time(notification)
  end

  @doc """
  Returns the description of the event that the daemon records for the
  notification, for example "packetloss triggered on Internet.Cloudflare.
  15% packet loss to 1.1.1.1."
  """
  @spec event_description(t()) :: String.t()
  def event_description(%__MODULE__{} = notification) do
    title(notification) <> ". " <> short_text(notification)
  end

  @doc "Returns the mail body. The subject identifies the alert and target."
  @spec long_text(t()) :: String.t()
  def long_text(%__MODULE__{} = notification) do
    alert_lines = [
      short_text(notification),
      "Time: #{Clock.local_time(notification.occurred_at_unix_seconds)}",
      "",
      "#{pattern_label(notification.alert_type)}: #{notification.pattern}",
      notification.pattern_explanation
    ]

    comment_lines =
      if notification.comment == "" do
        []
      else
        ["Comment: #{notification.comment}"]
      end

    Enum.join(alert_lines ++ comment_lines ++ [""] ++ history_lines(notification), "\n")
  end

  @doc """
  Returns SmokePing's arguments for alert programs. They are the alert
  name, the target, the packet loss history, the round-trip time history
  and the host. Edge-triggered alerts have a sixth argument. It is 1 when
  the alert was raised and 0 when it was cleared.
  """
  @spec program_arguments(t()) :: [String.t()]
  def program_arguments(%__MODULE__{} = notification) do
    arguments = [
      notification.alert_name,
      notification.target_identifier,
      "loss: " <> join(notification.loss_percent_history, fn value -> "#{round(value)}%" end, "U"),
      "rtt: " <> join(notification.median_milliseconds_history, fn value -> "#{round(value)}ms" end, "U"),
      notification.host
    ]

    arguments ++ edge_trigger_arguments(notification)
  end

  @doc "Returns a complete mail message with CRLF line endings."
  @spec email_message(t(), String.t(), String.t()) :: String.t()
  def email_message(%__MODULE__{} = notification, sender, recipient) do
    date =
      notification.occurred_at_unix_seconds
      |> DateTime.from_unix!()
      |> Calendar.strftime("%a, %d %b %Y %H:%M:%S +0000")

    headers = [
      "From: retrospectrum <#{sender}>",
      "To: #{recipient}",
      "Subject: [retrospectrum] #{title(notification)}",
      "Date: #{date}",
      "MIME-Version: 1.0",
      "Content-Type: text/plain; charset=utf-8"
    ]

    body_lines = String.split(long_text(notification), "\n")
    Enum.join(headers ++ [""] ++ body_lines, "\r\n") <> "\r\n"
  end

  @doc """
  Formats a round-trip time in milliseconds for people to read. Larger
  times have fewer decimals, for example "0.052 ms" and "12.3 ms".
  """
  @spec milliseconds(number()) :: String.t()
  def milliseconds(value) when value < 1 do
    :erlang.float_to_binary(value / 1, decimals: 3) <> " ms"
  end

  def milliseconds(value) when value < 10 do
    :erlang.float_to_binary(value / 1, decimals: 2) <> " ms"
  end

  def milliseconds(value) do
    :erlang.float_to_binary(value / 1, decimals: 1) <> " ms"
  end

  @doc "Formats a percentage for people to read, with one decimal when the value is not whole, as in \"12.5%\" and \"20%\"."
  @spec percent(number()) :: String.t()
  def percent(value) do
    String.trim_trailing(:erlang.float_to_binary(value / 1, decimals: 1), ".0") <> "%"
  end

  # ------------------------------------------------------------ internals

  defp describe_host(%__MODULE__{host: "_gateway", probed_address: probed_address})
       when probed_address not in [nil, ""] do
    "_gateway (#{probed_address})"
  end

  defp describe_host(%__MODULE__{} = notification) do
    notification.host
  end

  defp pattern_label("loss") do
    "Packet loss pattern"
  end

  defp pattern_label("rtt") do
    "Median round-trip time pattern"
  end

  # Returns a sentence about the time for which a cleared alert was
  # active, preceded by a space, or an empty string when the time is
  # unknown.
  defp describe_active_time(%__MODULE__{transition: :cleared, active_since_unix_seconds: since} = notification)
       when is_integer(since) do
    active_seconds = max(notification.occurred_at_unix_seconds - since, 0)
    " Active for #{Clock.describe_duration(active_seconds)}."
  end

  defp describe_active_time(%__MODULE__{}) do
    ""
  end

  defp describe_latest_round(%__MODULE__{alert_type: "loss"} = notification, host) do
    case List.last(notification.loss_percent_history) do
      nil -> "No packet loss reading for #{host}."
      value -> "#{percent(value)} packet loss to #{host}."
    end
  end

  defp describe_latest_round(%__MODULE__{} = notification, host) do
    case {List.last(notification.median_milliseconds_history), List.last(notification.loss_percent_history)} do
      {nil, loss} when loss == 100 -> "No replies from #{host}."
      {nil, _loss} -> "No round-trip time reading for #{host}."
      {value, _loss} -> "Median round-trip time to #{host} was #{milliseconds(value)}."
    end
  end

  defp history_lines(%__MODULE__{loss_percent_history: [], median_milliseconds_history: []}) do
    ["No recent rounds."]
  end

  defp history_lines(%__MODULE__{} = notification) do
    [
      "Recent rounds (oldest first)",
      "Packet loss: " <> join(notification.loss_percent_history, &percent/1, "unknown"),
      "Median round-trip time: " <> join(notification.median_milliseconds_history, &milliseconds/1, "unknown")
    ]
  end

  defp edge_trigger_arguments(%__MODULE__{edge_triggered: false}) do
    []
  end

  defp edge_trigger_arguments(%__MODULE__{transition: :raised}) do
    ["1"]
  end

  defp edge_trigger_arguments(%__MODULE__{}) do
    ["0"]
  end

  defp join(values, format, unknown_text) do
    values
    |> Enum.map(fn
      nil -> unknown_text
      value -> format.(value)
    end)
    |> Enum.join(", ")
  end
end
