defmodule Retrospectrumd.CompletedRound do
  @moduledoc """
  The struct contains a round that the worker measured and stored. The
  probe runner passes it to the `Retrospectrumd.Status` and
  `Retrospectrumd.Alerts` processes after each round.
  """
  alias Retrospectrumd.Protocol.{RecordResult, RoundResult}

  @enforce_keys [:probe_name, :round, :recorded, :timestamp_unix_seconds]
  defstruct @enforce_keys

  @typedoc """
  `round` contains the measurements of the probe. `recorded` is the result
  of storing them under the time `timestamp_unix_seconds`. This time is
  the end of the round in whole seconds.
  """
  @type t :: %__MODULE__{
          probe_name: String.t(),
          round: RoundResult.t(),
          recorded: RecordResult.t(),
          timestamp_unix_seconds: integer()
        }
end
