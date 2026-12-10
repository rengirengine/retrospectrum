# This script is a reference model of rrdtool's update algorithm for GAUGE
# data sources. Only the test in go/internal/rrd/reference_test.go uses it,
# to check that the Go engine computes exactly the same bits.
#
# The model is an independent, line-by-line port of the relevant parts of
# rrdtool 1.4's src/rrd_update.c (update_pdp_prep, calculate_elapsed_steps,
# simple_update, process_pdp_st, update_all_cdp_prep, update_cdp,
# initialize_cdp_val, initialize_carry_over, calculate_cdp_val,
# write_to_rras) and of the initial scratch values of rrd_create.c.
#
# The script requires Erlang/OTP 27 or newer, because it uses the :json
# module.
#
#   elixir tests/rrdref/rrdref.exs < scenarios.json
#
# Floats are exchanged as hexadecimal text such as "0x1.8p+01", so that
# their precision is preserved. The scenarios are read from standard input
# in this form.
#   {"scenarios": [{"step", "start", "ds": [{"hb", "min", "max"}],
#                   "rra": [{"cf", "xff", "steps", "rows"}],
#                   "updates": [[time, [hexadecimal value, ...]], ...]}]}
# The results are written to standard output in this form.
#   {"results": [{"last", "pdp": [{"unk", "val"}],
#                 "cdp": [[{"val", "unk", "pri", "sec"}, ...], ...],
#                 "cur_row": [...],
#                 "rows": [[[hexadecimal value, ...] per row] per archive]}]}

