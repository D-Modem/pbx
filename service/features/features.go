// Package features keeps the call settings that users set from their
// phones with feature codes: do not disturb and call forwarding
// (module.Features). Memory keeps them in memory, for a D-PBX with no
// database. Store keeps them in the table pbx_features.
package features

import (
	"context"
	"database/sql"
	"errors"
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
	return m.users[user], nil
}

// SetUserFeatures replaces the settings of a user.
func (m *Memory) SetUserFeatures(_ context.Context, user string, f module.UserFeatures) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.users == nil {
		m.users = make(map[string]module.UserFeatures)
	}
	if f == (module.UserFeatures{}) {
		delete(m.users, user)
	} else {
		m.users[user] = f
	}
	return nil
}

// Store keeps the settings in the table pbx_features of one tenant.
type Store struct {
	st     *store.Store
	tenant int64
}

// NewStore returns the settings of a tenant in a database. The
// database must have migration 7.
//
//   - st: the database.
//   - tenant: the tenant id.
func NewStore(st *store.Store, tenant int64) *Store { return &Store{st: st, tenant: tenant} }

// UserFeatures returns the settings of a user, or the zero value if
// the user has no row.
func (s *Store) UserFeatures(ctx context.Context, user string) (module.UserFeatures, error) {
	var (
		f                   module.UserFeatures
		all, busy, noAnswer sql.NullString
	)
	err := s.st.QueryRow(ctx, "SELECT dnd, forward_all, forward_busy, forward_noanswer FROM pbx_features WHERE tenant_id = ? AND number = ?",
		s.tenant, user).Scan(&f.DND, &all, &busy, &noAnswer)
	if errors.Is(err, sql.ErrNoRows) {
		return module.UserFeatures{}, nil
	}
	f.ForwardAll, f.ForwardBusy, f.ForwardNoAnswer = all.String, busy.String, noAnswer.String
	return f, err
}

// SetUserFeatures replaces the settings of a user. It changes the row
// of the user, or adds a row if there is none.
func (s *Store) SetUserFeatures(ctx context.Context, user string, f module.UserFeatures) error {
	now := time.Now().UTC()
	args := []any{f.DND, nullable(f.ForwardAll), nullable(f.ForwardBusy), nullable(f.ForwardNoAnswer), now}
	res, err := s.st.Exec(ctx, "UPDATE pbx_features SET dnd = ?, forward_all = ?, forward_busy = ?, forward_noanswer = ?, updated = ? WHERE tenant_id = ? AND number = ?",
		append(args, s.tenant, user)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	_, err = s.st.Insert(ctx, "pbx_features", []string{"tenant_id", "number", "dnd", "forward_all", "forward_busy", "forward_noanswer", "updated"},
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
