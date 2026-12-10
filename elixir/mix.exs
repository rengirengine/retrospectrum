defmodule Retrospectrumd.MixProject do
  use Mix.Project

  # retrospectrumd is the measuring daemon (see lib/retrospectrumd.ex). It
  # runs only on Erlang/OTP 27 or later, because it uses the `:json`
  # module. Elixir supports Erlang/OTP 27 from version 1.17. The daemon
  # does not depend on Hex packages.
  def project do
    [
      app: :retrospectrumd,
      version: "0.9.0-dev",
      elixir: "~> 1.17",
      start_permanent: Mix.env() == :prod,
      deps: [],
      # The application is not started for the tests, because each test
      # starts the processes that it uses.
      aliases: [test: "test --no-start"],
      releases: [
        retrospectrumd: [include_executables_for: [:unix], strip_beams: true]
      ]
    ]
  end

  def application do
    [extra_applications: [:logger], mod: {Retrospectrumd.Application, []}]
  end
end
