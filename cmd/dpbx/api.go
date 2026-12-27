package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/auth"
	"github.com/D-Modem/pbx/modules/conference"
	"github.com/D-Modem/pbx/modules/dial"
	"github.com/D-Modem/pbx/modules/door"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/modules/timecond"
	"github.com/D-Modem/pbx/modules/wakeup"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/service/cluster"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/callme"
	"github.com/D-Modem/pbx/system/webhook"
)

// startAPI starts the control API of the "api" object.
//
//   - ch: the SIP channel, for the registrations.
//   - node: the cluster node; nil for no cluster.
//   - vm: the voicemail boxes; nil for none.
//   - hub: the call events.
//   - reload: applies the configuration again.
//   - pool: the AI servers; nil for none.
//
// It returns the function that waits for the end of the server.
func startAPI(ctx context.Context, cfg *fileConfig, sw *core.Switch, dp *core.Dialplan, ch module.Module, node *cluster.Node, vm module.Voicemail, hub *api.Hub, reload func(context.Context) error, pool *ai.Pool, log *slog.Logger) (func() error, error) {
	acfg := *cfg.API
	var err error
	if acfg.Addr, err = onNetwork(cfg.Networks, acfg.Network, acfg.Addr, "127.0.0.1:8090"); err != nil {
		return nil, err
	}
	deps := apiDeps(sw, dp, ch, node, vm, hub, reload, pool, log)
	if d := cfg.diag; d != nil {
		deps.Alarms, deps.Health = d.board, d.health
	}
	deps.Analytics = cfg.analytics
	if cfg.phones != nil {
		deps.Phones = cfg.phones
	}
	if hub != nil {
		// The webhooks that clients make: the triggers of Zapier, Make and n8n.
		policy, err := webhook.ParseAddrPolicy(acfg.HooksAllow)
		if err != nil {
			return nil, err
		}
		reg, err := webhook.NewRegistry(ctx, hub, acfg.HooksFile, policy, log)
		if err != nil {
			return nil, err
		}
		deps.Hooks = reg
	}
	srv, err := api.New(acfg, deps)
	if err != nil {
		return nil, err
	}
	var l net.Listener
	if l, err = srv.Listen(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	return func() error { return <-done }, nil
}

// apiDeps returns what the control API and the MQTT bridge use from
// the rest of D-PBX: the calls, the apps and the channel.
func apiDeps(sw *core.Switch, dp *core.Dialplan, ch module.Module, node *cluster.Node, vm module.Voicemail, hub *api.Hub, reload func(context.Context) error, pool *ai.Pool, log *slog.Logger) api.Deps {
	deps := api.Deps{
		Log: log, Calls: dp.Calls, EndCall: dp.EndCall, Redirect: dp.Redirect, Voicemail: vm, Reload: reload, Events: hub,
		Originate: func(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
			return sw.Originate(dp, target, dest, c, ring)
		},
	}
	if node != nil {
		deps.Cluster = clusterNodes(node)
	}
	if h := (hotelLink{dp}); h.loaded() {
		deps.Hotel = h
	}
	deps.Prepaid = prepaidStore(dp)
	deps.Changes = changedNumbers(dp)
	if pool != nil {
		deps.AIServers = func() []api.AIServer {
			var out []api.AIServer
			for _, st := range pool.Status() {
				out = append(out, api.AIServer(st))
			}
			return out
		}
	}
	deps.Conferences = func() []api.Conference {
		a, _ := dp.App("app.conference")
		c, ok := a.(*conference.App)
		if !ok {
			return nil // no route uses conferences
		}
		var out []api.Conference
		for _, r := range c.Rooms() {
			out = append(out, api.Conference{Name: r.Name, Members: r.Members})
		}
		return out
	}
	deps.Queues = func() []api.Queue {
		a, _ := dp.App("app.queue")
		q, ok := a.(*dial.App)
		if !ok {
			return nil // no route uses queues
		}
		var out []api.Queue
		for _, s := range q.Queues() {
			aq := api.Queue{Name: s.Name, Waiting: s.Waiting, Longest: s.Longest,
				Level: s.Level, Calls: s.Calls, Seconds: s.Seconds, Target: s.Target, Window: s.Window}
			for _, m := range s.Members {
				aq.Members = append(aq.Members, api.QueueMember{Target: m.Target, Dynamic: m.Dynamic, Busy: m.Busy, Calls: m.Calls,
					Skills: m.Skills, State: m.State, Since: m.Since})
			}
			out = append(out, aq)
		}
		return out
	}
	queueApp := func() (*dial.App, error) {
		a, _ := dp.App("app.queue")
		q, ok := a.(*dial.App)
		if !ok {
			return nil, errors.New("no route uses app.queue")
		}
		return q, nil
	}
	deps.Campaigns = func() []api.Campaign {
		q, err := queueApp()
		if err != nil {
			return nil
		}
		var out []api.Campaign
		for _, c := range q.Campaigns() {
			out = append(out, api.Campaign(c))
		}
		return out
	}
	deps.CampaignNumbers = func(name string) ([]api.CampaignNumber, error) {
		q, err := queueApp()
		if err != nil {
			return nil, err
		}
		nums, err := q.Numbers(name)
		out := make([]api.CampaignNumber, len(nums))
		for i, n := range nums {
			out[i] = api.CampaignNumber{Number: n.Number, State: n.State, Tries: n.Tries, Cause: n.Cause, Agent: n.Agent, Next: n.Next, Ended: n.Ended}
		}
		return out, err
	}
	deps.AddNumbers = func(name string, numbers []string) (int, error) {
		q, err := queueApp()
		if err != nil {
			return 0, err
		}
		return q.AddNumbers(name, numbers)
	}
	deps.ClearNumbers = func(name string) error {
		q, err := queueApp()
		if err != nil {
			return err
		}
		return q.ClearNumbers(name)
	}
	deps.SetCampaign = func(name string, run bool) error {
		q, err := queueApp()
		if err != nil {
			return err
		}
		return q.SetCampaign(name, run)
	}
	deps.SetPaused = func(target string, paused bool) error {
		q, err := queueApp()
		if err != nil {
			return err
		}
		return q.SetPaused(target, paused)
	}
	wakeApp := func() (*wakeup.App, bool) {
		a, _ := dp.App("app.wakeup")
		w, ok := a.(*wakeup.App)
		return w, ok
	}
	deps.Reminders = func() []api.Reminder {
		w, ok := wakeApp()
		if !ok {
			return nil // no route uses app.wakeup
		}
		var out []api.Reminder
		for _, c := range w.Calls() {
			out = append(out, api.Reminder{ID: c.ID, User: c.User, Target: c.Target, At: c.At, Daily: c.Daily, Text: c.Text, Appointment: c.Appointment})
		}
		return out
	}
	deps.AddReminder = func(r api.Reminder) (string, error) {
		w, ok := wakeApp()
		if !ok {
			return "", errors.New("no route uses app.wakeup")
		}
		return w.Add(wakeup.Call{User: r.User, Target: r.Target, At: r.At, Daily: r.Daily, Text: r.Text, Appointment: r.Appointment})
	}
	deps.ReminderResults = func() []api.ReminderResult {
		w, ok := wakeApp()
		if !ok {
			return nil
		}
		var out []api.ReminderResult
		for _, r := range w.Results() {
			out = append(out, api.ReminderResult(r))
		}
		return out
	}
	deps.DeleteReminder = func(id string) bool {
		w, ok := wakeApp()
		return ok && w.Remove(id)
	}
	doorApp := func() (*door.App, bool) {
		a, _ := dp.App("app.door")
		d, ok := a.(*door.App)
		return d, ok
	}
	deps.Doors = func() []string {
		d, ok := doorApp()
		if !ok {
			return nil // no route uses app.door
		}
		return d.Names()
	}
	deps.OpenDoor = func(ctx context.Context, name string) error {
		d, ok := doorApp()
		if !ok {
			return errors.New("no route uses app.door")
		}
		return d.Open(ctx, name, "api")
	}
	alertApp := func() (*dial.App, bool) {
		a, _ := dp.App("app.alert")
		d, ok := a.(*dial.App)
		return d, ok
	}
	deps.Alerts = func() []string {
		if a, ok := alertApp(); ok {
			return a.AlertNames()
		}
		return nil // no route uses app.alert
	}
	deps.SendAlert = func(ctx context.Context, name, by string) error {
		a, ok := alertApp()
		if !ok {
			return errors.New("no route uses app.alert")
		}
		return a.SendAlert(ctx, name, by)
	}
	// The hot desks come from the switch. A logout goes through
	// app.hotdesk, if a route uses it, so that its file changes too.
	deps.HotDesks = func() []api.HotDesk {
		var out []api.HotDesk
		for _, d := range sw.HotDesks() {
			out = append(out, api.HotDesk(d))
		}
		return out
	}
	deps.HotLogout = func(desk string) bool {
		if a, _ := dp.App("app.hotdesk"); a != nil {
			if h, ok := a.(*auth.App); ok {
				return h.Logout(desk)
			}
		}
		_, ok := sw.HotLogout(desk)
		return ok
	}
	timeApp := func() (*timecond.App, bool) {
		a, _ := dp.App("app.timecond")
		t, ok := a.(*timecond.App)
		return t, ok
	}
	deps.Schedules = func() []api.Schedule {
		t, ok := timeApp()
		if !ok {
			return nil // no route uses time conditions
		}
		var out []api.Schedule
		for _, s := range t.States() {
			out = append(out, api.Schedule{Name: s.Name, Open: s.Open, Override: s.Override.String()})
		}
		return out
	}
	deps.SetSchedule = func(name, mode string) error {
		t, ok := timeApp()
		if !ok {
			return errors.New("no route uses app.timecond")
		}
		_, err := t.Set(name, mode)
		return err
	}
	if s, ok := ch.(*sip.Channel); ok {
		deps.Registrations = func() []api.Registration {
			var out []api.Registration
			for u, b := range s.Registrations() {
				out = append(out, api.Registration{User: u, Contact: b.Contact, Source: b.Source, Network: b.Network, Expires: b.Expires})
			}
			return out
		}
	}
	return deps
}

// startCallMe starts the "call me" web form of the "callme" object.
// It returns the function that waits for the end of the server.
func startCallMe(ctx context.Context, cfg *fileConfig, sw *core.Switch, dp *core.Dialplan, log *slog.Logger) (func() error, error) {
	dial := func(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
		return sw.Originate(dp, target, dest, c, ring)
	}
	cm := *cfg.CallMe
	cm.Brand = cfg.brand
	srv, err := callme.New(cm, dial, log)
	if err != nil {
		return nil, err
	}
	addr, err := onNetwork(cfg.Networks, cfg.CallMe.Network, srv.Addr(), ":8095")
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	return func() error { return <-done }, nil
}
