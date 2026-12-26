package alarm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/mailer"
)

// EmailConfig sends the alarms by email.
type EmailConfig struct {
	SMTP mailer.SMTP `json:"smtp"`
	To   []string    `json:"to"` // the receivers
	// MinSeverity is the lowest severity to send; default "major".
	MinSeverity string `json:"min_severity"`
	// Prefix starts each subject, for example the name of the site;
	// default "[D-PBX]".
	Prefix string `json:"prefix"`
}

// Validate checks the configuration.
func (c *EmailConfig) Validate() error {
	if len(c.To) == 0 {
		return errors.New("alarms email: no receiver in to")
	}
	if c.MinSeverity != "" {
		if s, err := ParseSeverity(c.MinSeverity); err != nil || s == Cleared {
			return fmt.Errorf("alarms email: min_severity %q is not critical, major, minor or warning", c.MinSeverity)
		}
	}
	return c.SMTP.Validate()
}

// sender is the SMTP client (mailer.SMTP); tests give another one.
type sender interface {
	Send(ctx context.Context, m mailer.Message) error
}

// Email sends an email for each raise, change and clear of an alarm of
// the minimum severity, until ctx ends. It sends in its own goroutine,
// so a slow mail server never delays the board. The configuration
// must be valid.
func Email(ctx context.Context, b *Board, c EmailConfig, log *slog.Logger) {
	email(ctx, b, c, &c.SMTP, log)
}

// email is Email with a sender.
func email(ctx context.Context, b *Board, c EmailConfig, s sender, log *slog.Logger) {
	minSev, _ := ParseSeverity(cmp.Or(c.MinSeverity, "major"))
	prefix := cmp.Or(c.Prefix, "[D-PBX]")
	queue := make(chan Event, 64)
	b.Notify(func(e Event) {
		if e.Kind == Ack || e.Level() < minSev {
			return
		}
		select {
		case queue <- e:
		default:
			log.Warn("alarms email: the queue is full; the email is lost", "alarm", e.Alarm.Name())
		}
	})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-queue:
				for _, to := range c.To {
					sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
					err := s.Send(sctx, emailOf(e, to, prefix))
					cancel()
					if err != nil {
						log.Warn("alarms email: not sent", "to", to, "err", err)
					}
				}
			}
		}
	}()
}

// emailOf returns the email of an event.
func emailOf(e Event, to, prefix string) mailer.Message {
	a := e.Alarm
	lines := []string{e.Text(), "",
		"Severity: " + strings.ToUpper(a.Severity.String()),
		"Source: " + a.Source}
	if a.Object != "" {
		lines = append(lines, "Object: "+a.Object)
	}
	lines = append(lines, "Raised: "+a.Raised.Local().Format("2006-01-02 15:04:05 MST"))
	if !a.Cleared.IsZero() {
		lines = append(lines, "Cleared: "+a.Cleared.Local().Format("2006-01-02 15:04:05 MST"))
	}
	lines = append(lines, "", "Sent by D-PBX.")
	return mailer.Message{To: to, Subject: prefix + " " + e.Text(), Date: time.Now(), Text: strings.Join(lines, "\n") + "\n",
		Kind: "alarm", Fields: map[string]string{"Alarm": e.Text(), "Severity": a.Severity.String(), "Source": a.Source, "Object": a.Object}}
}
