defmodule Retrospectrumd.Protocol.LoadedConfiguration do
  @moduledoc """
  The struct contains the result of `configuration.load`. This result is
  the configuration as the worker loaded it.
  """
  alias Retrospectrumd.Protocol
  alias Retrospectrumd.Protocol.{Alert, MailSettings, Probe, Target}

  @enforce_keys [
    :configuration_path,
    :warnings,
    :probes,
    :targets,
    :alerts,
    :mail
  ]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          configuration_path: String.t(),
          warnings: [String.t()],
          probes: [Probe.t()],
          targets: [Target.t()],
          alerts: [Alert.t()],
          mail: MailSettings.t()
        }

  @doc "Decodes the result of `configuration.load`."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    probes = Protocol.fetch_list!(json, "probes", __MODULE__)
    targets = Protocol.fetch_list!(json, "targets", __MODULE__)
    alerts = Protocol.fetch_list!(json, "alerts", __MODULE__)
    mail = Protocol.fetch!(json, "mail", __MODULE__)

    %__MODULE__{
      configuration_path: Protocol.fetch!(json, "configuration_path", __MODULE__),
      warnings: Protocol.fetch_list!(json, "warnings", __MODULE__),
      probes: Enum.map(probes, &Probe.from_json/1),
      targets: Enum.map(targets, &Target.from_json/1),
      alerts: Enum.map(alerts, &Alert.from_json/1),
      mail: MailSettings.from_json(mail)
    }
  end
end
