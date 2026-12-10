package config

// The *** General *** section contains the directory where retrospectrum
// stores its data and the program that sends alert mail. Its offset
// variable is the default time within the step at which probe rounds
// start.

import "slices"

// retrospectrum uses the variables in generalUsedVariables and accepts
// those in generalAcceptedVariables without a warning. It also accepts the
// variables in generalIgnoredVariables for compatibility with SmokePing.
// However, it ignores them with a warning.
var (
	generalUsedVariables     = []string{"datadir", "sendmail", "offset"}
	generalAcceptedVariables = []string{"owner", "contact", "display_name"}
	generalIgnoredVariables  = []string{
		"imgcache", "imgurl", "piddir", "cgiurl", "smokemail", "tmail", "syslogfacility", "syslogpriority",
		"concurrentprobes", "changeprocessnames", "changecgiprogramname", "pagedir", "precreateperms", "tmpdir", "linkstyle", "dyndir",
	}
	// generalMailVariables are SmokePing's settings for sending mail
	// through an SMTP server. retrospectrum ignores them with a warning,
	// because it sends alert mail only with the sendmail program.
	generalMailVariables = []string{"mailhost", "mailuser", "mailpass"}
)

func (builder *configurationBuilder) buildGeneral() {
	general := &builder.configuration.General
	general.Variables = map[string]ResolvedValue{}
	general.DefaultProbeOffset = "50%"
	general.DataDirectory = builder.options.DefaultDataDirectory
	section, exists := builder.sections["General"]
	if !exists {
		return
	}
	builder.noRows(section, "General")
	builder.noSubsections(section, "General")
	for _, variable := range section.Variables {
		general.Variables[variable.Name] = setHere(variable)
		builder.setGeneralVariable(general, variable)
	}
	if general.DataDirectory == "" {
		builder.fail(section.Position, "the data directory is not set (set datadir in *** General ***)")
	}
}

// setGeneralVariable applies one variable of *** General ***.
func (builder *configurationBuilder) setGeneralVariable(general *General, variable rawVariable) {
	switch {
	case variable.Name == "datadir":
		general.DataDirectory = variable.Value
	case variable.Name == "sendmail":
		general.SendmailProgram = variable.Value
	case variable.Name == "offset":
		builder.checkOffset(variable.Value, variable.Position)
		general.DefaultProbeOffset = variable.Value
	case slices.Contains(generalAcceptedVariables, variable.Name):
		// SmokePing displays owner and contact on its web pages and uses
		// display_name in master-slave mode. retrospectrum has neither
		// feature. It does not warn about these variables, because SmokePing
		// configurations must contain owner and contact.
	case slices.Contains(generalMailVariables, variable.Name):
		builder.warn(variable.Position, "%q is accepted for compatibility but ignored, because alert mail is sent with the sendmail program "+
			"(set sendmail to the full path of a program such as msmtp for mail providers that require a login)", variable.Name)
	case slices.Contains(generalIgnoredVariables, variable.Name):
		builder.warn(variable.Position, "%q is accepted for compatibility but ignored", variable.Name)
	default:
		knownNames := slices.Concat(generalUsedVariables, generalAcceptedVariables, generalMailVariables, generalIgnoredVariables)
		builder.unknownVariable(variable, "General", knownNames)
	}
}
