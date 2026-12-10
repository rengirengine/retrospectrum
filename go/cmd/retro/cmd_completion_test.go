package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestCompletionScripts(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, starterConfiguration)
	commandNames := strings.Fields(newCompletionData(allCommands()).commandNames())
	if slices.Contains(commandNames, "worker") || !slices.Contains(commandNames, "completion") {
		t.Fatalf("the scripts complete the commands %q, which must include completion but not the hidden worker", commandNames)
	}
	for _, shell := range completionShells {
		r := runCLI(t, home, "completion", shell)
		requireSuccess(t, r)
		requireContains(t, r.stdout, "retro completion targets", "send-test", "import-rrdtool", "TCPPing", "alert_raised")
		shellPath, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		check := exec.Command(shellPath, "-n")
		check.Stdin = strings.NewReader(r.stdout)
		output, err := check.CombinedOutput()
		if err != nil {
			t.Fatalf("%s -n: %v\n%s", shell, err, output)
		}
	}
	r := runCLI(t, home, "completion", "targets")
	requireSuccess(t, r)
	if r.stdout != "Local.Gateway\nInternet.Cloudflare\nInternet.Google\nInternet.Quad9\nWeb.Apple\n" {
		t.Fatalf("completion targets:\n%s", r.stdout)
	}
	r = runCLI(t, home, "completion", "bsh")
	if r.exitCode != exitUsage || !strings.Contains(r.stderr, `SHELL must be bash, zsh or fish (did you mean "bash"?)`) {
		t.Fatalf("misspelled shell: %+v", r)
	}
}
