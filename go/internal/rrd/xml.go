package rrd

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// XMLOptions contains the options of WriteXML.
type XMLOptions struct {
	// ExactNumbers makes WriteXML write float64 values in the shortest form
	// that ReadXML reads as the same number. Otherwise, WriteXML uses the
	// format "%0.10e" of rrdtool with 11 significant digits.
	ExactNumbers bool
}

// formatXMLNumber formats a number as `rrdtool dump` does, or in its exact
// shortest form when exact is true.
func formatXMLNumber(value float64, exact bool) string {
	switch {
	case isNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Inf"
	case math.IsInf(value, -1):
		return "-Inf"
	case exact:
		return strconv.FormatFloat(value, 'e', -1, 64)
	}
	return strconv.FormatFloat(value, 'e', 10, 64)
}

// formatXMLTime formats a time for the XML comments in the format of
// `rrdtool dump`, but in UTC instead of the local time zone.
func formatXMLTime(unixSeconds int64) string {
	return time.Unix(unixSeconds, 0).UTC().Format("2006-01-02 15:04:05 UTC")
}

// WriteXML writes the database in the format of `rrdtool dump`, which
// `rrdtool restore` and ReadXML accept.
func (db *Database) WriteXML(writer io.Writer, options XMLOptions) error {
	buffered := bufio.NewWriter(writer)
	fmt.Fprint(buffered, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n")
	fmt.Fprint(buffered, "<!DOCTYPE rrd SYSTEM \"http://oss.oetiker.ch/rrdtool/rrdtool.dtd\">\n")
	fmt.Fprint(buffered, "<!-- Round Robin Database Dump -->\n<rrd>\n\t<version>0003</version>\n")
	fmt.Fprintf(buffered, "\t<step>%d</step> <!-- Seconds -->\n", db.step)
	fmt.Fprintf(buffered, "\t<lastupdate>%d</lastupdate> <!-- %s -->\n\n", db.last, formatXMLTime(db.last))
	for dataSourceIndex := range db.ds {
		db.writeXMLDataSource(buffered, dataSourceIndex, options.ExactNumbers)
	}
	fmt.Fprint(buffered, "\t<!-- Round Robin Archives -->\n")
	for archiveIndex := range db.rra {
		err := db.writeXMLArchive(buffered, archiveIndex, options.ExactNumbers)
		if err != nil {
			return err
		}
	}
	fmt.Fprint(buffered, "</rrd>\n")
	return buffered.Flush()
}

// writeXMLDataSource writes the <ds> element of a data source, including its
// primary data point scratch area.
func (db *Database) writeXMLDataSource(writer *bufio.Writer, dataSourceIndex int, exact bool) {
	dataSource := db.ds[dataSourceIndex]
	prep := db.pdp[dataSourceIndex]
	fmt.Fprintf(writer, "\t<ds>\n\t\t<name> %s </name>\n\t\t<type> GAUGE </type>\n", dataSource.Name)
	fmt.Fprintf(writer, "\t\t<minimal_heartbeat>%d</minimal_heartbeat>\n", dataSource.HeartbeatSeconds)
	fmt.Fprintf(writer, "\t\t<min>%s</min>\n\t\t<max>%s</max>\n\n",
		formatXMLNumber(dataSource.Minimum, exact), formatXMLNumber(dataSource.Maximum, exact))
	fmt.Fprint(writer, "\t\t<!-- PDP Status -->\n\t\t<last_ds>")
	// The error can be ignored, because bufio.Writer stores its first error.
	// WriteXML returns that error from Flush.
	_ = xml.EscapeText(writer, []byte(prep.lastDS))
	fmt.Fprintf(writer, "</last_ds>\n\t\t<value>%s</value>\n", formatXMLNumber(prep.value, exact))
	fmt.Fprintf(writer, "\t\t<unknown_sec> %d </unknown_sec>\n\t</ds>\n\n", prep.unknownSec)
}

// writeXMLArchive writes the <rra> element of an archive, with its
// definition and its consolidated data point scratch areas. The rows are
// written last, oldest first.
func (db *Database) writeXMLArchive(writer *bufio.Writer, archiveIndex int, exact bool) error {
	archive := db.rra[archiveIndex]
	rowStepSeconds := db.step * int64(archive.StepsPerRow)
	fmt.Fprintf(writer, "\t<rra>\n\t\t<cf>%s</cf>\n", archive.ConsolidationFunction)
	fmt.Fprintf(writer, "\t\t<pdp_per_row>%d</pdp_per_row> <!-- %d seconds -->\n\n",
		archive.StepsPerRow, rowStepSeconds)
	fmt.Fprintf(writer, "\t\t<params>\n\t\t<xff>%s</xff>\n\t\t</params>\n\t\t<cdp_prep>\n",
		formatXMLNumber(archive.XFilesFactor, exact))
	for _, prep := range db.cdp[archiveIndex] {
		fmt.Fprintf(writer, "\t\t\t<ds>\n\t\t\t<primary_value>%s</primary_value>\n",
			formatXMLNumber(prep.primary, exact))
		fmt.Fprintf(writer, "\t\t\t<secondary_value>%s</secondary_value>\n", formatXMLNumber(prep.secondary, exact))
		fmt.Fprintf(writer, "\t\t\t<value>%s</value>\n", formatXMLNumber(prep.value, exact))
		fmt.Fprintf(writer, "\t\t\t<unknown_datapoints>%d</unknown_datapoints>\n\t\t\t</ds>\n", prep.unknownPDPs)
	}
	fmt.Fprint(writer, "\t\t</cdp_prep>\n\t\t<database>\n")
	newestRowEndUnixSeconds := db.last - floorMod(db.last, rowStepSeconds)
	row := make([]float64, len(db.ds))
	// The oldest row is the one after the row written last.
	for oldestFirstIndex := 0; oldestFirstIndex < archive.Rows; oldestFirstIndex++ {
		rowIndex := (db.curRow[archiveIndex] + 1 + oldestFirstIndex) % archive.Rows
		err := db.store.read(archiveIndex, rowIndex, row)
		if err != nil {
			return err
		}
		rowEndUnixSeconds := newestRowEndUnixSeconds - int64(archive.Rows-1-oldestFirstIndex)*rowStepSeconds
		fmt.Fprintf(writer, "\t\t\t<!-- %s / %d --> <row>", formatXMLTime(rowEndUnixSeconds), rowEndUnixSeconds)
		for _, value := range row {
			fmt.Fprintf(writer, "<v>%s</v>", formatXMLNumber(value, exact))
		}
		fmt.Fprint(writer, "</row>\n")
	}
	fmt.Fprint(writer, "\t\t</database>\n\t</rra>\n")
	return nil
}

// xmlDump is the part of an XML dump that ReadXML reads.
type xmlDump struct {
	XMLName               xml.Name        `xml:"rrd"`
	StepSeconds           *string         `xml:"step"`
	LastUpdateUnixSeconds *string         `xml:"lastupdate"`
	DataSources           []xmlDataSource `xml:"ds"`
	Archives              []xmlArchive    `xml:"rra"`
}

// xmlDataSource is the <ds> element of a data source.
type xmlDataSource struct {
	Name             string `xml:"name"`
	Type             string `xml:"type"`
	HeartbeatSeconds string `xml:"minimal_heartbeat"`
	Minimum          string `xml:"min"`
	Maximum          string `xml:"max"`
	LastDS           string `xml:"last_ds"`
	Value            string `xml:"value"`
	UnknownSec       string `xml:"unknown_sec"`
}

// xmlArchive is the <rra> element of an archive.
type xmlArchive struct {
	ConsolidationFunction string       `xml:"cf"`
	StepsPerRow           string       `xml:"pdp_per_row"`
	XFilesFactor          string       `xml:"params>xff"`
	CDPPreps              []xmlCDPPrep `xml:"cdp_prep>ds"`
	Rows                  []xmlRow     `xml:"database>row"`
}

// xmlCDPPrep is the <ds> element of a data source in the <cdp_prep> of an
// archive.
type xmlCDPPrep struct {
	PrimaryValue      string `xml:"primary_value"`
	SecondaryValue    string `xml:"secondary_value"`
	Value             string `xml:"value"`
	UnknownDataPoints string `xml:"unknown_datapoints"`
}

// xmlRow is a <row> in the <database> of an archive.
type xmlRow struct {
	Values []string `xml:"v"`
}

// parseXMLNumber parses the numbers that `rrdtool dump` writes on any
// platform, including "-nan" and "inf" from glibc.
func parseXMLNumber(text string) (float64, error) {
	trimmed := strings.TrimSpace(text)
	switch strings.ToLower(trimmed) {
	case "nan", "-nan", "+nan", "u":
		return math.NaN(), nil
	case "inf", "+inf", "infinity":
		return math.Inf(1), nil
	case "-inf", "-infinity":
		return math.Inf(-1), nil
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, fmt.Errorf("rrd: invalid number %q in XML dump", trimmed)
	}
	return value, nil
}

// parseXMLInteger parses a non-negative integer. element is the name of the
// XML element for the error message.
func parseXMLInteger(text string, element string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("rrd: invalid %s %q in XML dump", element, text)
	}
	return value, nil
}

