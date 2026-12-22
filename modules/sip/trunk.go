package sip

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/guard"
)

// TrunkConfig is the configuration of one SIP trunk, for example a
// Telnyx credential connection.
type TrunkConfig struct {
	Host     string   `json:"host"`      // host or host:port of the provider, for example "sip.telnyx.com"
	User     string   `json:"user"`      // the user name for digest authentication
	Password string   `json:"password"`  // the password for digest authentication
	FromUser string   `json:"from_user"` // the caller ID to send; empty sends the caller's number
	Register bool     `json:"register"`  // register with the provider, so that it sends incoming calls
	Expires  int      `json:"expires"`   // the registration time in seconds; default 600
	Allow    []string `json:"allow"`     // number prefixes that can go out; default guard.DefaultAllow
	Deny     []string `json:"deny"`      // number prefixes that cannot; default guard.DefaultDeny

	MaxCalls     int   `json:"max_calls"`      // calls at the same time; 0: no limit
	MaxCallsHour int   `json:"max_calls_hour"` // new calls in 60 minutes; 0: no limit
	MaxSpendDay  int64 `json:"max_spend_day"`  // see guard.TrunkLimits
}

// trunk is a configured trunk with its guards.
type trunk struct {
	name   string
	cfg    TrunkConfig
	host   string // the host part of URIs
	port   int    // 0 for the default
	policy guard.Policy
	limits *guard.Trunk
}

// newTrunk checks a trunk configuration.
//
//   - name: the name of the trunk in targets ("sip:number@name").
//   - tc: its configuration.
func newTrunk(name string, tc TrunkConfig) (*trunk, error) {
	if tc.Host == "" {
		return nil, fmt.Errorf("trunk %s: no host", name)
	}
	t := &trunk{name: name, cfg: tc, host: tc.Host}
	if h, p, err := net.SplitHostPort(tc.Host); err == nil {
		t.host = h
		if t.port, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("trunk %s: port: %w", name, err)
		}
	}
	if t.cfg.Expires == 0 {
		t.cfg.Expires = 600
	}
	t.policy = guard.Policy{Allow: tc.Allow, Deny: tc.Deny}
	t.limits = guard.NewTrunk(guard.TrunkLimits{
		MaxCalls: tc.MaxCalls, MaxCallsHour: tc.MaxCallsHour, MaxSpendDay: tc.MaxSpendDay,
	}, nil)
	return t, nil
}

// uri returns the URI of a user or number at the provider.
func (t *trunk) uri(user string) sip.Uri {
	return sip.Uri{Scheme: "sip", User: user, Host: t.host, Port: t.port}
}

// registerLoop registers with the provider and renews the registration
// at half of its time, until ctx ends. After a failure it tries again
// after 30 seconds, then after longer times up to 5 minutes.
func (c *Channel) registerLoop(ctx context.Context, t *trunk) {
	retry := 30 * time.Second
	for {
		expires, err := c.registerOnce(ctx, t)
		wait := time.Duration(expires) * time.Second / 2
		if err != nil {
			c.log.Warn("sip: trunk registration failed", "trunk", t.name, "err", err)
			wait, retry = retry, min(2*retry, 5*time.Minute)
		} else {
			retry = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// registerOnce sends one REGISTER with digest authentication and
// returns the time that the provider gave.
func (c *Channel) registerOnce(ctx context.Context, t *trunk) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.REGISTER, sip.Uri{Scheme: "sip", Host: t.host, Port: t.port})
	to := &sip.ToHeader{Address: t.uri(t.cfg.User)}
	req.AppendHeader(to)
	from := &sip.FromHeader{Address: t.uri(t.cfg.User)}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	local := c.LocalAddr()
	req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{
		Scheme: "sip", User: t.cfg.User, Host: c.client.Hostname(), Port: int(local.Port()),
	}})
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(t.cfg.Expires)))

	res, err := c.client.Do(ctx, req)
	if err == nil && (res.StatusCode == 401 || res.StatusCode == 407) {
		res, err = c.client.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: t.cfg.User, Password: t.cfg.Password})
	}
	if err != nil {
		return 0, err
	}
	if !res.IsSuccess() {
		return 0, fmt.Errorf("%d %s", res.StatusCode, res.Reason)
	}
	expires := t.cfg.Expires
	if h := res.GetHeader("Expires"); h != nil {
		if v, err := strconv.Atoi(h.Value()); err == nil && v > 0 {
			expires = v
		}
	}
	c.log.Info("sip: trunk registered", "trunk", t.name, "expires", expires)
	return expires, nil
}
