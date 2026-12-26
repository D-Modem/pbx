package cdr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"time"

	"github.com/D-Modem/pbx/service/mailer"
)

// ReportConfig sends the queue report of the day before by email, each
// day. It needs the call records in the database.
type ReportConfig struct {
	// To are the receivers, for example "Ann <ann@example.com>".
	To []string `json:"to"`
	// At is the local time of day, "HH:MM", when D-PBX sends the
	// report; default "07:00".
	At string `json:"at"`
	// Level is the service level in seconds; default 20.
	Level int `json:"level"`
	// SMTP is the mail server and the sender.
	SMTP mailer.SMTP `json:"smtp"`
}

// validate checks the configuration and sets the defaults.
func (c *ReportConfig) validate() error {
	if len(c.To) == 0 {
		return errors.New(`cdr: queue_report: "to" is necessary`)
	}
	for _, to := range c.To {
		if _, err := mail.ParseAddress(to); err != nil {
			return fmt.Errorf("cdr: queue_report: to %q: %w", to, err)
		}
	}
	if c.At == "" {
		c.At = "07:00"
	}
	if _, err := time.Parse("15:04", c.At); err != nil {
		return fmt.Errorf("cdr: queue_report: at %q is not HH:MM", c.At)
	}
	if c.Level < 0 {
		return errors.New("cdr: queue_report: a negative level")
	}
	if c.Level == 0 {
		c.Level = int(DefaultServiceLevel / time.Second)
	}
	return c.SMTP.Validate()
}

// nextRun returns the next time of day at after now, in the location
// of now.
func nextRun(now time.Time, at string) time.Time {
	t, _ := time.Parse("15:04", at)
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// StartQueueReports sends the queue report of the day before each day,
// until Close. The sink keeps the goroutine and stops it at Close,
// before the store closes.
//
//   - cfg: the report; it is checked here.
func (s *StoreSink) StartQueueReports(cfg ReportConfig, log *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.stopReports = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		for {
			next := nextRun(time.Now(), cfg.At)
			t := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if err := s.sendQueueReport(ctx, cfg, next); err != nil {
				log.Error("cdr: queue report", "err", err)
			}
		}
	}()
	return nil
}

// sendQueueReport sends the report of the day before the day of at.
func (s *StoreSink) sendQueueReport(ctx context.Context, cfg ReportConfig, at time.Time) error {
	to := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
	from := to.AddDate(0, 0, -1)
	calls, err := s.st.QueueCalls(ctx, s.tenant, from, to)
	if err != nil {
		return err
	}
	level := time.Duration(cfg.Level) * time.Second
	text := ReportText(QueueReport(calls, level), from, to, level)
	var errs []error
	for _, rcpt := range cfg.To {
		m := mailer.Message{To: rcpt, Subject: "Call queues on " + from.Format("2006-01-02"), Date: time.Now(), Text: text,
			Kind: "report", Fields: map[string]string{"Day": from.Format("2006-01-02")}}
		errs = append(errs, cfg.SMTP.Send(ctx, m))
	}
	return errors.Join(errs...)
}
