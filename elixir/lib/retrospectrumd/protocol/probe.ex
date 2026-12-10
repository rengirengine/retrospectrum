defmodule Retrospectrumd.Protocol.Probe do
  @moduledoc """
  The struct describes a probe of the loaded configuration. The daemon
  measures the targets in `target_identifiers` with this probe once every
  `step_seconds`. `measured_before` is true when the data file of at least
  one of these targets exists.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [
    :probe_name,
    :probe_type,
    :step_seconds,
    :pings_per_round,
    :offset,
    :target_identifiers,
    :measured_before
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          probe_name: String.t(),
          probe_type: String.t(),
          step_seconds: pos_integer(),
          pings_per_round: pos_integer(),
          offset: String.t(),
          target_identifiers: [String.t()],
          measured_before: boolean()
        }

  @doc "Decodes a probe as the worker writes it. `offset` is a percentage such as \"50%\", or \"random\"."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      probe_name: Protocol.fetch!(json, "probe_name", __MODULE__),
      probe_type: Protocol.fetch!(json, "probe_type", __MODULE__),
      step_seconds: Protocol.fetch!(json, "step_seconds", __MODULE__),
      pings_per_round: Protocol.fetch!(json, "pings_per_round", __MODULE__),
      offset: Protocol.fetch!(json, "offset", __MODULE__),
      target_identifiers: Protocol.fetch_list!(json, "target_identifiers", __MODULE__),
      measured_before: Protocol.fetch!(json, "measured_before", __MODULE__)
    }
  end
end
