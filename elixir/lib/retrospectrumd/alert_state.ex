defmodule Retrospectrumd.AlertState do
  @moduledoc """
  This module computes the state of an alert after a new evaluation of its
  pattern. The daemon sends one notification when an edge-triggered alert
  is raised and another when it is cleared. It sends a notification for
  other alerts after each round in which the pattern matches, as
  SmokePing does.

  The outcome of an evaluation is undecided when the history has a gap and
  the unknown rounds before the gap could still make the pattern match.
  Such gaps occur after the computer slept, after the daemon was stopped
  and after a failed round. An undecided evaluation does not change the
  state of the alert. Otherwise, the daemon would clear active alerts
  after a sleep only because their histories are short. It would raise
  them again a few rounds later.
  """

  @type transition :: :raised | :cleared | :matched

  @typedoc """
  The outcome of comparing an alert pattern with a history is one of these
  values. `:undecided` means that the unknown rounds before the history
  could still make the pattern match.
  """
  @type pattern_outcome :: :matches | :does_not_match | :undecided

  @doc """
  Computes the outcome of an evaluation from the two booleans in the
  answer of the worker. `pattern_matches` is true when the pattern matches
  the history. `could_match_with_earlier_rounds` is true when the unknown
  rounds before the history could make the pattern match.
  """
  @spec pattern_outcome(boolean(), boolean()) :: pattern_outcome()
  def pattern_outcome(pattern_matches, could_match_with_earlier_rounds)

  def pattern_outcome(true, _could_match_with_earlier_rounds) do
    :matches
  end

  def pattern_outcome(false, true) do
    :undecided
  end

  def pattern_outcome(false, false) do
    :does_not_match
  end

  @doc """
  Returns the state of the alert after an evaluation of its pattern (true
  when the alert is active), together with the notifications to send.
  `was_active` is the state of the alert before the evaluation that
  produced `pattern_outcome`.
  """
  @spec evaluate(boolean(), pattern_outcome(), boolean()) :: {boolean(), [transition()]}
  def evaluate(was_active, pattern_outcome, edge_triggered)

  def evaluate(was_active, :undecided, _edge_triggered) do
    {was_active, []}
  end

  def evaluate(false, :matches, true) do
    {true, [:raised]}
  end

  def evaluate(true, :does_not_match, true) do
    {false, [:cleared]}
  end

  def evaluate(true, :matches, true) do
    {true, []}
  end

  def evaluate(false, :does_not_match, true) do
    {false, []}
  end

  def evaluate(_was_active, :matches, false) do
    {true, [:matched]}
  end

  def evaluate(_was_active, :does_not_match, false) do
    {false, []}
  end
end
