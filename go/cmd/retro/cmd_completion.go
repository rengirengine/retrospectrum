package main

// `retro completion SHELL` prints a script that completes the commands,
// options and targets of retro in bash, zsh or fish.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"retrospectrum/internal/probe"
)

const completionUsage = `usage: retro completion bash|zsh|fish
       retro completion targets [--config FILE]

This command prints a script that completes the commands, the options, the
probe types and the targets of retro. The scripts ask retro completion
targets for the targets of the configuration each time they complete one.

Load the completion in the current shell with the line for your shell:
  bash:  eval "$(retro completion bash)"
  zsh:   eval "$(retro completion zsh)"
  fish:  retro completion fish | source

Add the bash or zsh line to ~/.bashrc or ~/.zshrc to load the completion
in every new shell. Write the fish script to
~/.config/fish/completions/retro.fish if you use fish.`

// completionShells are the shells that `retro completion` writes scripts
// for.
var completionShells = []string{"bash", "zsh", "fish"}

func runCompletion(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 && arguments[0] == "targets" {
		return runCompletionTargets(invocation, arguments[1:])
	}
	positionals, problem := parseFlags(newFlagSet("completion"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, completionUsage, problem)
	}
	if len(positionals) != 1 {
		return printUsageProblem(invocation, completionUsage, newUsageProblem("completion requires one SHELL: bash, zsh or fish"))
	}
	completion := newCompletionData(allCommands())
	switch positionals[0] {
	case "bash":
		fmt.Fprint(invocation.stdout, bashCompletionScript(completion))
	case "zsh":
		fmt.Fprint(invocation.stdout, zshCompletionScript(completion))
	case "fish":
		fmt.Fprint(invocation.stdout, fishCompletionScript(completion))
	default:
		return printUsageProblem(invocation, completionUsage, choiceProblem("SHELL", positionals[0], completionShells))
	}
	return exitSuccess
}

// runCompletionTargets prints the identifiers of the measured targets, one
// per line, for the completion scripts.
func runCompletionTargets(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("completion targets")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, completionUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, *configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	for _, target := range configuration.MeasuredTargets() {
		fmt.Fprintln(invocation.stdout, target.Identifier)
	}
	return exitSuccess
}

// completionCommand is what the completion scripts know about one command.
type completionCommand struct {
	name        string
	summary     string
	subcommands []string
	// options are the options of the usage text, without the leading --.
	options []string
	// optionsWithValues are the options that take a value, such as last.
	optionsWithValues []string
	// argument is what the command takes after its name: "targets",
	// "commands", "probe-types", "files", a list of words separated by
	// spaces, or "" for nothing that the scripts complete.
	argument string
}

// completionData is the content of a completion script.
type completionData struct {
	commands   []completionCommand
	probeTypes []string
}

// usageOptionPattern finds the options in the option lists of the usage
// texts, such as "  --last SPAN" and "  --json". The second group is the
// name of the value, which is empty for options without a value.
var usageOptionPattern = regexp.MustCompile(`(?m)^ {2,}--([a-z][a-z-]*)(?: ([A-Z][A-Z=_]*))?`)

// synopsisOptionPattern finds the options in the synopsis of a usage
// text, such as "[--config FILE]", "[--type loss|rtt]" and "[--strict]".
var synopsisOptionPattern = regexp.MustCompile(`--([a-z][a-z-]*)( [A-Z][A-Z:=_]*| [a-z0-9]+(?:\|[a-z0-9]+)+)?`)

// usageOptions returns the options of a usage text, from its synopsis and
// from its option list, with the names of their values.
func usageOptions(usage string) [][2]string {
	var options [][2]string
	synopsis, _, _ := strings.Cut(usage, "\n\n")
	for _, match := range synopsisOptionPattern.FindAllStringSubmatch(synopsis, -1) {
		options = append(options, [2]string{match[1], strings.TrimSpace(match[2])})
	}
	for _, match := range usageOptionPattern.FindAllStringSubmatch(usage, -1) {
		options = append(options, [2]string{match[1], match[2]})
	}
	return options
}

