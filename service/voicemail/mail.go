package voicemail

import (
	"fmt"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/mailer"
)

// SMTP is the mail server for voicemail to email.
type SMTP = mailer.SMTP

// caller returns the caller as text, for example `"Ann" <202>`.
func caller(m module.VoicemailMessage) string {
	from := mailer.Clean(m.From)
	if from == "" {
		from = "an unknown number"
	}
	if name := mailer.Clean(m.FromName); name != "" {
		return fmt.Sprintf("%s (%s)", name, from)
	}
	return from
}

// mailMessage makes the email of a message: a text part and, with
// attach, the WAV file.
func mailMessage(to string, m module.VoicemailMessage, box string, wavBytes []byte, attach bool) mailer.Message {
	who := caller(m)
	var text strings.Builder
	fmt.Fprintf(&text, "Box %s has a new message.\n\nFrom: %s\nTime: %s\nLength: %s\n",
		box, who, m.Time.Format("Mon 2 Jan 2006 15:04 MST"), m.Duration.Round(time.Second))
	if m.Transcript != "" {
		fmt.Fprintf(&text, "\nTranscript (made by a machine, can have errors):\n%s\n", m.Transcript)
	}
	msg := mailer.Message{To: to, Subject: "New voicemail from " + who, Date: m.Time, Kind: "voicemail",
		Fields: map[string]string{"From": who, "Box": box, "Time": m.Time.Format("Mon 2 Jan 2006 15:04 MST"),
			"Length": m.Duration.Round(time.Second).String(), "Transcript": m.Transcript}}
	if attach {
		msg.Attachments = []mailer.Attachment{{Name: "voicemail-" + m.ID + ".wav", Type: "audio/wav", Data: wavBytes}}
	} else {
		text.WriteString("\nCall your voicemail to listen to it.\n")
	}
	msg.Text = text.String()
	return msg
}
