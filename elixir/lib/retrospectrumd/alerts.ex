defmodule Retrospectrumd.Alerts do
  @moduledoc """
  The alerts process tracks the alert state of the targets. It keeps the
  recent rounds of each target with alerts in a `Retrospectrumd.History`,
  together with the active alerts and the times at which they were
  raised. It evaluates the alerts of the measured targets after each
  round and sends the notifications. The Go worker matches the patterns
  (`alerts.evaluate`). Therefore, `retro alerts test` and the daemon use
  the same code to match patterns.

  Rounds measured shortly after the computer wakes are stored but not used
  for alerts, because the network is often unavailable immediately after
  a wake. A failed round of a probe starts the histories of its targets
  over, as a sleep does. Therefore, alert patterns never match across a
  round that was not measured.

  The process saves the active alerts and the histories in the state
  directory after each change (see `Retrospectrumd.AlertStateFile`) and
  restores them when it starts. It continues a saved history when the
  newest round is at most two steps and one minute old, as after a
  restart of the worker. Older histories start over as after a sleep.
  Alerts that were active stay active until an evaluation of their
  patterns returns `:does_not_match`.

  A reload that removes an active alert from a target clears the alert.
  The process records an `alert_cleared` event. It also sends a cleared
  notification when the alert is edge-triggered. Therefore, alert programs
  that track raised alerts receive the argument 0.

  `test/2` sends a test notification to each recipient of the alerts and
  returns the result of each delivery (POST /v1/alerts/test).
  """
  use GenServer

  alias Retrospectrumd.{
    AlertState,
    AlertStateFile,
    Clock,
    CompletedRound,
    Events,
    History,
    Notification,
    Notifier,
    Suggest,
    Worker
  }

  alias Retrospectrumd.Protocol.{LoadedConfiguration, Recipient}

  # The process continues saved histories whose newest round is at most
  # two steps plus this many seconds old.
  @restore_slack_seconds 60

  # Programs that deliver notifications are killed after 60 seconds (see
  # `Retrospectrumd.Notifier`). A test delivery that has not finished after
  # 90 seconds is reported as failed.
  @test_delivery_timeout_milliseconds 90_000

  # The number of test deliveries that run at the same time.
  @test_delivery_concurrency 8

  # Alert programs receive this variable with the value 1 in a test.
  @test_environment [{"RETROSPECTRUM_ALERT_TEST", "1"}]

  defmodule State do
    @moduledoc false
    alias Retrospectrumd.Protocol.{Alert, MailSettings, Recipient, Target}

    @enforce_keys [:evaluate, :deliver, :deliver_test, :record_event, :state_path, :restored]
    defstruct @enforce_keys ++
                [
                  alerts_by_name: %{},
                  alert_names_in_order: [],
                  targets_by_identifier: %{},
                  target_identifiers_in_order: [],
                  mail_settings: nil,
                  histories: %{},
                  probed_addresses: %{},
                  active_alerts: %{},
                  saving_fails: false
                ]

    @typedoc """
    `histories` contains the histories of the targets with alerts, by
    target identifier. `probed_addresses` contains the address that the
    latest round of each target measured. `active_alerts` maps the active
    alerts, as {target identifier, alert name} pairs, to the Unix time at
    which they were raised, or to nil when that time is unknown.
    `mail_settings` is nil before the first configuration. `state_path` is
    the file of the saved state, or nil when the process does not save
    its state. `restored` contains the saved state until the process
    applies the first configuration. `saving_fails` is true after a failed
    save. The process uses it to record a failed save only once until a
    save succeeds.
    """
    @type t :: %__MODULE__{
            evaluate: ([Retrospectrumd.Worker.alert_evaluation()] ->
                         {:ok, [Retrospectrumd.AlertState.pattern_outcome()]} | {:error, String.t()}),
            deliver: (Retrospectrumd.Notification.t(), [Recipient.t()], MailSettings.t() -> term()),
            deliver_test: (Retrospectrumd.Notification.t(), Recipient.t(), MailSettings.t() ->
                             :ok | {:error, String.t()}),
            record_event: (String.t(), String.t(), map() -> term()),
            state_path: String.t() | nil,
            restored: Retrospectrumd.AlertStateFile.Saved.t(),
            alerts_by_name: %{String.t() => Alert.t()},
            alert_names_in_order: [String.t()],
            targets_by_identifier: %{String.t() => Target.t()},
            target_identifiers_in_order: [String.t()],
            mail_settings: MailSettings.t() | nil,
            histories: %{String.t() => Retrospectrumd.History.t()},
            probed_addresses: %{String.t() => String.t()},
            active_alerts: %{{String.t(), String.t()} => integer() | nil},
            saving_fails: boolean()
          }
  end

  @typedoc """
  The map describes one delivery of POST /v1/alerts/test. `recipient` is
  written as in the configuration, and `recipient_kind` is
  "desktop_notification", "email" or "program". `error_message` is nil
  when the delivery succeeded.
  """
  @type test_delivery :: %{
          alert_name: String.t(),
          target_identifier: String.t(),
          recipient: String.t(),
          recipient_kind: String.t(),
          succeeded: boolean(),
          error_message: String.t() | nil,
          duration_milliseconds: non_neg_integer()
        }

  @doc """
  Starts the alerts process under the registered name `:name`. The name
  defaults to `Retrospectrumd.Alerts`. The process saves its state in
  `:state_directory` when this option is set. It restores the state from
  there. Outgoing mail is also written to a subdirectory of it before
  sendmail reads the mail. `:notifier_program` is the program of the macOS
  notifier app, or nil.

  Tests replace the collaborators of the process with the remaining
  options.

    * `:evaluate` is a function from a list of evaluations to
      `{:ok, [pattern_outcome]}` or `{:error, message}`.
    * `:deliver` is a function of the notification, the recipients and the
      mail settings. It delivers in the background.
    * `:deliver_test` is a function of a test notification, one recipient
      and the mail settings. It delivers the notification and returns
      `:ok` or `{:error, message}`.
    * `:record_event` is a function of the kind, the description and the
      details of an event.
  """
  @spec start_link(keyword()) :: GenServer.on_start()
  def start_link(options \\ []) do
    GenServer.start_link(__MODULE__, options, name: Keyword.get(options, :name, __MODULE__))
  end

  @doc """
  Sets the alerts and targets of a loaded configuration. The process keeps
  the histories of the targets that are still configured. It clears the
  active alerts that the configuration no longer applies to their targets.
  """
  @spec configure(LoadedConfiguration.t(), GenServer.server()) :: :ok
  def configure(loaded_configuration, server \\ __MODULE__) do
    GenServer.call(server, {:configure, loaded_configuration})
  end

  @doc """
  Adds the results of a round to the histories and evaluates the alerts
  of its targets. A round with `in_grace_period` set is not used for
  alerts. The process records a `round_not_used_for_alerts` event for it
  when a target of the round has alerts.
  """
  @spec round_completed(CompletedRound.t(), boolean(), GenServer.server()) :: :ok
  def round_completed(completed_round, in_grace_period, server \\ __MODULE__) do
    GenServer.cast(server, {:round_completed, completed_round, in_grace_period})
  end

  @doc """
  Starts the histories of the targets over after a failed round of their
  probe, because the round does not have values for them.
  """
  @spec round_failed([String.t()], GenServer.server()) :: :ok
  def round_failed(target_identifiers, server \\ __MODULE__) do
    GenServer.cast(server, {:round_failed, target_identifiers})
  end

  @doc """
  Empties all histories, because rounds from before the sleep must not be
  evaluated together with rounds after it.
  """
  @spec computer_woke(GenServer.server()) :: :ok
  def computer_woke(server \\ __MODULE__) do
    GenServer.cast(server, :computer_woke)
  end

  @doc """
  Returns a map from target identifiers to their active alerts, sorted by
  name. Each alert has its name and the Unix time at which it was raised.
  The time is nil when it is unknown, as for alerts restored from the
  state file of an earlier version.
  """
  @spec active_alerts(GenServer.server()) :: %{
          String.t() => [%{alert_name: String.t(), raised_at_unix_seconds: integer() | nil}]
        }
  def active_alerts(server \\ __MODULE__) do
    GenServer.call(server, :active_alerts)
  end

  @doc """
  Sends a test notification to each recipient of the alert `alert_name`,
  or of all alerts when `alert_name` is nil, and waits for the results.
  The recipients of an alert are its `to` list and the `alertee`
  recipients of the targets that use it. Each recipient receives one
  notification. Alerts that are not used by any target are not tested.
  The deliveries run in tasks of the calling process. Therefore, the alerts process
  continues to evaluate rounds in the meantime.

  The function returns `{:error, :unknown_alert, message}` when the
  configuration does not define the alert, and
  `{:error, :unused_alert, message}` when the targets do not use it.
  """
  @spec test(String.t() | nil, GenServer.server()) ::
          {:ok, [test_delivery()]} | {:error, :unknown_alert | :unused_alert, String.t()}
  def test(alert_name, server \\ __MODULE__) do
    case GenServer.call(server, {:plan_test, alert_name}) do
      {:ok, test_plan} -> {:ok, run_test_deliveries(test_plan)}
      {:error, reason, message} -> {:error, reason, message}
    end
  end

  @doc """
  Sends the evaluations to the worker and returns their outcomes in the
  same order. The alerts process calls this function unless a test
  replaces it with the `:evaluate` option.
  """
  @spec evaluate_with_worker([Worker.alert_evaluation()]) ::
          {:ok, [AlertState.pattern_outcome()]} | {:error, String.t()}
  def evaluate_with_worker(evaluations) do
    case Worker.evaluate_alerts(evaluations) do
      {:ok, pattern_outcomes} -> {:ok, pattern_outcomes}
      {:error, error} -> {:error, error.message}
    end
  end

  @impl true
  def init(options) do
    # The process traps exits to finish the evaluation of the current round
    # when the daemon stops. The evaluation ends with saving the state. An
    # untrapped exit would stop the process in the middle of the
    # evaluation. The saved state would then lack an alert that the
    # process had just raised.
    Process.flag(:trap_exit, true)
    state_directory = Keyword.get(options, :state_directory)
    notifier_program = Keyword.get(options, :notifier_program)
    record_event = Keyword.get(options, :record_event, &Events.record/3)

    state_path =
      case state_directory do
        nil -> nil
        directory -> AlertStateFile.path(directory)
      end

    delivery_options = [mail_directory: mail_directory(state_directory), notifier_program: notifier_program]

    default_deliver = fn notification, recipients, mail_settings ->
      Notifier.deliver(notification, recipients, mail_settings, delivery_options)
    end

    default_deliver_test = fn notification, recipient, mail_settings ->
      Notifier.deliver_to(notification, recipient, mail_settings, [environment: @test_environment] ++ delivery_options)
    end

    state = %State{
      evaluate: Keyword.get(options, :evaluate, &evaluate_with_worker/1),
      deliver: Keyword.get(options, :deliver, default_deliver),
      deliver_test: Keyword.get(options, :deliver_test, default_deliver_test),
      record_event: record_event,
      state_path: state_path,
      restored: load_saved_state(state_path, record_event)
    }

    {:ok, state}
  end

  @impl true
  def handle_call({:configure, configuration}, _from, %State{} = state) do
    alerts_by_name = Map.new(configuration.alerts, fn alert -> {alert.alert_name, alert} end)
    targets_by_identifier = Map.new(configuration.targets, fn target -> {target.target_identifier, target} end)

    {active_alerts, removed_alerts} =
      state.restored.active_alerts
      |> Map.merge(state.active_alerts)
      |> Map.split_with(fn {{target_identifier, alert_name}, _raised_at_unix_seconds} ->
        alert_configured?(targets_by_identifier, target_identifier, alert_name)
      end)

    # The removed alerts are cleared with the previous configuration,
    # because the new one no longer describes them.
    state = clear_removed_alerts(state, removed_alerts)

    state = %State{
      state
      | alerts_by_name: alerts_by_name,
        alert_names_in_order: Enum.map(configuration.alerts, fn alert -> alert.alert_name end),
        targets_by_identifier: targets_by_identifier,
        target_identifiers_in_order: Enum.map(configuration.targets, fn target -> target.target_identifier end),
        mail_settings: configuration.mail,
        histories: configured_histories(state, configuration, alerts_by_name, targets_by_identifier),
        active_alerts: active_alerts,
        restored: %AlertStateFile.Saved{}
    }

    {:reply, :ok, save(state)}
  end

  def handle_call(:active_alerts, _from, %State{} = state) do
    active_alerts =
      state.active_alerts
      |> Enum.group_by(
        fn {{target_identifier, _alert_name}, _raised_at_unix_seconds} -> target_identifier end,
        fn {{_target_identifier, alert_name}, raised_at_unix_seconds} ->
          %{alert_name: alert_name, raised_at_unix_seconds: raised_at_unix_seconds}
        end
      )
      |> Map.new(fn {target_identifier, alerts} ->
        {target_identifier, Enum.sort_by(alerts, fn active_alert -> active_alert.alert_name end)}
      end)

    {:reply, active_alerts, state}
  end

  def handle_call({:plan_test, alert_name}, _from, %State{} = state) do
    case alerts_to_test(state, alert_name) do
      {:ok, alerts} ->
        test_plan = %{
          deliveries: Enum.flat_map(alerts, fn alert -> test_deliveries_of_alert(state, alert) end),
          deliver_test: state.deliver_test,
          record_event: state.record_event,
          mail_settings: state.mail_settings
        }

        {:reply, {:ok, test_plan}, state}

      {:error, reason, message} ->
        {:reply, {:error, reason, message}, state}
    end
  end

  @impl true
  def handle_cast({:round_completed, completed_round, in_grace_period}, %State{} = state) do
    state = remember_probed_addresses(state, completed_round)

    watched_targets =
      Enum.filter(completed_round.round.targets, fn target ->
        Map.has_key?(state.histories, target.target_identifier)
      end)

    cond do
      watched_targets == [] ->
        {:noreply, state}

      in_grace_period ->
        state.record_event.(
          "round_not_used_for_alerts",
          "The round of probe #{completed_round.probe_name} ran while the computer slept or shortly after it woke. " <>
            "It is stored but not used for alerts.",
          %{probe_name: completed_round.probe_name}
        )

        {:noreply, state}

      true ->
        histories =
          Enum.reduce(watched_targets, state.histories, fn target, histories ->
            Map.update!(histories, target.target_identifier, fn history ->
              History.push(
                history,
                target.packet_loss_percent,
                target.median_round_trip_time_milliseconds,
                completed_round.timestamp_unix_seconds
              )
            end)
          end)

        state = %State{state | histories: histories}
        target_identifiers = Enum.map(watched_targets, fn target -> target.target_identifier end)
        {:noreply, state |> evaluate_targets(target_identifiers, completed_round) |> save()}
    end
  end

  def handle_cast({:round_failed, target_identifiers}, %State{} = state) do
    histories =
      Enum.reduce(target_identifiers, state.histories, fn target_identifier, histories ->
        case Map.fetch(histories, target_identifier) do
          {:ok, history} -> Map.put(histories, target_identifier, History.restart_after_gap(history))
          :error -> histories
        end
      end)

    {:noreply, save(%State{state | histories: histories})}
  end

  def handle_cast(:computer_woke, %State{} = state) do
    histories =
      Map.new(state.histories, fn {target_identifier, history} ->
        {target_identifier, History.restart_after_gap(history)}
      end)

    {:noreply, save(%State{state | histories: histories})}
  end

  # ------------------------------------------------------------ internals for configurations

  defp mail_directory(nil) do
    nil
  end

  defp mail_directory(state_directory) do
    Path.join(state_directory, "outgoing-mail")
  end

  defp load_saved_state(nil, _record_event) do
    %AlertStateFile.Saved{}
  end

  defp load_saved_state(state_path, record_event) do
    case AlertStateFile.load(state_path) do
      {:ok, saved} ->
        saved

      {:error, message} ->
        record_event.(
          "alert_state_not_restored",
          "The active alerts and the alert histories from before the restart were not restored: #{message}.",
          %{}
        )

        %AlertStateFile.Saved{}
    end
  end

  # Returns the histories of the targets with alerts in the new
  # configuration. A target keeps its known history. Otherwise, it
  # continues its saved history or starts a new one.
  defp configured_histories(%State{} = state, configuration, alerts_by_name, targets_by_identifier) do
    step_seconds_by_probe_name = Map.new(configuration.probes, fn probe -> {probe.probe_name, probe.step_seconds} end)
    now_unix_seconds = Clock.now_unix_seconds()

    for {target_identifier, target} <- targets_by_identifier, target.alert_names != [], into: %{} do
      capacity = history_capacity(alerts_by_name, target)
      step_seconds = Map.fetch!(step_seconds_by_probe_name, target.probe_name)

      history =
        case {Map.fetch(state.histories, target_identifier), Map.fetch(state.restored.histories, target_identifier)} do
          {{:ok, known_history}, _restored} -> History.with_capacity(known_history, capacity)
          {:error, {:ok, saved_history}} -> restore_history(saved_history, capacity, step_seconds, now_unix_seconds)
          {:error, :error} -> History.new(capacity)
        end

      {target_identifier, history}
    end
  end

  # Continues a saved history when its newest round is recent enough for
  # the next round to follow it. Otherwise, the history starts over.
  defp restore_history(saved_history, capacity, step_seconds, now_unix_seconds) do
    history = History.with_capacity(saved_history, capacity)

    case history.last_round_unix_seconds do
      nil ->
        history

      last_round_unix_seconds ->
        if now_unix_seconds - last_round_unix_seconds <= 2 * step_seconds + @restore_slack_seconds do
          history
        else
          History.restart_after_gap(history)
        end
    end
  end

  # Clears the active alerts that a new configuration no longer applies to
  # their targets. The state still contains the previous configuration.
  defp clear_removed_alerts(%State{} = state, removed_alerts) do
    removed_alerts
    |> Enum.sort()
    |> Enum.each(fn {{target_identifier, alert_name}, raised_at_unix_seconds} ->
      clear_removed_alert(state, target_identifier, alert_name, raised_at_unix_seconds)
    end)

    state
  end

  # The previous configuration is unknown for alerts restored from the
  # state file. In that case, the process records the event without a
  # notification.
  defp clear_removed_alert(%State{} = state, target_identifier, alert_name, raised_at_unix_seconds) do
    case {Map.fetch(state.alerts_by_name, alert_name), Map.fetch(state.targets_by_identifier, target_identifier)} do
      {{:ok, alert}, {:ok, target}} ->
        notification = %Notification{
          build_notification(state, target, alert, :cleared, Clock.now_unix_seconds())
          | removed_from_configuration: true,
            active_since_unix_seconds: raised_at_unix_seconds
        }

        recipients = alert.recipient_list ++ target.additional_recipients
        record_alert_event(state, notification, recipients, %{reason: "removed_from_configuration"})

        if alert.edge_triggered do
          state.deliver.(notification, recipients, state.mail_settings)
        end

      _restored_alert ->
        state.record_event.(
          "alert_cleared",
          "The alert #{alert_name} was cleared for #{target_identifier}, " <>
            "because the configuration no longer applies the alert to the target.",
          %{
            target_identifier: target_identifier,
            alert_name: alert_name,
            reason: "removed_from_configuration",
            recipients: [],
            recipient_count: 0
          }
        )
    end
  end

  defp save(%State{state_path: nil} = state) do
    state
  end

  defp save(%State{} = state) do
    case AlertStateFile.save(state.state_path, state.active_alerts, state.histories) do
      :ok ->
        %State{state | saving_fails: false}

      {:error, _message} when state.saving_fails ->
        state

      {:error, message} ->
        state.record_event.(
          "alert_state_not_saved",
          "The active alerts and the alert histories were not saved: #{message}. " <>
            "They are lost if the daemon restarts before they can be saved again.",
          %{}
        )

        %State{state | saving_fails: true}
    end
  end

  # Returns the number of rounds in the history of a target. This number
  # is the largest `history_rounds_needed` of its alerts.
  defp history_capacity(alerts_by_name, target) do
    target.alert_names
    |> Enum.map(fn alert_name -> Map.fetch!(alerts_by_name, alert_name).history_rounds_needed end)
    |> Enum.max()
  end

  defp alert_configured?(targets_by_identifier, target_identifier, alert_name) do
    case Map.fetch(targets_by_identifier, target_identifier) do
      {:ok, target} -> alert_name in target.alert_names
      :error -> false
    end
  end

  # ------------------------------------------------------------ internals for rounds

  # Notifications show the measured address of targets such as `_gateway`,
  # whose address changes.
  defp remember_probed_addresses(%State{} = state, completed_round) do
    probed_addresses =
      Enum.reduce(completed_round.round.targets, state.probed_addresses, fn target, probed_addresses ->
        Map.put(probed_addresses, target.target_identifier, target.probed_address)
      end)

    %State{state | probed_addresses: probed_addresses}
  end

  defp evaluate_targets(%State{} = state, target_identifiers, completed_round) do
    evaluation_requests =
      Enum.flat_map(target_identifiers, fn target_identifier ->
        evaluation_requests_of_target(state, target_identifier)
      end)

    evaluations = Enum.map(evaluation_requests, fn {_target_identifier, _alert_name, evaluation} -> evaluation end)
    evaluation_result = state.evaluate.(evaluations)
    apply_evaluation_result(state, evaluation_requests, evaluation_result, completed_round)
  end

  # Returns {target identifier, alert name, evaluation} tuples for the
  # alerts of the target. The worker passes only the names of defined
  # alerts in `alert_names`.
  defp evaluation_requests_of_target(%State{} = state, target_identifier) do
    history = Map.fetch!(state.histories, target_identifier)
    target = Map.fetch!(state.targets_by_identifier, target_identifier)

    Enum.map(target.alert_names, fn alert_name ->
      alert = Map.fetch!(state.alerts_by_name, alert_name)

      evaluation = %{
        alert_name: alert_name,
        values: History.values(history, alert.alert_type),
        complete_since_start: history.complete_since_start,
        earlier_rounds_unknown: History.earlier_rounds_unknown?(history)
      }

      {target_identifier, alert_name, evaluation}
    end)
  end

  defp apply_evaluation_result(%State{} = state, evaluation_requests, evaluation_result, completed_round) do
    case evaluation_result do
      {:ok, pattern_outcomes} when length(pattern_outcomes) == length(evaluation_requests) ->
        evaluation_requests
        |> Enum.zip(pattern_outcomes)
        |> Enum.reduce(state, fn {{target_identifier, alert_name, _evaluation}, pattern_outcome}, updated_state ->
          apply_evaluation(updated_state, target_identifier, alert_name, pattern_outcome, completed_round)
        end)

      {:ok, pattern_outcomes} ->
        state.record_event.(
          "alerts_not_evaluated",
          "The alerts for the targets of probe #{completed_round.probe_name} were not evaluated for this round. " <>
            "The worker returned " <>
            "#{Events.describe_count(length(pattern_outcomes), "evaluation", "evaluations")} " <>
            "instead of #{length(evaluation_requests)}.",
          %{probe_name: completed_round.probe_name}
        )

        state

      {:error, message} ->
        state.record_event.(
          "alerts_not_evaluated",
          "The alerts for the targets of probe #{completed_round.probe_name} were not evaluated for this round: " <>
            "#{message}.",
          %{probe_name: completed_round.probe_name}
        )

        state
    end
  end

  # An alert keeps the time of the round in which it became active for as
  # long as it stays active.
  defp apply_evaluation(%State{} = state, target_identifier, alert_name, pattern_outcome, completed_round) do
    alert = Map.fetch!(state.alerts_by_name, alert_name)
    target = Map.fetch!(state.targets_by_identifier, target_identifier)
    active_alert = {target_identifier, alert_name}
    was_active = Map.has_key?(state.active_alerts, active_alert)
    raised_at_unix_seconds = Map.get(state.active_alerts, active_alert)

    {active_now, transitions} = AlertState.evaluate(was_active, pattern_outcome, alert.edge_triggered)

    Enum.each(transitions, fn transition ->
      notification = %Notification{
        build_notification(state, target, alert, transition, completed_round.timestamp_unix_seconds)
        | active_since_unix_seconds: raised_at_unix_seconds
      }

      recipients = alert.recipient_list ++ target.additional_recipients
      record_alert_event(state, notification, recipients, %{})
      state.deliver.(notification, recipients, state.mail_settings)
    end)

    active_alerts =
      if active_now do
        Map.put_new(state.active_alerts, active_alert, completed_round.timestamp_unix_seconds)
      else
        Map.delete(state.active_alerts, active_alert)
      end

    %State{state | active_alerts: active_alerts}
  end

  defp build_notification(%State{} = state, target, alert, transition, occurred_at_unix_seconds) do
    history = Map.fetch!(state.histories, target.target_identifier)

    %Notification{
      alert_name: alert.alert_name,
      alert_type: alert.alert_type,
      transition: transition,
      target_identifier: target.target_identifier,
      host: target.host,
      probed_address: Map.get(state.probed_addresses, target.target_identifier),
      pattern: alert.pattern,
      pattern_explanation: alert.pattern_explanation,
      comment: alert.comment,
      loss_percent_history: history.loss_percent,
      median_milliseconds_history: history.median_milliseconds,
      occurred_at_unix_seconds: occurred_at_unix_seconds,
      edge_triggered: alert.edge_triggered
    }
  end

  # Records the `alert_raised`, `alert_cleared` or `alert_matched` event of
  # a notification, with the recipients as the configuration writes them.
  defp record_alert_event(%State{} = state, notification, recipients, extra_details) do
    details =
      Map.merge(
        %{
          target_identifier: notification.target_identifier,
          alert_name: notification.alert_name,
          recipients: Enum.map(recipients, &Recipient.written_form/1),
          recipient_count: length(recipients)
        },
        extra_details
      )

    state.record_event.("alert_#{notification.transition}", Notification.event_description(notification), details)
  end

  # ------------------------------------------------------------ internals for tests of the delivery

  defp alerts_to_test(%State{} = state, nil) do
    alerts = Enum.map(state.alert_names_in_order, fn alert_name -> Map.fetch!(state.alerts_by_name, alert_name) end)
    {:ok, alerts}
  end

  defp alerts_to_test(%State{} = state, alert_name) do
    case Map.fetch(state.alerts_by_name, alert_name) do
      {:ok, alert} ->
        if targets_using_alert(state, alert_name) == [] do
          {:error, :unused_alert,
           "the alert #{inspect(alert_name)} is not used by any target (add it to the alerts setting of a target)"}
        else
          {:ok, [alert]}
        end

      :error ->
        suggestion = Suggest.did_you_mean(alert_name, state.alert_names_in_order)
        {:error, :unknown_alert, "unknown alert #{inspect(alert_name)}#{suggestion}"}
    end
  end

  defp targets_using_alert(%State{} = state, alert_name) do
    state.target_identifiers_in_order
    |> Enum.map(fn target_identifier -> Map.fetch!(state.targets_by_identifier, target_identifier) end)
    |> Enum.filter(fn target -> alert_name in target.alert_names end)
  end

  # Returns one delivery for each distinct recipient of the alert. The
  # recipients of the alert's `to` list receive the notification of the
  # first target that uses the alert. The `alertee` recipients of a target
  # receive the notification of that target.
  defp test_deliveries_of_alert(%State{} = state, alert) do
    case targets_using_alert(state, alert.alert_name) do
      [] ->
        []

      [first_target | _other_targets] = targets ->
        alert_recipients = Enum.map(alert.recipient_list, fn recipient -> {recipient, first_target} end)

        target_recipients =
          Enum.flat_map(targets, fn target ->
            Enum.map(target.additional_recipients, fn recipient -> {recipient, target} end)
          end)

        (alert_recipients ++ target_recipients)
        |> Enum.uniq_by(fn {recipient, _target} -> recipient end)
        |> Enum.map(fn {recipient, target} ->
          notification = %Notification{
            build_notification(state, target, alert, :raised, Clock.now_unix_seconds())
            | test: true
          }

          %{notification: notification, recipient: recipient}
        end)
    end
  end

  # Runs in the process that called `test/2`.
  defp run_test_deliveries(test_plan) do
    test_plan.deliveries
    |> Task.async_stream(fn delivery -> run_test_delivery(test_plan, delivery) end,
      max_concurrency: @test_delivery_concurrency,
      timeout: @test_delivery_timeout_milliseconds,
      on_timeout: :kill_task,
      ordered: true
    )
    |> Enum.zip(test_plan.deliveries)
    |> Enum.map(fn {task_result, delivery} ->
      test_delivery =
        case task_result do
          {:ok, test_delivery} ->
            test_delivery

          {:exit, _reason} ->
            message = "the delivery did not finish within #{div(@test_delivery_timeout_milliseconds, 1000)} s"
            test_delivery(delivery, {:error, message}, @test_delivery_timeout_milliseconds)
        end

      record_test_delivery(test_plan, delivery, test_delivery)
    end)
  end

  defp run_test_delivery(test_plan, delivery) do
    started_at_milliseconds = Clock.monotonic_milliseconds()
    outcome = test_plan.deliver_test.(delivery.notification, delivery.recipient, test_plan.mail_settings)
    test_delivery(delivery, outcome, Clock.monotonic_milliseconds() - started_at_milliseconds)
  end

  defp test_delivery(delivery, outcome, duration_milliseconds) do
    error_message =
      case outcome do
        :ok -> nil
        {:error, message} -> message
      end

    %{
      alert_name: delivery.notification.alert_name,
      target_identifier: delivery.notification.target_identifier,
      recipient: Recipient.written_form(delivery.recipient),
      recipient_kind: Atom.to_string(delivery.recipient.recipient_kind),
      succeeded: error_message == nil,
      error_message: error_message,
      duration_milliseconds: duration_milliseconds
    }
  end

  # Records an `alert_tested` event for each delivery and returns the
  # delivery.
  defp record_test_delivery(test_plan, delivery, test_delivery) do
    recipient_description = Notifier.describe_recipient(delivery.recipient)
    subject = "The test notification of the alert #{test_delivery.alert_name} for #{test_delivery.target_identifier}"

    description =
      case test_delivery.error_message do
        nil -> "#{subject} was delivered to #{recipient_description}."
        message -> "#{subject} could not be delivered to #{recipient_description}: #{message}."
      end

    test_plan.record_event.("alert_tested", description, Map.delete(test_delivery, :duration_milliseconds))
    test_delivery
  end
end