// commandArguments are the arguments that the completion scripts complete
// after the name of a command.
var commandArguments = map[string]string{
	"show":           "targets",
	"export":         "targets",
	"dump":           "targets",
	"help":           "commands",
	"probes":         "probe-types",
	"import-rrdtool": "files",
	"completion":     "bash zsh fish",
}

// newCompletionData collects the commands that `retro help` lists, with
// their subcommands and the options of their usage texts.
func newCompletionData(commands []command) completionData {
	var completion completionData
	for _, command := range commands {
		if command.hidden {
			continue
		}
		completionCommand := completionCommand{
			name:     command.name,
			summary:  command.summary,
			argument: commandArguments[command.name],
		}
		usages := []string{command.usage}
		for _, subcommand := range command.subcommands {
			completionCommand.subcommands = append(completionCommand.subcommands, subcommand.name)
			usages = append(usages, subcommand.usage)
		}
		for _, usage := range usages {
			for _, option := range usageOptions(usage) {
				name, valueName := option[0], option[1]
				if slices.Contains(completionCommand.options, name) {
					continue
				}
				completionCommand.options = append(completionCommand.options, name)
				if valueName != "" {
					completionCommand.optionsWithValues = append(completionCommand.optionsWithValues, name)
				}
			}
		}
		completionCommand.options = append(completionCommand.options, "help")
		completion.commands = append(completion.commands, completionCommand)
	}
	completion.probeTypes = probe.TypeNames()
	return completion
}

// commandNames returns the names of the commands, separated by spaces.
func (completion completionData) commandNames() string {
	var names []string
	for _, command := range completion.commands {
		names = append(names, command.name)
	}
	return strings.Join(names, " ")
}

// optionValueChoices are the values that the completion scripts offer
// after an option. "files" stands for file names and "targets" for the
// targets of the configuration.
var optionValueChoices = map[string]string{
	"config": "files",
	"output": "files",
	"target": "targets",
	"probe":  "probe-types",
	"format": "csv json svg",
	"sort":   "worst name median loss jitter",
	"color":  "auto always never",
	"kind":   strings.Join(eventKinds, " "),
	"type":   "loss rtt",
}

func bashCompletionScript(completion completionData) string {
	var script strings.Builder
	script.WriteString(`# bash completion for retro, written by retro completion bash.
# Load it with: eval "$(retro completion bash)"

_retro_targets() {
    local configuration="" index
    for ((index = 1; index < COMP_CWORD; index++)); do
        if [[ ${COMP_WORDS[index]} == --config ]]; then
            configuration=${COMP_WORDS[index + 1]}
        fi
    done
    if [[ -n $configuration ]]; then
        retro completion targets --config "$configuration" 2>/dev/null
    else
        retro completion targets 2>/dev/null
    fi
}

_retro_complete_value() {
    local choices=$1 current=$2
    case $choices in
        files) COMPREPLY=($(compgen -f -- "$current")) ;;
        targets) COMPREPLY=($(compgen -W "$(_retro_targets)" -- "$current")) ;;
        probe-types) COMPREPLY=($(compgen -W "`)
	script.WriteString(strings.Join(completion.probeTypes, " "))
	script.WriteString(`" -- "$current")) ;;
        commands) COMPREPLY=($(compgen -W "`)
	script.WriteString(completion.commandNames())
	script.WriteString(`" -- "$current")) ;;
        *) COMPREPLY=($(compgen -W "$choices" -- "$current")) ;;
    esac
}

_retro() {
    local current=${COMP_WORDS[COMP_CWORD]}
    local previous=${COMP_WORDS[COMP_CWORD - 1]}
    local command=${COMP_WORDS[1]}
    COMPREPLY=()
    if ((COMP_CWORD == 1)); then
        _retro_complete_value commands "$current"
        return
    fi
    local options="" options_with_values="" subcommands="" argument=""
    case $command in
`)
	for _, command := range completion.commands {
		fmt.Fprintf(&script, "        %s)\n", command.name)
		fmt.Fprintf(&script, "            options=%q\n", "--"+strings.Join(command.options, " --"))
		fmt.Fprintf(&script, "            options_with_values=%q\n", " "+strings.Join(command.optionsWithValues, " ")+" ")
		if len(command.subcommands) > 0 {
			fmt.Fprintf(&script, "            subcommands=%q\n", strings.Join(command.subcommands, " "))
		}
		if command.argument != "" {
			fmt.Fprintf(&script, "            argument=%q\n", command.argument)
		}
		script.WriteString("            ;;\n")
	}
	script.WriteString(`        *) return ;;
    esac
    if [[ $previous == --* && $options_with_values == *" ${previous#--} "* ]]; then
        case ${previous#--} in
`)
	for _, optionName := range sortedKeys(optionValueChoices) {
		fmt.Fprintf(&script, "            %s) _retro_complete_value %q \"$current\" ;;\n", optionName, optionValueChoices[optionName])
	}
	script.WriteString(`        esac
        return
    fi
    if [[ $current == -* ]]; then
        COMPREPLY=($(compgen -W "$options" -- "$current"))
        return
    fi
    if [[ -n $subcommands ]] && ((COMP_CWORD == 2)); then
        COMPREPLY=($(compgen -W "$subcommands" -- "$current"))
        return
    fi
    if [[ -n $argument ]]; then
        _retro_complete_value "$argument" "$current"
    fi
}

complete -F _retro retro
`)
	return script.String()
}

