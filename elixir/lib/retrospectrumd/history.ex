defmodule Retrospectrumd.History do
  @moduledoc """
  The history contains the recent rounds of a target in the form that the
  worker compares with the alert patterns. It stores the packet loss in
  percent and the median round-trip time in milliseconds for at most
  `capacity` rounds, oldest first. Unknown values are nil.
  `complete_since_start` is true while the history still contains all
  rounds since the start of measuring (SmokePing's `==S`).
  `last_round_unix_seconds` is the time of the newest round, or nil before
  the first round.
  """

  @enforce_keys [:capacity]
  defstruct [
    :capacity,
    loss_percent: [],
    median_milliseconds: [],
    complete_since_start: true,
    last_round_unix_seconds: nil
  ]

  @type t :: %__MODULE__{
          capacity: pos_integer(),
          loss_percent: [number() | nil],
          median_milliseconds: [number() | nil],
          complete_since_start: boolean(),
          last_round_unix_seconds: integer() | nil
        }

  @doc "Returns an empty history for `capacity` rounds."
  @spec new(pos_integer()) :: t()
  def new(capacity) when is_integer(capacity) and capacity >= 1 do
    %__MODULE__{capacity: capacity}
  end

  @doc """
  Adds the newest round, which finished at `round_unix_seconds`. The
  oldest round is removed when the history is full.
  """
  @spec push(t(), number() | nil, number() | nil, integer()) :: t()
  def push(%__MODULE__{} = history, loss_percent, median_milliseconds, round_unix_seconds) do
    pushed_loss_percent = history.loss_percent ++ [loss_percent]
    pushed_median_milliseconds = history.median_milliseconds ++ [median_milliseconds]
    history = %__MODULE__{history | last_round_unix_seconds: round_unix_seconds}

    if length(pushed_loss_percent) > history.capacity do
      %__MODULE__{
        history
        | loss_percent: tl(pushed_loss_percent),
          median_milliseconds: tl(pushed_median_milliseconds),
          complete_since_start: false
      }
    else
      %__MODULE__{history | loss_percent: pushed_loss_percent, median_milliseconds: pushed_median_milliseconds}
    end
  end

  @doc """
  Empties the history after a gap in measuring. The gap is a sleep of the
  computer, a long stop of the daemon or a failed round of the probe.
  Therefore, rounds from before and after the gap are never part of the
  same alert. The emptied history is no longer complete since the start
  of measuring. Patterns with `==S` cannot match until the measuring of
  the target starts again from its first round.
  """
  @spec restart_after_gap(t()) :: t()
  def restart_after_gap(%__MODULE__{} = history) do
    %__MODULE__{history | loss_percent: [], median_milliseconds: [], complete_since_start: false}
  end

  @doc """
  Returns the history with a new capacity after a configuration reload.
  The oldest rounds are removed when the history has more rounds than the
  new capacity. The history is then no longer complete since the start of
  measuring.
  """
  @spec with_capacity(t(), pos_integer()) :: t()
  def with_capacity(%__MODULE__{} = history, capacity) when is_integer(capacity) and capacity >= 1 do
    dropped_rounds = max(size(history) - capacity, 0)

    %__MODULE__{
      history
      | capacity: capacity,
        loss_percent: Enum.drop(history.loss_percent, dropped_rounds),
        median_milliseconds: Enum.drop(history.median_milliseconds, dropped_rounds),
        complete_since_start: history.complete_since_start and dropped_rounds == 0
    }
  end

  @doc """
  Returns true when the history has room for rounds that were measured
  before its oldest round. These rounds are no longer in the history.
  Patterns that do not match the history could still match with their
  values. This state lasts from a gap in measuring until the history
  is full again.
  """
  @spec earlier_rounds_unknown?(t()) :: boolean()
  def earlier_rounds_unknown?(%__MODULE__{} = history) do
    not history.complete_since_start and size(history) < history.capacity
  end

  @doc """
  Returns the values that the worker compares with the pattern of an
  alert of the given type. These are the packet loss percentages for
  "loss" alerts and the median round-trip times for "rtt" alerts.
  """
  @spec values(t(), String.t()) :: [number() | nil]
  def values(%__MODULE__{} = history, "loss") do
    history.loss_percent
  end

  def values(%__MODULE__{} = history, "rtt") do
    history.median_milliseconds
  end

  @doc "Returns the number of rounds in the history."
  @spec size(t()) :: non_neg_integer()
  def size(%__MODULE__{} = history) do
    length(history.loss_percent)
  end
end
