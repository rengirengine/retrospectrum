package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"retrospectrum/internal/suggest"
)

// Recipient is one entry of an alert's `to` or a target's `alertee`.
type Recipient struct {
	Kind         RecipientKind
	EmailAddress string // for RecipientEmail
	ProgramPath  string // for RecipientProgram, always absolute
}

// RecipientKind is the way in which a recipient is notified.
type RecipientKind string

const (
	// RecipientDesktopNotification is written `notification`. The
	// notification appears in Notification Center on macOS. The daemon shows
	// it with notify-send on Linux and the BSDs.
	RecipientDesktopNotification RecipientKind = "desktop_notification"
	// RecipientEmail is written as the address, for example ops@example.org.
	RecipientEmail RecipientKind = "email"
	// RecipientProgram is written `|/path/to/program`, as in SmokePing. The
	// program is run with SmokePing's arguments: the alert name, the target,
	// the loss history, the round-trip time history and the host.
	// Edge-triggered alerts add an argument that is 1 when the alert is
	// raised and 0 when it is cleared.
	RecipientProgram RecipientKind = "program"
)

// ParseRecipients reads a comma-separated recipient list. It returns an
// empty list for empty or blank text.
func ParseRecipients(text string) ([]Recipient, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var recipients []Recipient
	for _, field := range strings.Split(text, ",") {
		item := strings.TrimSpace(field)
		switch {
		case item == "":
			return nil, errors.New("empty recipient (two commas in a row?)")
		case item == "notification":
			recipients = append(recipients, Recipient{Kind: RecipientDesktopNotification})
		case strings.HasPrefix(item, "|"):
			path := strings.TrimSpace(strings.TrimPrefix(item, "|"))
			if !filepath.IsAbs(path) {
				return nil, fmt.Errorf("%q: program recipients require an absolute path, such as |/usr/local/bin/page-me", item)
			}
			recipients = append(recipients, Recipient{Kind: RecipientProgram, ProgramPath: path})
		case looksLikeEmailAddress(item):
			recipients = append(recipients, Recipient{Kind: RecipientEmail, EmailAddress: item})
		default:
			return nil, fmt.Errorf("%q is not a recipient%s. Use notification (a desktop notification), an email address or |/absolute/path/to/program",
				item, suggest.DidYouMean(item, []string{"notification"}))
		}
	}
	return recipients, nil
}

// looksLikeEmailAddress returns true if text contains an at sign with text
// on both sides of it, without spaces, tabs or characters that separate
// addresses.
func looksLikeEmailAddress(text string) bool {
	atSignIndex := strings.LastIndex(text, "@")
	return atSignIndex > 0 && atSignIndex < len(text)-1 && !strings.ContainsAny(text, " \t<>,;")
}

// DefaultSendmailProgram is the program that sends alert mail when
// *** General *** does not set sendmail.
const DefaultSendmailProgram = "/usr/sbin/sendmail"

// CheckProgramCanRun returns the reason why the program at path cannot
// run, or nil when it is an executable file.
func CheckProgramCanRun(path string) error {
	information, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("it does not exist")
	}
	if err != nil {
		return err
	}
	if information.IsDir() {
		return errors.New("it is a directory")
	}
	if information.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("it is not executable (make it executable with chmod +x %s)", path)
	}
	return nil
}

// checkRecipientPrograms warns about the program recipients that cannot
// run. It also remembers the position of the first email recipient, so
// that checkSendmailProgram can check the program that sends the mail.
// These problems are warnings, because the programs may be installed after
// the configuration is checked.
func (builder *configurationBuilder) checkRecipientPrograms(recipients []Recipient, position Position) {
	for _, recipient := range recipients {
		switch recipient.Kind {
		case RecipientProgram:
			err := builder.options.CheckProgram(recipient.ProgramPath)
			if err != nil {
				builder.warn(position, "the alert program %s cannot run, because %v", recipient.ProgramPath, err)
			}
		case RecipientEmail:
			if builder.firstEmailRecipientPosition == nil {
				emailPosition := position
				builder.firstEmailRecipientPosition = &emailPosition
			}
		}
	}
}

// checkSendmailProgram warns when the configuration sends alert mail but
// the sendmail program cannot run.
func (builder *configurationBuilder) checkSendmailProgram() {
	if builder.firstEmailRecipientPosition == nil {
		return
	}
	program := builder.configuration.General.SendmailProgram
	if program == "" {
		program = DefaultSendmailProgram
	}
	err := builder.options.CheckProgram(program)
	if err != nil {
		builder.warn(*builder.firstEmailRecipientPosition, "alert mail cannot be sent, because the sendmail program %s cannot run: %v. "+
			"Set sendmail in *** General *** to the full path of a program such as msmtp", program, err)
	}
}
