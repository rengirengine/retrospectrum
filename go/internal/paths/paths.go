// Package paths computes the locations of retrospectrum's files according
// to the XDG base directory convention, on all platforms. It records the
// reason for each path. The reason is an environment variable or the
// default.
package paths

import (
	"fmt"
	"path/filepath"
)

// Location is a path and the reason it was chosen.
type Location struct {
	Path          string
	ChosenBecause string
}

// Paths contains the locations that retrospectrum uses.
type Paths struct {
	ConfigurationFile Location
	// DataDirectory is used when the configuration does not set datadir.
	DataDirectory  Location
	StateDirectory Location
	// DaemonSocket is the Unix socket on which the daemon serves its HTTP
	// API.
	DaemonSocket  Location
	DaemonLogFile Location
	// EventLogFile is the event log, with one JSON object per line.
	EventLogFile Location
	// DaemonProgram is retrospectrumd, the Elixir daemon.
	DaemonProgram Location
	// NotifierProgram is the program inside the notifier app. The app shows
	// desktop notifications on macOS under retrospectrum's own name. The
	// daemon uses osascript instead if the app is not installed.
	NotifierProgram Location
}

// Resolve computes the paths from the environment and the home directory.
// The paths of the daemon program and the notifier program are computed
// from executable if RETROSPECTRUMD and RETROSPECTRUM_NOTIFIER are not set.
// The executable argument is the path of the running retro program.
func Resolve(environment func(string) string, homeDirectory string, executable string) Paths {
	var resolved Paths
	configurationFile := environment("RETROSPECTRUM_CONFIG")
	if configurationFile != "" {
		resolved.ConfigurationFile = Location{Path: configurationFile, ChosenBecause: "RETROSPECTRUM_CONFIG is set"}
	} else {
		resolved.ConfigurationFile = fromEnvironmentOr(environment, "XDG_CONFIG_HOME", "retrospectrum/config",
			filepath.Join(homeDirectory, ".config", "retrospectrum", "config"), "the XDG default, ~/.config")
	}
	resolved.DataDirectory = fromEnvironmentOr(environment, "XDG_DATA_HOME", "retrospectrum",
		filepath.Join(homeDirectory, ".local", "share", "retrospectrum"), "the XDG default, ~/.local/share")
	resolved.StateDirectory = fromEnvironmentOr(environment, "XDG_STATE_HOME", "retrospectrum",
		filepath.Join(homeDirectory, ".local", "state", "retrospectrum"), "the XDG default, ~/.local/state")
	resolved.DaemonSocket = insideStateDirectory(resolved.StateDirectory, "retrospectrumd.sock")
	resolved.DaemonLogFile = insideStateDirectory(resolved.StateDirectory, "retrospectrumd.log")
	resolved.EventLogFile = insideStateDirectory(resolved.StateDirectory, "events.jsonl")
	daemonProgram := environment("RETROSPECTRUMD")
	if daemonProgram != "" {
		resolved.DaemonProgram = Location{Path: daemonProgram, ChosenBecause: "RETROSPECTRUMD is set"}
	} else {
		resolved.DaemonProgram = Location{
			Path:          installedDaemonProgram(executable),
			ChosenBecause: "where make install puts it, in the same prefix as the retro program",
		}
	}
	notifierProgram := environment("RETROSPECTRUM_NOTIFIER")
	if notifierProgram != "" {
		resolved.NotifierProgram = Location{Path: notifierProgram, ChosenBecause: "RETROSPECTRUM_NOTIFIER is set"}
	} else {
		resolved.NotifierProgram = Location{
			Path:          installedNotifierProgram(executable),
			ChosenBecause: "where make install puts it on macOS, in the same prefix as the retro program",
		}
	}
	return resolved
}

// fromEnvironmentOr returns subdirectory inside the directory that variable
// is set to, or fallback when variable is not set.
func fromEnvironmentOr(environment func(string) string, variable string, subdirectory string, fallback string,
	fallbackReason string) Location {
	directory := environment(variable)
	if directory != "" {
		return Location{Path: filepath.Join(directory, subdirectory), ChosenBecause: variable + " is set"}
	}
	return Location{Path: fallback, ChosenBecause: fallbackReason}
}

func insideStateDirectory(stateDirectory Location, name string) Location {
	return Location{Path: filepath.Join(stateDirectory.Path, name), ChosenBecause: "inside the state directory"}
}

// installedDaemonProgram returns the path to which make install copies
// retrospectrumd. This path is
// PREFIX/lib/retrospectrum/retrospectrumd/bin/retrospectrumd if the retro
// program is installed as PREFIX/bin/retro.
func installedDaemonProgram(executable string) string {
	prefix := filepath.Dir(filepath.Dir(executable))
	return filepath.Join(prefix, "lib", "retrospectrum", "retrospectrumd", "bin", "retrospectrumd")
}

// NotifierAppName is the name of the notifier app's bundle.
const NotifierAppName = "RetrospectrumNotifier.app"

// installedNotifierProgram returns the path to which make install copies
// the program of the notifier app. The path is
// PREFIX/lib/retrospectrum/RetrospectrumNotifier.app/Contents/MacOS/retrospectrum-notifier.
func installedNotifierProgram(executable string) string {
	prefix := filepath.Dir(filepath.Dir(executable))
	return filepath.Join(prefix, "lib", "retrospectrum", NotifierAppName, "Contents", "MacOS", "retrospectrum-notifier")
}

// longestSocketPathBytes returns the longest path that a Unix socket may
// have on the operating system. The limit is the size of sun_path in
// struct sockaddr_un minus the terminating zero byte. sun_path has 104
// bytes on macOS and the BSDs, and 108 bytes on Linux.
func longestSocketPathBytes(operatingSystem string) int {
	switch operatingSystem {
	case "linux":
		return 107
	default:
		return 103
	}
}

// CheckSocketPath returns an error if the daemon cannot listen on a Unix
// socket at path on the operating system, because the path is too long.
// The error contains the fix.
func CheckSocketPath(path string, operatingSystem string) error {
	limit := longestSocketPathBytes(operatingSystem)
	if len(path) <= limit {
		return nil
	}
	return fmt.Errorf("the daemon socket path %s has %d bytes, but Unix socket paths may have at most %d bytes on %s "+
		"(set XDG_STATE_HOME to a shorter directory)", path, len(path), limit, operatingSystem)
}
