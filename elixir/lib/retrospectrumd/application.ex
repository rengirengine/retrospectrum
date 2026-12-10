defmodule Retrospectrumd.Application do
  @moduledoc false
  use Application

  @impl true
  def start(_type, _arguments) do
    case Retrospectrumd.Settings.from_environment(System.get_env()) do
      {:ok, settings} ->
        start_supervisor(settings)

      {:error, message} ->
        IO.puts(:stderr, "retrospectrumd: " <> message)
        System.halt(2)
    end
  end

  # A process that fails to start with `{:shutdown, message}`, such as the
  # API on a socket path that is too long, has already written the message
  # to standard error. Other failed starts are reported here. The daemon
  # exits with status 1 in both cases. Otherwise, the Erlang runtime would
  # print its own report of the failed start and write erl_crash.dump. That
  # report hides the reason. The dump does not help users either.
  defp start_supervisor(settings) do
    case Retrospectrumd.Supervisor.start_link(settings) do
      {:ok, supervisor} ->
        {:ok, supervisor}

      {:error, reason} ->
        report_failed_start(reason)
        System.halt(1)
    end
  end

  defp report_failed_start({:shutdown, {:failed_to_start_child, _child, {:shutdown, message}}})
       when is_binary(message) do
    :ok
  end

  defp report_failed_start({:shutdown, {:failed_to_start_child, child, reason}}) do
    IO.puts(:stderr, "retrospectrumd: the process #{inspect(child)} could not be started: #{inspect(reason)}")
  end

  defp report_failed_start(reason) do
    IO.puts(:stderr, "retrospectrumd: the daemon could not be started: #{inspect(reason)}")
  end
end
