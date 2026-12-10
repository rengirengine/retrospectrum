defmodule Retrospectrumd.Worker do
  @moduledoc """
  This process runs the Go worker (`retro worker`) as an Erlang port.
  Requests and responses are JSON documents, each preceded by its length
  as 4 bytes in big-endian order (docs/PROTOCOL.md). The `{:packet, 4}`
  option makes the port add the length to the requests and remove it from
  the responses. The process matches the responses to their requests by
  `request_id`, because requests can overlap.

  The worker loads the configuration while this process starts.
  Therefore, the worker is ready for requests immediately after a
  restart. `reload/1` loads the configuration again. The worker continues
  to use the previous configuration when the new one is invalid.
  """
  use GenServer
  require Logger
  alias Retrospectrumd.{AlertState, Events, Json, Protocol}

  alias Retrospectrumd.Protocol.{
    AlertEvaluations,
    LoadedConfiguration,
    RecordResult,
    RoundResult,
    TargetRoundResult,
    WorkerDescription
  }

  @typedoc """
  Errors have one of the kinds of the worker (docs/PROTOCOL.md) or one of
  two kinds that the daemon adds. "worker_unavailable" means that the
  worker is restarting or did not answer within the timeout.
  "malformed_result" means that a field of a result is missing or has the
  wrong shape.
  """
  @type error :: %{kind: String.t(), message: String.t()}

  @typedoc "The map describes one alert of an `alerts.evaluate` request. The worker compares its pattern with `values`."
  @type alert_evaluation :: %{
          alert_name: String.t(),
          values: [number() | nil],
          complete_since_start: boolean(),
          earlier_rounds_unknown: boolean()
        }

  @startup_timeout_milliseconds 30_000
  @request_timeout_milliseconds 60_000

  defmodule State do
    @moduledoc false
    @enforce_keys [:port, :load_arguments, :record_event]
    defstruct [
      :port,
      :load_arguments,
      :record_event,
      next_request_id: 1,
      pending_requests: %{},
      loaded_configuration: nil,
      description: nil
    ]

    @typedoc """
    `pending_requests` contains an entry for each running request by
    request id, with the caller that waits for the result and the kind of
    the request (`:reload` or `:plain`). `loaded_configuration` is replaced
    with the valid result of a reload.
    """
    @type t :: %__MODULE__{
            port: port() | nil,
            load_arguments: %{configuration_path: String.t(), default_data_directory: String.t()},
            record_event: (String.t(), String.t(), map() -> term()),
            next_request_id: pos_integer(),
            pending_requests: %{pos_integer() => {GenServer.from(), :plain | :reload}},
            loaded_configuration: Retrospectrumd.Protocol.LoadedConfiguration.t() | nil,
            description: Retrospectrumd.Protocol.WorkerDescription.t() | nil
          }
  end

  @doc """
  Starts the worker.

    * `:program` is the path of the `retro` executable. The process
      starts it as `retro worker`.
    * `:configuration_path` is the configuration file to load.
    * `:default_data_directory` is the data directory when the
      configuration does not set `datadir`.
    * `:name` is the registered name. It defaults to
      `Retrospectrumd.Worker`.
    * `:record_event` is a function like `Retrospectrumd.Events.record/3`.
      The process records an unexpected exit of the worker with it. Tests
      replace it.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Sends one request and waits for its result. The result is the decoded
  JSON of the worker. The other functions of this module convert the results
  that the daemon uses to structs.
  """
  @spec request(String.t(), map(), timeout(), GenServer.server()) :: {:ok, term()} | {:error, error()}
  def request(operation, arguments, timeout_milliseconds \\ @request_timeout_milliseconds, server \\ __MODULE__) do
    GenServer.call(server, {:request, operation, arguments}, timeout_milliseconds)
  catch
    :exit, {:timeout, _call} ->
      {:error,
       %{
         kind: "worker_unavailable",
         message: "the worker did not answer #{operation} within #{div(timeout_milliseconds, 1000)} s"
       }}

    :exit, _reason ->
      {:error,
       %{kind: "worker_unavailable", message: "the worker did not answer #{operation}, because it is restarting"}}
  end

  @doc "Returns the configuration that the worker uses, as `configuration.load` returned it."
  @spec loaded_configuration(GenServer.server()) :: LoadedConfiguration.t()
  def loaded_configuration(server \\ __MODULE__) do
    GenServer.call(server, :loaded_configuration)
  end

  @doc "Returns the description of the worker from `worker.describe`."
  @spec description(GenServer.server()) :: WorkerDescription.t()
  def description(server \\ __MODULE__) do
    GenServer.call(server, :description)
  end

  @doc """
  Loads the configuration file again. The worker continues to use the
  previous configuration when the file is invalid.
  """
  @spec reload(GenServer.server()) :: {:ok, LoadedConfiguration.t()} | {:error, error()}
  def reload(server \\ __MODULE__) do
    GenServer.call(server, :reload, 120_000)
  catch
    :exit, _reason ->
      {:error,
       %{
         kind: "worker_unavailable",
         message: "the worker did not load the configuration within 120 s or is restarting"
       }}
  end

  @doc """
  Measures one round for all targets of a probe with `probe.run_round`.
  The caller sets the timeout, because a round can last as long as the
  step of the probe.
  """
  @spec run_round(String.t(), timeout(), GenServer.server()) :: {:ok, RoundResult.t()} | {:error, error()}
  def run_round(probe_name, timeout_milliseconds, server \\ __MODULE__) do
    result = request("probe.run_round", %{probe_name: probe_name}, timeout_milliseconds, server)
    Protocol.decode_result(result, "probe.run_round", &RoundResult.from_json/1)
  end

  @doc """
  Stores the round-trip times of the targets of a round with
  `storage.record_round`, at the time `timestamp_unix_seconds`.
  """
  @spec record_round(String.t(), integer(), [TargetRoundResult.t()], GenServer.server()) ::
          {:ok, RecordResult.t()} | {:error, error()}
  def record_round(probe_name, timestamp_unix_seconds, targets, server \\ __MODULE__) do
    target_arguments =
      Enum.map(targets, fn target ->
        %{target_identifier: target.target_identifier, round_trip_times_seconds: target.round_trip_times_seconds}
      end)

    arguments = %{probe_name: probe_name, timestamp_unix_seconds: timestamp_unix_seconds, targets: target_arguments}
    result = request("storage.record_round", arguments, @request_timeout_milliseconds, server)
    Protocol.decode_result(result, "storage.record_round", &RecordResult.from_json/1)
  end

  @doc """
  Sends the evaluations to `alerts.evaluate` and returns their outcomes in
  the order of `evaluations`.
  """
  @spec evaluate_alerts([alert_evaluation()], GenServer.server()) ::
          {:ok, [AlertState.pattern_outcome()]} | {:error, error()}
  def evaluate_alerts(evaluations, server \\ __MODULE__) do
    result = request("alerts.evaluate", %{evaluations: evaluations}, @request_timeout_milliseconds, server)

    with {:ok, alert_evaluations} <- Protocol.decode_result(result, "alerts.evaluate", &AlertEvaluations.from_json/1) do
      pattern_outcomes =
        Enum.map(alert_evaluations.evaluations, fn evaluation ->
          AlertState.pattern_outcome(evaluation.pattern_matches, evaluation.pattern_could_match_with_earlier_rounds)
        end)

      {:ok, pattern_outcomes}
    end
  end

  @impl true
  def init(options) do
    Process.flag(:trap_exit, true)
    program = Keyword.fetch!(options, :program)

    load_arguments = %{
      configuration_path: Keyword.fetch!(options, :configuration_path),
      default_data_directory: Keyword.fetch!(options, :default_data_directory)
    }

    record_event = Keyword.get(options, :record_event, &Events.record/3)

    with :ok <- check_program(program),
         {:ok, port} <- open_port(program),
         {:ok, state} <-
           describe_and_load(%State{port: port, load_arguments: load_arguments, record_event: record_event}) do
      {:ok, state}
    else
      {:error, message} -> stop_init(message)
    end
  end

  @impl true
  def handle_call({:request, operation, arguments}, from, %State{} = state) do
    {:noreply, send_request(state, operation, arguments, {from, :plain})}
  end

  def handle_call(:reload, from, %State{} = state) do
    {:noreply, send_request(state, "configuration.load", state.load_arguments, {from, :reload})}
  end

  def handle_call(:loaded_configuration, _from, %State{} = state) do
    {:reply, state.loaded_configuration, state}
  end

  def handle_call(:description, _from, %State{} = state) do
    {:reply, state.description, state}
  end

  @impl true
  def handle_info({port, {:data, data}}, %State{port: port} = state) do
    case decode_response(data) do
      {:ok, request_id, result} ->
        {pending_request, pending_requests} = Map.pop(state.pending_requests, request_id)
        state = %State{state | pending_requests: pending_requests}
        {:noreply, answer_request(state, pending_request, request_id, result)}

      {:error, message} ->
        Logger.error("The worker sent an unreadable response: #{message}.")
        {:noreply, state}
    end
  end

  # The supervisor restarts the worker together with the processes that
  # depend on it. The event explains the restart that follows in the
  # event log.
  def handle_info({port, {:exit_status, exit_status}}, %State{port: port} = state) do
    message = "the worker exited with status #{exit_status}"

    for {_request_id, {from, _request_kind}} <- state.pending_requests do
      GenServer.reply(from, {:error, %{kind: "worker_unavailable", message: message}})
    end

    state.record_event.(
      "worker_exited",
      "The worker exited unexpectedly with status #{exit_status}. " <>
        "The daemon starts it again together with the probes and the alerts. " <>
        "The daemon log may contain the output of the worker.",
      %{exit_status: exit_status}
    )

    {:stop, {:shutdown, message}, %State{state | port: nil, pending_requests: %{}}}
  end

  def handle_info({:EXIT, _port, _reason}, %State{} = state) do
    {:noreply, state}
  end

  @impl true
  def terminate(_reason, %State{port: port}) when is_port(port) do
    # The worker completes the running requests and exits when its stdin
    # is closed.
    Port.close(port)
  catch
    :error, _reason -> :ok
  end

  def terminate(_reason, _state) do
    :ok
  end

  # ------------------------------------------------------------ internals

  defp check_program(program) do
    if File.regular?(program) do
      :ok
    else
      {:error,
       "the worker program #{program} does not exist (retro start passes its own path as RETROSPECTRUM_WORKER_PROGRAM)"}
    end
  end

  defp open_port(program) do
    port_options = [:binary, {:packet, 4}, :exit_status, :use_stdio, args: ["worker"]]
    {:ok, Port.open({:spawn_executable, program}, port_options)}
  rescue
    error -> {:error, "cannot run the worker program #{program}: #{Exception.message(error)}"}
  end

  # The process requests the worker description and the configuration
  # immediately after the start, because the daemon uses both from the
  # beginning.
  defp describe_and_load(%State{} = state) do
    with {:ok, description, %State{} = state} <-
           request_during_init(state, "worker.describe", %{}, &WorkerDescription.from_json/1),
         {:ok, loaded_configuration, %State{} = state} <-
           request_during_init(state, "configuration.load", state.load_arguments, &LoadedConfiguration.from_json/1) do
      {:ok, %State{state | description: description, loaded_configuration: loaded_configuration}}
    end
  end

  defp stop_init(message) do
    Logger.error("The worker could not be started: #{message}.")
    IO.puts(:stderr, "retrospectrumd: #{message}")
    {:stop, {:shutdown, message}}
  end

  # Writes a request to the worker. Returns the id of the request, and the
  # state with the id of the next request.
  defp write_request(%State{} = state, operation, arguments) do
    request_id = state.next_request_id
    Port.command(state.port, Json.encode!(%{request_id: request_id, operation: operation, arguments: arguments}))
    {request_id, %State{state | next_request_id: request_id + 1}}
  end

  # Sends a request for a caller. `handle_info` answers the caller when
  # the worker replies.
  defp send_request(%State{} = state, operation, arguments, pending_request) do
    {request_id, %State{} = state} = write_request(state, operation, arguments)
    %State{state | pending_requests: Map.put(state.pending_requests, request_id, pending_request)}
  end

  # Answers the caller that waits for the result of a request. The result
  # of a reload is decoded here. A valid result replaces the loaded
  # configuration.
  defp answer_request(%State{} = state, nil, request_id, _result) do
    Logger.warning("The worker answered request #{request_id}, which is not pending.")
    state
  end

  defp answer_request(%State{} = state, {from, :plain}, _request_id, result) do
    GenServer.reply(from, result)
    state
  end

  defp answer_request(%State{} = state, {from, :reload}, _request_id, result) do
    decoded_result = Protocol.decode_result(result, "configuration.load", &LoadedConfiguration.from_json/1)
    GenServer.reply(from, decoded_result)

    case decoded_result do
      {:ok, loaded_configuration} -> %State{state | loaded_configuration: loaded_configuration}
      {:error, _error} -> state
    end
  end

  # This function waits for the reply itself, because the GenServer loop
  # does not run yet. It decodes the reply with `from_json`.
  defp request_during_init(%State{} = state, operation, arguments, from_json) do
    {request_id, %State{port: port} = state} = write_request(state, operation, arguments)

    receive do
      {^port, {:data, data}} ->
        with {:ok, ^request_id, result} <- decode_response(data),
             {:ok, decoded} <- Protocol.decode_result(result, operation, from_json) do
          {:ok, decoded, state}
        else
          {:ok, other_request_id, _result} ->
            {:error, "the worker answered request #{other_request_id} instead of #{request_id}"}

          {:error, %{message: message}} ->
            {:error, message}

          {:error, message} when is_binary(message) ->
            {:error, message}
        end

      {^port, {:exit_status, exit_status}} ->
        {:error, "the worker exited with status #{exit_status} while starting (see the daemon log)"}
    after
      @startup_timeout_milliseconds ->
        {:error, "the worker did not answer #{operation} within #{div(@startup_timeout_milliseconds, 1000)} s"}
    end
  end

  defp decode_response(data) do
    case Json.decode(data) do
      {:ok, %{"request_id" => request_id, "succeeded" => true} = response} ->
        {:ok, request_id, {:ok, Map.get(response, "result")}}

      {:ok, %{"request_id" => request_id, "succeeded" => false, "error" => %{"kind" => kind, "message" => message}}} ->
        {:ok, request_id, {:error, %{kind: kind, message: message}}}

      {:ok, other} ->
        {:error, "unexpected JSON #{inspect(other, limit: 10)}"}

      {:error, message} ->
        {:error, message}
    end
  end
end
