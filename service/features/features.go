// Package features keeps the call settings that users set from their
// phones with feature codes, for example do not disturb, call
// forwarding, speed dial and the block list (module.Features). Memory
// keeps them in memory, for a D-PBX with no database. Store keeps them
// in the table pbx_features.
package features

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// Memory keeps the settings in memory. They go away when D-PBX stops.
// It is safe for concurrent use. Its zero value is ready to use.
type Memory struct {
	mu    sync.Mutex
	users map[string]module.UserFeatures
}

// UserFeatures returns the settings of a user.
func (m *Memory) UserFeatures(_ context.Context, user string) (module.UserFeatures, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.users[user]
	f.Blocked = slices.Clone(f.Blocked) // the caller can change its copy
	return f, nil
}

// SetUserFeatures replaces the settings of a user.
func (m *Memory) SetUserFeatures(_ context.Context, user string, f module.UserFeatures) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.users == nil {
		m.users = make(map[string]module.UserFeatures)
	}
	if f.IsZero() {
		delete(m.users, user)
	} else {
		f.Blocked = slices.Clone(f.Blocked)
		m.users[user] = f
	}
	return nil
}

// ExtraVersion is the migration that adds the column extra, for the
// settings after do not disturb and call forwarding.
const ExtraVersion = 13

// Store keeps the settings in the table pbx_features of one tenant.
type Store struct {
	st     *store.Store
	tenant int64
	extra  bool // the table has the column extra
}

// NewStore returns the settings of a tenant in a database. The
// database must have migration 7. Before migration 13 (ExtraVersion),
// the store keeps only do not disturb and call forwarding.
//
//   - st: the database.
//   - tenant: the tenant id.
//   - version: the migration of the database.
func NewStore(st *store.Store, tenant int64, version int) *Store {
	return &Store{st: st, tenant: tenant, extra: version >= ExtraVersion}
}

// extraFields are the settings in the column extra, as JSON.
type extraFields struct {
	RejectAnonymous bool       `json:"reject_anonymous,omitempty"`
	CallWaitingOff  bool       `json:"call_waiting_off,omitempty"`
	FollowMeOff     bool       `json:"followme_off,omitempty"`
	HideCallerID    bool       `json:"hide_callerid,omitempty"`
	SpeedDial       [10]string `json:"speed_dial"`
	Blocked         []string   `json:"blocked,omitempty"`
	FilterOff       bool       `json:"filter_off,omitempty"`
}

// UserFeatures returns the settings of a user, or the zero value if
// the user has no row.
func (s *Store) UserFeatures(ctx context.Context, user string) (module.UserFeatures, error) {
	var (
		f                          module.UserFeatures
		all, busy, noAnswer, extra sql.NullString
	)
	q, dest := "SELECT dnd, forward_all, forward_busy, forward_noanswer", []any{&f.DND, &all, &busy, &noAnswer}
	if s.extra {
		q, dest = q+", extra", append(dest, &extra)
	}
	err := s.st.QueryRow(ctx, q+" FROM pbx_features WHERE tenant_id = ? AND number = ?", s.tenant, user).Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return module.UserFeatures{}, nil
	}
	if err != nil {
		return f, err
	}
	f.ForwardAll, f.ForwardBusy, f.ForwardNoAnswer = all.String, busy.String, noAnswer.String
	if extra.Valid && extra.String != "" {
		var x extraFields
		if err := json.Unmarshal([]byte(extra.String), &x); err != nil {
			return f, err
		}
		f.RejectAnonymous, f.CallWaitingOff, f.FollowMeOff, f.HideCallerID = x.RejectAnonymous, x.CallWaitingOff, x.FollowMeOff, x.HideCallerID
		f.SpeedDial, f.Blocked, f.FilterOff = x.SpeedDial, x.Blocked, x.FilterOff
	}
	return f, nil
}

// SetUserFeatures replaces the settings of a user. It changes the row
// of the user, or adds a row if there is none.
func (s *Store) SetUserFeatures(ctx context.Context, user string, f module.UserFeatures) error {
	cols := []string{"dnd", "forward_all", "forward_busy", "forward_noanswer", "updated"}
	args := []any{f.DND, nullable(f.ForwardAll), nullable(f.ForwardBusy), nullable(f.ForwardNoAnswer), time.Now().UTC()}
	if s.extra {
		x, err := json.Marshal(extraFields{
			RejectAnonymous: f.RejectAnonymous, CallWaitingOff: f.CallWaitingOff, FollowMeOff: f.FollowMeOff,
			HideCallerID: f.HideCallerID, SpeedDial: f.SpeedDial, Blocked: f.Blocked, FilterOff: f.FilterOff,
		})
		if err != nil {
			return err
		}
		cols, args = append(cols, "extra"), append(args, string(x))
	}
	set := ""
	for i, c := range cols {
		if i > 0 {
			set += ", "
		}
		set += c + " = ?"
	}
	res, err := s.st.Exec(ctx, "UPDATE pbx_features SET "+set+" WHERE tenant_id = ? AND number = ?",
		append(slices.Clone(args), s.tenant, user)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	_, err = s.st.Insert(ctx, "pbx_features", append([]string{"tenant_id", "number"}, cols...),
		append([]any{s.tenant, user}, args...)...)
	return err
}

// nullable returns NULL for an empty string.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

var (
	_ module.Features = (*Memory)(nil)
	_ module.Features = (*Store)(nil)
)