// lastDSPattern matches the last_ds values of a dump that ReadXML accepts.
// ReadXML reads other values as "U".
var lastDSPattern = regexp.MustCompile(`^[0-9A-Za-z.+\-]{1,31}$`)

// ReadXML parses an XML dump written by `rrdtool dump` or WriteXML. It
// supports only GAUGE data sources and archives with the consolidation
// functions AVERAGE, MIN, MAX and LAST.
func ReadXML(reader io.Reader) (*Database, error) {
	var dump xmlDump
	err := xml.NewDecoder(reader).Decode(&dump)
	if err != nil {
		return nil, fmt.Errorf("rrd: parsing XML dump: %w", err)
	}
	definition, pdpPreps, err := definitionFromXML(dump)
	if err != nil {
		return nil, err
	}
	err = definition.validate()
	if err != nil {
		return nil, err
	}
	db := newDatabaseWithoutStore(definition)
	copy(db.pdp, pdpPreps)
	store, err := db.archivesFromXML(dump.Archives)
	if err != nil {
		return nil, err
	}
	db.store = store
	return db, nil
}

// definitionFromXML reads the definition of a database and the primary data
// point scratch areas of its data sources from a dump.
func definitionFromXML(dump xmlDump) (Definition, []pdpPrep, error) {
	if dump.StepSeconds == nil || dump.LastUpdateUnixSeconds == nil {
		return Definition{}, nil, errors.New("rrd: XML dump lacks <step> or <lastupdate>")
	}
	stepSeconds, err := parseXMLInteger(*dump.StepSeconds, "step")
	if err != nil {
		return Definition{}, nil, err
	}
	lastUpdateUnixSeconds, err := parseXMLInteger(*dump.LastUpdateUnixSeconds, "lastupdate")
	if err != nil {
		return Definition{}, nil, err
	}
	definition := Definition{StepSeconds: stepSeconds, StartUnixSeconds: lastUpdateUnixSeconds}
	pdpPreps := make([]pdpPrep, 0, len(dump.DataSources))
	for _, element := range dump.DataSources {
		dataSource, prep, err := dataSourceFromXML(element)
		if err != nil {
			return Definition{}, nil, err
		}
		definition.DataSources = append(definition.DataSources, dataSource)
		pdpPreps = append(pdpPreps, prep)
	}
	for _, element := range dump.Archives {
		archive, err := archiveFromXML(element)
		if err != nil {
			return Definition{}, nil, err
		}
		definition.Archives = append(definition.Archives, archive)
	}
	return definition, pdpPreps, nil
}

