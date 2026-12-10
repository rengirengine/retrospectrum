defmodule Retrospectrumd.Http do
  @moduledoc """
  This module implements the part of HTTP/1.1 that the API of the daemon
  uses. The API has a fixed list of endpoints. It answers one request per
  connection with a JSON response, or with text for /metrics. The daemon
  serves a subset of the endpoints on each of its addresses. The code
  identifies the endpoints by their actions. POST /v1/alerts/test is the
  only endpoint that reads a request body.
  """

  @endpoints [
    {"GET", "/v1/status", :status},
    {"POST", "/v1/stop", :stop},
    {"POST", "/v1/reload", :reload},
    {"POST", "/v1/alerts/test", :test_alerts},
    {"GET", "/metrics", :metrics}
  ]

  @reasons %{
    200 => "OK",
    202 => "Accepted",
    400 => "Bad Request",
    404 => "Not Found",
    405 => "Method Not Allowed",
    413 => "Content Too Large",
    422 => "Unprocessable Entity",
    500 => "Internal Server Error",
    503 => "Service Unavailable"
  }

  @doc "Returns the actions of the endpoints. The daemon serves all of them on its Unix socket."
  @spec all_actions() :: [atom()]
  def all_actions do
    Enum.map(@endpoints, fn {_method, _path, action} -> action end)
  end

  @doc """
  Finds the action for the method and path of a request among the
  `served_actions` of an address, and returns `{:ok, action}`. The
  function returns `{:error, 405, message, headers}` when a served
  endpoint has the path but another method. The headers then contain the
  `Allow` header with that method. It returns `{:error, 404, message, []}`
  when none of the served endpoints has the path.
  """
  @spec route(String.t(), String.t(), [atom()]) ::
          {:ok, atom()} | {:error, pos_integer(), String.t(), [{String.t(), String.t()}]}
  def route(method, path, served_actions) do
    served_endpoints = Enum.filter(@endpoints, fn {_method, _path, action} -> action in served_actions end)

    matching_endpoint =
      Enum.find(served_endpoints, fn {endpoint_method, endpoint_path, _action} ->
        endpoint_method == method and endpoint_path == path
      end)

    case matching_endpoint do
      {_method, _path, action} ->
        {:ok, action}

      nil ->
        endpoints_with_path =
          Enum.filter(served_endpoints, fn {_method, endpoint_path, _action} -> endpoint_path == path end)

        case endpoints_with_path do
          [{allowed_method, _path, _action} | _] ->
            {:error, 405, "#{method} is not allowed for #{path} (use #{allowed_method})", [{"Allow", allowed_method}]}

          [] ->
            {:error, 404, "unknown endpoint #{method} #{path} (#{describe_endpoints(served_endpoints)})", []}
        end
    end
  end

  @doc """
  Returns a complete response. The daemon closes the connection after
  sending it. Maps are sent as JSON. Strings are sent as text in the
  format of Prometheus, because GET /metrics is the only endpoint that
  responds with text.
  `headers` contains additional headers as {name, value} pairs.
  """
  @spec response(pos_integer(), map() | String.t(), [{String.t(), String.t()}]) :: iodata()
  def response(status, body, headers \\ [])

  def response(status, body, headers) when is_map(body) do
    complete_response(status, "application/json", Retrospectrumd.Json.encode!(body), headers)
  end

  def response(status, text, headers) when is_binary(text) do
    complete_response(status, "text/plain; version=0.0.4; charset=utf-8", text, headers)
  end

  # ------------------------------------------------------------ internals

  # Describes the endpoints for an error message, as "the only endpoint is
  # GET /metrics" or "the endpoints are GET /v1/status, POST /v1/stop,
  # POST /v1/reload, POST /v1/alerts/test and GET /metrics".
  defp describe_endpoints([{method, path, _action}]) do
    "the only endpoint is #{method} #{path}"
  end

  defp describe_endpoints(endpoints) do
    texts = Enum.map(endpoints, fn {method, path, _action} -> "#{method} #{path}" end)
    "the endpoints are " <> Enum.join(Enum.drop(texts, -1), ", ") <> " and " <> List.last(texts)
  end

  defp complete_response(status, content_type, content, headers) do
    [
      "HTTP/1.1 #{status} #{Map.get(@reasons, status, "Unknown")}\r\n",
      "Content-Type: #{content_type}\r\n",
      "Content-Length: #{byte_size(content)}\r\n",
      Enum.map(headers, fn {name, value} -> "#{name}: #{value}\r\n" end),
      "Connection: close\r\n",
      "\r\n",
      content
    ]
  end
end
