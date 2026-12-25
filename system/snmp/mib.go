// Package snmp is the SNMP agent of D-PBX. A network management system
// reads the status light and the active alarms with SNMP v2c, and gets
// a trap (v2c or v3) for each raise, change and clear of an alarm.
//
// The objects are in D-PBX-MIB (docs/D-PBX-MIB.txt), under the private
// enterprise number of the configuration. The severities use the
// values of ItuPerceivedSeverity (ITU-ALARM-TC-MIB, RFC 3877), so that
// a manager shows them as the alarms of other telephone equipment.
package snmp

import (
	"cmp"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/D-Modem/pbx/system/alarm"
)

// oid is an object identifier as numbers.
type oid []uint32

// String returns the dotted form with a leading dot, as gosnmp uses it.
func (o oid) String() string {
	var b strings.Builder
	for _, n := range o {
		b.WriteByte('.')
		b.WriteString(strconv.FormatUint(uint64(n), 10))
	}
	return b.String()
}

// parseOID reads a dotted object identifier, with or without the
// leading dot.
func parseOID(s string) (oid, bool) {
	s = strings.TrimPrefix(s, ".")
	if s == "" {
		return nil, true
	}
	var out oid
	for p := range strings.SplitSeq(s, ".") {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, false
		}
		out = append(out, uint32(n))
	}
	return out, true
}

// with returns o followed by more numbers, in a new slice.
func (o oid) with(n ...uint32) oid { return append(slices.Clip(o), n...) }

// compare orders object identifiers lexicographically, as SNMP walks
// them.
func compare(a, b oid) int {
	for i := range min(len(a), len(b)) {
		if c := cmp.Compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

// ItuPerceivedSeverity values (RFC 3877).
const (
	ituCleared  = 1
	ituCritical = 3
	ituMajor    = 4
	ituMinor    = 5
	ituWarning  = 6
)

// itu returns the ItuPerceivedSeverity of a severity.
func itu(s alarm.Severity) int {
	switch s {
	case alarm.Critical:
		return ituCritical
	case alarm.Major:
		return ituMajor
	case alarm.Minor:
		return ituMinor
	case alarm.Warning:
		return ituWarning
	}
	return ituCleared
}

// The object identifiers of the system group (SNMPv2-MIB).
var (
	sysDescr    = oid{1, 3, 6, 1, 2, 1, 1, 1, 0}
	sysObjectID = oid{1, 3, 6, 1, 2, 1, 1, 2, 0}
	sysUpTime   = oid{1, 3, 6, 1, 2, 1, 1, 3, 0}
	sysContact  = oid{1, 3, 6, 1, 2, 1, 1, 4, 0}
	sysName     = oid{1, 3, 6, 1, 2, 1, 1, 5, 0}
	sysLocation = oid{1, 3, 6, 1, 2, 1, 1, 6, 0}
	snmpTrapOID = oid{1, 3, 6, 1, 6, 3, 1, 1, 4, 1, 0}
)

// tree is the D-PBX subtree: enterprises.<pen>.1.
type tree struct{ base oid }

// newTree returns the subtree of a private enterprise number.
func newTree(pen uint32) tree { return tree{oid{1, 3, 6, 1, 4, 1, pen, 1}} }

// The objects of D-PBX-MIB, under base.1 (dpbxObjects).
func (t tree) status() oid      { return t.base.with(1, 1, 0) } // dpbxStatus: the worst active alarm
func (t tree) statusText() oid  { return t.base.with(1, 2, 0) } // dpbxStatusText: "Normal", "Critical", ...
func (t tree) count(i int) oid  { return t.base.with(1, uint32(3+i), 0) }
func (t tree) column(c int) oid { return t.base.with(1, 7, 1, uint32(c)) } // dpbxAlarmEntry
func (t tree) notify(n int) oid { return t.base.with(2, 0, uint32(n)) }    // dpbxNotifications

// The columns of dpbxAlarmTable.
const (
	colIndex = iota + 1
	colSeverity
	colSource
	colObject
	colText
	colRaised
	colAcked
)

// The notifications.
const (
	notifyRaised = iota + 1
	notifyChanged
	notifyCleared
)

// countLevels are the severities of dpbxAlarmsCritical to
// dpbxAlarmsWarning, in order.
var countLevels = []alarm.Severity{alarm.Critical, alarm.Major, alarm.Minor, alarm.Warning}

// variable is one object and its value.
type variable struct {
	oid oid
	pdu gosnmp.SnmpPDU
}

// System is the system group.
type System struct {
	Descr, Contact, Name, Location string
	Started                        time.Time
}

// snapshot returns all the objects in the order of their identifiers.
func (t tree) snapshot(sys System, b *alarm.Board, now time.Time) []variable {
	str := func(o oid, s string) variable {
		return variable{o, gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.OctetString, Value: s}}
	}
	num := func(o oid, n int) variable {
		return variable{o, gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.Integer, Value: n}}
	}
	gauge := func(o oid, n int) variable {
		return variable{o, gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.Gauge32, Value: uint32(n)}}
	}
	ticks := uint32(now.Sub(sys.Started) / (10 * time.Millisecond))
	vars := []variable{
		str(sysDescr, sys.Descr),
		{sysObjectID, gosnmp.SnmpPDU{Name: sysObjectID.String(), Type: gosnmp.ObjectIdentifier, Value: t.base.String()}},
		{sysUpTime, gosnmp.SnmpPDU{Name: sysUpTime.String(), Type: gosnmp.TimeTicks, Value: ticks}},
		str(sysContact, sys.Contact), str(sysName, sys.Name), str(sysLocation, sys.Location),
	}
	counts := b.Counts()
	vars = append(vars, num(t.status(), itu(counts.Highest())), str(t.statusText(), counts.Highest().Title()))
	for i, s := range countLevels {
		vars = append(vars, gauge(t.count(i), counts[s]))
	}
	active := b.Active()
	slices.SortFunc(active, func(x, y alarm.Alarm) int { return cmp.Compare(x.ID, y.ID) })
	// The table goes column by column.
	for c := colIndex; c <= colAcked; c++ {
		for _, a := range active {
			o := t.column(c).with(uint32(a.ID))
			switch c {
			case colIndex:
				vars = append(vars, num(o, int(a.ID)))
			case colSeverity:
				vars = append(vars, num(o, itu(a.Severity)))
			case colSource:
				vars = append(vars, str(o, a.Source))
			case colObject:
				vars = append(vars, str(o, a.Object))
			case colText:
				vars = append(vars, str(o, a.Text))
			case colRaised:
				vars = append(vars, variable{o, gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.OctetString, Value: dateAndTime(a.Raised)}})
			case colAcked:
				vars = append(vars, num(o, truth(a.Acked)))
			}
		}
	}
	return vars
}

// truth returns a TruthValue: 1 for true, 2 for false.
func truth(b bool) int {
	if b {
		return 1
	}
	return 2
}

// dateAndTime returns the DateAndTime of SNMPv2-TC in UTC (11 octets).
func dateAndTime(t time.Time) []byte {
	t = t.UTC()
	b := make([]byte, 11)
	binary.BigEndian.PutUint16(b, uint16(t.Year()))
	b[2], b[3], b[4], b[5], b[6] = byte(t.Month()), byte(t.Day()), byte(t.Hour()), byte(t.Minute()), byte(t.Second())
	b[7] = byte(t.Nanosecond() / 1e8)
	b[8] = '+'
	return b
}
