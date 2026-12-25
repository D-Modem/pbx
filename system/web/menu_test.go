package web

import "testing"

// TestMenuGroups checks the groups of the main menu: the links that show
// for the features, the current item, the badges and the empty groups.
func TestMenuGroups(t *testing.T) {
	p := page{Alarms: 2, AlarmLevel: "major", Updates: 3, TrunkTests: true, Queues: true}
	groups := menuGroups(&p, "/trunks/tests", []menuItem{{Href: "/addons/bbs", Title: "BBS"}})
	byTitle := map[string]menuGroup{}
	for _, g := range groups {
		byTitle[g.Title] = g
	}
	// No clients and no billing: the Clients group does not show.
	if _, ok := byTitle["Clients"]; ok {
		t.Error("the Clients group shows with no client pages")
	}
	// The longest link that matches the path is the current item.
	conn := byTitle["Connectivity"]
	if !conn.Current || conn.Items[0].Current || !conn.Items[1].Current {
		t.Errorf("current item of /trunks/tests: %+v", conn)
	}
	if byTitle["Dashboard"].Current {
		t.Error("Status is current on /trunks/tests")
	}
	// The badges of the items add up in their group.
	if d := byTitle["Dashboard"]; d.Badge != 2 || d.Level != "major" {
		t.Errorf("Dashboard badge: %d %q", d.Badge, d.Level)
	}
	if a := byTitle["Admin"]; a.Badge != 3 || len(a.Items) != 2 || a.Items[0].Title != "BBS" {
		t.Errorf("Admin group: %+v", a)
	}
	// "/" matches only the status page.
	groups = menuGroups(&p, "/", nil)
	if !groups[0].Items[0].Current {
		t.Error("Status is not current on /")
	}
	groups = menuGroups(&p, "/queues/report", nil)
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Current != (it.Href == "/queues/report") {
				t.Errorf("on /queues/report, %s current = %v", it.Href, it.Current)
			}
		}
	}
}
