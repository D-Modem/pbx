package clients

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// OnlineStale is the time with no update after which a session in
// progress is not online: its process stopped with no clean end, or
// cannot reach the database. It is a number of updates of "dpbx -ppp".
const OnlineStale = 30 * time.Second

// ErrNotOnline tells that a session is not in the list of the sessions
// in progress.
var ErrNotOnline = errors.New("clients: the session is not online")

// Online is a session in progress.
type Online struct {
	ID int64
	Session
	Host string    // the computer of the process
	PID  int       // the process ID
	Seen time.Time // the last update of the process
	Kick bool      // a sysop asked to end the session
}

// onlineCols are the columns that GoOnline sets.
var onlineCols = []string{"tenant_id", "client", "caller", "protocol", "address", "rate", "modulation", "host", "pid", "started", "seen", "bytes_in", "bytes_out", "kick"}

// GoOnline adds a session in progress, and returns its ID.
//
//   - s: the session, with no end.
//   - host, pid: the computer and the process that serve the session.
func (d *Directory) GoOnline(ctx context.Context, s Session, host string, pid int) (int64, error) {
	now := time.Now().UTC()
	return d.st.Insert(ctx, "pbx_online", onlineCols,
		d.tenant, s.Client, null(s.Caller), s.Protocol, null(s.Address), null(s.Rate), null(s.Modulation),
		host, pid, s.Started.UTC(), now, s.BytesIn, s.BytesOut, false)
}

// Beat updates a session in progress, and tells if a sysop asked to end
// it. It returns ErrNotOnline if the row is gone.
//
//   - id: the ID from GoOnline.
//   - in, out: the bytes from and to the caller, until now.
func (d *Directory) Beat(ctx context.Context, id, in, out int64) (kick bool, err error) {
	res, err := d.st.Exec(ctx, `UPDATE pbx_online SET seen = ?, bytes_in = ?, bytes_out = ? WHERE tenant_id = ? AND id = ?`,
		time.Now().UTC(), in, out, d.tenant, id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return false, ErrNotOnline
	}
	err = d.st.QueryRow(ctx, `SELECT kick FROM pbx_online WHERE tenant_id = ? AND id = ?`, d.tenant, id).Scan(&kick)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotOnline
	}
	return kick, err
}

// GoOffline removes a session in progress.
//
//   - id: the ID from GoOnline.
func (d *Directory) GoOffline(ctx context.Context, id int64) error {
	_, err := d.st.Exec(ctx, `DELETE FROM pbx_online WHERE tenant_id = ? AND id = ?`, d.tenant, id)
	return err
}

// Kick asks the process of a session in progress to end it. The
// process sees the request at its next update.
//
//   - id: the ID of the session.
func (d *Directory) Kick(ctx context.Context, id int64) error {
	res, err := d.st.Exec(ctx, `UPDATE pbx_online SET kick = ? WHERE tenant_id = ? AND id = ?`, true, d.tenant, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotOnline
	}
	return nil
}

// ListOnline returns the sessions in progress, the oldest first. A row
// with no update for the stale time is not in the list; a row with no
// update for one day is removed.
//
//   - stale: the time with no update after which a row is not online
//     (normally OnlineStale).
func (d *Directory) ListOnline(ctx context.Context, stale time.Duration) ([]Online, error) {
	now := time.Now()
	_, err := d.st.Exec(ctx, `DELETE FROM pbx_online WHERE tenant_id = ? AND seen < ?`, d.tenant, now.Add(-24*time.Hour).UTC())
	if err != nil {
		return nil, err
	}
	rows, err := d.st.Query(ctx, `SELECT id, client, caller, protocol, address, rate, modulation, host, pid, started, seen, bytes_in, bytes_out, kick
		FROM pbx_online WHERE tenant_id = ? AND seen >= ? ORDER BY started`, d.tenant, now.Add(-stale).UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Online
	for rows.Next() {
		var o Online
		var caller, addr, rate, mod sql.NullString
		err := rows.Scan(&o.ID, &o.Client, &caller, &o.Protocol, &addr, &rate, &mod, &o.Host, &o.PID, &o.Started, &o.Seen, &o.BytesIn, &o.BytesOut, &o.Kick)
		if err != nil {
			return nil, err
		}
		o.Caller, o.Address, o.Rate, o.Modulation = caller.String, addr.String, rate.String, mod.String
		o.Started, o.Seen = o.Started.UTC(), o.Seen.UTC()
		out = append(out, o)
	}
	return out, rows.Err()
}
