# The integration tests run the real Go worker. `make test` builds it and
# passes its path. The integration tests are excluded with a note when the
# path is not set.
worker = System.get_env("RETROSPECTRUM_TEST_WORKER_PROGRAM", "")

exclude =
  if worker == "" do
    IO.puts(
      "note: the integration tests are excluded, because RETROSPECTRUM_TEST_WORKER_PROGRAM is not set " <>
        "(make test sets it to bin/retro)"
    )

    [:integration]
  else
    []
  end

ExUnit.start(exclude: exclude)
