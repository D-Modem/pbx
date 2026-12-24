package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// BillingVersion is the migration that billing needs: it adds the
// account codes of the call records.
const BillingVersion = 11

// BillCall is an answered call that did not come from a trunk: a call
// that billing can rate.
type BillCall struct {
	ID       int64
	Started  time.Time
	Answered time.Time
	Ended    time.Time // zero if not known
	Src, Dst string
	Peer     string // the target that answered, for example "sip:+15551234567@pstn"
	Account  string // the account code; empty for none
}

// BillCalls gives each answered call of a tenant that did not come from
// a trunk to fn, the oldest first. It reads the rows one at a time, so
// that a month of calls does not stay in memory. The database must be
// at BillingVersion.
//
//   - from, to: the calls that started at or after from, and before to.
//   - fn: gets each call; an error stops the read and BillCalls returns
//     it.
func (s *Store) BillCalls(ctx context.Context, tenant int64, from, to time.Time, fn func(BillCall) error) error {
	d := s.Dialect
	c := func(name string) string { return d.Quote(name) }
	q := "SELECT " + strings.Join([]string{c("id"), c("started"), c("answered"), c("ended"), c("src"), c("dst"), c("peer"), c("account")}, ", ") +
		" FROM " + c("pbx_cdr") + " WHERE " + c("tenant_id") + " = ? AND " + c("started") + " >= ? AND " + c("started") + " < ? AND " +
		c("disposition") + " = ? AND " + c("trunk_id") + " IS NULL ORDER BY " + c("id")
	rows, err := s.Query(ctx, q, tenant, from.UTC(), to.UTC(), "answered")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			b               BillCall
			answered, ended sql.NullTime
			peer, account   sql.NullString
		)
		if err := rows.Scan(&b.ID, &b.Started, &answered, &ended, &b.Src, &b.Dst, &peer, &account); err != nil {
			return err
		}
		b.Answered, b.Ended, b.Peer, b.Account = answered.Time, ended.Time, peer.String, account.String
		if err := fn(b); err != nil {
			return err
		}
	}
	return rows.Err()
}