defmodule RrdReference.Double do
  @moduledoc """
  This module computes with IEEE 754 doubles in the same way as rrdtool's C
  code.

  Erlang floats are always finite. Erlang raises an error instead when the
  result of an operation would be NaN or infinite. rrdtool's algorithm
  requires both kinds of values. In that algorithm, unknown values are NaN,
  while running minimums and maximums start at an infinity. Therefore, the
  values in this module are floats or one of the atoms `:nan`,
  `:positive_infinity` and `:negative_infinity`. `RrdReference.Database`
  uses this module for all operations on such values. For finite operands,
  the result is the processor's own IEEE 754 result, including signed
  zeros.
  """

  @type t :: float() | :nan | :positive_infinity | :negative_infinity

  @doc "Returns true when the value is NaN."
  @spec nan?(t()) :: boolean()
  def nan?(value) do
    value == :nan
  end

  @doc "Converts the integer to a double. The conversion is exact, because all integers here are less than 2 to the power of 53."
  @spec from_integer(integer()) :: float()
  def from_integer(integer) when is_integer(integer) do
    integer * 1.0
  end

  @doc "Returns the sum of a and b."
  @spec add(t(), t()) :: t()
  def add(:nan, _b) do
    :nan
  end

  def add(_a, :nan) do
    :nan
  end

  def add(:positive_infinity, :negative_infinity) do
    :nan
  end

  def add(:negative_infinity, :positive_infinity) do
    :nan
  end

  def add(:positive_infinity, _b) do
    :positive_infinity
  end

  def add(:negative_infinity, _b) do
    :negative_infinity
  end

  def add(_a, :positive_infinity) do
    :positive_infinity
  end

  def add(_a, :negative_infinity) do
    :negative_infinity
  end

  # The sum of two finite values overflows only when both have the same
  # sign, which is also the sign of the resulting infinity.
  def add(a, b) when is_float(a) and is_float(b) do
    a + b
  rescue
    ArithmeticError -> infinity(negative?(a))
  end

  @doc "Returns the difference of a and b, which IEEE 754 defines as the sum of a and the negation of b."
  @spec subtract(t(), t()) :: t()
  def subtract(a, b) do
    add(a, negate(b))
  end

  @doc "Returns the product of a and b."
  @spec multiply(t(), t()) :: t()
  def multiply(:nan, _b) do
    :nan
  end

  def multiply(_a, :nan) do
    :nan
  end

  def multiply(a, b) when is_atom(a) or is_atom(b) do
    if zero?(a) or zero?(b) do
      :nan
    else
      infinity(negative?(a) != negative?(b))
    end
  end

  def multiply(a, b) when is_float(a) and is_float(b) do
    a * b
  rescue
    ArithmeticError -> infinity(negative?(a) != negative?(b))
  end

  @doc """
  Returns the quotient of a and b. The division of a nonzero value by zero
  results in an infinity with the sign of the quotient, while zero divided
  by zero is NaN.
  """
  @spec divide(t(), t()) :: t()
  def divide(:nan, _b) do
    :nan
  end

  def divide(_a, :nan) do
    :nan
  end

  def divide(a, b) when is_atom(a) and is_atom(b) do
    :nan
  end

  def divide(a, b) when is_atom(a) do
    infinity(negative?(a) != negative?(b))
  end

  def divide(a, b) when is_atom(b) do
    signed_zero(negative?(a) != negative?(b))
  end

  def divide(a, b) when is_float(a) and is_float(b) do
    cond do
      zero?(a) and zero?(b) -> :nan
      zero?(b) -> infinity(negative?(a) != negative?(b))
      true -> divide_finite(a, b)
    end
  end

  @doc "Returns true when a is less than b, and false when either value is NaN."
  @spec less_than?(t(), t()) :: boolean()
  def less_than?(:nan, _b) do
    false
  end

  def less_than?(_a, :nan) do
    false
  end

  def less_than?(a, a) when is_atom(a) do
    false
  end

  def less_than?(:negative_infinity, _b) do
    true
  end

  def less_than?(_a, :positive_infinity) do
    true
  end

  def less_than?(:positive_infinity, _b) do
    false
  end

  def less_than?(_a, :negative_infinity) do
    false
  end

  def less_than?(a, b) when is_float(a) and is_float(b) do
    a < b
  end

  @doc "Returns true when a is greater than b, and false when either value is NaN."
  @spec greater_than?(t(), t()) :: boolean()
  def greater_than?(a, b) do
    less_than?(b, a)
  end

  # ------------------------------------------------------------ internals

  defp divide_finite(a, b) do
    a / b
  rescue
    ArithmeticError -> infinity(negative?(a) != negative?(b))
  end

  defp negate(:nan) do
    :nan
  end

  defp negate(:positive_infinity) do
    :negative_infinity
  end

  defp negate(:negative_infinity) do
    :positive_infinity
  end

  defp negate(value) when is_float(value) do
    value * -1.0
  end

  defp zero?(value) when is_float(value) do
    value == 0.0
  end

  defp zero?(_infinity) do
    false
  end

  # Returns true when the sign bit is set, as it is for -0.0.
  defp negative?(:positive_infinity) do
    false
  end

  defp negative?(:negative_infinity) do
    true
  end

  defp negative?(value) when is_float(value) do
    <<sign_bit::1, _rest::63>> = <<value::float-64>>
    sign_bit == 1
  end

  defp infinity(negative) do
    if negative do
      :negative_infinity
    else
      :positive_infinity
    end
  end

  defp signed_zero(negative) do
    if negative do
      0.0 * -1.0
    else
      0.0
    end
  end
end

