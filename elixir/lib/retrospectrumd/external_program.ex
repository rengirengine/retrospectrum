defmodule Retrospectrumd.ExternalProgram do
  @moduledoc """
  This module runs programs that the daemon does not control, such as
  alert programs and sendmail, and waits for them for a limited time.

  `System.cmd/3` waits for as long as the program runs. However, programs
  can hang. For example, msmtp can hang right after the computer wakes,
  while the network is still unavailable. The task that runs such a
  program would never end. Each later alert would add another hung task.
  The module kills programs that do not finish in time. It also kills all
  processes that they started. Alert programs are often shell scripts
  that start curl or mail.
  """
  alias Retrospectrumd.Clock

  # The module keeps at most this many bytes of the output of the program
  # for the error message. It reads and discards the rest. Therefore,
  # programs that write endlessly cannot fill the memory of the daemon.
  @kept_output_bytes 4096

  # The shell script passes `input_path` to the program as its standard
  # input. Otherwise, programs that read their standard input would wait
  # on the pipe of the port until the timeout. This path is /dev/null
  # except for programs that read a message from it, such as sendmail.
  @shell_script ~S(input_path="$1"; shift; exec "$0" "$@" < "$input_path")

  @doc """
  Runs the program at `program_path` with `arguments`, with the file at
  `input_path` as its standard input. Returns `:ok` when the program exits
  with status 0 within `timeout_milliseconds`, or an error message
  otherwise. The program receives the environment of the daemon together
  with the variables in `environment`, a list of {name, value} pairs.
  """
  @spec run(String.t(), [String.t()], String.t(), pos_integer(), [{String.t(), String.t()}]) ::
          :ok | {:error, String.t()}
  def run(program_path, arguments, input_path, timeout_milliseconds, environment \\ []) do
    with :ok <- check_executable(program_path),
         {:ok, port} <- open_port(program_path, arguments, input_path, environment) do
      deadline_milliseconds = Clock.monotonic_milliseconds() + timeout_milliseconds
      wait_for_exit(port, program_path, "", deadline_milliseconds, timeout_milliseconds)
    end
  end

  @doc """
  Sends SIGKILL to the process `os_pid` and to all processes that it
  started. The function reads the processes and their parents from `ps`,
  or from /proc on Linux systems without `ps`, such as slim container
  images.
  """
  @spec kill_process_tree(pos_integer()) :: :ok
  def kill_process_tree(os_pid) do
    os_pids = [os_pid | descendants(os_pid, parent_os_pids())]
    # The kill command of the shell is a builtin. It exists even where the
    # kill program is missing, as on Debian without procps.
    System.cmd("/bin/sh", ["-c", ~S(kill -KILL "$@"), "sh" | Enum.map(os_pids, &Integer.to_string/1)],
      stderr_to_stdout: true
    )

    :ok
  rescue
    # The function cannot do anything more when even the shell cannot run.
    # The caller still reports the timeout.
    _error -> :ok
  end

  @doc """
  Returns all descendants of `os_pid` in `parent_os_pids`. This list
  contains {process id, parent process id} pairs. Children come before
  grandchildren.
  """
  @spec descendants(pos_integer(), [{pos_integer(), non_neg_integer()}]) :: [pos_integer()]
  def descendants(os_pid, parent_os_pids) do
    children =
      for {child_os_pid, parent_os_pid} <- parent_os_pids, parent_os_pid == os_pid do
        child_os_pid
      end

    children ++ Enum.flat_map(children, fn child_os_pid -> descendants(child_os_pid, parent_os_pids) end)
  end

  @doc "Formats a timeout for an error message, for example \"60 s\" or \"300 ms\"."
  @spec describe_timeout(pos_integer()) :: String.t()
  def describe_timeout(timeout_milliseconds) when rem(timeout_milliseconds, 1000) == 0 do
    "#{div(timeout_milliseconds, 1000)} s"
  end

  def describe_timeout(timeout_milliseconds) do
    "#{timeout_milliseconds} ms"
  end

  @doc """
  Returns the parent process id from the text of /proc/PID/stat on Linux,
  or nil when the text has another form. The text starts with the process
  id and the program name in parentheses. The name itself can contain
  spaces and parentheses. Therefore, the function reads the parent
  process id from the second field after the last closing parenthesis.
  """
  @spec parent_os_pid_from_proc_stat(String.t()) :: non_neg_integer() | nil
  def parent_os_pid_from_proc_stat(stat_text) do
    with {:ok, after_name} <- text_after_last_parenthesis(stat_text),
         [_state, parent_os_pid_text | _rest] <- String.split(after_name),
         {parent_os_pid, ""} <- Integer.parse(parent_os_pid_text) do
      parent_os_pid
    else
      _other -> nil
    end
  end

  # ------------------------------------------------------------ internals

  # Returns an error message when the program is not an executable file.
  # Otherwise, the shell would report a missing program with its own exit
  # status 127. That status is less clear.
  defp check_executable(program_path) do
    case File.stat(program_path) do
      {:ok, %File.Stat{type: :regular, mode: mode}} when Bitwise.band(mode, 0o111) != 0 ->
        :ok

      {:ok, _stat} ->
        {:error, "cannot run #{program_path}: it is not an executable file"}

      {:error, reason} ->
        {:error, "cannot run #{program_path}: #{:file.format_error(reason)}"}
    end
  end

  defp open_port(program_path, arguments, input_path, environment) do
    port_environment =
      Enum.map(environment, fn {name, value} -> {String.to_charlist(name), String.to_charlist(value)} end)

    port_options = [
      :binary,
      :exit_status,
      :stderr_to_stdout,
      :hide,
      env: port_environment,
      args: ["-c", @shell_script, program_path, input_path | arguments]
    ]

    {:ok, Port.open({:spawn_executable, "/bin/sh"}, port_options)}
  rescue
    error -> {:error, "cannot run #{program_path}: #{Exception.message(error)}"}
  end

  defp wait_for_exit(port, program_path, output, deadline_milliseconds, timeout_milliseconds) do
    remaining_milliseconds = max(deadline_milliseconds - Clock.monotonic_milliseconds(), 0)

    receive do
      {^port, {:data, data}} ->
        joined_output = output <> data
        kept_output = binary_part(joined_output, 0, min(byte_size(joined_output), @kept_output_bytes))
        wait_for_exit(port, program_path, kept_output, deadline_milliseconds, timeout_milliseconds)

      {^port, {:exit_status, 0}} ->
        :ok

      {^port, {:exit_status, exit_status}} ->
        output_start = output |> String.trim() |> String.slice(0, 300)
        {:error, describe_exit_status(program_path, exit_status, output_start)}
    after
      remaining_milliseconds ->
        kill_program(port)
        close_port(port)

        {:error,
         "#{program_path} did not finish within #{describe_timeout(timeout_milliseconds)} " <>
           "and was killed together with the processes that it started"}
    end
  end

  # Kills the program of the port and the processes that it started.
  # Port.info/2 returns nil for a closed port. The port of a program that
  # exits right after it starts can close before the caller of Port.open/2
  # reaches its next line. Therefore, the function reads the process id
  # only at the deadline. The function does not kill any process when the
  # program exits just as the deadline passes.
  defp kill_program(port) do
    case Port.info(port, :os_pid) do
      {:os_pid, os_pid} -> kill_process_tree(os_pid)
      nil -> :ok
    end
  end

  # Describes a failed exit, followed by the start of the output when the
  # program wrote any.
  defp describe_exit_status(program_path, exit_status, "") do
    "#{program_path} exited with status #{exit_status}"
  end

  defp describe_exit_status(program_path, exit_status, output_start) do
    "#{program_path} exited with status #{exit_status} and printed \"#{output_start}\""
  end

  # Closes the port and discards its remaining messages, because the
  # caller may be a long-lived process.
  defp close_port(port) do
    Port.close(port)
    drop_port_messages(port)
  rescue
    ArgumentError -> drop_port_messages(port)
  end

  defp drop_port_messages(port) do
    receive do
      {^port, _message} -> drop_port_messages(port)
    after
      0 -> :ok
    end
  end

  # Lists the {process id, parent process id} pairs of all processes. POSIX
  # ps provides these columns on macOS, Linux and the BSDs.
  defp parent_os_pids do
    case System.cmd("ps", ["-A", "-o", "pid=", "-o", "ppid="], stderr_to_stdout: true) do
      {output, 0} -> parse_ps_output(output)
      {_output, _exit_status} -> parent_os_pids_from_proc()
    end
  rescue
    _error -> parent_os_pids_from_proc()
  end

  # The /proc directory of Linux contains a directory for each process.
  # The BSDs do not mount /proc by default. However, they always have ps.
  defp parent_os_pids_from_proc do
    case File.ls("/proc") do
      {:ok, names} -> Enum.flat_map(names, &parent_os_pid_from_proc/1)
      {:error, _reason} -> []
    end
  end

  defp parent_os_pid_from_proc(name) do
    with {os_pid, ""} <- Integer.parse(name),
         {:ok, stat_text} <- File.read("/proc/#{name}/stat"),
         parent_os_pid when is_integer(parent_os_pid) <- parent_os_pid_from_proc_stat(stat_text) do
      [{os_pid, parent_os_pid}]
    else
      # The process may have exited since /proc was listed.
      _other -> []
    end
  end

  defp text_after_last_parenthesis(stat_text) do
    case :binary.matches(stat_text, ")") do
      [] ->
        :error

      matches ->
        {position, 1} = List.last(matches)
        {:ok, binary_part(stat_text, position + 1, byte_size(stat_text) - position - 1)}
    end
  end

  defp parse_ps_output(output) do
    output
    |> String.split("\n", trim: true)
    |> Enum.flat_map(fn line ->
      case String.split(line) do
        [os_pid, parent_os_pid] -> parse_pair(os_pid, parent_os_pid)
        _other -> []
      end
    end)
  end

  defp parse_pair(os_pid_text, parent_os_pid_text) do
    case {Integer.parse(os_pid_text), Integer.parse(parent_os_pid_text)} do
      {{os_pid, ""}, {parent_os_pid, ""}} -> [{os_pid, parent_os_pid}]
      _other -> []
    end
  end
end
