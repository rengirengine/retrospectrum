package config

// The *** Database *** section contains the default step and pings of the
// probes, together with the archives in which the measurements are stored.

import (
	"slices"
	"strconv"
	"strings"
)

// DefaultArchives is SmokePing's default *** Database *** table.
var DefaultArchives = []Archive{
	{ConsolidationFunction: "AVERAGE", XFilesFactor: 0.5, StepsPerRow: 1, Rows: 1008},
	{ConsolidationFunction: "AVERAGE", XFilesFactor: 0.5, StepsPerRow: 12, Rows: 4320},
	{ConsolidationFunction: "MIN", XFilesFactor: 0.5, StepsPerRow: 12, Rows: 4320},
	{ConsolidationFunction: "MAX", XFilesFactor: 0.5, StepsPerRow: 12, Rows: 4320},
	{ConsolidationFunction: "AVERAGE", XFilesFactor: 0.5, StepsPerRow: 144, Rows: 720},
	{ConsolidationFunction: "MAX", XFilesFactor: 0.5, StepsPerRow: 144, Rows: 720},
	{ConsolidationFunction: "MIN", XFilesFactor: 0.5, StepsPerRow: 144, Rows: 720},
}

// maximumArchiveRows is the largest number of rows that an archive may
// have.
const maximumArchiveRows = 1 << 24

// archiveConsolidationFunctions are the consolidation functions that are
// allowed in an archive.
var archiveConsolidationFunctions = []string{"AVERAGE", "MIN", "MAX", "LAST"}

func (builder *configurationBuilder) buildDatabase() {
	database := &builder.configuration.Database
	database.StepSeconds = 300
	database.PingsPerRound = 20
	database.Variables = map[string]ResolvedValue{
		"step": {
			Value:         "300",
			DefaultReason: "the step of SmokePing's example configuration",
		},
		"pings": {
			Value:         "20",
			DefaultReason: "the number of pings that SmokePing suggests",
		},
	}
	database.Archives = slices.Clone(DefaultArchives)
	section, exists := builder.sections["Database"]
	if !exists {
		return
	}
	builder.noSubsections(section, "Database")
	for _, variable := range section.Variables {
		builder.setDatabaseVariable(database, variable)
	}
	if len(section.Rows) == 0 {
		return
	}
	// The default archives are replaced by the table, even when some of its
	// lines are wrong.
	database.Archives = nil
	for _, row := range section.Rows {
		archive, ok := builder.parseArchive(row)
		if !ok {
			continue
		}
		database.Archives = append(database.Archives, archive)
	}
}

// setDatabaseVariable applies one variable of *** Database ***.
func (builder *configurationBuilder) setDatabaseVariable(database *Database, variable rawVariable) {
	switch variable.Name {
	case "step":
		stepSeconds, ok := builder.readStepSeconds(variable.Value, variable.Position)
		if !ok {
			return
		}
		database.StepSeconds = stepSeconds
		database.Variables["step"] = setHere(variable)
	case "pings":
		pingsPerRound, ok := builder.readPingsPerRound(variable.Value, variable.Position)
		if !ok {
			return
		}
		database.PingsPerRound = pingsPerRound
		database.Variables["pings"] = setHere(variable)
	default:
		builder.unknownVariable(variable, "Database", []string{"step", "pings"})
	}
}

// parseArchive reads one line of the *** Database *** table, in the form
// `consolidation-function xff steps rows`. It reports the reason and
// returns false if the line is not a valid archive.
func (builder *configurationBuilder) parseArchive(row rawRow) (Archive, bool) {
	if len(row.Cells) != 4 {
		builder.fail(row.Position, "archive line %q must have the 4 columns `consolidation-function xff steps rows` (e.g. AVERAGE 0.5 1 1008)",
			strings.Join(row.Cells, " "))
		return Archive{}, false
	}
	consolidationFunction := strings.ToUpper(row.Cells[0])
	if !slices.Contains(archiveConsolidationFunctions, consolidationFunction) {
		builder.fail(row.Position, "consolidation function %q must be AVERAGE, MIN, MAX or LAST", row.Cells[0])
		return Archive{}, false
	}
	xFilesFactor, err := strconv.ParseFloat(row.Cells[1], 64)
	// NaN is rejected too, because every comparison with NaN is false.
	if err != nil || !(xFilesFactor >= 0 && xFilesFactor < 1) {
		builder.fail(row.Position, "xff %s must be at least 0 and below 1", row.Cells[1])
		return Archive{}, false
	}
	stepsPerRow, err := strconv.Atoi(row.Cells[2])
	if err != nil || stepsPerRow < 1 {
		builder.fail(row.Position, "steps %q must be a whole number of at least 1", row.Cells[2])
		return Archive{}, false
	}
	rowCount, err := strconv.Atoi(row.Cells[3])
	if err != nil || rowCount < 1 || rowCount > maximumArchiveRows {
		builder.fail(row.Position, "rows %q must be a whole number between 1 and %d", row.Cells[3], maximumArchiveRows)
		return Archive{}, false
	}
	archive := Archive{
		ConsolidationFunction: consolidationFunction,
		XFilesFactor:          xFilesFactor,
		StepsPerRow:           stepsPerRow,
		Rows:                  rowCount,
		Position:              row.Position,
	}
	return archive, true
}
