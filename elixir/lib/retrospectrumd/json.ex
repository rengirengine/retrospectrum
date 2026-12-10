defmodule Retrospectrumd.Json do
  @moduledoc """
  This module encodes and decodes JSON with the `:json` module of
  Erlang/OTP 27 and converts Elixir's `nil` to JSON `null` in both
  directions. `:json` by itself writes `nil` as the string "nil" and reads
  `null` as the atom `:null`.
  """

  if not Code.ensure_loaded?(:json) do
    raise "the :json module is missing (Erlang/OTP 27 or newer is required)"
  end

  @doc """
  Encodes maps with atom or string keys, lists, strings, numbers,
  booleans and nil. Other atoms are encoded as strings. The function
  raises an `ArgumentError` for structs. Callers convert structs to maps
  first to choose the fields in the output explicitly.
  """
  @spec encode!(term()) :: String.t()
  def encode!(term) do
    term |> to_json_term() |> :json.encode() |> IO.iodata_to_binary()
  end

  @doc "Decodes JSON text into maps with string keys for objects and nil for null."
  @spec decode(String.t()) :: {:ok, term()} | {:error, String.t()}
  def decode(text) when is_binary(text) do
    {:ok, text |> :json.decode() |> from_json_term()}
  rescue
    error -> {:error, "not valid JSON (#{Exception.message(error)})"}
  end

  # ------------------------------------------------------------ internals

  defp to_json_term(nil) do
    :null
  end

  defp to_json_term(value) when is_boolean(value) or is_number(value) or is_binary(value) do
    value
  end

  defp to_json_term(value) when is_atom(value) do
    Atom.to_string(value)
  end

  defp to_json_term(list) when is_list(list) do
    Enum.map(list, &to_json_term/1)
  end

  defp to_json_term(%module{}) do
    raise ArgumentError, "cannot write a #{inspect(module)} as JSON (convert it to a map first)"
  end

  defp to_json_term(map) when is_map(map) do
    Map.new(map, fn {key, value} -> {json_key(key), to_json_term(value)} end)
  end

  defp json_key(key) when is_binary(key) do
    key
  end

  defp json_key(key) when is_atom(key) do
    Atom.to_string(key)
  end

  defp from_json_term(:null) do
    nil
  end

  defp from_json_term(list) when is_list(list) do
    Enum.map(list, &from_json_term/1)
  end

  defp from_json_term(map) when is_map(map) do
    Map.new(map, fn {key, value} -> {key, from_json_term(value)} end)
  end

  defp from_json_term(value) do
    value
  end
end
