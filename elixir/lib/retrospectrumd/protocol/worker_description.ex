defmodule Retrospectrumd.Protocol.WorkerDescription do
  @moduledoc """
  The struct contains the result of `worker.describe`. The result consists
  of the version of the worker and the platform that it runs on. The
  daemon writes these values into its `daemon_started` event.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [:worker_version, :operating_system, :architecture]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          worker_version: String.t(),
          operating_system: String.t(),
          architecture: String.t()
        }

  @doc "Decodes the result of `worker.describe`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      worker_version: Protocol.fetch!(json, "worker_version", __MODULE__),
      operating_system: Protocol.fetch!(json, "operating_system", __MODULE__),
      architecture: Protocol.fetch!(json, "architecture", __MODULE__)
    }
  end
end
