defmodule Retrospectrumd.Protocol.AlertEvaluation do
  @moduledoc """
  The struct contains the result of `alerts.evaluate` for one alert.
  `pattern_matches` is true when the pattern of the alert matches the
  values in the request. `pattern_could_match_with_earlier_rounds` is true
  when the pattern matches. It is also true when the unknown rounds before
  the values could make the pattern match. The second case is possible
  only when the request sets `earlier_rounds_unknown`.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [:alert_name, :pattern_matches, :pattern_could_match_with_earlier_rounds]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          alert_name: String.t(),
          pattern_matches: boolean(),
          pattern_could_match_with_earlier_rounds: boolean()
        }

  @doc "Decodes one evaluation in the result of `alerts.evaluate`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      alert_name: Protocol.fetch!(json, "alert_name", __MODULE__),
      pattern_matches: Protocol.fetch!(json, "pattern_matches", __MODULE__),
      pattern_could_match_with_earlier_rounds:
        Protocol.fetch!(json, "pattern_could_match_with_earlier_rounds", __MODULE__)
    }
  end
end
