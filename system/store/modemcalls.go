package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// ModemCall is one call of app.modem, for the modem line report.
type ModemCall struct {
	Started, Ended time.Time
	Src, Dst       string
	Modulation     string // empty if the modems did not connect
	RxRate, TxRate int    // bit/s
	Protocol       string // LAPM or NONE
	Compression    string // V42bis or NONE
	Handshake      time.Duration
	Reason         string // how the call ended
	BytesIn        int64
	BytesOut       int64
}

// ModemCalls returns the modem calls of a tenant that started at or
// after from and before to, the newest first.
func (s *Store) ModemCalls(ctx context.Context, tenant int64, from, to time.Time) ([]ModemCall, error) {
	d := s.Dialect
	cols := []string{"started", "ended", "src", "dst", "modem_modulation", "modem_rx_rate", "modem_tx_rate",
		"modem_protocol", "modem_compression", "modem_handshake_ms", "modem_reason", "bytes_in", "bytes_out"}
	for i, c := range cols {
		cols[i] = d.Quote(c)
	}
	q := "SELECT " + strings.Join(cols, ", ") + " FROM " + d.Quote("pbx_cdr") +
		" WHERE " + d.Quote("tenant_id") + " = ? AND " + d.Quote("modem_reason") + " IS NOT NULL AND " +
		d.Quote("started") + " >= ? AND " + d.Quote("started") + " < ? ORDER BY " + d.Quote("started") + " DESC"
	rows, err := s.Query(ctx, q, tenant, from.UTC(), to.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModemCall
	for rows.Next() {
		var (
			c                             ModemCall
			rx, tx, hs, in, outB          sql.NullInt64
			mod, proto, comp, reason, dst sql.NullString
		)
		if err := rows.Scan(&c.Started, &c.Ended, &c.Src, &dst, &mod, &rx, &tx, &proto, &comp, &hs, &reason, &in, &outB); err != nil {
			return nil, err
		}
		c.Dst, c.Modulation, c.Protocol, c.Compression, c.Reason = dst.String, mod.String, proto.String, comp.String, reason.String
		c.RxRate, c.TxRate = int(rx.Int64), int(tx.Int64)
		c.Handshake = time.Duration(hs.Int64) * time.Millisecond
		c.BytesIn, c.BytesOut = in.Int64, outB.Int64
		out = append(out, c)
	}
	return out, rows.Err()
}
