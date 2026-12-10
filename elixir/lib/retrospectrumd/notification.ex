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
  Returns the title, for example "packetloss raised for
  Internet.Cloudflare", or "Test of packetloss for Internet.Cloudflare" for
  a test notification.
  """
  @spec title(t()) :: String.t()
  def title(%__MODULE__{test: true} = notification) do
    "Test of #{notification.alert_name} for #{notification.target_identifier}"
  end

  def title(%__MODULE__{} = notification) do
    "#{notification.alert_name} #{notification.transition} for #{notification.target_identifier}"
  end

  @doc "Returns one line of text for a desktop notification."
  @spec short_text(t()) :: String.t()
  def short_text(%__MODULE__{test: true} = notification) do
    "This notification tests the delivery of the alert #{notification.alert_name} " <>
      "for #{describe_target(notification)}."
  end

  def short_text(%__MODULE__{removed_from_configuration: true} = notification) do
    "The reloaded configuration no longer applies the alert to #{describe_target(notification)}." <>
      describe_active_time(notification)
  end

  def short_text(%__MODULE__{} = notification) do
    describe_latest_round(notification, describe_target(notification)) <> describe_active_time(notification)
  end

  @doc """
  Returns the description of the event that the daemon records for the
  notification, for example "The alert packetloss was raised.
  Internet.Cloudflare (1.1.1.1) had a packet loss of 15% in the latest
  round."
  """
  @spec event_description(t()) :: String.t()
  def event_description(%__MODULE__{} = notification) do
    describe_alert_transition(notification) <> " " <> short_text(notification)
  end

  @doc "Returns the full text for mail."
  @spec long_text(t()) :: String.t()
  def long_text(%__MODULE__{} = notification) do
    alert_lines = [
      describe_transition(notification) <> describe_active_time(notification),
      "",
      "Target: #{describe_target(notification)}",
      "Alert: #{notification.alert_name}, #{describe_alert_type(notification.alert_type)} with pattern #{notification.pattern}",
      notification.pattern_explanation
    ]

    comment_lines =
      if notification.comment == "" do
        []
      else
        ["Comment: #{notification.comment}"]
      end

    history_lines = [
      "",
      "Packet loss, oldest round first: " <> join(notification.loss_percent_history, &percent/1, "unknown"),
      "Median round-trip time, oldest round first: " <>
        join(notification.median_milliseconds_history, &milliseconds/1, "unknown"),
      "",
      "Time: #{Clock.local_time(notification.occurred_at_unix_seconds)}"
    ]

    Enum.join(alert_lines ++ comment_lines ++ history_lines, "\n")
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

  # Describes the target with its host in parentheses, as in
  # "Internet.Cloudflare (1.1.1.1)". The address of the router follows
  # `_gateway`, as in "Local.Gateway (_gateway, 192.168.1.1)".
  defp describe_target(%__MODULE__{host: "_gateway", probed_address: probed_address} = notification)
       when probed_address not in [nil, ""] do
    "#{notification.target_identifier} (_gateway, #{probed_address})"
  end

  defp describe_target(%__MODULE__{} = notification) do
    "#{notification.target_identifier} (#{notification.host})"
  end

  defp describe_alert_type("loss"), do: "a packet loss alert"
  defp describe_alert_type("rtt"), do: "a round-trip time alert"

  # Returns a sentence about the time for which a cleared alert was
  # active, preceded by a space, or an empty string when the time is
  # unknown.
  defp describe_active_time(%__MODULE__{transition: :cleared, active_since_unix_seconds: since} = notification)
       when is_integer(since) do
    active_seconds = max(notification.occurred_at_unix_seconds - since, 0)
    " The alert was active for #{Clock.describe_duration(active_seconds)}."
  end

  defp describe_active_time(%__MODULE__{}) do
    ""
  end

  # Describes the packet loss or the median round-trip time of the latest
  # round, depending on the type of the alert. `target` is the target
  # identifier with the host in parentheses.
  defp describe_latest_round(%__MODULE__{alert_type: "loss"} = notification, target) do
    case List.last(notification.loss_percent_history) do
      nil -> "The packet loss of #{target} in the latest round is unknown."
      value -> "#{target} had a packet loss of #{percent(value)} in the latest round."
    end
  end

  defp describe_latest_round(%__MODULE__{} = notification, target) do
    case List.last(notification.median_milliseconds_history) do
      nil -> "All pings to #{target} were lost in the latest round. Its median round-trip time is unknown."
      value -> "#{target} had a median round-trip time of #{milliseconds(value)} in the latest round."
    end
  end

  defp describe_alert_transition(%__MODULE__{transition: :raised} = notification) do
    "The alert #{notification.alert_name} was raised."
  end

  defp describe_alert_transition(%__MODULE__{transition: :cleared} = notification) do
    "The alert #{notification.alert_name} was cleared."
  end

  defp describe_alert_transition(%__MODULE__{transition: :matched} = notification) do
    "The pattern of the alert #{notification.alert_name} matched."
  end

  defp describe_transition(%__MODULE__{test: true}) do
    "This message tests the delivery of the alert. The alert was not raised."
  end

  defp describe_transition(%__MODULE__{removed_from_configuration: true}) do
    "The alert was cleared, because the reloaded configuration no longer applies it to this target."
  end

  defp describe_transition(%__MODULE__{transition: :raised}) do
    "The alert was raised, because its pattern matches the latest rounds."
  end

  defp describe_transition(%__MODULE__{transition: :cleared}) do
    "The alert was cleared, because its pattern no longer matches the latest rounds."
  end

  defp describe_transition(%__MODULE__{transition: :matched}) do
    "The pattern of the alert matched the latest rounds."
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
