defmodule Retrospectrumd.Protocol.MailSettings do
  @moduledoc """
  The struct contains the settings for email notifications. The daemon
  sends these notifications with the sendmail program. Settings that are
  missing from the configuration are empty strings.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [:sender, :sendmail_program]
  defstruct @enforce_keys

  @type t :: %__MODULE__{
          sender: String.t(),
          sendmail_program: String.t()
        }

  @doc "Decodes the mail settings as the worker writes them."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    %__MODULE__{
      sender: Protocol.fetch!(json, "sender", __MODULE__),
      sendmail_program: Protocol.fetch!(json, "sendmail_program", __MODULE__)
    }
  end
end
