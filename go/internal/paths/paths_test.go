package paths

import (
	"strings"
	"testing"
)

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaultsFollowXDG(t *testing.T) {
	p := Resolve(environment(nil), "/Users/someone", "/opt/retrospectrum/bin/retro")
	checks := map[string]Location{
		"/Users/someone/.config/retrospectrum/config":                                                          p.ConfigurationFile,
		"/Users/someone/.local/share/retrospectrum":                                                            p.DataDirectory,
		"/Users/someone/.local/state/retrospectrum":                                                            p.StateDirectory,
		"/Users/someone/.local/state/retrospectrum/retrospectrumd.sock":                                        p.DaemonSocket,
		"/Users/someone/.local/state/retrospectrum/retrospectrumd.log":                                         p.DaemonLogFile,
		"/Users/someone/.local/state/retrospectrum/events.jsonl":                                               p.EventLogFile,
		"/opt/retrospectrum/lib/retrospectrum/retrospectrumd/bin/retrospectrumd":                               p.DaemonProgram,
		"/opt/retrospectrum/lib/retrospectrum/RetrospectrumNotifier.app/Contents/MacOS/retrospectrum-notifier": p.NotifierProgram,
	}
	for want, got := range checks {
		if got.Path != want {
			t.Errorf("got %q, want %q", got.Path, want)
		}
		if got.ChosenBecause == "" {
			t.Errorf("%s: no reason given", got.Path)
		}
	}
	// Unix socket paths may have at most 103 bytes on macOS.
	if len(p.DaemonSocket.Path) >= 104 {
		t.Fatalf("socket path too long: %d", len(p.DaemonSocket.Path))
	}
}

func TestEnvironmentOverridesSayWhy(t *testing.T) {
	p := Resolve(environment(map[string]string{
		"RETROSPECTRUM_CONFIG":   "/etc/smokeping/config",
		"XDG_DATA_HOME":          "/data",
		"XDG_STATE_HOME":         "/state",
		"RETROSPECTRUMD":         "/usr/local/bin/retrospectrumd",
		"RETROSPECTRUM_NOTIFIER": "/Applications/Notifier.app/Contents/MacOS/notifier",
	}), "/home/x", "/usr/bin/retro")
	if p.NotifierProgram.Path != "/Applications/Notifier.app/Contents/MacOS/notifier" ||
		!strings.Contains(p.NotifierProgram.ChosenBecause, "RETROSPECTRUM_NOTIFIER") {
		t.Fatalf("notifier: %+v", p.NotifierProgram)
	}
	if p.ConfigurationFile.Path != "/etc/smokeping/config" || !strings.Contains(p.ConfigurationFile.ChosenBecause, "RETROSPECTRUM_CONFIG") {
		t.Fatalf("config: %+v", p.ConfigurationFile)
	}
	if p.DataDirectory.Path != "/data/retrospectrum" || !strings.Contains(p.DataDirectory.ChosenBecause, "XDG_DATA_HOME") {
		t.Fatalf("data: %+v", p.DataDirectory)
	}
	if p.DaemonSocket.Path != "/state/retrospectrum/retrospectrumd.sock" {
		t.Fatalf("socket: %+v", p.DaemonSocket)
	}
	if p.DaemonProgram.Path != "/usr/local/bin/retrospectrumd" || !strings.Contains(p.DaemonProgram.ChosenBecause, "RETROSPECTRUMD") {
		t.Fatalf("daemon: %+v", p.DaemonProgram)
	}
}

func TestReasonsReadWellInsideParentheses(t *testing.T) {
	// retro prints a location as "PATH (REASON)". Reasons with parentheses
	// of their own would be printed as "(default (XDG: ~/.config))".
	p := Resolve(func(string) string { return "" }, "/home/u", "/usr/local/bin/retro")
	for _, l := range []Location{p.ConfigurationFile, p.DataDirectory, p.StateDirectory, p.DaemonSocket, p.DaemonLogFile, p.EventLogFile, p.DaemonProgram, p.NotifierProgram} {
		if strings.ContainsAny(l.ChosenBecause, "()") {
			t.Errorf("%s: reason %q has parentheses", l.Path, l.ChosenBecause)
		}
	}
	if got := p.ConfigurationFile.ChosenBecause; got != "the XDG default, ~/.config" {
		t.Errorf("configuration reason %q", got)
	}
}

func TestSocketPathsAreLimitedByTheOperatingSystem(t *testing.T) {
	path := "/" + strings.Repeat("s", 102)
	if err := CheckSocketPath(path, "darwin"); err != nil {
		t.Fatalf("103 bytes are allowed on macOS: %v", err)
	}
	err := CheckSocketPath(path+"s", "darwin")
	if err == nil || !strings.Contains(err.Error(), "104 bytes") || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Fatalf("104 bytes are too long on macOS: %v", err)
	}
	if err := CheckSocketPath(path+"ssss", "linux"); err != nil {
		t.Fatalf("107 bytes are allowed on Linux: %v", err)
	}
	if err := CheckSocketPath(path+"sssss", "linux"); err == nil {
		t.Fatal("108 bytes are too long on Linux")
	}
}
