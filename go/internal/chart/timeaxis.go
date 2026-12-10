package chart

import (
	"math"
	"time"
)

// timeTick is a tick of the time axis of a chart.
type timeTick struct {
	// moment is the time of the tick.
	moment time.Time
	// column is the plot column that contains the time of the tick.
	column int
	// label is the time of the tick, such as "18:00", "Thu 3" or "Jan". The
	// first tick in a new day, month or year has the label of that day,
	// month or year instead, such as "Sat 5" for 00:00 on Saturday.
	label string
	// startsLongerUnit is true for the ticks with the label of a day, a
	// month or a year. The charts write these labels more prominently.
	startsLongerUnit bool
}

// tickUnitKind is the calendar unit in which the ticks of a time axis are
// counted.
type tickUnitKind int

const (
	tickUnitMinutes tickUnitKind = iota
	tickUnitDays
	tickUnitWeeks
	tickUnitMonths
	tickUnitYears
)

// tickUnit is a distance between two ticks of a time axis, such as 3 hours
// or 1 month. Ticks fall on the multiples of the distance in local time,
// for example at 00:00, 03:00 and 06:00, on Mondays or on the first day of
// a month.
type tickUnit struct {
	kind  tickUnitKind
	count int
	// labelLayout is the time layout of the tick labels.
	labelLayout string
	// longerUnitLayout identifies the longer unit that a tick belongs to,
	// such as its day for ticks in hours. It is empty when the labels do not
	// mark the start of a longer unit.
	longerUnitLayout string
	// longerUnitLabelLayout is the layout of the label of a tick that starts
	// a longer unit, such as "Mon 2" for the tick at midnight.
	longerUnitLabelLayout string
}

// tickUnits returns the distances between ticks, from the shortest to the
// longest.
func tickUnits() []tickUnit {
	hourLabels := tickUnit{kind: tickUnitMinutes, labelLayout: "15:04", longerUnitLayout: "2006-01-02", longerUnitLabelLayout: "Mon 2"}
	units := []tickUnit{}
	for _, minutes := range []int{1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720} {
		unit := hourLabels
		unit.count = minutes
		units = append(units, unit)
	}
	units = append(units,
		tickUnit{kind: tickUnitDays, count: 1, labelLayout: "Mon 2", longerUnitLayout: "2006-01", longerUnitLabelLayout: "Jan 2"},
		tickUnit{kind: tickUnitDays, count: 2, labelLayout: "Mon 2", longerUnitLayout: "2006-01", longerUnitLabelLayout: "Jan 2"},
		tickUnit{kind: tickUnitWeeks, count: 1, labelLayout: "Jan 2"},
		tickUnit{kind: tickUnitMonths, count: 1, labelLayout: "Jan", longerUnitLayout: "2006", longerUnitLabelLayout: "2006"},
		tickUnit{kind: tickUnitMonths, count: 3, labelLayout: "Jan", longerUnitLayout: "2006", longerUnitLabelLayout: "2006"},
		tickUnit{kind: tickUnitYears, count: 1, labelLayout: "2006"},
		tickUnit{kind: tickUnitYears, count: 5, labelLayout: "2006"},
	)
	return units
}

// approximateSeconds returns the usual distance between two ticks of the
// unit. Months and years vary in length.
func (unit tickUnit) approximateSeconds() float64 {
	switch unit.kind {
	case tickUnitMinutes:
		return float64(unit.count) * 60
	case tickUnitDays:
		return float64(unit.count) * 86400
	case tickUnitWeeks:
		return float64(unit.count) * 7 * 86400
	case tickUnitMonths:
		return float64(unit.count) * 30.44 * 86400
	}
	return float64(unit.count) * 365.25 * 86400
}

