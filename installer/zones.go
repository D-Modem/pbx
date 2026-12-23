package installer

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// zoneRegions are the first parts of the time zone names that the list
// shows. The other folders of zoneinfo (posix, right, Etc, SystemV) are
// copies or old names.
var zoneRegions = []string{"Africa", "America", "Antarctica", "Arctic", "Asia",
	"Atlantic", "Australia", "Europe", "Indian", "Pacific"}

// ListZones returns "UTC" and the time zones in a zoneinfo folder, in
// alphabetical order.
//
//   - dir: the folder, "/usr/share/zoneinfo".
func ListZones(dir string) []string {
	out := []string{"UTC"}
	for _, r := range zoneRegions {
		filepath.WalkDir(filepath.Join(dir, r), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				rel, _ := filepath.Rel(dir, p)
				out = append(out, filepath.ToSlash(rel))
			}
			return nil
		})
	}
	slices.Sort(out[1:])
	return out
}

// ZoneTime returns the time now in a zone, for example
// "14:05 CET (+01:00)", or an empty string for an unknown zone.
//
//   - dir: the zoneinfo folder.
//   - zone: the zone name.
//   - now: the time.
func ZoneTime(dir, zone string, now time.Time) string {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(zone)))
	if err != nil && zone != "UTC" {
		return ""
	}
	loc := time.UTC
	if err == nil {
		if loc, err = time.LoadLocationFromTZData(zone, b); err != nil {
			return ""
		}
	}
	t := now.In(loc)
	return t.Format("15:04 MST (-07:00)")
}

// filterList returns the items that have all the words of a filter, with
// no difference between upper and lower case.
//
//   - items: the list.
//   - filter: the words.
func filterList(items []string, filter string) []string {
	words := strings.Fields(strings.ToLower(filter))
	if len(words) == 0 {
		return items
	}
	var out []string
	for _, it := range items {
		low := strings.ToLower(it)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(low, w) }) {
			out = append(out, it)
		}
	}
	return out
}
