defmodule Retrospectrumd.Protocol.StoredTarget do
  @moduledoc """
  The struct describes one target in the result of
  `storage.record_round`, with its data file and the summary that was
  stored in that file. `created_new_file` is true when the file was
  created for this round. `error_message` is empty when the round was
  stored.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [
    :target_identifier,
    :data_file_path,
    :created_new_file,
    :stored,
    :pings_lost,
    :packet_loss_percent,
    :median_round_trip_time_milliseconds,
    :error_message
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          target_identifier: String.t(),
          data_file_path: String.t(),
          created_new_file: boolean(),
          stored: boolean(),
          pings_lost: non_neg_integer(),
          packet_loss_percent: number(),
          median_round_trip_time_milliseconds: number() | nil,
          error_message: String.t()
        }

  @doc "Decodes one target in the result of `storage.record_round`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      target_identifier: Protocol.fetch!(json, "target_identifier", __MODULE__),
      data_file_path: Protocol.fetch!(json, "data_file_path", __MODULE__),
      created_new_file: Protocol.fetch!(json, "created_new_file", __MODULE__),
      stored: Protocol.fetch!(json, "stored", __MODULE__),
      pings_lost: Protocol.fetch!(json, "pings_lost", __MODULE__),
      packet_loss_percent: Protocol.fetch!(json, "packet_loss_percent", __MODULE__),
      median_round_trip_time_milliseconds: Protocol.fetch!(json, "median_round_trip_time_milliseconds", __MODULE__),
      error_message: Protocol.fetch!(json, "error_message", __MODULE__)
    }
  end
end
