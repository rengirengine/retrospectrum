defmodule Retrospectrumd.Notifier do
  @moduledoc """
  This module delivers notifications to their recipients.

    * The retrospectrum notifier app posts desktop notifications to the
      Notification Center of macOS when the app is installed. Otherwise,
      osascript posts them. The notify-send program displays them on
      other systems.
    * Alert programs are run with SmokePing's arguments.
    * Emails are sent with the sendmail program.

  Each delivery runs in its own task. This design prevents a slow mail
  server from delaying measuring. Programs that have not finished after
  60 seconds are killed (see `Retrospectrumd.ExternalProgram`).
  Therefore, their tasks always end. Failures are recorded as events.
  """
  alias Retrospectrumd.{Events, ExternalProgram, Notification}
  alias Retrospectrumd.Protocol.{MailSettings, Recipient}

  @delivery_timeout_milliseconds 60_000

  @doc """
  Delivers the notification to the recipients in the background, each in
  a task of `:task_supervisor`. The function passes the options
  `:timeout_milliseconds`, `:mail_directory` and `:notifier_program` to
  `deliver_to/4`. `:record_event` records failed deliveries and defaults
  to `Retrospectrumd.Events.record/3`. Tests replace it.
  """
  @spec deliver(Notification.t(), [Recipient.t()], MailSettings.t(), keyword()) :: :ok
  def deliver(%Notification{} = notification, recipients, mail_settings, options \\ []) do
    task_supervisor = Keyword.get(options, :task_supervisor, Retrospectrumd.TaskSupervisor)
    record_event = Keyword.get(options, :record_event, &Events.record/3)

    for recipient <- recipients do
      Task.Supervisor.start_child(task_supervisor, fn ->
        case deliver_to(notification, recipient, mail_settings, options) do
          :ok ->
            :ok

          {:error, message} ->
            record_event.(
              "notification_failed",
              "The notification \"#{Notification.title(notification)}\" could not be delivered to " <>
                "#{describe_recipient(recipient)}: #{message}.",
              %{
                alert_name: notification.alert_name,
                target_identifier: notification.target_identifier,
                recipient: Recipient.written_form(recipient)
              }
            )
        end
      end)
    end

    :ok
  end

  @doc """
  Delivers the notification to one recipient and waits for the result.

    * `:timeout_milliseconds` is the time that the program may run before
      it is killed (60 seconds by default).
    * `:mail_directory` is the directory for the message file that
      sendmail reads. The function creates it with permissions 0700. This
      mode prevents other users from reading the alerts. This option is
      required for email recipients.
    * `:notifier_program` is the program of the retrospectrum notifier
      app on macOS, or nil to use osascript.
    * `:environment` is a list of {name, value} pairs. The programs that
      deliver the notification receive these variables in addition to the
      environment of the daemon.
  """
  @spec deliver_to(Notification.t(), Recipient.t(), MailSettings.t(), keyword()) :: :ok | {:error, String.t()}
  def deliver_to(notification, recipient, mail_settings, options \\ [])

  def deliver_to(notification, %Recipient{recipient_kind: :desktop_notification}, _mail_settings, options) do
    timeout_milliseconds = Keyword.get(options, :timeout_milliseconds, @delivery_timeout_milliseconds)
    notifier_program = Keyword.get(options, :notifier_program)

    {program, arguments} =
      desktop_command(
        Notification.title(notification),
        Notification.short_text(notification),
        desktop_platform(platform(), notifier_program)
      )

    case System.find_executable(program) do
      nil ->
        {:error, describe_missing_desktop_program(program)}

      program_path ->
        ExternalProgram.run(program_path, arguments, "/dev/null", timeout_milliseconds, environment(options))
    end
  end

  def deliver_to(
        notification,
        %Recipient{recipient_kind: :program, program_path: program_path},
        _mail_settings,
        options
      ) do
    timeout_milliseconds = Keyword.get(options, :timeout_milliseconds, @delivery_timeout_milliseconds)
    arguments = Notification.program_arguments(notification)
    ExternalProgram.run(program_path, arguments, "/dev/null", timeout_milliseconds, environment(options))
  end

  def deliver_to(notification, %Recipient{recipient_kind: :email, email_address: email_address}, mail_settings, options) do
    timeout_milliseconds = Keyword.get(options, :timeout_milliseconds, @delivery_timeout_milliseconds)
    message = Notification.email_message(notification, sender(mail_settings), email_address)

    case Keyword.get(options, :mail_directory) do
      nil ->
        {:error, "the daemon does not have a state directory for the message file"}

      mail_directory ->
        sendmail(mail_settings.sendmail_program, message, mail_directory, timeout_milliseconds, environment(options))
    end
  end

  @doc """
  Returns the command that displays a desktop notification. The command
  is the notifier app (`{:macos_app, program}`) or osascript (`:macos`) on
  macOS. It is notify-send (`:other`) on other systems.
  """
  @spec desktop_command(String.t(), String.t(), :macos | {:macos_app, String.t()} | :other) ::
          {String.t(), [String.t()]}
  def desktop_command(title, text, {:macos_app, notifier_program}) do
    {notifier_program, ["--title", title, "--text", text]}
  end

  def desktop_command(title, text, :macos) do
    {"/usr/bin/osascript",
     ["-e", "display notification #{applescript_string(text)} with title #{applescript_string(title)}"]}
  end

  def desktop_command(title, text, :other) do
    {"notify-send", ["--app-name=retrospectrum", title, text]}
  end

  @doc """
  Describes a recipient for an event, as "the desktop", the email address
  or "the program /usr/local/bin/page-me". Paths in the home directory
  start with `~`.
  """
  @spec describe_recipient(Recipient.t()) :: String.t()
  def describe_recipient(%Recipient{recipient_kind: :email, email_address: email_address}) do
    email_address
  end

  def describe_recipient(%Recipient{recipient_kind: :program, program_path: program_path}) do
    "the program " <> Events.describe_path(program_path)
  end

  def describe_recipient(%Recipient{recipient_kind: :desktop_notification}) do
    "the desktop"
  end

  @doc "Quotes a string as an AppleScript string literal, with quotes, backslashes and line breaks escaped."
  @spec applescript_string(String.t()) :: String.t()
  def applescript_string(text) do
    escaped =
      text
      |> String.replace("\\", "\\\\")
      |> String.replace("\"", "\\\"")
      |> String.replace("\r", "\\r")
      |> String.replace("\n", "\\n")

    "\"" <> escaped <> "\""
  end

  # ------------------------------------------------------------ internals

  defp environment(options) do
    Keyword.get(options, :environment, [])
  end

  # notify-send is part of libnotify. Debian and Ubuntu package it as
  # libnotify-bin.
  defp describe_missing_desktop_program("notify-send") do
    "notify-send is not installed (install the package libnotify-bin on Debian and Ubuntu, or libnotify on other systems)"
  end

  defp describe_missing_desktop_program(program) do
    "#{program} is not installed"
  end

  defp platform do
    case :os.type() do
      {:unix, :darwin} -> :macos
      _ -> :other
    end
  end

  # osascript posts its notifications under the name of Script Editor.
  # The notifier app has its own name and icon. Therefore, the daemon uses
  # the app when it is installed.
  defp desktop_platform(:macos, nil) do
    :macos
  end

  defp desktop_platform(:macos, notifier_program) do
    if File.regular?(notifier_program) do
      {:macos_app, notifier_program}
    else
      :macos
    end
  end

  defp desktop_platform(:other, _notifier_program) do
    :other
  end

  defp sendmail(sendmail_program, message, mail_directory, timeout_milliseconds, environment) do
    {program_path, failure_hint} =
      if sendmail_program == "" do
        {"/usr/sbin/sendmail", " (set sendmail in *** General *** to the full path of a program such as msmtp)"}
      else
        {sendmail_program, ""}
      end

    message_path = Path.join(mail_directory, "message-#{System.unique_integer([:positive])}.txt")

    case write_private_file(mail_directory, message_path, message) do
      :ok ->
        try do
          run_sendmail(program_path, failure_hint, message_path, timeout_milliseconds, environment)
        after
          File.rm(message_path)
        end

      {:error, reason} ->
        {:error, "cannot write the message to #{message_path}: #{:file.format_error(reason)}"}
    end
  end

  # The option -t makes sendmail read the recipients from the headers. The
  # option -i keeps a line with a single dot from ending the message. The
  # error message of a failure ends with `failure_hint`. The hint for the
  # default program names the sendmail setting, because the default
  # program often fails on laptops. It requires a configured mail server.
  defp run_sendmail(program_path, failure_hint, message_path, timeout_milliseconds, environment) do
    case ExternalProgram.run(program_path, ["-t", "-i"], message_path, timeout_milliseconds, environment) do
      :ok ->
        :ok

      {:error, message} ->
        {:error, message <> failure_hint}
    end
  end

  # Writes a file that only this user may read. Only this user may open
  # the directory of the file. The function creates the file exclusively.
  # Therefore, it never writes to an existing file or through a link at
  # the path.
  defp write_private_file(directory, path, content) do
    with :ok <- File.mkdir_p(directory),
         :ok <- File.chmod(directory, 0o700),
         {:ok, file} <- File.open(path, [:write, :exclusive, :binary]) do
      try do
        with :ok <- File.chmod(path, 0o600) do
          IO.binwrite(file, content)
        end
      after
        File.close(file)
      end
    end
  end

  defp sender(mail_settings) do
    case mail_settings.sender do
      "" ->
        {:ok, hostname} = :inet.gethostname()
        "retrospectrum@#{hostname}"

      sender ->
        sender
    end
  end
end
