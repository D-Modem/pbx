// Package helpdesk opens tickets in a helpdesk for missed calls, new
// voicemail and other notices (package notice): Zendesk, Freshdesk,
// ServiceNow and Jira Service Management. A support team then calls the
// customer back from the ticket queue.
package helpdesk

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/notice"
	"github.com/D-Modem/pbx/system/webhook"
)

// Config is one item of the "helpdesk" list.
type Config struct {
	Type string `json:"type"` // "zendesk", "freshdesk", "servicenow" or "jira"
	// URL is the address of the helpdesk, for example
	// https://example.zendesk.com or https://example.atlassian.net.
	URL string `json:"url"`
	// User is the account: the email of the agent (Zendesk, Jira) or
	// the user name (ServiceNow). Freshdesk uses only the API key.
	User  string `json:"user"`
	Token string `json:"token"` // the API token, the API key (Freshdesk) or the password (ServiceNow)
	// Project is the Jira project key, for example "SUP". Jira needs it.
	Project string `json:"project"`
	// IssueType is the Jira issue type; default "Task". Use the type
	// of the service project, for example "[System] Service request".
	IssueType string `json:"issue_type"`
	// Group is the group that gets the tickets: the group ID (Zendesk,
	// Freshdesk) or the assignment group (ServiceNow); empty for the
	// default.
	Group   string   `json:"group"`
	Notices []string `json:"notices"` // the notices that open a ticket; default missed and voicemail
	Numbers []string `json:"numbers"` // only calls to these numbers or mailboxes; empty: all
	MinMOS  float64  `json:"min_mos"` // for quality: a call under this MOS; default 3.5
	Prefix  string   `json:"prefix"`  // the text before each subject, for example the name of the site
}

// ticket is the content of a ticket before the format of the helpdesk.
type ticket struct {
	Subject string
	Body    string
	notice.Notice
}

// kind is one type of helpdesk: the path of the new ticket, the body,
// and the authorization.
type kind struct {
	path string
	body func(c *Config, t ticket) any
	auth func(c *Config) string
}