// dataSourceFromXML reads the data source in a <ds> element and its primary
// data point scratch area.
func dataSourceFromXML(element xmlDataSource) (DataSource, pdpPrep, error) {
	name := strings.TrimSpace(element.Name)
	dataSourceType := strings.TrimSpace(element.Type)
	if !strings.EqualFold(dataSourceType, "GAUGE") {
		return DataSource{}, pdpPrep{}, fmt.Errorf(
			"rrd: data source %q has the unsupported type %s (only GAUGE is supported)", name, dataSourceType)
	}
	heartbeatSeconds, err := parseXMLInteger(element.HeartbeatSeconds, "minimal_heartbeat")
	if err != nil {
		return DataSource{}, pdpPrep{}, err
	}
	minimum, err := parseXMLNumber(element.Minimum)
	if err != nil {
		return DataSource{}, pdpPrep{}, err
	}
	maximum, err := parseXMLNumber(element.Maximum)
	if err != nil {
		return DataSource{}, pdpPrep{}, err
	}
	dataSource := DataSource{Name: name, HeartbeatSeconds: heartbeatSeconds, Minimum: minimum, Maximum: maximum}
	prep := pdpPrep{lastDS: strings.TrimSpace(element.LastDS)}
	if !lastDSPattern.MatchString(prep.lastDS) {
		prep.lastDS = "U"
	}
	prep.value, err = parseXMLNumber(element.Value)
	if err != nil {
		return DataSource{}, pdpPrep{}, err
	}
	prep.unknownSec, err = parseXMLInteger(element.UnknownSec, "unknown_sec")
	if err != nil {
		return DataSource{}, pdpPrep{}, err
	}
	return dataSource, prep, nil
}

