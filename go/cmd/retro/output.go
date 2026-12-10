package main

// This file contains the functions that print failures and JSON documents,
// as well as the functions that format table cells.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"retrospectrum/internal/textfmt"
)

// printFailure prints "retro: " followed by the message to standard error
// and returns exitFailure.
func printFailure(invocation *invocation, format string, arguments ...any) int {
	fmt.Fprintf(invocation.stderr, "retro: "+format+"\n", arguments...)
	return exitFailure
}

// printConfigurationError prints the reason why the configuration could not
// be loaded, and returns exitFailure. It writes the error to standard error
// without the "retro: " prefix, unlike printFailure, because configuration
// errors are lists of problems, one per line. Each line starts with a file
// name and a line number. A missing configuration file is a single problem,
// which is printed with the prefix.
func printConfigurationError(invocation *invocation, err error) int {
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stderr, "%v\n", err)
	return exitFailure
}

// printJSON writes document to standard output as indented JSON.
func printJSON(invocation *invocation, document any) int {
	err := writeIndentedJSON(invocation.stdout, document)
	if err != nil {
		return printFailure(invocation, "writing JSON: %v", err)
	}
	return exitSuccess
}

// writeIndentedJSON writes document as JSON indented by two spaces, with a
// final newline.
func writeIndentedJSON(writer io.Writer, document any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	return encoder.Encode(document)
}

// millisecondsOrDash formats milliseconds for a table cell, or returns "-"
// when the value is unknown.
func millisecondsOrDash(value *float64) string {
	if value == nil {
		return "-"
	}
	return textfmt.Milliseconds(*value)
}

// percentOrDash formats a percentage with one decimal for a table cell, or
// returns "-" when the value is unknown.
func percentOrDash(value *float64) string {
	if value == nil {
		return "-"
	}
	return strconv.FormatFloat(*value, 'f', 1, 64)
}

func isTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	if !ok {
		return false
	}
	information, err := file.Stat()
	return err == nil && information.Mode()&os.ModeCharDevice != 0
}
