defmodule Retrospectrumd.NotificationTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.{Clock, Notification}

  def notification(changes \\ []) do
    struct!(
      %Notification{
        alert_name: "packetloss",
        alert_type: "loss",
        transition: :raised,
        target_identifier: "Internet.Cloudflare",
        host: "1.1.1.1",
        pattern: ">0%,*12*,>0%",
        pattern_explanation:
          "The pattern matches when the most recent rounds, from oldest to newest, are a round with packet loss " <>
            "above 0%, then up to 12 rounds with any value, then the latest round with packet loss above 0%.",
        comment: "loss twice within an hour",
        loss_percent_history: [0.0, 5.0, nil, 15.0],
        median_milliseconds_history: [12.04, 13.5, nil, 0.25],
        occurred_at_unix_seconds: 1_700_000_100,
        edge_triggered: true
      },
      changes
    )
  end

  test "programs get SmokePing's arguments, with 1 or 0 for edge-triggered alerts" do
    assert Notification.program_arguments(notification()) ==
             ["packetloss", "Internet.Cloudflare", "loss: 0%, 5%, U, 15%", "rtt: 12ms, 14ms, U, 0ms", "1.1.1.1", "1"]

    assert List.last(Notification.program_arguments(notification(transition: :cleared))) == "0"
    assert length(Notification.program_arguments(notification(edge_triggered: false, transition: :matched))) == 5
  end

  test "people get a title, a one-line text and a full text with units" do
    assert Notification.title(notification()) == "packetloss triggered on Internet.Cloudflare"

    assert Notification.short_text(notification()) ==
             "15% packet loss to 1.1.1.1."

    assert Notification.short_text(notification(transition: :cleared, loss_percent_history: [15.0, 0.0])) ==
             "0% packet loss to 1.1.1.1."

    assert Notification.short_text(notification(loss_percent_history: [nil])) == "No packet loss reading for 1.1.1.1."

    assert Notification.short_text(notification(alert_type: "rtt")) ==
             "Median round-trip time to 1.1.1.1 was 0.250 ms."

    assert Notification.short_text(notification(alert_type: "rtt", median_milliseconds_history: [nil])) ==
             "No round-trip time reading for 1.1.1.1."

    no_replies = notification(alert_type: "rtt", median_milliseconds_history: [nil], loss_percent_history: [100.0])
    assert Notification.short_text(no_replies) == "No replies from 1.1.1.1."

    assert Notification.event_description(notification()) ==
             "packetloss triggered on Internet.Cloudflare. 15% packet loss to 1.1.1.1."

    assert Notification.event_description(notification(transition: :matched, edge_triggered: false)) ==
             "packetloss matched on Internet.Cloudflare. 15% packet loss to 1.1.1.1."

    text = Notification.long_text(notification())
    assert text =~ "Packet loss pattern: >0%,*12*,>0%\n" <> notification().pattern_explanation
    assert text =~ "Recent rounds (oldest first)\nPacket loss: 0%, 5%, unknown, 15%"
    assert text =~ "Median round-trip time: 12.0 ms, 13.5 ms, unknown, 0.250 ms"
    assert text =~ "Comment: loss twice within an hour"
    assert text =~ "Time: #{Clock.local_time(1_700_000_100)}"
    refute Notification.long_text(notification(comment: "")) =~ "Comment:"
  end

  test "the address of the router follows _gateway" do
    gateway = notification(target_identifier: "Local.Gateway", host: "_gateway", probed_address: "192.168.1.1")

    assert Notification.short_text(gateway) ==
             "15% packet loss to _gateway (192.168.1.1)."

    assert Notification.long_text(gateway) =~ "15% packet loss to _gateway (192.168.1.1)."

    # The address is unknown before the first round of the daemon.
    assert Notification.short_text(%{gateway | probed_address: nil}) == "15% packet loss to _gateway."

    # Other targets keep their host alone, because the address rarely
    # differs from it in an interesting way.
    assert Notification.short_text(notification(probed_address: "192.0.2.1")) == "15% packet loss to 1.1.1.1."
  end

  test "a cleared notification states how long the alert was active" do
    cleared = notification(transition: :cleared, active_since_unix_seconds: 1_700_000_100 - 4320)

    assert Notification.short_text(cleared) ==
             "15% packet loss to 1.1.1.1. Active for 1 h 12 min."

    assert Notification.long_text(cleared) =~ "Active for 1 h 12 min."

    assert Notification.event_description(cleared) ==
             "packetloss cleared on Internet.Cloudflare. 15% packet loss to 1.1.1.1. Active for 1 h 12 min."

    # Alerts restored from an older state file have an unknown start.
    refute Notification.short_text(notification(transition: :cleared)) =~ "Active for"
  end

  test "the texts state that a reload removed the alert, or that the notification is a test" do
    removed = notification(transition: :cleared, removed_from_configuration: true)

    assert Notification.short_text(removed) ==
             "The configuration no longer uses this alert for 1.1.1.1."

    assert Notification.long_text(removed) =~ "The configuration no longer uses this alert for 1.1.1.1."

    test_notification = notification(test: true, loss_percent_history: [], median_milliseconds_history: [])
    assert Notification.title(test_notification) == "Delivery test for packetloss on Internet.Cloudflare"

    assert Notification.short_text(test_notification) ==
             "This test leaves alerts for 1.1.1.1 unchanged."

    assert Notification.long_text(test_notification) =~ "This test leaves alerts for 1.1.1.1 unchanged."
    assert Notification.long_text(test_notification) =~ "No recent rounds."

    assert Notification.email_message(test_notification, "retrospectrum@laptop", "ops@example.org") =~
             "Subject: [retrospectrum] Delivery test for packetloss on Internet.Cloudflare\r\n"
  end

  test "a mail message has headers and CRLF line ends" do
    message = Notification.email_message(notification(), "retrospectrum@laptop", "ops@example.org")

    assert message =~
             "From: retrospectrum <retrospectrum@laptop>\r\nTo: ops@example.org\r\nSubject: [retrospectrum] packetloss triggered on Internet.Cloudflare\r\n"

    assert message =~ "Date: Tue, 14 Nov 2023 22:15:00 +0000\r\n"
    assert message =~ "\r\n\r\n15% packet loss to 1.1.1.1.\r\n"
    assert String.ends_with?(message, "\r\n")
    refute message =~ ~r/[^\r]\n/
  end

  test "milliseconds and percentages are rounded for display" do
    assert Notification.milliseconds(0.0523) == "0.052 ms"
    assert Notification.milliseconds(1.234) == "1.23 ms"
    assert Notification.milliseconds(123) == "123.0 ms"
    assert Notification.percent(5) == "5%"
    assert Notification.percent(33.3333) == "33.3%"
    assert Notification.percent(100.0) == "100%"
    assert Notification.percent(0) == "0%"
  end
