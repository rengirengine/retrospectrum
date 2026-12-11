package main

// `retro dump` writes the round-robin database of a target as the XML of
// "rrdtool dump". `retro import-rrdtool` imports such a dump into a target,
// such as the dump of an old SmokePing RRD.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"retrospectrum/internal/config"
	"retrospectrum/internal/measure"
	"retrospectrum/internal/rrd"
)

const dumpUsage = `usage: retro dump TARGET [--exact] [--config FILE]

Export the target's round-robin database as XML for rrdtool restore or
retro import-rrdtool. By default, the dump uses rrdtool's 11-digit
precision. Add --exact to preserve the full precision of each number.`

const importUsage = `usage: retro import-rrdtool DUMP.xml --target TARGET [--overwrite] [--config FILE]

Import a target's measurement history from a SmokePing database. Create
the XML dump on the computer that holds the original database.

  rrdtool dump /var/lib/smokeping/Group/Target.rrd > Target.xml

The dump must use SmokePing's data sources. Its measurement interval
(step) and number of pings per round must match the target's settings.`

type dumpOptions struct {
	configurationPath string
	targetQuery       string
	exactNumbers      bool
}

func runDump(invocation *invocation, arguments []string) int {
	options, problem := parseDumpOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, dumpUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	xmlOptions := rrd.XMLOptions{ExactNumbers: options.exactNumbers}
	err := rrd.DumpXML(configuration.DataFilePath(target), invocation.stdout, xmlOptions)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return exitSuccess
}

func parseDumpOptions(invocation *invocation, arguments []string) (dumpOptions, *usageProblem) {
	flagSet := newFlagSet("dump")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	exactNumbers := flagSet.Bool("exact", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return dumpOptions{}, problem
	}
	if len(positionals) != 1 {
		return dumpOptions{}, targetCountProblem(invocation, "dump", *configurationPath)
	}
	options := dumpOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		exactNumbers:      *exactNumbers,
	}
	return options, nil
}

type importOptions struct {
	configurationPath string
	dumpPath          string
	targetQuery       string
	overwrite         bool
}

func runImport(invocation *invocation, arguments []string) int {
	options, problem := parseImportOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, importUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	database, err := readDump(options.dumpPath)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	err = checkDumpLayout(database, target, configuration.Probes[target.ProbeName])
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	destination := configuration.DataFilePath(target)
	err = rrd.WriteDatabase(destination, database, options.overwrite)
	if errors.Is(err, fs.ErrExist) {
		return printFailure(invocation, "%s already has data in %s (add --overwrite to replace it with the imported history)",
			target.Identifier, destination)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	lastUpdate := time.Unix(database.LastUpdateUnixSeconds(), 0).Format("2006-01-02 15:04 MST")
	fmt.Fprintf(invocation.stdout, "Imported %s into %s. The last recorded update was at %s.\n", options.dumpPath, destination, lastUpdate)
	return exitSuccess
}

// readDump reads the database of an XML dump file.
func readDump(dumpPath string) (*rrd.Database, error) {
	dumpFile, err := os.Open(dumpPath)
	if err != nil {
		return nil, err
	}
	// An error from Close is not important, because the dump is only read.
	defer dumpFile.Close()
	return rrd.ReadXML(dumpFile)
}

func parseImportOptions(invocation *invocation, arguments []string) (importOptions, *usageProblem) {
	flagSet := newFlagSet("import-rrdtool")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	targetQuery := flagSet.String("target", "", "")
	overwrite := flagSet.Bool("overwrite", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return importOptions{}, problem
	}
	if len(positionals) != 1 || *targetQuery == "" {
		return importOptions{}, newUsageProblem("import-rrdtool requires one DUMP.xml and --target TARGET")
	}
	options := importOptions{
		configurationPath: *configurationPath,
		dumpPath:          positionals[0],
		targetQuery:       *targetQuery,
		overwrite:         *overwrite,
	}
	return options, nil
}

// checkDumpLayout returns an error when the dumped database cannot store
// the measurements of the target. The database needs SmokePing's data
// sources for the target's pings per round and the same step as the target
// to store them.
func checkDumpLayout(database *rrd.Database, target *config.TargetSection, probeInstance *config.ProbeInstance) error {
	wantedNames := measure.DataSourceNames(probeInstance.PingsPerRound)
	dumpedNames := database.DataSourceNames()
	if strings.Join(dumpedNames, ",") != strings.Join(wantedNames, ",") {
		return fmt.Errorf("the dump has the data sources %s, but %s requires SmokePing's %d-ping layout (%s ... %s). "+
			"Was the old target measured with pings = %d?",
			summarizeDataSourceNames(dumpedNames), target.Identifier, probeInstance.PingsPerRound,
			wantedNames[0], wantedNames[len(wantedNames)-1], len(dumpedNames)-measure.FirstPingDataSourceIndex)
	}
	if database.StepSeconds() != int64(probeInstance.StepSeconds) {
		return fmt.Errorf("the dump has a step of %d seconds, but %s is measured every %d seconds",
			database.StepSeconds(), target.Identifier, probeInstance.StepSeconds)
	}
	return nil
}

// summarizeDataSourceNames returns lists of at most four names in full.
// Longer lists are shortened to the first three names and the last one,
// followed by the count.
func summarizeDataSourceNames(names []string) string {
	if len(names) <= 4 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, %s, %s ... %s (%d)", names[0], names[1], names[2], names[len(names)-1], len(names))
}
