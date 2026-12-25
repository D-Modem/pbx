package cdr

import (
	"cmp"
	"slices"
	"time"

	"github.com/D-Modem/pbx/system/store"
)

// ModemStats are the statistics of a group of modem calls in a period:
// all calls, the calls of one caller, or the calls of one modulation.
type ModemStats struct {
	Key       string `json:"key"`       // the caller or the modulation; empty for all calls
	Calls     int    `json:"calls"`     // all modem calls
	Connected int    `json:"connected"` // the calls where the modems connected
	// ConnectPct is Connected in percent of Calls.
	ConnectPct float64 `json:"connect_pct"`
	// Drops are the connected calls that lost the carrier ("NO
	// CARRIER"); a hangup of the caller or the data side is not a drop.
	Drops   int     `json:"drops"`
	DropPct float64 `json:"drop_pct"` // Drops in percent of Connected
	AvgRate int     `json:"avg_rate"` // the average receive rate of the connected calls, in bit/s
	MinRate int     `json:"min_rate"`
	MaxRate int     `json:"max_rate"`
	// RecentRate is the average receive rate of the last 5 connected
	// calls. A RecentRate under AvgRate shows that the line gets worse.
	RecentRate   int           `json:"recent_rate"`
	Modulation   string        `json:"modulation"` // the modulation of most connected calls
	LAPMPct      float64       `json:"lapm_pct"`   // the connected calls with error correction, in percent
	AvgHandshake time.Duration `json:"avg_handshake_ns"`
	AvgTime      time.Duration `json:"avg_time_ns"` // the average time of the connected calls
	Bytes        int64         `json:"bytes"`       // the bytes in both directions
}

// Trend returns "down" when the recent rate is 10% or more under the
// average, "up" when it is 10% or more over it, else "".
func (s ModemStats) Trend() string {
	switch {
	case s.AvgRate == 0 || s.RecentRate == 0:
		return ""
	case s.RecentRate*10 <= s.AvgRate*9:
		return "down"
	case s.RecentRate*10 >= s.AvgRate*11:
		return "up"
	}
	return ""
}

// recentCalls is the number of calls of ModemStats.RecentRate.
const recentCalls = 5

// ModemReport makes the statistics of modem calls: for all calls, for
// each caller sorted by calls, and for each modulation sorted by name.
//
//   - calls: the modem calls of the period, the newest first.
func ModemReport(calls []store.ModemCall) (all ModemStats, callers, modulations []ModemStats) {
	all = modemStats("", calls)
	by := func(key func(store.ModemCall) string) []ModemStats {
		groups := map[string][]store.ModemCall{}
		for _, c := range calls {
			if k := key(c); k != "" {
				groups[k] = append(groups[k], c)
			}
		}
		var out []ModemStats
		for k, g := range groups {
			out = append(out, modemStats(k, g))
		}
		return out
	}
	callers = by(func(c store.ModemCall) string { return cmp.Or(c.Src, "unknown") })
	slices.SortFunc(callers, func(a, b ModemStats) int { return cmp.Or(b.Calls-a.Calls, cmp.Compare(a.Key, b.Key)) })
	modulations = by(func(c store.ModemCall) string { return c.Modulation })
	slices.SortFunc(modulations, func(a, b ModemStats) int { return cmp.Compare(a.Key, b.Key) })
	return all, callers, modulations
}

// modemStats makes the statistics of one group of calls.
//
//   - key: the name of the group.
//   - calls: the calls, the newest first.
func modemStats(key string, calls []store.ModemCall) ModemStats {
	s := ModemStats{Key: key, Calls: len(calls)}
	var rate, recent, recentN, lapm int
	var handshake, length time.Duration
	mods := map[string]int{}
	for _, c := range calls {
		s.Bytes += c.BytesIn + c.BytesOut
		if c.Modulation == "" {
			continue
		}
		s.Connected++
		if c.Reason == "NO CARRIER" {
			s.Drops++
		}
		rate += c.RxRate
		if s.MinRate == 0 || c.RxRate < s.MinRate {
			s.MinRate = c.RxRate
		}
		s.MaxRate = max(s.MaxRate, c.RxRate)
		if recentN < recentCalls {
			recent += c.RxRate
			recentN++
		}
		if c.Protocol == "LAPM" {
			lapm++
		}
		handshake += c.Handshake
		length += c.Ended.Sub(c.Started)
		mods[c.Modulation]++
	}
	if s.Calls > 0 {
		s.ConnectPct = 100 * float64(s.Connected) / float64(s.Calls)
	}
	if n := s.Connected; n > 0 {
		s.DropPct = 100 * float64(s.Drops) / float64(n)
		s.AvgRate, s.RecentRate = rate/n, recent/recentN
		s.LAPMPct = 100 * float64(lapm) / float64(n)
		s.AvgHandshake, s.AvgTime = handshake/time.Duration(n), length/time.Duration(n)
	}
	best := 0
	for m, n := range mods {
		if n > best || (n == best && m < s.Modulation) {
			s.Modulation, best = m, n
		}
	}
	return s
}
