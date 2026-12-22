package clients

import (
	"context"
	"database/sql"
	"time"
)

// Session is one dial-up session of a client.
type Session struct {
	Client     string // the log-in name
	Caller     string // the caller ID; "" if not known
	Protocol   string // "ppp"
	Address    string // the IP address of the caller; "" if none
	Started    time.Time
	Ended      time.Time
	Rate       string // the connect rate, for example "56000/41333"; "" if not known
	Modulation string // for example "V.92"; "" if not known
	Link       string // error correction and compression, for example "LAPM/V.42bis"; "" if not known
	BytesIn    int64  // from the caller
	BytesOut   int64  // to the caller
}

// Duration returns the time of the session.
func (s Session) Duration() time.Duration { return s.Ended.Sub(s.Started) }

// Usage is the total of the sessions of a client in a period.
type Usage struct {
	Sessions int
	Time     time.Duration
	BytesIn  int64
	BytesOut int64
}

// sessionCols are the columns of pbx_sessions, in the order of
// sessionArgs and scanSession.
var sessionCols = []string{"tenant_id", "client", "caller", "protocol", "address", "started", "ended", "rate", "modulation", "link", "bytes_in", "bytes_out"}

// AddSession records a session.
//
//   - s: the session.
func (d *Directory) AddSession(ctx context.Context, s Session) error {
	_, err := d.st.Insert(ctx, "pbx_sessions", sessionCols,
		d.tenant, s.Client, null(s.Caller), s.Protocol, null(s.Address), s.Started.UTC(), s.Ended.UTC(),
		null(s.Rate), null(s.Modulation), null(s.Link), s.BytesIn, s.BytesOut)
	return err
}

// null returns nil for "", so that the column is NULL.
func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Sessions returns the last sessions of a client, the newest first.
//
//   - name: the log-in name.
//   - limit: the most sessions.
func (d *Directory) Sessions(ctx context.Context, name string, limit int) ([]Session, error) {
	rows, err := d.st.Query(ctx, `SELECT client, caller, protocol, address, started, ended, rate, modulation, link, bytes_in, bytes_out
		FROM pbx_sessions WHERE tenant_id = ? AND client = ? ORDER BY started DESC`, d.tenant, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() && len(out) < limit {
		var s Session
		var caller, addr, rate, mod, link sql.NullString
		err := rows.Scan(&s.Client, &caller, &s.Protocol, &addr, &s.Started, &s.Ended, &rate, &mod, &link, &s.BytesIn, &s.BytesOut)
		if err != nil {
			return nil, err
		}
		s.Caller, s.Address, s.Rate, s.Modulation, s.Link = caller.String, addr.String, rate.String, mod.String, link.String
		s.Started, s.Ended = s.Started.UTC(), s.Ended.UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

// Usage returns the total of the sessions of a client that started at
// or after a time.
//
//   - name: the log-in name.
//   - since: the start of the period.
func (d *Directory) Usage(ctx context.Context, name string, since time.Time) (Usage, error) {
	rows, err := d.st.Query(ctx, `SELECT started, ended, bytes_in, bytes_out FROM pbx_sessions
		WHERE tenant_id = ? AND client = ? AND started >= ?`, d.tenant, name, since.UTC())
	if err != nil {
		return Usage{}, err
	}
	defer rows.Close()
	var u Usage
	for rows.Next() {
		var start, end time.Time
		var in, out int64
		if err := rows.Scan(&start, &end, &in, &out); err != nil {
			return Usage{}, err
		}
		u.Sessions++
		u.Time += end.Sub(start)
		u.BytesIn += in
		u.BytesOut += out
	}
	return u, rows.Err()
}