// zshCompletionScript returns the completion script for zsh. The script
// loads the bash completion with bashcompinit, which zsh includes.
func zshCompletionScript(completion completionData) string {
	return `# zsh completion for retro, written by retro completion zsh.
# Load it with: eval "$(retro completion zsh)"
# It uses the bash completion through bashcompinit, which zsh includes.

if (( ! $+functions[compdef] )); then
    autoload -U +X compinit && compinit
fi
autoload -U +X bashcompinit && bashcompinit

` + bashCompletionScript(completion)
}

func fishCompletionScript(completion completionData) string {
	var script strings.Builder
	script.WriteString(`# fish completion for retro, written by retro completion fish.
# Load it with: retro completion fish | source

function __retro_targets
    set -l tokens (commandline -opc)
    set -l index (contains -i -- --config $tokens)
    if test -n "$index"; and test (count $tokens) -gt $index
        retro completion targets --config $tokens[(math $index + 1)] 2>/dev/null
    else
        retro completion targets 2>/dev/null
    end
end

complete -c retro -f
`)
	fishArguments := map[string]string{
		"targets":     "-a '(__retro_targets)'",
		"commands":    "-a '" + completion.commandNames() + "'",
		"probe-types": "-a '" + strings.Join(completion.probeTypes, " ") + "'",
		"files":       "-F",
	}
	for _, command := range completion.commands {
		fmt.Fprintf(&script, "complete -c retro -n __fish_use_subcommand -a %s -d %s\n", command.name, fishQuote(command.summary))
		condition := "__fish_seen_subcommand_from " + command.name
		for _, optionName := range command.options {
			line := fmt.Sprintf("complete -c retro -n '%s' -l %s", condition, optionName)
			if slices.Contains(command.optionsWithValues, optionName) {
				line += " -r"
				choices := optionValueChoices[optionName]
				if argument, isKind := fishArguments[choices]; isKind {
					line += " " + argument
				} else if choices != "" {
					line += " -a '" + choices + "'"
				}
			}
			script.WriteString(line + "\n")
		}
		if len(command.subcommands) > 0 {
			fmt.Fprintf(&script, "complete -c retro -n '%s; and not __fish_seen_subcommand_from %s' -a '%s'\n",
				condition, strings.Join(command.subcommands, " "), strings.Join(command.subcommands, " "))
		}
		if argument, isKind := fishArguments[command.argument]; isKind {
			fmt.Fprintf(&script, "complete -c retro -n '%s' %s\n", condition, argument)
		} else if command.argument != "" {
			fmt.Fprintf(&script, "complete -c retro -n '%s' -a '%s'\n", condition, command.argument)
		}
	}
	return script.String()
}

// fishQuote quotes text for a fish script.
func fishQuote(text string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", `\'`) + "'"
}

// sortedKeys returns the keys of the map in alphabetical order, so that
// the scripts do not change from one run to the next.
func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