// basic returns a Basic authorization value.
func basic(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// id returns a group ID as a number when it is one: Zendesk and
// Freshdesk refuse a string.
func id(s string) any {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	return s
}

// kinds are the helpdesks.
var kinds = map[string]kind{
	"zendesk": {
		path: "/api/v2/tickets.json",
		body: func(c *Config, t ticket) any {
			tk := map[string]any{"subject": t.Subject, "comment": map[string]any{"body": t.Body},
				"tags": []string{"dpbx", t.Kind}, "via": map[string]any{"channel": "voice"}}
			if c.Group != "" {
				tk["group_id"] = id(c.Group)
			}
			return map[string]any{"ticket": tk}
		},
		auth: func(c *Config) string { return basic(c.User+"/token", c.Token) },
	},
	"freshdesk": {
		path: "/api/v2/tickets",
		body: func(c *Config, t ticket) any {
			// Freshdesk needs a requester: the phone number and a name.
			b := map[string]any{"subject": t.Subject, "description": strings.ReplaceAll(t.Body, "\n", "<br>"),
				"phone": cmp.Or(t.From, "unknown"), "name": cmp.Or(t.FromName, t.From, "Unknown caller"),
				"status": 2, "priority": 1, "source": 3, "tags": []string{"dpbx", t.Kind}}
			if c.Group != "" {
				b["group_id"] = id(c.Group)
			}
			return b
		},
		auth: func(c *Config) string { return basic(c.Token, "X") },
	},
	"servicenow": {
		path: "/api/now/table/incident",
		body: func(c *Config, t ticket) any {
			b := map[string]any{"short_description": t.Subject, "description": t.Body, "contact_type": "phone"}
			if c.Group != "" {
				b["assignment_group"] = c.Group
			}
			return b
		},
		auth: func(c *Config) string { return basic(c.User, c.Token) },
	},
	"jira": {
		path: "/rest/api/3/issue",
		body: func(c *Config, t ticket) any {
			// The description is in the Atlassian Document Format: one
			// paragraph for each line.
			var paras []any
			for _, line := range strings.Split(t.Body, "\n") {
				if line != "" {
					paras = append(paras, map[string]any{"type": "paragraph",
						"content": []any{map[string]any{"type": "text", "text": line}}})
				}
			}
			return map[string]any{"fields": map[string]any{
				"project": map[string]string{"key": c.Project}, "summary": t.Subject,
				"issuetype":   map[string]string{"name": cmp.Or(c.IssueType, "Task")},
				"description": map[string]any{"type": "doc", "version": 1, "content": paras},
				"labels":      []string{"dpbx", t.Kind},
			}}
		},
		auth: func(c *Config) string { return basic(c.User, c.Token) },
	},
}

// Validate checks the configuration of a helpdesk.
func (c Config) Validate() error {
	if _, ok := kinds[c.Type]; !ok {
		return fmt.Errorf("helpdesk: type %q is not zendesk, freshdesk, servicenow or jira", c.Type)
	}
	if u, err := url.Parse(c.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("helpdesk: the %s url must be https", c.Type)
	}
	if c.Token == "" || (c.User == "" && c.Type != "freshdesk") {
		return fmt.Errorf("helpdesk: %s needs user and token", c.Type)
	}
	if c.Type == "jira" && c.Project == "" {
		return fmt.Errorf("helpdesk: jira needs project")
	}
	for _, k := range c.Notices {
		if !slices.Contains(notice.Kinds, k) {
			return fmt.Errorf("helpdesk: unknown notice %q; the notices are %s", k, strings.Join(notice.Kinds, ", "))
		}
	}
	return nil
}

// desk is one configured helpdesk.
type desk struct {
	Config
	kind   kind
	client *http.Client
	log    *slog.Logger
}

// Start opens the tickets of the events of hub in each helpdesk until
// ctx ends. It returns a function that waits for the end.
//
//   - cfgs: the helpdesks; each must be valid.
func Start(ctx context.Context, hub *api.Hub, cfgs []Config, log *slog.Logger) (wait func()) {
	return start(ctx, hub, cfgs, log, &http.Client{Timeout: 15 * time.Second})
}

// start is Start with an HTTP client. Tests give a client that trusts
// their server.
func start(ctx context.Context, hub *api.Hub, cfgs []Config, log *slog.Logger, client *http.Client) (wait func()) {
	var handlers []func(context.Context, api.Event)
	for _, c := range cfgs {
		if len(c.Notices) == 0 {
			c.Notices = []string{notice.Missed, notice.Voicemail}
		}
		c.MinMOS = cmp.Or(c.MinMOS, 3.5)
		c.URL = strings.TrimRight(c.URL, "/")
		handlers = append(handlers, (&desk{Config: c, kind: kinds[c.Type], client: client, log: log}).open)
	}
	return notice.Start(ctx, hub, handlers)
}

// ticketOf returns the ticket of an event, and false if the helpdesk
// does not want one.
func (d *desk) ticketOf(e api.Event) (ticket, bool) {
	n, ok := notice.From(e, d.MinMOS)
	if !ok || !slices.Contains(d.Notices, n.Kind) || (n.Kind == notice.Alarm && n.Event != alarm.Raise) ||
		(len(d.Numbers) > 0 && n.Number != "" && !slices.Contains(d.Numbers, n.Number)) {
		return ticket{}, false
	}
	t := ticket{Notice: n, Subject: strings.TrimSpace(d.Prefix + " " + n.Text)}
	lines := []string{n.Text, ""}
	if n.From != "" {
		lines = append(lines, "Caller: "+n.Caller())
	}
	if n.Number != "" {
		lines = append(lines, "Number: "+n.Number)
	}
	if !n.Time.IsZero() {
		lines = append(lines, "Time: "+n.Time.Local().Format("2006-01-02 15:04:05 MST"))
	}
	lines = append(lines, "", "Opened by D-PBX.")
	t.Body = strings.Join(lines, "\n")
	return t, true
}

// open opens the ticket of an event, if the helpdesk wants one.
func (d *desk) open(ctx context.Context, e api.Event) {
	t, ok := d.ticketOf(e)
	if !ok {
		return
	}
	body, err := json.Marshal(d.kind.body(&d.Config, t))
	if err == nil {
		err = webhook.Post(ctx, d.client, d.URL+d.kind.path, http.Header{"Authorization": {d.kind.auth(&d.Config)}}, body)
	}
	if err != nil {
		d.log.Warn("helpdesk: the ticket was not opened", "type", d.Type, "notice", t.Kind, "err", err)
		return
	}
	d.log.Info("helpdesk: ticket opened", "type", d.Type, "notice", t.Kind, "from", t.From)
}
