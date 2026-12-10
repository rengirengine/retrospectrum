defmodule Retrospectrumd.Protocol.Recipient do
  @moduledoc """
  The struct describes a recipient of the notifications of an alert. The
  recipient is a desktop notification, an email address or a program.
  The fields that do not apply to its kind are empty strings.
  """
  alias Retrospectrumd.Protocol

  @enforce_keys [:recipient_kind, :email_address, :program_path]
  defstruct @enforce_keys

  @type recipient_kind :: :desktop_notification | :email | :program

  @type t :: %__MODULE__{
          recipient_kind: recipient_kind(),
          email_address: String.t(),
          program_path: String.t()
        }

  @recipient_kinds_by_name %{
    "desktop_notification" => :desktop_notification,
    "email" => :email,
    "program" => :program
  }

  @doc "Decodes a recipient as the worker writes it, and raises an `ArgumentError` for an unknown kind."
  @spec from_json(Protocol.json_object()) :: t()
  def from_json(json) do
    recipient_kind_name = Protocol.fetch!(json, "recipient_kind", __MODULE__)

    %__MODULE__{
      recipient_kind: recipient_kind!(recipient_kind_name),
      email_address: Protocol.fetch!(json, "email_address", __MODULE__),
      program_path: Protocol.fetch!(json, "program_path", __MODULE__)
    }
  end

  @doc """
  Returns the recipient as the configuration writes it: "notification",
  the email address, or "|" followed by the path of the program. Events
  and the answers of the API contain this form.
  """
  @spec written_form(t()) :: String.t()
  def written_form(%__MODULE__{recipient_kind: :desktop_notification}) do
    "notification"
  end

  def written_form(%__MODULE__{recipient_kind: :email, email_address: email_address}) do
    email_address
  end

  def written_form(%__MODULE__{recipient_kind: :program, program_path: program_path}) do
    "|" <> program_path
  end

  # ------------------------------------------------------------ internals

  defp recipient_kind!(recipient_kind_name) do
    case Map.fetch(@recipient_kinds_by_name, recipient_kind_name) do
      {:ok, recipient_kind} ->
        recipient_kind

      :error ->
        raise ArgumentError,
              "the field \"recipient_kind\" of #{inspect(__MODULE__)} is #{inspect(recipient_kind_name)} " <>
                "instead of desktop_notification, email or program"
    end
  end
end
