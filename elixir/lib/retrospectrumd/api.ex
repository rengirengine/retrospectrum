defmodule Retrospectrumd.Api do
  @moduledoc """
  This module serves the local API of the daemon. The API is HTTP over a
  Unix socket that only the user of the daemon can open (mode 0600).

    * `GET /v1/status` returns the targets with their latest rounds and
      active alerts, and the probes with their next rounds
      (`retro status`).
    * `POST /v1/stop` stops the daemon (`retro stop`).
    * `POST /v1/reload` reloads the configuration (`retro reload`).
    * `POST /v1/alerts/test` sends a test notification to each recipient
      of the alerts and returns the results of the deliveries.
    * `GET /metrics` returns the latest rounds of the targets in the text
      format of Prometheus.

  Prometheus cannot scrape a Unix socket. Therefore, a second process of
  this module serves only GET /metrics on the TCP address that
  `retro start` receives in `--metrics-address`.

  The module removes the socket file of a crashed daemon. This daemon
  does not start when another daemon still answers on the socket.
  """
  use GenServer
  require Logger
  alias Retrospectrumd.Http

  # Clients have this long to send the whole request, headers and body
  # included.
  @read_timeout_milliseconds 5_000

  # The only request body is the small JSON object of POST /v1/alerts/test.
  @maximum_body_bytes 65_536

  # The request line and the headers are read in the http_bin packet mode.
  @listen_options [:binary, packet: :http_bin, active: false]

  defmodule State do
    @moduledoc false
    @enforce_keys [:listener, :listen_on, :acceptor]
    defstruct @enforce_keys

    @type t :: %__MODULE__{
            listener: :gen_tcp.socket(),
            listen_on: {:unix_socket, String.t()} | {:tcp, String.t()},
            acceptor: pid()
          }
  end

  @doc """
  Starts the API on `:listen_on`. This option is `{:unix_socket, path}`
  for all endpoints or `{:tcp, "127.0.0.1:9375"}` for GET /metrics alone.
  The process is registered under `:name`. The name defaults to
  `Retrospectrumd.Api`.

  Tests replace the daemon with the `:handlers` option, a map from
  `:status`, `:stop`, `:reload`, `:test_alerts` and `:metrics` to
  functions. The functions take the request body as their only argument,
  or they do not take arguments. They return `{http_status, body}` or
  `{http_status, body, after_reply}`. The process calls `after_reply`
  after it has sent the response and closed the connection.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Returns the alert name of a body of POST /v1/alerts/test, or nil when
  the body selects all alerts. The body is empty, `{}` or
  `{"alert_name": "NAME"}`.
  """
  @spec alert_name_to_test(String.t()) :: {:ok, String.t() | nil} | {:error, :invalid_body, String.t()}
  def alert_name_to_test(request_body) do
    if String.trim(request_body) == "" do
      {:ok, nil}
    else
      case Retrospectrumd.Json.decode(request_body) do
        {:ok, json} when json == %{} ->
          {:ok, nil}

        {:ok, %{"alert_name" => alert_name} = json} when is_binary(alert_name) and map_size(json) == 1 ->
          {:ok, alert_name}

        {:ok, _json} ->
          {:error, :invalid_body,
           ~s(the request body must be {} or {"alert_name": "NAME"}, with the name of the alert as a string)}

        {:error, message} ->
          {:error, :invalid_body, "the request body is #{message}"}
      end
    end
  end

  @impl true
  def init(options) do
    Process.flag(:trap_exit, true)
    listen_on = Keyword.fetch!(options, :listen_on)
    handlers = Keyword.get_lazy(options, :handlers, &default_handlers/0)
    # The process keeps only the handlers of the endpoints that it serves
    # on this address.
    served_handlers = Map.take(handlers, served_actions(listen_on))

    case listen(listen_on) do
      {:ok, listener} ->
        acceptor = spawn_link(fn -> accept_loop(listener, served_handlers) end)
        {:ok, %State{listener: listener, listen_on: listen_on, acceptor: acceptor}}

      {:error, reason} ->
        message = describe_listen_error(reason, listen_on)
        IO.puts(:stderr, "retrospectrumd: " <> message)
        {:stop, {:shutdown, message}}
    end
  end

  @impl true
  def handle_info({:EXIT, acceptor, reason}, %State{acceptor: acceptor} = state) do
    {:stop, reason, state}
  end

  def handle_info({:EXIT, _other_process, _reason}, %State{} = state) do
    {:noreply, state}
  end

  @impl true
  def terminate(_reason, %State{} = state) do
    :gen_tcp.close(state.listener)
    remove_socket_file(state.listen_on)
  end

  # ------------------------------------------------------------ internals for listening

  # Only the user who runs the daemon can open its Unix socket. All users
  # of the computer can connect to a TCP address. Other computers can
  # also connect when the address is 0.0.0.0. Therefore, the daemon serves
  # only GET /metrics on TCP.
  defp served_actions({:unix_socket, _socket_path}) do
    Http.all_actions()
  end

  defp served_actions({:tcp, _address}) do
    [:metrics]
  end

  defp listen({:unix_socket, socket_path}) do
    File.mkdir_p!(Path.dirname(socket_path))
    listen_options = [{:ifaddr, {:local, String.to_charlist(socket_path)}} | @listen_options]

    with :ok <- remove_stale_socket(socket_path),
         {:ok, listener} <- :gen_tcp.listen(0, listen_options) do
      File.chmod!(socket_path, 0o600)
      {:ok, listener}
    end
  end

  # The daemon closes the connections itself. Therefore, the port stays in
  # TIME_WAIT for about a minute after the daemon stops. The option
  # reuseaddr lets the restarted daemon listen on the port during that
  # time.
  defp listen({:tcp, address}) do
    with {:ok, ip_address, port} <- parse_tcp_address(address),
         {:ok, listener} <- :gen_tcp.listen(port, [{:ip, ip_address}, {:reuseaddr, true} | @listen_options]) do
      Logger.info("The daemon serves GET /metrics on #{address}.")
      {:ok, listener}
    end
  end

  # The address is written as in a URL, for example 127.0.0.1:9375 or
  # [::1]:9375. `retro start` has already checked it.
  defp parse_tcp_address(address) do
    with {:ok, %URI{host: host, port: port}} when port in 0..65535 <- URI.new("//" <> address),
         {:ok, ip_address} <- :inet.parse_strict_address(String.to_charlist(host)) do
      {:ok, ip_address, port}
    else
      _not_an_address -> {:error, :not_an_ip_address_and_port}
    end
  end

  defp remove_socket_file({:unix_socket, socket_path}) do
    File.rm(socket_path)
  end

  defp remove_socket_file({:tcp, _address}) do
    :ok
  end

  # ------------------------------------------------------------ internals for connections

  defp accept_loop(listener, handlers) do
    case :gen_tcp.accept(listener) do
      {:ok, socket} ->
        handler =
          spawn(fn ->
            receive do
              :socket_handed_over -> handle_connection(socket, handlers)
            end
          end)

        :ok = :gen_tcp.controlling_process(socket, handler)
        send(handler, :socket_handed_over)
        accept_loop(listener, handlers)

      {:error, :closed} ->
        :ok
    end
  end

  defp handle_connection(socket, handlers) do
    {http_status, body, headers, after_reply} =
      with {:ok, method, path, request_body} <- read_request(socket),
           {:ok, action} <- Http.route(method, path, Map.keys(handlers)) do
        run_handler(handlers, action, request_body)
      else
        {:error, http_status, message} -> {http_status, %{error_message: message}, [], nil}
        {:error, http_status, message, headers} -> {http_status, %{error_message: message}, headers, nil}
      end

    # The http_bin packet mode is only for reading the request. The
    # response is written in raw mode.
    :inet.setopts(socket, packet: :raw)
    :gen_tcp.send(socket, Http.response(http_status, body, headers))
    :gen_tcp.close(socket)

    if after_reply != nil do
      after_reply.()
    end
  end

  # Error messages are sentences for people. The daemon log receives the
  # Erlang terms of unexpected errors.
  defp run_handler(handlers, action, request_body) do
    handler = Map.fetch!(handlers, action)

    handler_result =
      if is_function(handler, 1) do
        handler.(request_body)
      else
        handler.()
      end

    case handler_result do
      {http_status, body} -> {http_status, body, [], nil}
      {http_status, body, after_reply} -> {http_status, body, [], after_reply}
    end
  rescue
    error ->
      Logger.error("The API could not answer: " <> Exception.format(:error, error, __STACKTRACE__))
      {500, %{error_message: describe_handler_failure(:internal_error)}, [], nil}
  catch
    :exit, reason ->
      {http_status, failure} = classify_exit(reason)

      if failure == :internal_error do
        Logger.error("The API could not answer: #{inspect(reason)}")
      end

      {http_status, %{error_message: describe_handler_failure(failure)}, [], nil}
  end

  # The exit reason of a GenServer.call contains the reason and the call.
  defp classify_exit({reason, {GenServer, :call, _call}}) do
    classify_exit(reason)
  end

  defp classify_exit(:timeout) do
    {503, :timeout}
  end

  defp classify_exit(reason) when reason in [:noproc, :shutdown, :normal] do
    {503, :restarting}
  end

  defp classify_exit({:shutdown, _details}) do
    {503, :restarting}
  end

  defp classify_exit(_reason) do
    {500, :internal_error}
  end

  defp describe_handler_failure(:timeout) do
    "the daemon did not answer in time, because it is busy, for example with a reload of the configuration " <>
      "(try again in a minute)"
  end

  defp describe_handler_failure(:restarting) do
    "the daemon is restarting its probes, for example after an exit of the worker (try again in a few seconds)"
  end

  defp describe_handler_failure(:internal_error) do
    "the daemon could not answer because of an internal error (the daemon log contains the details)"
  end

  # The deadline applies to the whole request. Therefore, clients cannot
  # keep a connection open by sending a header line occasionally.
  defp read_request(socket) do
    deadline_milliseconds = System.monotonic_time(:millisecond) + @read_timeout_milliseconds

    with {:ok, {:http_request, method, {:abs_path, request_target}, _version}} <-
           receive_before(socket, deadline_milliseconds),
         {:ok, content_length} <- read_headers(socket, deadline_milliseconds, 0),
         {:ok, request_body} <- read_body(socket, content_length, deadline_milliseconds) do
      [path | _query] = String.split(request_target, "?", parts: 2)
      {:ok, to_string(method), path, request_body}
    else
      {:ok, _other} ->
        {:error, 400,
         "the first line of the request is not an HTTP request line with a path, such as GET /v1/status HTTP/1.1"}

      {:error, :body_too_large} ->
        {:error, 413, "the request body is larger than #{@maximum_body_bytes} bytes"}

      {:error, :invalid_content_length} ->
        {:error, 400, "the Content-Length header is not a whole number"}

      {:error, :timeout} ->
        {:error, 400, "the request was not complete within #{div(@read_timeout_milliseconds, 1000)} s"}

      {:error, reason} ->
        {:error, 400, "the request could not be read (#{describe_read_error(reason)})"}
    end
  end

  # Returns the value of the Content-Length header, or 0 when the request
  # has none.
  defp read_headers(socket, deadline_milliseconds, content_length) do
    case receive_before(socket, deadline_milliseconds) do
      {:ok, :http_eoh} ->
        {:ok, content_length}

      {:ok, {:http_header, _number, :"Content-Length", _reserved, value}} ->
        case Integer.parse(value) do
          {length, ""} when length >= 0 -> read_headers(socket, deadline_milliseconds, length)
          _other -> {:error, :invalid_content_length}
        end

      {:ok, {:http_header, _number, _field, _reserved, _value}} ->
        read_headers(socket, deadline_milliseconds, content_length)

      {:ok, other} ->
        {:error, {:unexpected, other}}

      {:error, reason} ->
        {:error, reason}
    end
  end

  defp read_body(_socket, 0, _deadline_milliseconds) do
    {:ok, ""}
  end

  defp read_body(_socket, content_length, _deadline_milliseconds) when content_length > @maximum_body_bytes do
    {:error, :body_too_large}
  end

  defp read_body(socket, content_length, deadline_milliseconds) do
    :inet.setopts(socket, packet: :raw)
    remaining_milliseconds = max(deadline_milliseconds - System.monotonic_time(:millisecond), 0)
    :gen_tcp.recv(socket, content_length, remaining_milliseconds)
  end

  defp describe_read_error(:closed) do
    "the client closed the connection"
  end

  defp describe_read_error({:unexpected, _packet}) do
    "a header line is malformed"
  end

  defp describe_read_error(reason) when is_atom(reason) do
    to_string(:inet.format_error(reason))
  end

  defp describe_read_error(_reason) do
    "the request is malformed"
  end

  defp receive_before(socket, deadline_milliseconds) do
    remaining_milliseconds = max(deadline_milliseconds - System.monotonic_time(:millisecond), 0)
    :gen_tcp.recv(socket, 0, remaining_milliseconds)
  end

  # ------------------------------------------------------------ internals for the socket file

  defp remove_stale_socket(socket_path) do
    if File.exists?(socket_path) do
      case :gen_tcp.connect({:local, String.to_charlist(socket_path)}, 0, [:binary, active: false], 1_000) do
        {:ok, socket} ->
          :gen_tcp.close(socket)
          {:error, :another_daemon_answers}

        {:error, _nobody_listens} ->
          Logger.info(
            "The daemon removes the stale socket #{Retrospectrumd.Events.describe_path(socket_path)} " <>
              "of an earlier daemon that did not stop cleanly."
          )

          File.rm(socket_path)
      end
    else
      :ok
    end
  end

  defp describe_listen_error(:another_daemon_answers, {:unix_socket, socket_path}) do
    "another retrospectrumd is already running on #{socket_path} (stop it with `retro stop`)"
  end

  defp describe_listen_error(:einval, {:unix_socket, socket_path}) do
    "cannot listen on #{socket_path}: the path is too long for a Unix socket " <>
      "(at most 103 bytes on macOS and the BSDs, 107 on Linux)"
  end

  defp describe_listen_error(:not_an_ip_address_and_port, {:tcp, address}) do
    "cannot serve GET /metrics on #{address}: it is not an IP address with a port, such as 127.0.0.1:9375"
  end

  defp describe_listen_error(reason, listen_on) when is_atom(reason) do
    "cannot listen on #{describe_listen_on(listen_on)}: #{:inet.format_error(reason)}"
  end

  defp describe_listen_error(reason, listen_on) do
    "cannot listen on #{describe_listen_on(listen_on)}: #{inspect(reason)}"
  end

  defp describe_listen_on({:unix_socket, socket_path}) do
    socket_path
  end

  defp describe_listen_on({:tcp, address}) do
    "#{address} (from --metrics-address)"
  end

  defp default_handlers do
    %{
      status: fn -> {200, Retrospectrumd.Daemon.status()} end,
      stop: fn -> {202, %{stopping: true}, fn -> System.stop(0) end} end,
      reload: fn ->
        case Retrospectrumd.Daemon.reload() do
          {:ok, summary} -> {200, summary}
          {:error, message} -> {422, %{error_message: message}}
        end
      end,
      test_alerts: &test_alerts/1,
      metrics: fn -> {200, Retrospectrumd.Metrics.render(Retrospectrumd.Daemon.status().targets)} end
    }
  end

  defp test_alerts(request_body) do
    with {:ok, alert_name} <- alert_name_to_test(request_body),
         {:ok, deliveries} <- Retrospectrumd.Alerts.test(alert_name) do
      {200, %{deliveries: deliveries}}
    else
      {:error, :invalid_body, message} -> {400, %{error_message: message}}
      {:error, :unknown_alert, message} -> {404, %{error_message: message}}
      {:error, :unused_alert, message} -> {422, %{error_message: message}}
    end
  end
end
