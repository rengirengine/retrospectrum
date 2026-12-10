defmodule Retrospectrumd.Suggest do
  @moduledoc """
  This module finds the words that users probably meant when they made a
  typo, for the error messages of the API. It applies the rule of the Go
  package `internal/suggest`. Therefore, the daemon and `retro` suggest
  the same word for the same typo.

  The distance between two words is the optimal string alignment
  distance. It counts insertions, deletions, substitutions and swaps of
  two adjacent characters as one edit each. A candidate is suggested when
  its distance to the typed word, ignoring case, is below 3 and below the
  length of the typed word. The first of several equally close candidates
  is chosen.
  """

  @suggestion_distance_limit 3

  @doc ~S"""
  Returns ` (did you mean "CANDIDATE"?)` for the candidate closest to
  `word`, or an empty string when none of the candidates is close enough.
  """
  @spec did_you_mean(String.t(), [String.t()]) :: String.t()
  def did_you_mean(word, candidates) do
    lower_case_word = String.downcase(word)

    {best_candidate, _best_distance} =
      Enum.reduce(candidates, {nil, @suggestion_distance_limit}, fn candidate, {best_candidate, best_distance} ->
        distance = edit_distance(lower_case_word, String.downcase(candidate))

        if distance < best_distance and distance < String.length(word) do
          {candidate, distance}
        else
          {best_candidate, best_distance}
        end
      end)

    case best_candidate do
      nil -> ""
      candidate -> " (did you mean #{inspect(candidate)}?)"
    end
  end

  @doc """
  Returns the optimal string alignment distance between two words. The
  function compares graphemes, whereas the Go package compares bytes. The
  two agree on the ASCII names of alerts and targets.
  """
  @spec edit_distance(String.t(), String.t()) :: non_neg_integer()
  def edit_distance(first, second) do
    first_letters = first |> String.graphemes() |> List.to_tuple()
    second_letters = second |> String.graphemes() |> List.to_tuple()
    first_length = tuple_size(first_letters)
    second_length = tuple_size(second_letters)

    first_row = Map.new(0..second_length, fn j -> {{0, j}, j} end)

    distances =
      Enum.reduce(1..first_length//1, first_row, fn i, distances ->
        Enum.reduce(0..second_length, distances, fn j, row_distances ->
          Map.put(row_distances, {i, j}, distance_at(row_distances, first_letters, second_letters, i, j))
        end)
      end)

    Map.fetch!(distances, {first_length, second_length})
  end

  # ------------------------------------------------------------ internals

  defp distance_at(_distances, _first_letters, _second_letters, i, 0) do
    i
  end

  defp distance_at(distances, first_letters, second_letters, i, j) do
    first_letter = elem(first_letters, i - 1)
    second_letter = elem(second_letters, j - 1)

    substitution_cost =
      if first_letter == second_letter do
        0
      else
        1
      end

    best =
      Enum.min([
        Map.fetch!(distances, {i - 1, j}) + 1,
        Map.fetch!(distances, {i, j - 1}) + 1,
        Map.fetch!(distances, {i - 1, j - 1}) + substitution_cost
      ])

    swapped =
      i > 1 and j > 1 and first_letter == elem(second_letters, j - 2) and
        elem(first_letters, i - 2) == second_letter

    if swapped do
      min(best, Map.fetch!(distances, {i - 2, j - 2}) + 1)
    else
      best
    end
  end
end
