package probe

// The settings of a probe section and of its targets are text. This file
// contains the code that converts them to typed values and checks them.
// Invalid settings are reported as SettingError values.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"retrospectrum/internal/suggest"
)

// SettingError is an error about one invalid setting. TargetIdentifier is
// empty for probe-level settings. SettingName is empty when the problem is
// not caused by a single setting. The configuration loader uses these
// fields to report the line of the invalid setting.
type SettingError struct {
	TargetIdentifier string
	SettingName      string
	Problem          string
}

func (settingError *SettingError) Error() string {
	if settingError.TargetIdentifier != "" {
		return "target " + settingError.TargetIdentifier + ": " + settingError.Problem
	}
	return settingError.Problem
}

// newSettingError returns a SettingError about one setting.
func newSettingError(settingName string, format string, arguments ...any) error {
	return &SettingError{SettingName: settingName, Problem: fmt.Sprintf(format, arguments...)}
}

// forTarget attributes err to a target. Setting errors are copied with
// TargetIdentifier set. Other errors are wrapped with the target's
// identifier.
func forTarget(targetIdentifier string, err error) error {
	var settingError *SettingError
	if errors.As(err, &settingError) {
		copied := *settingError
		copied.TargetIdentifier = targetIdentifier
		return &copied
	}
	return fmt.Errorf("target %s: %w", targetIdentifier, err)
}

// Settings maps the names of settings to their values as text, such as
// "timeout" to "1.5", exactly as they were written in the configuration
// file or on the command line. The typed getters below convert the values
// and check them. The errors that they return contain the name of the
// setting.
type Settings map[string]string

// overlaidWith returns a copy of these settings in which the values of
// override replace their own. The result contains the settings that apply
// to a target if a probe's settings are overlaid with the target's own
// settings.
func (settings Settings) overlaidWith(override Settings) Settings {
	merged := Settings{}
	for name, value := range settings {
		merged[name] = value
	}
	for name, value := range override {
		merged[name] = value
	}
	return merged
}

// checkSettingNames checks that the probe section contains only settings
// of its probe type. The targets may contain only the settings that may be
// set per target.
func (description TypeDescription) checkSettingNames(probeSettings Settings, targets []Target) error {
	var settingNames []string
	for _, setting := range description.Settings {
		settingNames = append(settingNames, setting.Name)
	}
	err := probeSettings.checkNames(description.Type, "", settingNames)
	if err != nil {
		return err
	}
	targetSettingNames := description.TargetSettingNames()
	for _, target := range targets {
		err = target.Settings.checkNames(description.Type, target.Identifier, targetSettingNames)
		if err != nil {
			return err
		}
	}
	return nil
}

// checkNames returns an error about the first setting that is not one of
// knownNames, with a suggestion when a known name is close. The settings
// are checked in alphabetical order. Therefore, the error is the same on
// every run.
func (settings Settings) checkNames(probeTypeName string, targetIdentifier string, knownNames []string) error {
	for _, name := range settings.sortedNames() {
		if slices.Contains(knownNames, name) {
			continue
		}
		problem := fmt.Sprintf("setting %q does not exist for %s probes%s", name, probeTypeName, suggest.DidYouMean(name, knownNames))
		return &SettingError{
			TargetIdentifier: targetIdentifier,
			SettingName:      name,
			Problem:          problem,
		}
	}
	return nil
}

func (settings Settings) sortedNames() []string {
	names := make([]string, 0, len(settings))
	for name := range settings {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// seconds reads a setting that is a number of seconds, or its default. The
// value must be between minimumSeconds and maximumSeconds.
func (settings Settings) seconds(name string, defaultSeconds float64, minimumSeconds float64, maximumSeconds float64) (time.Duration, error) {
	valueSeconds := defaultSeconds
	text, isSet := settings[name]
	if isSet {
		parsedSeconds, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil || math.IsNaN(parsedSeconds) {
			return 0, newSettingError(name, "setting %s = %q: expected a number of seconds", name, text)
		}
		valueSeconds = parsedSeconds
	}
	if valueSeconds < minimumSeconds || valueSeconds > maximumSeconds {
		return 0, newSettingError(name, "setting %s = %v seconds: must be between %v and %v seconds",
			name, valueSeconds, minimumSeconds, maximumSeconds)
	}
	return time.Duration(valueSeconds * float64(time.Second)), nil
}

// integer reads a setting that is a whole number, or its default. The
// value must be between minimum and maximum.
func (settings Settings) integer(name string, defaultValue int, minimum int, maximum int) (int, error) {
	value := defaultValue
	text, isSet := settings[name]
	if isSet {
		parsedValue, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil {
			return 0, newSettingError(name, "setting %s = %q: expected a whole number", name, text)
		}
		value = parsedValue
	}
	if value < minimum || value > maximum {
		return 0, newSettingError(name, "setting %s = %d: must be between %d and %d", name, value, minimum, maximum)
	}
	return value, nil
}

// boolean reads a yes-or-no setting, or its default. It accepts "yes",
// "true", "on" and "1" as true and "no", "false", "off" and "0" as false,
// regardless of case.
func (settings Settings) boolean(name string, defaultValue bool) (bool, error) {
	text, isSet := settings[name]
	if !isSet {
		return defaultValue, nil
	}
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "yes", "true", "on", "1":
		return true, nil
	case "no", "false", "off", "0":
		return false, nil
	}
	return false, newSettingError(name, "setting %s = %q: expected yes or no", name, text)
}

// text reads a free-text setting without its surrounding spaces, or its
// default.
func (settings Settings) text(name string, defaultValue string) string {
	value, isSet := settings[name]
	if isSet {
		return strings.TrimSpace(value)
	}
	return defaultValue
}

// choice reads a setting that must be one of allowedValues regardless of
// case, or its default. It returns the value as written in allowedValues.
func (settings Settings) choice(name string, defaultValue string, allowedValues []string) (string, error) {
	value := settings.text(name, defaultValue)
	for _, allowedValue := range allowedValues {
		if strings.EqualFold(value, allowedValue) {
			return allowedValue, nil
		}
	}
	return "", newSettingError(name, "setting %s = %q: must be one of %s", name, value, strings.Join(allowedValues, ", "))
}
