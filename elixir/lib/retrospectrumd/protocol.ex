defmodule Retrospectrumd.Protocol do
  @moduledoc """
  This module and the structs under `Retrospectrumd.Protocol` decode the
  results of the Go worker (docs/PROTOCOL.md). Each kind of JSON object
  that the daemon receives from the worker has a struct under
  `Retrospectrumd.Protocol` with the same fields under the same names.
  The `from_json/1` function of each struct builds the struct from the
  decoded JSON. `from_json/1` raises an `ArgumentError` with the name of
  the field when a field is missing or has the wrong shape.
  `decode_result/3` converts this exception to an error value.

  All keys of these structs are enforced, because the worker writes all
  fields. The JSON encoder of Go writes slices that the worker never
  appended to as `null`. `fetch_list!/3` decodes these values as `[]`.

  Requests to the worker are maps, built in `Retrospectrumd.Worker`.
  """
  alias Retrospectrumd.Worker

  @typedoc "The type describes JSON objects as `Retrospectrumd.Json.decode/1` returns them."
  @type json_object :: %{optional(String.t()) => term()}

  @doc """
  Decodes a worker result with `from_json`, the `from_json/1` function of
  a struct. The return value is an error of kind "malformed_result" when
  `from_json` raises an `ArgumentError`. The message of this error
  contains the names of the operation and the field. Errors from the
  worker are returned unchanged.
  """
  @spec decode_result({:ok, term()} | {:error, Worker.error()}, String.t(), (term() -> decoded)) ::
          {:ok, decoded} | {:error, Worker.error()}
        when decoded: term()
  def decode_result({:ok, json}, operation, from_json) do
    {:ok, from_json.(json)}
  rescue
    error in ArgumentError ->
      message = "the worker's #{operation} result is malformed: #{Exception.message(error)}"
      {:error, %{kind: "malformed_result", message: message}}
  end

  def decode_result({:error, error}, _operation, _from_json) do
    {:error, error}
  end

  @doc """
  Returns the value of a field of a JSON object for the `from_json/1`
  function of `struct_module`. Raises an `ArgumentError` when the field is
  missing or `json` is not an object.
  """
  @spec fetch!(term(), String.t(), module()) :: term()
  def fetch!(json, field, struct_module) when is_map(json) do
    case Map.fetch(json, field) do
      {:ok, value} ->
        value

      :error ->
        raise ArgumentError, "the field #{inspect(field)} of #{inspect(struct_module)} is missing"
    end
  end

  def fetch!(_json, _field, struct_module) do
    raise ArgumentError, "#{inspect(struct_module)} is not a JSON object"
  end

  @doc """
  Returns the value of a list field like `fetch!/3`, with `null` decoded
  as the empty list. Raises an `ArgumentError` when the value is not a
  list.
  """
  @spec fetch_list!(term(), String.t(), module()) :: list()
  def fetch_list!(json, field, struct_module) do
    case fetch!(json, field, struct_module) do
      nil ->
        []

      list when is_list(list) ->
        list

      _other ->
        raise ArgumentError, "the field #{inspect(field)} of #{inspect(struct_module)} is not a list"
    end
  end
end
