defmodule Retrospectrumd.Metrics do
  @moduledoc """
  This module writes the latest rounds of the targets in the text format
  of Prometheus for GET /metrics. The output contains the numbers of
  GET /v1/status in the base units of Prometheus. These units are seconds
  and ratios instead of milliseconds and percent. Unknown numbers, such as
  the median of a round in which all pings were lost, do not have a
  sample. The gauge `retrospectrum_alert_active` has the value 1 for each
  active alert of a target. Alerts that are not active do not have a
  sample.
  """

  # Each metric is a field of the targets in the status document. The name
  # of the field ends with `status_unit`. The name of the metric ends with
  # the base unit to which in_base_unit/2 converts the value.
  @metrics [
    %{
      metric_name: "retrospectrum_median_round_trip_time_seconds",
      help: "Median round-trip time in the latest round of the target.",
      status_field: :median_round_trip_time_milliseconds,
      status_unit: :milliseconds
    },
    %{
      metric_name: "retrospectrum_packet_loss_ratio",
      help: "Share of the pings that did not receive a reply in the latest round of the target.",
      status_field: :packet_loss_percent,
      status_unit: :percent
    },
    %{
      metric_name: "retrospectrum_last_round_timestamp_seconds",
      help: "Unix time of the latest round of the target.",
      status_field: :last_round_unix_seconds,
      status_unit: :seconds
    }
  ]

  @alert_metric_name "retrospectrum_alert_active"
  @alert_metric_help "The value is 1 while the alert of the target is active."

  @doc "Formats the targets of a status document from `Retrospectrumd.Status.snapshot/4` as Prometheus gauges."
  @spec render([map()]) :: String.t()
  def render(targets) do
    round_metrics = Enum.map(@metrics, fn metric -> render_metric(metric, targets) end)
    IO.iodata_to_binary([round_metrics, render_alert_metric(targets)])
  end

  # ------------------------------------------------------------ internals

  defp render_metric(metric, targets) do
    status_field = metric.status_field

    samples =
      for %{^status_field => value, target_identifier: target_identifier} <- targets, value != nil do
        sample_value = in_base_unit(value, metric.status_unit)
        [metric.metric_name, "{target=\"", escape_label_value(target_identifier), "\"} ", to_string(sample_value), "\n"]
      end

    [header(metric.metric_name, metric.help), samples]
  end

  defp render_alert_metric(targets) do
    samples =
      for %{target_identifier: target_identifier, active_alert_names: alert_names} <- targets,
          alert_name <- alert_names do
        [
          @alert_metric_name,
          "{target=\"",
          escape_label_value(target_identifier),
          "\",alert=\"",
          escape_label_value(alert_name),
          "\"} 1\n"
        ]
      end

    [header(@alert_metric_name, @alert_metric_help), samples]
  end

  defp header(metric_name, help) do
    ["# HELP ", metric_name, " ", help, "\n", "# TYPE ", metric_name, " gauge\n"]
  end

  # The configuration allows only letters, digits and the characters '-',
  # '_' and '.' in target identifiers and alert names. The text format
  # requires a backslash before a backslash or a double quote, and \n for
  # a line break. The function escapes these characters anyway. Thus, the
  # output remains valid if the configuration ever allows them.
  defp escape_label_value(value) do
    value
    |> String.replace("\\", "\\\\")
    |> String.replace("\"", "\\\"")
    |> String.replace("\n", "\\n")
  end

  # The status document contains milliseconds and percentages, because
  # people read them in `retro status`. Prometheus uses seconds for time
  # and ratios from 0 to 1 for shares.
  defp in_base_unit(milliseconds, :milliseconds) do
    milliseconds / 1000
  end

  defp in_base_unit(percent, :percent) do
    percent / 100
  end

  defp in_base_unit(seconds, :seconds) do
    seconds
  end
end
