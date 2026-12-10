defmodule Retrospectrumd.Protocol.RoundResult do
  @moduledoc """
  The struct contains the result of `probe.run_round` with the
  measurements of one round of a probe.
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.TargetRoundResult

  @enforce_keys [
    :probe_name,
    :probe_type,
    :round_started_at_unix_seconds,
    :round_finished_at_unix_seconds,
    :notes,
    :targets
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          probe_name: String.t(),
          probe_type: String.t(),
          round_started_at_unix_seconds: number(),
          round_finished_at_unix_seconds: number(),
          notes: [String.t()],
          targets: [TargetRoundResult.t()]
        }

  @doc "Decodes the result of `probe.run_round`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    targets = Protocol.fetch_list!(json, "targets", __MODULE__)

    %__MODULE__{
      probe_name: Protocol.fetch!(json, "probe_name", __MODULE__),
      probe_type: Protocol.fetch!(json, "probe_type", __MODULE__),
      round_started_at_unix_seconds: Protocol.fetch!(json, "round_started_at_unix_seconds", __MODULE__),
      round_finished_at_unix_seconds: Protocol.fetch!(json, "round_finished_at_unix_seconds", __MODULE__),
      notes: Protocol.fetch_list!(json, "notes", __MODULE__),
      targets: Enum.map(targets, &TargetRoundResult.from_json/1)
    }
  end
end
