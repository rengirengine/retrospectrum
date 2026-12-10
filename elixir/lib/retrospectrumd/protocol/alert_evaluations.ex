defmodule Retrospectrumd.Protocol.AlertEvaluations do
  @moduledoc """
  The struct contains the result of `alerts.evaluate`, with one
  evaluation for each alert of the request in the same order.
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.AlertEvaluation

  @enforce_keys [:evaluations]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          evaluations: [AlertEvaluation.t()]
        }

  @doc "Decodes the result of `alerts.evaluate`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    evaluations = Protocol.fetch_list!(json, "evaluations", __MODULE__)

    %__MODULE__{
      evaluations: Enum.map(evaluations, &AlertEvaluation.from_json/1)
    }
  end
end