defmodule RrdReference.HexadecimalFloat do
  @moduledoc """
  This module converts doubles to hexadecimal text and back without a loss
  of precision. `parse/1` reads the output of Go's strconv package, such as
  "0x1.8p+01" and "+Inf", as well as the output of Python's float.hex.
  `format/1` writes the form of Python's float.hex, such as
  "0x1.8000000000000p+1" and "inf". Go's strconv.ParseFloat reads this
  form in go/internal/rrd/reference_test.go. NaN is written as "nan".
  """
  alias RrdReference.Double

  @hexadecimal_float ~r/^([+-]?)0[xX]([0-9a-fA-F]*)(?:\.([0-9a-fA-F]*))?[pP]([+-]?[0-9]+)$/

  @doc "Parses hexadecimal text into a double."
  @spec parse(String.t()) :: Double.t()
  def parse(text) when text in ["nan", "NaN"] do
    :nan
  end

  def parse(text) when text in ["inf", "+inf", "Inf", "+Inf"] do
    :positive_infinity
  end

  def parse(text) when text in ["-inf", "-Inf"] do
    :negative_infinity
  end

  def parse(text) do
    case Regex.run(@hexadecimal_float, text) do
      [_text, sign, integer_digits, fraction_digits, exponent_digits] ->
        if integer_digits == "" and fraction_digits == "" do
          raise ArgumentError, "not a hexadecimal float: #{inspect(text)}"
        end

        sign_bit =
          if sign == "-" do
            1
          else
            0
          end

        significand = String.to_integer(integer_digits <> fraction_digits, 16)
        binary_exponent = String.to_integer(exponent_digits) - 4 * String.length(fraction_digits)
        from_parts(sign_bit, significand, binary_exponent)

      _no_match ->
        raise ArgumentError, "not a hexadecimal float: #{inspect(text)}"
    end
  end

  @doc "Formats a double in Python's float.hex form, or as nan, inf or -inf."
  @spec format(Double.t()) :: String.t()
  def format(:nan) do
    "nan"
  end

  def format(:positive_infinity) do
    "inf"
  end

  def format(:negative_infinity) do
    "-inf"
  end

  def format(value) when is_float(value) do
    <<sign_bit::1, biased_exponent::11, fraction::52>> = <<value::float-64>>

    sign =
      if sign_bit == 1 do
        "-"
      else
        ""
      end

    cond do
      biased_exponent == 0 and fraction == 0 -> sign <> "0x0.0p+0"
      biased_exponent == 0 -> sign <> "0x0." <> fraction_digits(fraction) <> "p-1022"
      true -> sign <> "0x1." <> fraction_digits(fraction) <> "p" <> exponent_text(biased_exponent - 1023)
    end
  end

  # ------------------------------------------------------------ internals

  # from_parts returns the double whose magnitude is the significand
  # multiplied by 2 to the power of binary_exponent, negative when sign_bit
  # is 1. It raises an ArgumentError when a double cannot represent that
  # value exactly, for example when the value has more than 53 significant
  # bits.
  defp from_parts(sign_bit, 0, _binary_exponent) do
    double_from_bits(sign_bit, 0, 0)
  end

  defp from_parts(sign_bit, significand, binary_exponent) do
    significant_bit_count = length(Integer.digits(significand, 2))
    unbiased_exponent = significant_bit_count - 1 + binary_exponent

    cond do
      unbiased_exponent > 1023 ->
        raise ArgumentError, "too large for a double: #{significand} × 2^#{binary_exponent}"

      unbiased_exponent >= -1022 ->
        # Normal doubles have 53 significant bits, of which the first is
        # implicit.
        significand_53_bits = shift_exactly(significand, 53 - significant_bit_count)
        double_from_bits(sign_bit, unbiased_exponent + 1023, significand_53_bits - Integer.pow(2, 52))

      true ->
        # The fraction of a subnormal double is a number of units of 2 to
        # the power of minus 1074.
        double_from_bits(sign_bit, 0, shift_exactly(significand, binary_exponent + 1074))
    end
  end

  defp shift_exactly(integer, shift) when shift >= 0 do
    integer * Integer.pow(2, shift)
  end

  defp shift_exactly(integer, shift) do
    divisor = Integer.pow(2, -shift)

    if rem(integer, divisor) != 0 do
      raise ArgumentError, "more significant bits than a double holds: #{integer}"
    end

    div(integer, divisor)
  end

  defp double_from_bits(sign_bit, biased_exponent, fraction) do
    <<value::float-64>> = <<sign_bit::1, biased_exponent::11, fraction::52>>
    value
  end

  defp fraction_digits(fraction) do
    fraction
    |> Integer.to_string(16)
    |> String.downcase()
    |> String.pad_leading(13, "0")
  end

  defp exponent_text(exponent) when exponent >= 0 do
    "+#{exponent}"
  end

  defp exponent_text(exponent) do
    "#{exponent}"
  end
end

defmodule RrdReference.DataSource do
  @moduledoc "This struct holds a GAUGE data source with its heartbeat and its bounds. Missing bounds are NaN."
  @enforce_keys [:heartbeat, :minimum, :maximum]
  defstruct @enforce_keys
end

defmodule RrdReference.Archive do
  @moduledoc "This struct holds a round-robin archive whose rows consist of pdp_cnt primary data points each."
  @enforce_keys [:cf, :xff, :pdp_cnt, :row_cnt]
  defstruct @enforce_keys
end