end

defmodule Retrospectrumd.NotifierTest do
  use ExUnit.Case, async: true
  alias Retrospectrumd.{ExternalProgram, Notification, Notifier, NotificationTest}
  alias Retrospectrumd.Protocol.{MailSettings, Recipient}

  # The mail settings are not used for program recipients and desktop notifications.
  @unused_mail_settings %MailSettings{sender: "", sendmail_program: ""}

  defp program_recipient(program_path) do
    %Recipient{recipient_kind: :program, email_address: "", program_path: program_path}
  end

  @moduletag :tmp_dir

  defp script(dir, name, body) do
    path = Path.join(dir, name)
    File.write!(path, "#!/bin/sh\n" <> body)
    File.chmod!(path, 0o755)
    path
  end

  test "a program recipient is run with SmokePing's arguments", %{tmp_dir: dir} do
    output = Path.join(dir, "arguments")
    program = script(dir, "hook", ~s(for a in "$@"; do printf '%s\\n' "$a"; done > "#{output}"\n))
    notification = NotificationTest.notification()

    assert Notifier.deliver_to(notification, program_recipient(program), @unused_mail_settings) == :ok
    assert File.read!(output) |> String.split("\n", trim: true) == Notification.program_arguments(notification)
  end

  test "a failing or missing program is an explicit error", %{tmp_dir: dir} do
    failing = script(dir, "fails", "echo broken >&2\nexit 3\n")
    notification = NotificationTest.notification()

    assert {:error, message} =
             Notifier.deliver_to(notification, program_recipient(failing), @unused_mail_settings)

    assert message =~ ~s(exited with status 3 and printed "broken")

    quiet = script(dir, "quiet", "exit 4\n")

    assert {:error, message} =
             Notifier.deliver_to(notification, program_recipient(quiet), @unused_mail_settings)

    assert String.ends_with?(message, "exited with status 4")

    missing = Path.join(dir, "nothing-here")

    assert {:error, "cannot run " <> _} =
             Notifier.deliver_to(notification, program_recipient(missing), @unused_mail_settings)
  end

  test "mail goes through the sendmail program", %{tmp_dir: dir} do
    captured = Path.join(dir, "mail")
    mail_directory = Path.join(dir, "outgoing-mail")

    sendmail =
      script(dir, "sendmail", """
      printf '%s\\n' "$*" > "#{captured}.arguments"
      ls -ld "#{mail_directory}" > "#{captured}.directory"
      ls -l "#{mail_directory}" > "#{captured}.files"
      cat > "#{captured}"
      """)

    settings = %MailSettings{sender: "retrospectrum@test", sendmail_program: sendmail}

    recipient = %Recipient{recipient_kind: :email, email_address: "ops@example.org", program_path: ""}

    assert Notifier.deliver_to(NotificationTest.notification(), recipient, settings, mail_directory: mail_directory) ==
             :ok

    assert File.read!(captured <> ".arguments") == "-t -i\n"
    assert File.read!(captured) =~ "To: ops@example.org\r\n"

    # Only this user can open the mail directory and read the message
    # file. The file stays in the directory until sendmail has read it.
    assert File.read!(captured <> ".directory") =~ ~r/^drwx------/
    # macOS appends `@` or `+` to the mode for extended attributes and ACLs.
    assert File.read!(captured <> ".files") =~ ~r/^-rw-------[@+.]? .*message-\d+\.txt$/m
    assert File.ls!(mail_directory) == []
  end

  test "mail without a state directory is an explicit error" do
    recipient = %Recipient{recipient_kind: :email, email_address: "ops@example.org", program_path: ""}
    settings = %MailSettings{sender: "retrospectrum@test", sendmail_program: "/bin/true"}

    assert {:error, "sending mail requires a daemon state directory"} =
             Notifier.deliver_to(NotificationTest.notification(), recipient, settings)
  end

  test "a program that hangs is killed after the timeout, with the processes it started", %{tmp_dir: dir} do
    started = Path.join(dir, "started")
    # The script starts a child and writes both process ids. Then it waits,
    # as msmtp waits for a mail server that does not answer.
    hanging = script(dir, "hangs", ~s(sleep 30 &\necho "$$ $!" > "#{started}"\nwait\n))

    started_at = System.monotonic_time(:millisecond)

    assert {:error, message} =
             Notifier.deliver_to(NotificationTest.notification(), program_recipient(hanging), @unused_mail_settings,
               timeout_milliseconds: 500
             )

    assert System.monotonic_time(:millisecond) - started_at < 5_000
    assert message == "#{hanging} timed out after 500 ms"

    for os_pid <- started |> File.read!() |> String.split() do
      assert eventually(fn -> not process_alive?(os_pid) end), "process #{os_pid} still runs"
    end
  end

  test "a program that exits right after it starts is reported as finished, also when its port has closed",
       %{tmp_dir: dir} do
    quick = script(dir, "quick", "exit 0\n")
    test = self()

    {runner, _monitor} =
      spawn_monitor(fn ->
        receive do
          :start -> send(test, {:result, ExternalProgram.run(quick, [], "/dev/null", 5_000)})
        end
      end)

    # The runner links to the port when it opens the port. At that moment,
    # the test suspends the runner. The test resumes it after the program
    # has exited and the port has closed. The scheduler of a busy computer
    # can delay the runner in the same way.
    :erlang.trace(runner, true, [:procs])
    send(runner, :start)
    assert_receive {:trace, ^runner, :link, port} when is_port(port), 5_000
    :erlang.suspend_process(runner)
    assert eventually(fn -> Port.info(port) == nil end)
    :erlang.resume_process(runner)

    assert_receive {:result, :ok}, 5_000
  end

  test "a program gets an empty standard input instead of waiting on the daemon's pipe", %{tmp_dir: dir} do
    output = Path.join(dir, "stdin")
    reads_stdin = script(dir, "reads", ~s(cat > "#{output}"\n))

    assert Notifier.deliver_to(NotificationTest.notification(), program_recipient(reads_stdin), @unused_mail_settings,
             timeout_milliseconds: 5_000
           ) == :ok

    assert File.read!(output) == ""
  end

  test "background deliveries that hang end with their timeout and are recorded", %{tmp_dir: dir} do
    task_supervisor = start_supervised!({Task.Supervisor, name: :delivery_tasks})
    hanging = script(dir, "hangs", "exec sleep 30\n")
    test = self()

    Notifier.deliver(
      NotificationTest.notification(),
      [program_recipient(hanging), program_recipient(hanging)],
      @unused_mail_settings,
      task_supervisor: task_supervisor,
      timeout_milliseconds: 300,
      record_event: fn kind, description, details ->
        send(test, {:event, self(), kind, description, details})

        receive do
          :event_recorded -> :ok
        end
      end
    )

    workers =
      for _recipient <- 1..2 do
        assert_receive {:event, worker, "notification_failed", description, %{alert_name: "packetloss"}}, 5_000

        assert description =~
                 ~s(Couldn't send "packetloss triggered on Internet.Cloudflare" to the program )

        assert description =~ "#{hanging} timed out after 300 ms."
        worker
      end

    assert Enum.sort(Task.Supervisor.children(task_supervisor)) == Enum.sort(workers)
    Enum.each(workers, &send(&1, :event_recorded))
    assert eventually(fn -> Task.Supervisor.children(task_supervisor) == [] end)
  end

  test "the processes below a process are found through their parents" do
    parent_os_pids = [{1, 0}, {10, 1}, {11, 10}, {12, 11}, {13, 10}, {20, 1}]
    assert ExternalProgram.descendants(10, parent_os_pids) == [11, 13, 12]
    assert ExternalProgram.descendants(20, parent_os_pids) == []
  end

  test "the parent of a process is read from /proc/PID/stat, also when its name has parentheses" do
    assert ExternalProgram.parent_os_pid_from_proc_stat("4242 (msmtp) S 4240 4242 4240 0 -1 4194560 120") == 4240
    assert ExternalProgram.parent_os_pid_from_proc_stat("77 (a) b (c)) R 1 77 77 0 -1") == 1
    assert ExternalProgram.parent_os_pid_from_proc_stat("77 (sh) S") == nil
    assert ExternalProgram.parent_os_pid_from_proc_stat("") == nil
  end

  test "a timeout reads in seconds when it is whole seconds" do
    assert ExternalProgram.describe_timeout(60_000) == "60 s"
    assert ExternalProgram.describe_timeout(500) == "500 ms"
  end

  test "desktop notifications use osascript on macOS and notify-send elsewhere, safely quoted" do
    {program, ["-e", script]} = Notifier.desktop_command(~s(say "hi"), "line one\nback\\slash", :macos)
    assert program == "/usr/bin/osascript"
    assert script == ~S(display notification "line one\nback\\slash" with title "say \"hi\"")

    assert Notifier.desktop_command("title", "text", :other) ==
             {"notify-send", ["--app-name=retrospectrum", "title", "text"]}

    assert Notifier.desktop_command("title", "text", {:macos_app, "/opt/Notifier.app/Contents/MacOS/notifier"}) ==
             {"/opt/Notifier.app/Contents/MacOS/notifier", ["--title", "title", "--text", "text"]}
  end

  defp process_alive?(os_pid) do
    {_output, exit_status} = System.cmd("kill", ["-0", os_pid], stderr_to_stdout: true)
    exit_status == 0
  end

  defp eventually(check, timeout_milliseconds \\ 3_000) do
    deadline = System.monotonic_time(:millisecond) + timeout_milliseconds
    wait_for(check, deadline)
  end

  defp wait_for(check, deadline) do
    cond do
      check.() ->
        true

      System.monotonic_time(:millisecond) > deadline ->
        false

      true ->
        Process.sleep(50)
        wait_for(check, deadline)
    end
  end
end
