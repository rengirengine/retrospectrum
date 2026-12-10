defmodule Retrospectrumd.Protocol.Alert do
  @moduledoc """
  The struct describes an alert of the loaded configuration with its
  pattern and recipients. The worker compares the pattern with the packet
  loss when `alert_type` is "loss", and with the median round-trip times
  when it is "rtt".
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.Recipient

  @enforce_keys [
    :alert_name,
    :alert_type,
    :pattern,
    :pattern_explanation,
    :history_rounds_needed,
    :recipient_list,
    :edge_triggered,
    :comment
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          alert_name: String.t(),
          alert_type: String.t(),
          pattern: String.t(),
          pattern_explanation: String.t(),
          history_rounds_needed: pos_integer(),
          recipient_list: [Recipient.t()],
          edge_triggered: boolean(),
          comment: String.t()
        }

  @doc "Decodes an alert as the worker writes it."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    recipient_list = Protocol.fetch_list!(json, "recipient_list", __MODULE__)

    %__MODULE__{
      alert_name: Protocol.fetch!(json, "alert_name", __MODULE__),
      alert_type: Protocol.fetch!(json, "alert_type", __MODULE__),
      pattern: Protocol.fetch!(json, "pattern", __MODULE__),
      pattern_explanation: Protocol.fetch!(json, "pattern_explanation", __MODULE__),
      history_rounds_needed: Protocol.fetch!(json, "history_rounds_needed", __MODULE__),
      recipient_list: Enum.map(recipient_list, &Recipient.from_json/1),
      edge_triggered: Protocol.fetch!(json, "edge_triggered", __MODULE__),
      comment: Protocol.fetch!(json, "comment", __MODULE__)
    }
  end
end
