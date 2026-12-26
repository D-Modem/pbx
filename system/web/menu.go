package web

import "strings"

// menuItem is one link of a submenu of the main menu.
type menuItem struct {
	Href, Title string
	// Badge is the number on the link; 0 for no badge. Level is the
	// severity class of the badge ("" for the accent color).
	Badge   int
	Level   string
	Current bool // the link opens the page that shows now
}

// menuGroup is one menu of the main menu bar, with its submenu.
type menuGroup struct {
	Title   string
	Items   []menuItem
	Badge   int // the sum of the badges of the items
	Level   string
	Current bool // an item of the group is the current page
}

// menuGroups returns the main menu of the administrator GUI for a page.
// The groups follow the menu bar of FreePBX. A link shows only when the
// server has its page. A group with no link does not show.
//
//   - p: the page data, with the feature flags and the counts already set.
//   - path: the path of the request, to find the current item.
//   - addons: the installed add-ons, for the Admin menu.
func menuGroups(p *page, path string, addons []menuItem) []menuGroup {
	// item returns a one-link slice when on is true, else nil.
	item := func(on bool, href, title string) []menuItem {
		if !on {
			return nil
		}
		return []menuItem{{Href: href, Title: title}}
	}
	alarms := p.Alarms >= 0
	alarm := item(alarms, "/alarms", "Alarms")
	if alarms && p.AlarmLevel != "cleared" {
		alarm[0].Badge, alarm[0].Level = p.Alarms, p.AlarmLevel
	}
	update := item(p.Updates >= 0, "/updates", "Updates")
	if len(update) > 0 {
		update[0].Badge = p.Updates
	}
	groups := []menuGroup{
		{Title: "Dashboard", Items: join(item(true, "/", "Status"), alarm, item(alarms, "/alarms/log", "Status log"))},
		{Title: "Operator", Items: join(
			item(true, "/calls", "Calls"), item(true, "/switchboard", "Switchboard"), item(true, "/wallboard", "Wallboard"),
			item(p.Queues, "/queues", "Queues"), item(p.Conferences, "/conferences", "Conferences"),
			item(p.Hotel, "/hotel", "Hotel"), item(p.Voicemail, "/voicemail", "Voicemail"), item(p.Fax, "/fax", "Fax"))},
		{Title: "Applications", Items: join(
			item(true, "/extensions", "Extensions"), item(p.Devices, "/devices", "Devices"), item(true, "/labels", "Key labels"), item(p.Desks, "/desk-pairs", "Desk pairs"),
			item(true, "/flows", "Voice menus"))},
		{Title: "Connectivity", Items: join(
			item(true, "/trunks", "Trunks"), item(p.TrunkTests, "/trunks/tests", "Trunk tests"), item(true, "/routes", "Routes"), item(p.Changes, "/changed-numbers", "Changed numbers"))},
		{Title: "Clients", Items: join(
			item(p.Clients, "/clients", "Clients"), item(p.Clients, "/online", "Online"), item(p.Billing, "/billing", "Billing"), item(p.Payments, "/payments", "Payments"))},
		{Title: "Reports", Items: join(
			item(p.History, "/history", "History"), item(p.History, "/history/modems", "Modem lines"),
			item(p.Queues, "/queues/report", "Queue reports"), item(p.Analytics, "/analytics", "Call analytics"),
			item(p.Trace, "/sip-trace", "SIP trace"), item(p.Captures, "/captures", "Captures"))},
		{Title: "Admin", Items: join(addons, update, item(p.Passkeys, "/passkeys", "Passkeys"))},
	}
	markCurrent(groups, path)
	// Remove the empty groups, and add the badges of each group.
	shown := groups[:0]
	for _, g := range groups {
		if len(g.Items) == 0 {
			continue
		}
		for _, it := range g.Items {
			g.Badge += it.Badge
			if it.Level != "" {
				g.Level = it.Level
			}
		}
		shown = append(shown, g)
	}
	return shown
}

// join puts slices of menu items into one slice.
func join(parts ...[]menuItem) []menuItem {
	var all []menuItem
	for _, p := range parts {
		all = append(all, p...)
	}
	return all
}

// markCurrent marks the item whose link is the longest match of path, and
// its group. "/" matches only itself; another link also matches the paths
// under it. Thus /trunks/tests marks "Trunk tests" and /trunks/7 marks
// "Trunks".
func markCurrent(groups []menuGroup, path string) {
	best, bg, bi := -1, 0, 0
	for g := range groups {
		for i, it := range groups[g].Items {
			match := path == it.Href || (it.Href != "/" && strings.HasPrefix(path, it.Href+"/"))
			if match && len(it.Href) > best {
				best, bg, bi = len(it.Href), g, i
			}
		}
	}
	if best >= 0 {
		groups[bg].Current = true
		groups[bg].Items[bi].Current = true
	}
}
