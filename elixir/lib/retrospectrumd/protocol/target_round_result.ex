defmodule Retrospectrumd.Protocol.TargetRoundResult do
  @moduledoc """
  The struct describes one target in the result of a round. The
  round-trip times are in the order in which the pings were sent, with
  `nil` for lost pings. `error_message` is empty when the target could be
  measured.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [
    :target_identifier,
    :probed_address,
    :pings_sent,
    :pings_lost,
    :packet_loss_percent,
    :median_round_trip_time_milliseconds,
    :round_trip_times_seconds,
    :error_message
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          target_identifier: String.t(),
          probed_address: String.t(),
          pings_sent: non_neg_integer(),
          pings_lost: non_neg_integer(),
          packet_loss_percent: number(),
          median_round_trip_time_milliseconds: number() | nil,
          round_trip_times_seconds: [number() | nil],
          error_message: String.t()
        }

  @doc "Decodes one target in the result of `probe.run_round`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      target_identifier: Protocol.fetch!(json, "target_identifier", __MODULE__),
      probed_address: Protocol.fetch!(json, "probed_address", __MODULE__),
      pings_sent: Protocol.fetch!(json, "pings_sent", __MODULE__),
      pings_lost: Protocol.fetch!(json, "pings_lost", __MODULE__),
      packet_loss_percent: Protocol.fetch!(json, "packet_loss_percent", __MODULE__),
      median_round_trip_time_milliseconds: Protocol.fetch!(json, "median_round_trip_time_milliseconds", __MODULE__),
      round_trip_times_seconds: Protocol.fetch_list!(json, "round_trip_times_seconds", __MODULE__),
      error_message: Protocol.fetch!(json, "error_message", __MODULE__)
    }
  end
end