// archiveFromXML reads the definition in an <rra> element. archivesFromXML
// reads its scratch areas and rows.
func archiveFromXML(element xmlArchive) (Archive, error) {
	consolidationFunction, err := ParseConsolidationFunction(element.ConsolidationFunction)
	if err != nil {
		return Archive{}, err
	}
	stepsPerRow, err := parseXMLInteger(element.StepsPerRow, "pdp_per_row")
	if err != nil {
		return Archive{}, err
	}
	xFilesFactor, err := parseXMLNumber(element.XFilesFactor)
	if err != nil {
		return Archive{}, err
	}
	if stepsPerRow > maximumStepsPerRow {
		return Archive{}, fmt.Errorf("rrd: pdp_per_row %d too large", stepsPerRow)
	}
	archive := Archive{
		ConsolidationFunction: consolidationFunction,
		XFilesFactor:          xFilesFactor,
		StepsPerRow:           int(stepsPerRow),
		Rows:                  len(element.Rows),
	}
	return archive, nil
}

// archivesFromXML reads the consolidated data point scratch areas of the
// archives into db, and their rows into an in-memory store.
func (db *Database) archivesFromXML(elements []xmlArchive) (*memStore, error) {
	dataSourceCount := len(db.ds)
	store := &memStore{dataSourceCount: dataSourceCount, rowsByArchive: make([][]float64, len(elements))}
	for archiveIndex, element := range elements {
		err := db.cdpPrepsFromXML(archiveIndex, element.CDPPreps)
		if err != nil {
			return nil, err
		}
		values, err := rowValuesFromXML(archiveIndex, element.Rows, dataSourceCount)
		if err != nil {
			return nil, err
		}
		store.rowsByArchive[archiveIndex] = values
		// The rows of a dump are ordered from the oldest to the newest.
		// Therefore, the row written last is the last row of the dump.
		db.curRow[archiveIndex] = len(element.Rows) - 1
	}
	return store, nil
}

// cdpPrepsFromXML reads the <cdp_prep> element of an archive. The element
// has one entry per data source.
func (db *Database) cdpPrepsFromXML(archiveIndex int, elements []xmlCDPPrep) error {
	if len(elements) != len(db.ds) {
		return fmt.Errorf("rrd: archive %d: the number of cdp_prep entries (%d) differs from "+
			"the number of data sources (%d)", archiveIndex, len(elements), len(db.ds))
	}
	for dataSourceIndex, element := range elements {
		prep := &db.cdp[archiveIndex][dataSourceIndex]
		var err error
		prep.primary, err = parseXMLNumber(element.PrimaryValue)
		if err != nil {
			return err
		}
		prep.secondary, err = parseXMLNumber(element.SecondaryValue)
		if err != nil {
			return err
		}
		prep.value, err = parseXMLNumber(element.Value)
		if err != nil {
			return err
		}
		prep.unknownPDPs, err = parseXMLInteger(element.UnknownDataPoints, "unknown_datapoints")
		if err != nil {
			return err
		}
	}
	return nil
}

// rowValuesFromXML reads the rows of an archive, in their order, into one
// slice.
func rowValuesFromXML(archiveIndex int, rows []xmlRow, dataSourceCount int) ([]float64, error) {
	values := make([]float64, 0, len(rows)*dataSourceCount)
	for rowIndex, row := range rows {
		if len(row.Values) != dataSourceCount {
			return nil, fmt.Errorf("rrd: archive %d, row %d: the number of values (%d) differs from "+
				"the number of data sources (%d)", archiveIndex, rowIndex, len(row.Values), dataSourceCount)
		}
		for _, text := range row.Values {
			value, err := parseXMLNumber(text)
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
	}
	return values, nil
}
