package main

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// unusualInstallation has paths with characters that XML and systemd
// treat specially.
var unusualInstallation = serviceInstallation{
	homeDirectory:     "/Users/me",
	userID:            501,
	executable:        "/opt/my tools/bin/retro",
	configurationPath: "/Users/me/R&D <lab>/100% $HOME config",
	metricsAddress:    "127.0.0.1:9375",
	environment: []environmentVariable{
		{name: "PATH", value: "/opt/homebrew/bin:/usr/bin:/bin"},
		{name: "XDG_STATE_HOME", value: "/Users/me/state \"quoted\""},
	},
}

// plistStrings returns the text of the <string> elements of a property
// list, in document order. It fails the test when the document is not
// well-formed XML.
func plistStrings(t *testing.T, document string) []string {
	t.Helper()
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	var texts []string
	inString := false
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return texts
			}
			t.Fatalf("the property list is not well-formed: %v\n%s", err, document)
		}
		switch element := token.(type) {
		case xml.StartElement:
			inString = element.Name.Local == "string"
			if inString {
				texts = append(texts, "")
			}
		case xml.CharData:
			if inString {
				texts[len(texts)-1] += string(element)
			}
		case xml.EndElement:
			inString = false
		}
	}
}

func TestLaunchdServiceRunsThisRetroWithTheConfigurationAndEnvironment(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "darwin"
	definition, err := newServiceDefinition(installation, "/Users/me/state/retrospectrumd.log", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if definition.filePath != "/Users/me/Library/LaunchAgents/org.retrospectrum.plist" {
		t.Fatalf("file path %s", definition.filePath)
	}
	wantedStrings := []string{
		"org.retrospectrum",
		"/opt/my tools/bin/retro", "start", "--foreground", "--daemon-log",
		"--config", "/Users/me/R&D <lab>/100% $HOME config",
		"--metrics-address", "127.0.0.1:9375",
		"/opt/homebrew/bin:/usr/bin:/bin",
		"/Users/me/state \"quoted\"",
		"Background",
	}
	if got := plistStrings(t, definition.fileContent); !slices.Equal(got, wantedStrings) {
		t.Fatalf("the strings of the property list are\n%q\nwant\n%q\n%s", got, wantedStrings, definition.fileContent)
	}
	requireContains(t, definition.fileContent, "<key>PATH</key>", "<key>XDG_STATE_HOME</key>", "<key>RunAtLoad</key>")
	wantedLoad := [][]string{{"launchctl", "bootstrap", "gui/501", definition.filePath}}
	if !slices.EqualFunc(definition.loadCommands, wantedLoad, slices.Equal) {
		t.Fatalf("load commands %q", definition.loadCommands)
	}
	if !slices.Equal(definition.loadedCheck, []string{"launchctl", "print", "gui/501/org.retrospectrum"}) {
		t.Fatalf("loaded check %q", definition.loadedCheck)
	}
}

func TestLaunchdServiceWithoutEnvironmentHasNoEnvironmentKey(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "darwin"
	installation.environment = nil
	installation.metricsAddress = ""
	definition, err := newServiceDefinition(installation, "/log", func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(definition.fileContent, "EnvironmentVariables") || strings.Contains(definition.fileContent, "--metrics-address") {
		t.Fatalf("unset values must be left out:\n%s", definition.fileContent)
	}
	plistStrings(t, definition.fileContent)
}

func TestSystemdServiceQuotesSpecifiersAndVariables(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "linux"
	environment := func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return "/home/me/.cfg"
		}
		return ""
	}
	definition, err := newServiceDefinition(installation, "/log", environment)
	if err != nil {
		t.Fatal(err)
	}
	if definition.filePath != "/home/me/.cfg/systemd/user/retrospectrum.service" {
		t.Fatalf("file path %s", definition.filePath)
	}
	requireContains(t, definition.fileContent,
		`ExecStart="/opt/my tools/bin/retro" "start" "--foreground" "--config" "/Users/me/R&D <lab>/100%% $$HOME config" "--metrics-address" "127.0.0.1:9375"`,
		`ExecReload="/opt/my tools/bin/retro" "reload"`,
		`Environment="PATH=/opt/homebrew/bin:/usr/bin:/bin"`,
		`Environment="XDG_STATE_HOME=/Users/me/state \"quoted\""`,
		"Restart=on-failure",
		"WantedBy=default.target")
	if strings.Contains(definition.fileContent, "--daemon-log") {
		t.Fatalf("under systemd, the log goes to the journal:\n%s", definition.fileContent)
	}
	wantedLoad := [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "--now", "retrospectrum.service"},
	}
	if !slices.EqualFunc(definition.loadCommands, wantedLoad, slices.Equal) {
		t.Fatalf("load commands %q", definition.loadCommands)
	}
}

func TestServiceIsRefusedOnSystemsWithoutLaunchdOrSystemd(t *testing.T) {
	installation := unusualInstallation
	installation.operatingSystem = "openbsd"
	_, err := newServiceDefinition(installation, "/log", func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "does not support openbsd") || !strings.Contains(err.Error(), "retro start") {
		t.Fatalf("error %v", err)
	}
}

// runServiceCLI runs retro with an environment that contains PATH, as a
// shell would provide it, and RETROSPECTRUMD, which names an existing file
// in place of the daemon.
func runServiceCLI(t *testing.T, home string, arguments ...string) cliResult {
	t.Helper()
	daemonProgram := filepath.Join(home, "retrospectrumd")
	os.WriteFile(daemonProgram, []byte("#!/bin/sh\n"), 0o755)
	environment := map[string]string{
		"HOME":           home,
		"NO_COLOR":       "1",
		"PATH":           "/usr/local/bin:/usr/bin:/bin",
		"RETROSPECTRUMD": daemonProgram,
	}
	return runWithEnvironment(environment, arguments...)
}

func TestServiceInstallDryRunChangesNothing(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("retro service supports only macOS and Linux")
	}
	home := t.TempDir()
	configurationPath := writeConfig(t, home, "*** Targets ***\nprobe = ICMP\n+ Internet\n++ Cloudflare\nhost = 1.1.1.1\n")

	result := runServiceCLI(t, home, "service", "install", "--dry-run")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "If the service is running, retro would ask ", configurationPath, "/usr/local/bin:/usr/bin:/bin")
	for _, serviceDirectory := range []string{filepath.Join(home, "Library"), filepath.Join(home, ".config", "systemd")} {
		if _, err := os.Stat(serviceDirectory); err == nil {
			t.Fatalf("--dry-run must not write the service file, but %s exists", serviceDirectory)
		}
	}

	result = runServiceCLI(t, home, "service", "uninstall", "--dry-run")
	requireSuccess(t, result)
	requireContains(t, result.stdout, "It would remove")
}

func TestServiceInstallChecksTheConfigurationFirst(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("retro service supports only macOS and Linux")
	}
	home := t.TempDir()
	result := runServiceCLI(t, home, "service", "install", "--dry-run")
	if result.exitCode != exitFailure || !strings.Contains(result.stderr, "retro config init") ||
		!strings.Contains(result.stderr, "Fix these configuration errors before installing the service.") {
		t.Fatalf("a missing configuration must stop install: %+v", result)
	}

	result = runServiceCLI(t, home, "service", "instal")
	if result.exitCode != exitUsage || !strings.Contains(result.stderr, `did you mean "install"`) {
		t.Fatalf("typo: %+v", result)
	}
}
