defmodule Retrospectrumd.Protocol.RecordResult do
  @moduledoc """
  The struct contains the result of `storage.record_round`, with the time
  of the stored round and the outcome for each target.
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.StoredTarget

  @enforce_keys [:timestamp_unix_seconds, :targets]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          timestamp_unix_seconds: integer(),
          targets: [StoredTarget.t()]
        }

  @doc "Decodes the result of `storage.record_round`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    targets = Protocol.fetch_list!(json, "targets", __MODULE__)

    %__MODULE__{
      timestamp_unix_seconds: Protocol.fetch!(json, "timestamp_unix_seconds", __MODULE__),
      targets: Enum.map(targets, &StoredTarget.from_json/1)
    }
  end
end
