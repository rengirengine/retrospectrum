defmodule Retrospectrumd.SleepWatch do
  @moduledoc """
  The sleep watch detects when the computer slept. The process reads the
  wall clock and the monotonic clock every 5 seconds and compares two
  consecutive readings.

    * The length of the sleep is the amount by which the wall clock
      advanced further than the monotonic clock. This holds for monotonic
      clocks that stop during sleep. ERTS uses such a clock by default,
      for example `CLOCK_UPTIME_RAW` on macOS and `CLOCK_MONOTONIC` on
      Linux. Setting the wall clock forward produces the same difference.
    * The length of the sleep is the amount by which the monotonic clock
      advanced further than the interval between two readings. This
      holds for monotonic clocks that count during sleep, as in ERTS
      builds with `--enable-prefer-elapsed-monotonic-time-during-suspend`
      or with `CLOCK_MONOTONIC` on some BSDs. The same excess appears when
      the daemon was stopped with SIGSTOP or when the computer was too
      busy to run it.

  The process takes the larger of the two amounts. Therefore, it detects
  sleeps with both kinds of monotonic clock. `monotonic_clock/0` returns
  the clock that ERTS uses.

  The process calls `on_wake` with the wake time and the number of
  seconds slept when the computer wakes. The daemon then plans the rounds
  of all probes again and empties the alert histories.
  """
  use GenServer
  alias Retrospectrumd.Clock

  @check_interval_milliseconds 5_000
  @threshold_milliseconds 15_000

  defmodule State do
    @moduledoc false
    @enforce_keys [:on_wake, :check_interval_milliseconds, :last_reading]
    defstruct @enforce_keys

    @typedoc "`last_reading` is {wall clock, monotonic clock} at the last check, in milliseconds."
    @type t :: %__MODULE__{
            on_wake: (integer(), integer() -> term()),
            check_interval_milliseconds: pos_integer(),
            last_reading: {integer(), integer()}
          }
  end

  @doc """
  Starts the sleep watch.

    * `:on_wake` is a function of the wake time in Unix seconds and the
      number of seconds slept. It defaults to
      `Retrospectrumd.Daemon.computer_woke/2`.
    * `:check_interval_milliseconds` is the time between two readings of
      the clocks (5 seconds by default).
    * `:name` is the registered name. It defaults to
      `Retrospectrumd.SleepWatch`.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options \\ []) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Compares two readings of {wall clock, monotonic clock} in milliseconds.
  The readings were planned `interval_milliseconds` apart. Returns
  `{:slept, milliseconds}` when the computer slept longer than
  `threshold_milliseconds` between the readings, or `:awake` otherwise.
  """
  @spec compare({integer(), integer()}, {integer(), integer()}, non_neg_integer(), non_neg_integer()) ::
          :awake | {:slept, pos_integer()}
  def compare(reading_before, reading_after, interval_milliseconds, threshold_milliseconds) do
    {wall_before_milliseconds, monotonic_before_milliseconds} = reading_before
    {wall_after_milliseconds, monotonic_after_milliseconds} = reading_after
    wall_advanced_milliseconds = wall_after_milliseconds - wall_before_milliseconds
    monotonic_advanced_milliseconds = monotonic_after_milliseconds - monotonic_before_milliseconds
    # This value is the length of the sleep for monotonic clocks that stop
    # during sleep.
    wall_ahead_milliseconds = wall_advanced_milliseconds - monotonic_advanced_milliseconds
    # This value is the length of the sleep for monotonic clocks that count
    # during sleep.
    reading_late_milliseconds = monotonic_advanced_milliseconds - interval_milliseconds
    slept_milliseconds = max(wall_ahead_milliseconds, reading_late_milliseconds)

    if slept_milliseconds > threshold_milliseconds do
      {:slept, slept_milliseconds}
    else
      :awake
    end
  end

  @doc """
  Returns true when the computer slept between two readings of the
  clocks. The readings were planned `interval_milliseconds` apart. The
  function applies the rule of `compare/4` with the threshold of the sleep
  watch. The probe runners use it for the rounds that run while the
  computer sleeps or right after it wakes, before the next check of the
  sleep watch.
  """
  @spec slept_between?({integer(), integer()}, {integer(), integer()}, non_neg_integer()) :: boolean()
  def slept_between?(reading_before, reading_after, interval_milliseconds) do
    compare(reading_before, reading_after, interval_milliseconds, @threshold_milliseconds) != :awake
  end

  @doc "Reads {wall clock, monotonic clock} in milliseconds."
  @spec read_clocks() :: {integer(), integer()}
  def read_clocks do
    {Clock.now_unix_milliseconds(), Clock.monotonic_milliseconds()}
  end

  @doc """
  Returns the clock of the operating system behind Erlang's monotonic
  time, for example "CLOCK_UPTIME_RAW", from
  `erlang:system_info(os_monotonic_time_source)`.
  """
  @spec monotonic_clock() :: String.t()
  def monotonic_clock do
    source = :erlang.system_info(:os_monotonic_time_source)

    case {Keyword.get(source, :clock_id), Keyword.get(source, :function)} do
      {nil, nil} -> "unknown"
      {nil, function} -> to_string(function)
      {clock_id, _function} -> to_string(clock_id)
    end
  end

  @impl true
  def init(options) do
    state = %State{
      on_wake: Keyword.get(options, :on_wake, &Retrospectrumd.Daemon.computer_woke/2),
      check_interval_milliseconds: Keyword.get(options, :check_interval_milliseconds, @check_interval_milliseconds),
      last_reading: read_clocks()
    }

    schedule_check(state.check_interval_milliseconds)
    {:ok, state}
  end

  @impl true
  def handle_info(:check, %State{} = state) do
    reading = read_clocks()

    case compare(state.last_reading, reading, state.check_interval_milliseconds, @threshold_milliseconds) do
      :awake ->
        :ok

      {:slept, slept_milliseconds} ->
        {wall_milliseconds, _monotonic_milliseconds} = reading
        state.on_wake.(div(wall_milliseconds, 1000), div(slept_milliseconds, 1000))
    end

    schedule_check(state.check_interval_milliseconds)
    {:noreply, %State{state | last_reading: reading}}
  end

  # ------------------------------------------------------------ internals

  defp schedule_check(check_interval_milliseconds) do
    Process.send_after(self(), :check, check_interval_milliseconds)
  end
end
