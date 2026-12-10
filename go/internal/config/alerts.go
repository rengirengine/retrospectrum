package config

// The *** Alerts *** section contains the alert patterns and the recipients
// who are notified when their alerts are raised.

import "retrospectrum/internal/alertpattern"

// alertsVariables are the variables of the *** Alerts *** section itself.
// alertDefinitionVariables are the variables of the section of an alert.
var (
	alertsVariables          = []string{"to", "from", "edgetrigger", "mailtemplate"}
	alertDefinitionVariables = []string{"type", "pattern", "comment", "to", "edgetrigger", "priority", "mailtemplate"}
)

// alertDefaults are the recipients and the edgetrigger of *** Alerts ***.
// Alerts inherit them unless they set their own. The recipients are stored
// as written and as parsed.
type alertDefaults struct {
	recipients    string
	recipientList []Recipient
	edgeTrigger   bool
}

func (builder *configurationBuilder) buildAlerts() {
	alerts := &builder.configuration.Alerts
	alerts.Definitions = map[string]*AlertDefinition{}
	section, exists := builder.sections["Alerts"]
	if !exists {
		return
	}
	builder.noRows(section, "Alerts")
	defaults := builder.readAlertsVariables(section)
	for _, alertSection := range section.Children {
		definition, ok := builder.buildAlertDefinition(alertSection, defaults)
		if !ok {
			continue
		}
		alerts.Definitions[alertSection.Name] = definition
		alerts.Order = append(alerts.Order, alertSection.Name)
	}
}

// readAlertsVariables reads the variables of *** Alerts *** itself. They are
// the sender and the defaults of the alerts.
func (builder *configurationBuilder) readAlertsVariables(section *rawNode) alertDefaults {
	alerts := &builder.configuration.Alerts
	var defaults alertDefaults
	for _, variable := range section.Variables {
		switch variable.Name {
		case "to":
			defaults.recipients = variable.Value
			defaults.recipientList = builder.parseToVariable(variable)
		case "from":
			alerts.Sender = variable.Value
		case "edgetrigger":
			defaults.edgeTrigger = isYes(variable.Value)
		case "mailtemplate":
			builder.warn(variable.Position, "mailtemplate is accepted for compatibility but ignored (alert mail always has a built-in text)")
		default:
			builder.unknownVariable(variable, "Alerts", alertsVariables)
		}
	}
	return defaults
}

// buildAlertDefinition builds the definition of an alert from its section
// and the defaults of *** Alerts ***. It reports the reason and returns false
// if the section is not a valid alert.
func (builder *configurationBuilder) buildAlertDefinition(section *rawNode, defaults alertDefaults) (*AlertDefinition, bool) {
	sectionName := "Alerts." + section.Name
	builder.noRows(section, sectionName)
	builder.noSubsections(section, sectionName)
	definition := &AlertDefinition{
		Name:          section.Name,
		Recipients:    defaults.recipients,
		RecipientList: defaults.recipientList,
		EdgeTrigger:   defaults.edgeTrigger,
	}
	var typeVariable *rawVariable
	var patternVariable *rawVariable
	for index := range section.Variables {
		variable := &section.Variables[index]
		switch variable.Name {
		case "type":
			typeVariable = variable
		case "pattern":
			patternVariable = variable
		default:
			builder.setAlertVariable(definition, *variable, sectionName)
		}
	}
	if typeVariable == nil || patternVariable == nil {
		builder.fail(section.Position, "alert %s requires both `type = loss|rtt` and `pattern = ...`", section.Name)
		return nil, false
	}
	pattern, ok := builder.parseAlertPattern(*typeVariable, *patternVariable)
	if !ok {
		return nil, false
	}
	definition.Type = pattern.Kind
	definition.Pattern = pattern
	if definition.Recipients == "" {
		builder.warn(section.Position, "alert %s does not have recipients (`to`). It is only recorded and shown for the targets that do not have an `alertee`",
			section.Name)
	}
	return definition, true
}

// setAlertVariable applies a variable of an alert's section other than
// type and pattern.
func (builder *configurationBuilder) setAlertVariable(definition *AlertDefinition, variable rawVariable, sectionName string) {
	switch variable.Name {
	case "comment":
		definition.Comment = variable.Value
	case "to":
		definition.Recipients = variable.Value
		definition.RecipientList = builder.parseToVariable(variable)
	case "edgetrigger":
		definition.EdgeTrigger = isYes(variable.Value)
	case "priority":
		builder.warn(variable.Position, "priority is accepted for compatibility but ignored (all alerts whose patterns match are sent)")
	case "mailtemplate":
		builder.warn(variable.Position, "mailtemplate is accepted for compatibility but ignored")
	default:
		builder.unknownVariable(variable, sectionName, alertDefinitionVariables)
	}
}

// parseAlertPattern reads an alert's type and pattern. It reports the reason
// and returns false if they are not a valid alert pattern.
func (builder *configurationBuilder) parseAlertPattern(typeVariable rawVariable, patternVariable rawVariable) (*alertpattern.Pattern, bool) {
	kind, err := alertpattern.ParseKind(typeVariable.Value)
	if err != nil {
		builder.fail(typeVariable.Position, "%v", err)
		return nil, false
	}
	pattern, err := alertpattern.Parse(kind, patternVariable.Value)
	if err != nil {
		builder.fail(patternVariable.Position, "%v", err)
		return nil, false
	}
	return pattern, true
}

// parseToVariable reads the recipients of a `to` variable. It reports an
// error when they are not a valid recipient list.
func (builder *configurationBuilder) parseToVariable(variable rawVariable) []Recipient {
	recipients, err := ParseRecipients(variable.Value)
	if err != nil {
		builder.fail(variable.Position, "to = %q: %v", variable.Value, err)
	}
	builder.checkRecipientPrograms(recipients, variable.Position)
	return recipients
}