defmodule RrdReference.PdpScratch do
  @moduledoc "This struct holds the step in progress of a data source, which is rrdtool's pdp_prep scratch."
  @enforce_keys [:unkn_sec_cnt, :val]
  defstruct @enforce_keys
end

defmodule RrdReference.CdpScratch do
  @moduledoc "This struct holds the row in progress of a data source in one archive, which is rrdtool's cdp_prep scratch."
  @enforce_keys [:val, :unkn_pdp_cnt, :primary_val, :secondary_val]
  defstruct @enforce_keys
end

defmodule RrdReference.ElapsedSteps do
  @moduledoc "This struct holds the values that calculate_elapsed_steps computes for an update."
  @enforce_keys [:pre_int, :post_int, :proc_pdp_cnt, :elapsed_pdp_st]
  defstruct @enforce_keys
end

defmodule RrdReference.Database do
  @moduledoc """
  This struct holds one round-robin database, which this module updates in
  the same way as rrdtool's rrd_update.c.

  The names below are rrdtool's, so that the code can be compared line by
  line with the C code.

      step            seconds per primary data point
      last_up         time of the last update, Unix seconds
      ds_def          the data sources
      rra_def         the round-robin archives
      cf, xff         an archive's consolidation function and x-files factor
      pdp_cnt         primary data points per archive row
      row_cnt         rows per archive
      cur_row         per archive, the row written last
      pdp_prep        per data source, the step in progress (PdpScratch)
      cdp_prep        per archive and data source, the row in progress (CdpScratch)
      unkn_sec_cnt    unknown seconds in the step in progress
      unkn_pdp_cnt    unknown primary data points in the row in progress
      val             the value so far, of the step or of the row
      primary_val     the value of the first row completed by the update
      secondary_val   the value of the later rows completed by the same update
      pdp_new         per data source, the update's value times the interval
      proc_pdp_st     start of the step that contains the last update
      proc_pdp_age    seconds from proc_pdp_st to the last update
      proc_pdp_cnt    steps from the epoch to proc_pdp_st
      occu_pdp_st     start of the step that contains this update
      occu_pdp_age    seconds from occu_pdp_st to this update
      pre_int         seconds of the interval up to occu_pdp_st
      post_int        seconds of the interval after occu_pdp_st
      elapsed_pdp_st  the steps completed by this update
      diff_pdp_st     those steps in seconds
      pdp_temp        per data source, the value of the steps completed
      rra_step_cnt    per archive, the rows completed by this update
      start_pdp_offset  steps until the row in progress is complete
      cum, cur        the row's value so far and the steps' value

  `rows` contains one map per archive, which maps each row index to the
  values of the data sources.
  """
  alias RrdReference.{Archive, CdpScratch, DataSource, Double, ElapsedSteps, HexadecimalFloat, PdpScratch}

  @enforce_keys [:step, :last_up, :ds_def, :rra_def, :pdp_prep, :cdp_prep, :cur_row, :rows]
  defstruct @enforce_keys

  @doc "Returns a new database for a scenario of the input, initialized as rrd_create initializes it."
  def new(scenario) do
    step = Map.fetch!(scenario, "step")
    last_up = Map.fetch!(scenario, "start")

    ds_def =
      for data_source <- Map.fetch!(scenario, "ds") do
        %DataSource{
          heartbeat: Map.fetch!(data_source, "hb"),
          minimum: HexadecimalFloat.parse(Map.fetch!(data_source, "min")),
          maximum: HexadecimalFloat.parse(Map.fetch!(data_source, "max"))
        }
      end

    rra_def =
      for archive <- Map.fetch!(scenario, "rra") do
        %Archive{
          cf: Map.fetch!(archive, "cf"),
          xff: HexadecimalFloat.parse(Map.fetch!(archive, "xff")),
          pdp_cnt: Map.fetch!(archive, "steps"),
          row_cnt: Map.fetch!(archive, "rows")
        }
      end

    # The PDP scratch values are initialized as in rrd_create.
    pdp_prep =
      for _data_source <- ds_def do
        %PdpScratch{unkn_sec_cnt: Integer.mod(last_up, step), val: 0.0}
      end

    # The CDP scratch values are initialized as in rrd_create and init_cdp.
    cdp_prep =
      for archive <- rra_def do
        for pdp_scratch <- pdp_prep do
          unkn_pdp_cnt =
            Integer.floor_div(Integer.mod(last_up - pdp_scratch.unkn_sec_cnt, step * archive.pdp_cnt), step)

          %CdpScratch{val: :nan, unkn_pdp_cnt: unkn_pdp_cnt, primary_val: 0.0, secondary_val: 0.0}
        end
      end

    cur_row =
      for archive <- rra_def do
        archive.row_cnt - 1
      end

    rows =
      for archive <- rra_def do
        Map.new(0..(archive.row_cnt - 1)//1, fn row_index -> {row_index, List.duplicate(:nan, length(ds_def))} end)
      end

    %__MODULE__{
      step: step,
      last_up: last_up,
      ds_def: ds_def,
      rra_def: rra_def,
      pdp_prep: pdp_prep,
      cdp_prep: cdp_prep,
      cur_row: cur_row,
      rows: rows
    }
  end

  @doc "Returns the database after an update at time t with one value per data source."
  def update(%__MODULE__{} = database, t, vals) do
    if t <= database.last_up do
      raise ArgumentError, "time travel: an update at #{t} after one at #{database.last_up}"
    end

    interval = Double.from_integer(t - database.last_up)
    pdp_new = update_pdp_prep(database.ds_def, vals, interval)
    elapsed_steps = calculate_elapsed_steps(database.step, database.last_up, t, interval)

    database =
      if elapsed_steps.elapsed_pdp_st == 0 do
        simple_update(database, pdp_new, interval)
      else
        {database, pdp_temp} = process_all_pdp_st(database, pdp_new, interval, elapsed_steps)
        {database, rra_step_cnt} = update_all_cdp_prep(database, pdp_temp, elapsed_steps)
        write_to_rras(database, rra_step_cnt)
      end

    %__MODULE__{database | last_up: t}
  end

  @doc "Returns the database as a JSON object of the output."
  def result(%__MODULE__{} = database) do
    pdp =
      for pdp_scratch <- database.pdp_prep do
        %{"unk" => pdp_scratch.unkn_sec_cnt, "val" => HexadecimalFloat.format(pdp_scratch.val)}
      end

    cdp =
      for cdp_scratches <- database.cdp_prep do
        for cdp_scratch <- cdp_scratches do
          %{
            "val" => HexadecimalFloat.format(cdp_scratch.val),
            "unk" => cdp_scratch.unkn_pdp_cnt,
            "pri" => HexadecimalFloat.format(cdp_scratch.primary_val),
            "sec" => HexadecimalFloat.format(cdp_scratch.secondary_val)
          }
        end
      end

    rows =
      for {archive, archive_rows} <- Enum.zip(database.rra_def, database.rows) do
        for row_index <- 0..(archive.row_cnt - 1)//1 do
          Enum.map(Map.fetch!(archive_rows, row_index), fn value -> HexadecimalFloat.format(value) end)
        end
      end

    %{"last" => database.last_up, "pdp" => pdp, "cdp" => cdp, "cur_row" => database.cur_row, "rows" => rows}
  end

  # ------------------------------------------------------------ internals

  # update_pdp_prep multiplies each value by the interval. The result is NaN
  # for unknown values. It is NaN as well when the interval is longer than
  # the heartbeat or when the rate is outside the bounds of the data source.
  defp update_pdp_prep(ds_def, vals, interval) do
    Enum.zip_with(ds_def, vals, fn %DataSource{} = data_source, value ->
      if not Double.nan?(value) and data_source.heartbeat >= interval do
        pdp_new = Double.multiply(value, interval)
        rate = Double.divide(pdp_new, interval)

        above_maximum = not Double.nan?(data_source.maximum) and Double.greater_than?(rate, data_source.maximum)
        below_minimum = not Double.nan?(data_source.minimum) and Double.less_than?(rate, data_source.minimum)

        if not Double.nan?(rate) and (above_maximum or below_minimum) do
          :nan
        else
          pdp_new
        end
      else
        :nan
      end
    end)
  end

  defp calculate_elapsed_steps(step, last_up, t, interval) do
    proc_pdp_age = Integer.mod(last_up, step)
    proc_pdp_st = last_up - proc_pdp_age
    occu_pdp_age = Integer.mod(t, step)
    occu_pdp_st = t - occu_pdp_age

    {pre_int, post_int} =
      if occu_pdp_st > proc_pdp_st do
        {Double.from_integer(occu_pdp_st - last_up), Double.from_integer(occu_pdp_age)}
      else
        {interval, 0.0}
      end

    %ElapsedSteps{
      pre_int: pre_int,
      post_int: post_int,
      proc_pdp_cnt: Integer.floor_div(proc_pdp_st, step),
      elapsed_pdp_st: Integer.floor_div(occu_pdp_st - proc_pdp_st, step)
    }
  end

  defp simple_update(%__MODULE__{} = database, pdp_new, interval) do
    pdp_prep =
      Enum.zip_with(database.pdp_prep, pdp_new, fn %PdpScratch{} = pdp_scratch, new_value ->
        cond do
          Double.nan?(new_value) ->
            %PdpScratch{pdp_scratch | unkn_sec_cnt: pdp_scratch.unkn_sec_cnt + floor_to_integer(interval)}

          Double.nan?(pdp_scratch.val) ->
            %PdpScratch{pdp_scratch | val: new_value}

          true ->
            %PdpScratch{pdp_scratch | val: Double.add(pdp_scratch.val, new_value)}
        end
      end)

    %__MODULE__{database | pdp_prep: pdp_prep}
  end

  # process_all_pdp_st ports rrdtool's process_all_pdp_st, including
  # process_pdp_st for each data source. It returns {database, pdp_temp}, in
  # which the database contains the new PDP scratch values.
  defp process_all_pdp_st(%__MODULE__{} = database, pdp_new, interval, %ElapsedSteps{} = elapsed_steps) do
    step = database.step
    diff_pdp_st = elapsed_steps.elapsed_pdp_st * step

    processed =
      for {data_source, pdp_scratch, new_value} <- Enum.zip([database.ds_def, database.pdp_prep, pdp_new]) do
        {pre_unknown, val} =
          if Double.nan?(new_value) do
            {elapsed_steps.pre_int, pdp_scratch.val}
          else
            val_so_far =
              if Double.nan?(pdp_scratch.val) do
                0.0
              else
                pdp_scratch.val
              end

            {0.0, Double.add(val_so_far, Double.multiply(Double.divide(new_value, interval), elapsed_steps.pre_int))}
          end

        pdp_temp =
          if interval > data_source.heartbeat or step / 2 < pdp_scratch.unkn_sec_cnt do
            :nan
          else
            denominator = Double.subtract(Double.from_integer(diff_pdp_st - pdp_scratch.unkn_sec_cnt), pre_unknown)
            Double.divide(val, denominator)
          end

        new_pdp_scratch =
          if Double.nan?(new_value) do
            %PdpScratch{unkn_sec_cnt: floor_to_integer(elapsed_steps.post_int), val: :nan}
          else
            %PdpScratch{
              unkn_sec_cnt: 0,
              val: Double.multiply(Double.divide(new_value, interval), elapsed_steps.post_int)
            }
          end

        {new_pdp_scratch, pdp_temp}
      end

    pdp_prep = Enum.map(processed, fn {new_pdp_scratch, _pdp_temp} -> new_pdp_scratch end)
    pdp_temp = Enum.map(processed, fn {_new_pdp_scratch, pdp_temp} -> pdp_temp end)
    {%__MODULE__{database | pdp_prep: pdp_prep}, pdp_temp}
  end

  # update_all_cdp_prep returns {database, rra_step_cnt}, in which the
  # database contains the new CDP scratch values.
  defp update_all_cdp_prep(%__MODULE__{} = database, pdp_temp, %ElapsedSteps{} = elapsed_steps) do
    elapsed_pdp_st = elapsed_steps.elapsed_pdp_st

    updated =
      for {archive, cdp_scratches} <- Enum.zip(database.rra_def, database.cdp_prep) do
        pdp_cnt = archive.pdp_cnt
        start_pdp_offset = pdp_cnt - Integer.mod(elapsed_steps.proc_pdp_cnt, pdp_cnt)

        rra_step_cnt =
          if start_pdp_offset <= elapsed_pdp_st do
            Integer.floor_div(elapsed_pdp_st - start_pdp_offset, pdp_cnt) + 1
          else
            0
          end

        new_cdp_scratches =
          for {%CdpScratch{} = cdp_scratch, data_source_pdp_temp} <- Enum.zip(cdp_scratches, pdp_temp) do
            if pdp_cnt > 1 do
              update_cdp(cdp_scratch, archive, data_source_pdp_temp, rra_step_cnt, elapsed_pdp_st, start_pdp_offset)
            else
              # The archive has one primary data point per row. reset_cdp
              # sets both values when elapsed_pdp_st is greater than 2.
              # update_aberrant_cdps sets the primary value when
              # elapsed_pdp_st is 1 or 2. It sets the secondary value only
              # in its second pass, that is, when elapsed_pdp_st is 2.
              secondary_val =
                if elapsed_pdp_st >= 2 do
                  data_source_pdp_temp
                else
                  cdp_scratch.secondary_val
                end

              %CdpScratch{cdp_scratch | primary_val: data_source_pdp_temp, secondary_val: secondary_val}
            end
          end

        {new_cdp_scratches, rra_step_cnt}
      end

    cdp_prep = Enum.map(updated, fn {new_cdp_scratches, _rra_step_cnt} -> new_cdp_scratches end)
    rra_step_cnt = Enum.map(updated, fn {_new_cdp_scratches, rra_step_cnt} -> rra_step_cnt end)
    {%__MODULE__{database | cdp_prep: cdp_prep}, rra_step_cnt}
  end

  defp update_cdp(
         %CdpScratch{} = cdp_scratch,
         %Archive{} = archive,
         pdp_temp,
         rra_step_cnt,
         elapsed_pdp_st,
         start_pdp_offset
       ) do
    cf = archive.cf
    pdp_cnt = archive.pdp_cnt

    if rra_step_cnt > 0 do
      {unkn_pdp_cnt, secondary_val} =
        if Double.nan?(pdp_temp) do
          {cdp_scratch.unkn_pdp_cnt + start_pdp_offset, :nan}
        else
          {cdp_scratch.unkn_pdp_cnt, pdp_temp}
        end

      primary_val =
        if Double.greater_than?(
             Double.from_integer(unkn_pdp_cnt),
             Double.multiply(Double.from_integer(pdp_cnt), archive.xff)
           ) do
          :nan
        else
          initialize_cdp_val(cdp_scratch.val, pdp_temp, cf, start_pdp_offset, pdp_cnt, unkn_pdp_cnt)
        end

      # The lines below port initialize_carry_over.
      pdp_into_cdp_cnt = Integer.mod(elapsed_pdp_st - start_pdp_offset, pdp_cnt)

      val =
        cond do
          pdp_into_cdp_cnt == 0 or Double.nan?(pdp_temp) -> empty_cdp_val(cf)
          cf == "AVERAGE" -> Double.multiply(pdp_temp, Double.from_integer(pdp_into_cdp_cnt))
          true -> pdp_temp
        end

      carried_unkn_pdp_cnt =
        if Double.nan?(pdp_temp) do
          Integer.mod(elapsed_pdp_st - start_pdp_offset, pdp_cnt)
        else
          0
        end

      %CdpScratch{val: val, unkn_pdp_cnt: carried_unkn_pdp_cnt, primary_val: primary_val, secondary_val: secondary_val}
    else
      if Double.nan?(pdp_temp) do
        %CdpScratch{cdp_scratch | unkn_pdp_cnt: cdp_scratch.unkn_pdp_cnt + elapsed_pdp_st}
      else
        %CdpScratch{cdp_scratch | val: calculate_cdp_val(cdp_scratch.val, pdp_temp, cf, elapsed_pdp_st)}
      end
    end
  end

  defp initialize_cdp_val(val, pdp_temp, "AVERAGE", start_pdp_offset, pdp_cnt, unkn_pdp_cnt) do
    cum = known_or(val, 0.0)
    cur = known_or(pdp_temp, 0.0)
    sum = Double.add(cum, Double.multiply(cur, Double.from_integer(start_pdp_offset)))
    Double.divide(sum, Double.from_integer(pdp_cnt - unkn_pdp_cnt))
  end

  defp initialize_cdp_val(val, pdp_temp, "MAX", _start_pdp_offset, _pdp_cnt, _unkn_pdp_cnt) do
    cum = known_or(val, :negative_infinity)
    cur = known_or(pdp_temp, :negative_infinity)

    if Double.greater_than?(cur, cum) do
      cur
    else
      cum
    end
  end

  defp initialize_cdp_val(val, pdp_temp, "MIN", _start_pdp_offset, _pdp_cnt, _unkn_pdp_cnt) do
    cum = known_or(val, :positive_infinity)
    cur = known_or(pdp_temp, :positive_infinity)

    if Double.less_than?(cur, cum) do
      cur
    else
      cum
    end
  end

  defp initialize_cdp_val(_val, pdp_temp, _last, _start_pdp_offset, _pdp_cnt, _unkn_pdp_cnt) do
    pdp_temp
  end

  defp calculate_cdp_val(val, pdp_temp, cf, elapsed_pdp_st) do
    cond do
      Double.nan?(val) and cf == "AVERAGE" -> Double.multiply(pdp_temp, Double.from_integer(elapsed_pdp_st))
      Double.nan?(val) -> pdp_temp
      cf == "AVERAGE" -> Double.add(val, Double.multiply(pdp_temp, Double.from_integer(elapsed_pdp_st)))
      cf == "MIN" and Double.less_than?(pdp_temp, val) -> pdp_temp
      cf == "MIN" -> val
      cf == "MAX" and Double.greater_than?(pdp_temp, val) -> pdp_temp
      cf == "MAX" -> val
      true -> pdp_temp
    end
  end

  # empty_cdp_val returns the start value of a row, which rrdtool's
  # initialize_carry_over sets when nothing is carried over.
  defp empty_cdp_val("MAX") do
    :negative_infinity
  end

  defp empty_cdp_val("MIN") do
    :positive_infinity
  end

  defp empty_cdp_val("AVERAGE") do
    0.0
  end

  defp empty_cdp_val(_last) do
    :nan
  end

  defp write_to_rras(%__MODULE__{} = database, rra_step_cnt) do
    written =
      for {archive, cdp_scratches, archive_rows, cur_row, step_cnt} <-
            Enum.zip([database.rra_def, database.cdp_prep, database.rows, database.cur_row, rra_step_cnt]) do
        Enum.reduce(0..(step_cnt - 1)//1, {archive_rows, cur_row}, fn row_number, {rows_so_far, row_written_last} ->
          next_row = Integer.mod(row_written_last + 1, archive.row_cnt)

          values =
            for cdp_scratch <- cdp_scratches do
              if row_number == 0 do
                cdp_scratch.primary_val
              else
                cdp_scratch.secondary_val
              end
            end

          {Map.put(rows_so_far, next_row, values), next_row}
        end)
      end

    rows = Enum.map(written, fn {archive_rows, _cur_row} -> archive_rows end)
    cur_row = Enum.map(written, fn {_archive_rows, cur_row} -> cur_row end)
    %__MODULE__{database | rows: rows, cur_row: cur_row}
  end

  defp known_or(value, replacement) do
    if Double.nan?(value) do
      replacement
    else
      value
    end
  end

  # The interval and post_int are whole seconds stored in doubles, which
  # floor_to_integer converts back to integers.
  defp floor_to_integer(value) when is_float(value) do
    trunc(Float.floor(value))
  end
end

defmodule RrdReference do
  @moduledoc "This module reads the scenarios from standard input and writes the results to standard output."
  alias RrdReference.{Database, HexadecimalFloat}

  def main do
    request = :json.decode(IO.binread(:stdio, :eof))

    results =
      for scenario <- Map.fetch!(request, "scenarios") do
        updated_database =
          Enum.reduce(Map.fetch!(scenario, "updates"), Database.new(scenario), fn [t, hexadecimal_values], database ->
            vals = Enum.map(hexadecimal_values, fn text -> HexadecimalFloat.parse(text) end)
            Database.update(database, t, vals)
          end)

        Database.result(updated_database)
      end

    IO.binwrite(:stdio, :json.encode(%{"results" => results}))
  end
end

RrdReference.main()
