defmodule Retrospectrumd.Schedule do
  @moduledoc """
  This module computes the start times of rounds. The rounds of a probe
  start once per step at a fixed offset within the step, as in SmokePing.
  For example, an offset of "50%" in a 300-second step is 150
  seconds. The functions are pure and take times in Unix seconds.
  """

  @doc """
  Returns the offset in seconds at which rounds start in each step. The
  offset "random" is `random_integer.(step_seconds) - 1`.
  `random_integer` must return a number from 1 to `step_seconds`, as
  `:rand.uniform/1` does.
  """
  @spec offset_seconds(String.t(), pos_integer(), (pos_integer() -> pos_integer())) :: non_neg_integer()
  def offset_seconds("random", step_seconds, random_integer) do
    random_integer.(step_seconds) - 1
  end

  def offset_seconds(percentage, step_seconds, _random_integer) do
    case Integer.parse(percentage) do
      {percent, "%"} when percent in 0..100 -> rem(div(step_seconds * percent, 100), step_seconds)
      _ -> raise ArgumentError, "offset #{inspect(percentage)} is neither \"random\" nor a percentage from 0% to 100%"
    end
  end

  @doc """
  Returns the first round start at or after `now_unix_seconds`. This start
  is the smallest time that is at least `now_unix_seconds` and congruent to
  the offset modulo the step.
  """
  @spec next_start(integer(), pos_integer(), non_neg_integer()) :: integer()
  def next_start(now_unix_seconds, step_seconds, offset_seconds) do
    aligned_unix_seconds =
      Integer.floor_div(now_unix_seconds - offset_seconds, step_seconds) * step_seconds + offset_seconds

    if aligned_unix_seconds >= now_unix_seconds do
      aligned_unix_seconds
    else
      aligned_unix_seconds + step_seconds
    end
  end

  @doc """
  Returns the action for a timer that expires at `now_unix_seconds` for a
  round planned at `planned_unix_seconds`.

    * `:wait` when it is too early. Timers can expire before the planned
      time because the runner limits their length.
    * `:run` when the round is on time, or late but still in the first
      half of its step.
    * `{:skip, missed_rounds, next_planned}` when the round is too late
      because the computer slept or the daemon was stopped. The runner
      then skips `missed_rounds` planned starts until the next round at
      `next_planned`.
  """
  @spec decide(integer(), integer(), pos_integer()) :: :wait | :run | {:skip, pos_integer(), integer()}
  def decide(now_unix_seconds, planned_unix_seconds, step_seconds) do
    cond do
      now_unix_seconds < planned_unix_seconds ->
        :wait

      now_unix_seconds - planned_unix_seconds <= max(div(step_seconds, 2), 1) ->
        :run

      true ->
        offset_seconds = Integer.mod(planned_unix_seconds, step_seconds)
        next_planned_unix_seconds = next_start(now_unix_seconds, step_seconds, offset_seconds)
        missed_rounds = div(next_planned_unix_seconds - planned_unix_seconds, step_seconds)
        {:skip, missed_rounds, next_planned_unix_seconds}
    end
  end
end
