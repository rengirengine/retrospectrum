defmodule Retrospectrumd.ProbeRunner do
  @moduledoc """
  The probe runner runs the rounds of one probe on schedule, once per step
  at the probe's offset within the step. The runner measures the targets
  of the probe in each round with the worker operation `probe.run_round`.
  It stores the results with `storage.record_round`. Then it passes the
  results to the `Retrospectrumd.Status` and `Retrospectrumd.Alerts`
  processes.

  The runner starts the first round immediately when none of the probe's
  targets has been measured before. Therefore, users can see the first
  results with `retro status` within seconds after the daemon starts.
  Probes with existing data wait for their offset in the step. This wait
  keeps a restart or a reload from adding a round between the planned
  ones.

  The runner does not set timers longer than 30 seconds and reads the
  wall clock again whenever a timer expires. Therefore, it detects planned
  rounds that the computer slept through within 30 seconds after the
  computer wakes. The runner records these rounds in a `rounds_skipped`
  event without measuring them. The next round is planned from the
  current time. The daemon plans the rounds of every runner again with
  `replan/2` when the sleep watch reports the wake. A runner whose timer
  has not expired by then does not record a `rounds_skipped` event.

  Rounds that run while the computer sleeps, or that start right after it
  wakes, are not used for alerts. The sleep watch detects a wake up to 5
  seconds late. Therefore, the runner also compares the clocks itself,
  before and after each round, with the rule of
  `Retrospectrumd.SleepWatch.slept_between?/3`.
  """
  use GenServer
  alias Retrospectrumd.{Clock, CompletedRound, Events, Schedule, SleepWatch, Worker}
  alias Retrospectrumd.Protocol.Probe

  @longest_timer_milliseconds 30_000

  defmodule RunningRound do
    @moduledoc false
    @enforce_keys [:task_reference, :started_at_unix_seconds, :started_reading, :in_grace_period]
    defstruct @enforce_keys

    @typedoc """
    The struct describes the round in progress. `in_grace_period` is true
    when the round started in the grace period after a wake, or when the
    computer woke while the round was running. Such rounds are not used
    for alerts. `started_reading` is {wall clock, monotonic clock} in
    milliseconds at the start of the round.
    """
    @type t :: %__MODULE__{
            task_reference: reference(),
            started_at_unix_seconds: integer(),
            started_reading: {integer(), integer()},
            in_grace_period: boolean()
          }
  end

  defmodule State do
    @moduledoc false
    @enforce_keys [
      :probe,
      :offset_seconds,
      :execute_round,
      :on_round,
      :on_failed_round,
      :record_event,
      :task_supervisor,
      :planned_unix_seconds
    ]
    defstruct @enforce_keys ++
                [
                  timer_reference: nil,
                  armed_reading: nil,
                  armed_timer_milliseconds: 0,
                  running_round: nil,
                  grace_until_unix_seconds: 0,
                  last_round: nil,
                  rounds_completed: 0
                ]

    @typedoc """
    `last_round` is the latest finished round in the form that the status
    API returns, or nil before the first round. `armed_reading` is {wall
    clock, monotonic clock} in milliseconds when the runner set its
    current timer, and `armed_timer_milliseconds` is the delay of that
    timer.
    """
    @type t :: %__MODULE__{
            probe: Retrospectrumd.Protocol.Probe.t(),
            offset_seconds: non_neg_integer(),
            execute_round: (Retrospectrumd.Protocol.Probe.t() ->
                              {:ok, Retrospectrumd.CompletedRound.t()} | {:error, String.t()}),
            on_round: (Retrospectrumd.CompletedRound.t(), boolean() -> term()),
            on_failed_round: (Retrospectrumd.Protocol.Probe.t() -> term()),
            record_event: (String.t(), String.t(), map() -> term()),
            task_supervisor: GenServer.server(),
            planned_unix_seconds: integer(),
            timer_reference: reference() | nil,
            armed_reading: {integer(), integer()} | nil,
            armed_timer_milliseconds: non_neg_integer(),
            running_round: Retrospectrumd.ProbeRunner.RunningRound.t() | nil,
            grace_until_unix_seconds: integer(),
            last_round: map() | nil,
            rounds_completed: non_neg_integer()
          }
  end

  @doc """
  Starts a runner for `:probe`, a `Retrospectrumd.Protocol.Probe` of the
  loaded configuration. The runner calls `:on_round` after each completed
  round. The arguments are the completed round and a boolean that is true
  when the round ran in the grace period after a wake or while the
  computer slept. The runner calls `:on_failed_round` with the probe after
  a round that failed.

  Tests replace the other collaborators of the runner with the remaining
  options.

    * `:execute_round` is a function from the probe to
      `{:ok, completed_round}` or `{:error, message}`.
    * `:record_event` is a function like `Retrospectrumd.Events.record/3`.
    * `:task_supervisor` is the task supervisor that runs the rounds.
    * `:random_integer` is a function like `:rand.uniform/1`. The runner
      calls it when the offset of the probe is "random".
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options) do
    GenServer.start_link(__MODULE__, options)
  end

  @doc """
  Plans the next round from the current time. Rounds that start before
  `grace_until_unix_seconds` are not used for alerts.
  """
  @spec replan(GenServer.server(), integer()) :: :ok
  def replan(runner, grace_until_unix_seconds) do
    GenServer.cast(runner, {:replan, grace_until_unix_seconds})
  end

  @doc "Returns the state of the runner for the status API."
  @spec describe(GenServer.server()) :: map()
  def describe(runner) do
    GenServer.call(runner, :describe)
  end

  @doc """
  Measures one round of the probe and stores it with the worker. Runners
  call this function unless a test replaces it with the `:execute_round`
  option.
  """
  @spec execute_round(Probe.t()) :: {:ok, CompletedRound.t()} | {:error, String.t()}
  def execute_round(probe) do
    # The timeout is one step plus two minutes for the worker. One step is
    # the longest duration of a round.
    timeout_milliseconds = (probe.step_seconds + 120) * 1000

    with {:ok, round} <- Worker.run_round(probe.probe_name, timeout_milliseconds),
         {:ok, completed_round} <- record_round(probe, round) do
      {:ok, completed_round}
    else
      {:error, error} -> {:error, error.message}
    end
  end

  @impl true
  def init(options) do
    probe = Keyword.fetch!(options, :probe)
    random_integer = Keyword.get(options, :random_integer, &:rand.uniform/1)
    offset_seconds = Schedule.offset_seconds(probe.offset, probe.step_seconds, random_integer)
    now_unix_seconds = Clock.now_unix_seconds()

    state = %State{
      probe: probe,
      offset_seconds: offset_seconds,
      execute_round: Keyword.get(options, :execute_round, &execute_round/1),
      on_round: Keyword.get(options, :on_round, fn _completed_round, _in_grace_period -> :ok end),
      on_failed_round: Keyword.get(options, :on_failed_round, fn _probe -> :ok end),
      record_event: Keyword.get(options, :record_event, &Events.record/3),
      task_supervisor: Keyword.get(options, :task_supervisor, Retrospectrumd.TaskSupervisor),
      planned_unix_seconds: first_start(probe, now_unix_seconds, offset_seconds)
    }

    {:ok, arm(state)}
  end

  @impl true
  def handle_call(:describe, _from, %State{} = state) do
    description = %{
      probe_name: state.probe.probe_name,
      probe_type: state.probe.probe_type,
      step_seconds: state.probe.step_seconds,
      offset_seconds: state.offset_seconds,
      pings_per_round: state.probe.pings_per_round,
      target_count: length(state.probe.target_identifiers),
      next_round_unix_seconds: state.planned_unix_seconds,
      round_in_progress: state.running_round != nil,
      rounds_completed: state.rounds_completed,
      last_round: state.last_round
    }

    {:reply, description, state}
  end

  @impl true
  def handle_cast({:replan, grace_until_unix_seconds}, %State{running_round: nil} = state) do
    state = %State{state | grace_until_unix_seconds: grace_until_unix_seconds}
    {:noreply, plan(state, Clock.now_unix_seconds())}
  end

  # The runner stores the new grace period without planning while a round
  # is running. It plans the next round when the running round finishes.
  # The computer woke while the round was running. Therefore, the round is
  # not used for alerts.
  def handle_cast({:replan, grace_until_unix_seconds}, %State{running_round: %RunningRound{}} = state) do
    running_round = %RunningRound{state.running_round | in_grace_period: true}
    {:noreply, %State{state | grace_until_unix_seconds: grace_until_unix_seconds, running_round: running_round}}
  end

  @impl true
  def handle_info(
        {:tick, planned_unix_seconds},
        %State{planned_unix_seconds: planned_unix_seconds, running_round: nil} = state
      ) do
    now_unix_seconds = Clock.now_unix_seconds()
    state = %State{state | timer_reference: nil}

    case Schedule.decide(now_unix_seconds, planned_unix_seconds, state.probe.step_seconds) do
      :wait ->
        {:noreply, arm(state)}

      :run ->
        {:noreply, start_round(state, now_unix_seconds)}

      {:skip, missed_rounds, next_planned_unix_seconds} ->
        state.record_event.(
          "rounds_skipped",
          "Probe #{state.probe.probe_name} did not measure " <>
            Events.describe_count(missed_rounds, "round", "rounds") <>
            " that were due from #{Clock.local_time(planned_unix_seconds)} until now. " <>
            "The computer was asleep or busy. " <>
            "The next round starts at #{Clock.local_time(next_planned_unix_seconds)}.",
          %{probe_name: state.probe.probe_name, missed_rounds: missed_rounds}
        )

        {:noreply, arm(%State{state | planned_unix_seconds: next_planned_unix_seconds})}
    end
  end

  # The runner ignores ticks from the timers of earlier plans and ticks
  # that arrive while a round is running.
  def handle_info({:tick, _planned_unix_seconds}, %State{} = state) do
    {:noreply, state}
  end

  def handle_info(
        {task_reference, result},
        %State{running_round: %RunningRound{task_reference: task_reference} = running_round} = state
      ) do
    Process.demonitor(task_reference, [:flush])
    {:noreply, finish_round(state, running_round, result)}
  end

  def handle_info(
        {:DOWN, task_reference, :process, _pid, reason},
        %State{running_round: %RunningRound{task_reference: task_reference} = running_round} = state
      ) do
    {:noreply, finish_round(state, running_round, {:error, "the round crashed: #{inspect(reason)}"})}
  end

  def handle_info(_unexpected, %State{} = state) do
    {:noreply, state}
  end

  # ------------------------------------------------------------ internals

  # The round is stamped with the time at which it started, as SmokePing
  # stamps its rounds. Its pings belong to the step in which they were sent.
  defp record_round(probe, round) do
    timestamp_unix_seconds = trunc(round.round_started_at_unix_seconds)

    with {:ok, recorded} <- Worker.record_round(probe.probe_name, timestamp_unix_seconds, round.targets) do
      completed_round = %CompletedRound{
        probe_name: probe.probe_name,
        round: round,
        recorded: recorded,
        timestamp_unix_seconds: timestamp_unix_seconds
      }

      {:ok, completed_round}
    end
  end

  defp first_start(%Probe{measured_before: false}, now_unix_seconds, _offset_seconds) do
    now_unix_seconds
  end

  defp first_start(%Probe{measured_before: true} = probe, now_unix_seconds, offset_seconds) do
    Schedule.next_start(now_unix_seconds, probe.step_seconds, offset_seconds)
  end

  defp plan(%State{} = state, from_unix_seconds) do
    planned_unix_seconds = Schedule.next_start(from_unix_seconds, state.probe.step_seconds, state.offset_seconds)
    arm(%State{state | planned_unix_seconds: planned_unix_seconds})
  end

  defp arm(%State{} = state) do
    if state.timer_reference != nil do
      Process.cancel_timer(state.timer_reference)
    end

    delay_milliseconds = state.planned_unix_seconds * 1000 - Clock.now_unix_milliseconds()
    timer_milliseconds = delay_milliseconds |> max(0) |> min(@longest_timer_milliseconds)
    timer_reference = Process.send_after(self(), {:tick, state.planned_unix_seconds}, timer_milliseconds)

    %State{
      state
      | timer_reference: timer_reference,
        armed_reading: SleepWatch.read_clocks(),
        armed_timer_milliseconds: timer_milliseconds
    }
  end

  # A round is in the grace period when it starts before the end of the
  # grace period after the latest known wake. It is also in the grace
  # period when the computer slept while the timer of the round was
  # running. The sleep watch may not have noticed that wake yet.
  defp start_round(%State{} = state, now_unix_seconds) do
    task = Task.Supervisor.async_nolink(state.task_supervisor, fn -> state.execute_round.(state.probe) end)
    started_reading = SleepWatch.read_clocks()

    slept_before_start =
      SleepWatch.slept_between?(state.armed_reading, started_reading, state.armed_timer_milliseconds)

    running_round = %RunningRound{
      task_reference: task.ref,
      started_at_unix_seconds: now_unix_seconds,
      started_reading: started_reading,
      in_grace_period: now_unix_seconds < state.grace_until_unix_seconds or slept_before_start
    }

    %State{state | running_round: running_round}
  end

  defp finish_round(%State{} = state, %RunningRound{} = running_round, result) do
    finished_unix_seconds = Clock.now_unix_seconds()
    running_round = mark_sleep_during_round(running_round)
    error_message = report_result(state, running_round, result)
    report_overrun(state, running_round, finished_unix_seconds)

    last_round = %{
      started_at_unix_seconds: running_round.started_at_unix_seconds,
      finished_at_unix_seconds: finished_unix_seconds,
      succeeded: error_message == nil,
      error_message: error_message
    }

    state = %State{
      state
      | running_round: nil,
        last_round: last_round,
        rounds_completed: state.rounds_completed + 1
    }

    plan(state, max(finished_unix_seconds, state.planned_unix_seconds + 1))
  end

  # Marks the round as in the grace period when the computer slept while
  # it ran. The wall clock then advanced further than the monotonic clock.
  # The interval of the comparison is the monotonic duration of the round.
  # Therefore, only the difference between the two clocks counts.
  defp mark_sleep_during_round(%RunningRound{} = running_round) do
    finished_reading = SleepWatch.read_clocks()
    {_started_wall_milliseconds, started_monotonic_milliseconds} = running_round.started_reading
    {_finished_wall_milliseconds, finished_monotonic_milliseconds} = finished_reading
    round_milliseconds = finished_monotonic_milliseconds - started_monotonic_milliseconds

    if SleepWatch.slept_between?(running_round.started_reading, finished_reading, round_milliseconds) do
      %RunningRound{running_round | in_grace_period: true}
    else
      running_round
    end
  end

  # Passes a completed round to `on_round`, or records why the round
  # failed and passes the probe to `on_failed_round`. Returns the error
  # message of a failed round, or nil for a completed round.
  defp report_result(%State{} = state, %RunningRound{} = running_round, {:ok, completed_round}) do
    report_new_files(state, completed_round)
    state.on_round.(completed_round, running_round.in_grace_period)
    nil
  end

  defp report_result(%State{} = state, %RunningRound{}, {:error, message}) do
    probe_name = state.probe.probe_name

    state.record_event.(
      "round_failed",
      "The round of probe #{probe_name} failed: #{message}. " <>
        "The alert histories of its targets start over, so that alert patterns do not match across the failed round.",
      %{probe_name: probe_name}
    )

    state.on_failed_round.(state.probe)
    message
  end

  # Records a round that finished after the next round should have started.
  defp report_overrun(%State{} = state, %RunningRound{} = running_round, finished_unix_seconds) do
    probe_name = state.probe.probe_name
    step_seconds = state.probe.step_seconds

    if finished_unix_seconds > state.planned_unix_seconds + step_seconds do
      round_seconds = finished_unix_seconds - running_round.started_at_unix_seconds

      state.record_event.(
        "round_overran",
        "The round of probe #{probe_name} took #{round_seconds} s and finished after the next round was due. " <>
          "The rounds that were due while it ran were skipped.",
        %{probe_name: probe_name}
      )
    end
  end

  defp report_new_files(%State{} = state, completed_round) do
    for stored_target <- completed_round.recorded.targets, stored_target.created_new_file do
      state.record_event.(
        "data_file_created",
        "The data file #{Events.describe_path(stored_target.data_file_path)} was created for #{stored_target.target_identifier}.",
        %{target_identifier: stored_target.target_identifier, data_file_path: stored_target.data_file_path}
      )
    end
  end
end