// floor returns the latest tick of the unit at or before moment, in the
// time zone of moment.
func (unit tickUnit) floor(moment time.Time) time.Time {
	year, month, day := moment.Date()
	location := moment.Location()
	switch unit.kind {
	case tickUnitMinutes:
		minuteOfDay := moment.Hour()*60 + moment.Minute()
		return time.Date(year, month, day, 0, minuteOfDay/unit.count*unit.count, 0, 0, location)
	case tickUnitDays:
		// Ticks every second day fall on the odd days of the month.
		return time.Date(year, month, (day-1)/unit.count*unit.count+1, 0, 0, 0, 0, location)
	case tickUnitWeeks:
		daysSinceMonday := (int(moment.Weekday()) + 6) % 7
		return time.Date(year, month, day-daysSinceMonday, 0, 0, 0, 0, location)
	case tickUnitMonths:
		monthIndex := (int(month) - 1) / unit.count * unit.count
		return time.Date(year, time.Month(monthIndex+1), 1, 0, 0, 0, 0, location)
	}
	return time.Date(year/unit.count*unit.count, time.January, 1, 0, 0, 0, 0, location)
}

// next returns the first tick of the unit after the tick at moment. The
// calendar arithmetic of time.Date keeps the ticks on the wall clock across
// changes of daylight saving time.
func (unit tickUnit) next(moment time.Time) time.Time {
	year, month, day := moment.Date()
	location := moment.Location()
	var later time.Time
	switch unit.kind {
	case tickUnitMinutes:
		later = time.Date(year, month, day, moment.Hour(), moment.Minute()+unit.count, 0, 0, location)
	case tickUnitDays:
		later = time.Date(year, month, day+unit.count, 0, 0, 0, 0, location)
	case tickUnitWeeks:
		later = time.Date(year, month, day+7*unit.count, 0, 0, 0, 0, location)
	case tickUnitMonths:
		later = time.Date(year, month+time.Month(unit.count), 1, 0, 0, 0, 0, location)
	default:
		later = time.Date(year+unit.count, time.January, 1, 0, 0, 0, 0, location)
	}
	aligned := unit.floor(later)
	// A time on the wall clock occurs twice when daylight saving time ends.
	// time.Date can return the earlier of the two. In that case, the ticks
	// continue from moment in absolute time, so that they never move
	// backward.
	if !aligned.After(moment) {
		return moment.Add(time.Duration(unit.approximateSeconds() * float64(time.Second)))
	}
	return aligned
}

// chooseTickUnit returns the shortest unit whose ticks are at least the
// width of a label and a gap of 4 columns apart on a plot of width columns.
// It returns the longest unit if the window is too long for all units.
func chooseTickUnit(windowSeconds float64, width int) tickUnit {
	units := tickUnits()
	for _, unit := range units {
		columnsBetweenTicks := unit.approximateSeconds() / windowSeconds * float64(width)
		if columnsBetweenTicks >= float64(len(unit.labelLayout)+4) {
			return unit
		}
	}
	return units[len(units)-1]
}

// timeTicks returns the ticks of a time axis from start to end on a plot of
// width columns. Ticks fall on round times of the time zone of start, such
// as every 3 hours from midnight. The first and the last column do not get
// ticks, because their labels could not be centered on them. The first tick
// in each day (or month or year) after the one of start is labeled with
// that day. The charts write the day of start above the plot.
func timeTicks(start time.Time, end time.Time, width int) []timeTick {
	windowSeconds := end.Sub(start).Seconds()
	if windowSeconds <= 0 || width <= 0 {
		return nil
	}
	unit := chooseTickUnit(windowSeconds, width)
	var ticks []timeTick
	previousLongerUnit := ""
	if unit.longerUnitLayout != "" {
		previousLongerUnit = start.Format(unit.longerUnitLayout)
	}
	for moment := unit.floor(start); moment.Before(end); moment = unit.next(moment) {
		if moment.Before(start) {
			continue
		}
		fractionOfWindow := moment.Sub(start).Seconds() / windowSeconds
		column := int(math.Floor(fractionOfWindow * float64(width)))
		if column < 1 || column > width-2 {
			continue
		}
		tick := timeTick{moment: moment, column: column, label: moment.Format(unit.labelLayout)}
		if unit.longerUnitLayout != "" {
			longerUnit := moment.Format(unit.longerUnitLayout)
			if longerUnit != previousLongerUnit {
				tick.label = moment.Format(unit.longerUnitLabelLayout)
				tick.startsLongerUnit = true
			}
			previousLongerUnit = longerUnit
		}
		ticks = append(ticks, tick)
	}
	return ticks
}
