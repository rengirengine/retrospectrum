defmodule Retrospectrumd.Protocol.Target do
  @moduledoc """
  The struct describes a measured target of the loaded configuration.
  The notifications of its alerts are sent to the recipients of each alert
  and to `additional_recipients`. These additional recipients come from
  the `alertee` setting of the configuration.
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.Recipient

  @enforce_keys [
    :target_identifier,
    :host,
    :probe_name,
    :alert_names,
    :additional_recipients
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          target_identifier: String.t(),
          host: String.t(),
          probe_name: String.t(),
          alert_names: [String.t()],
          additional_recipients: [Recipient.t()]
        }

  @doc "Decodes a target as the worker writes it."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    additional_recipients = Protocol.fetch_list!(json, "additional_recipients", __MODULE__)

    %__MODULE__{
      target_identifier: Protocol.fetch!(json, "target_identifier", __MODULE__),
      host: Protocol.fetch!(json, "host", __MODULE__),
      probe_name: Protocol.fetch!(json, "probe_name", __MODULE__),
      alert_names: Protocol.fetch_list!(json, "alert_names", __MODULE__),
      additional_recipients: Enum.map(additional_recipients, &Recipient.from_json/1)
    }
  end
end
