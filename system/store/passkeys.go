package store

import (
	"context"
	"database/sql"
	"time"
)

// Passkey is one passkey (WebAuthn credential) of a web GUI user. The
// store keeps the credential as JSON: package web encodes it.
type Passkey struct {
	ID           int64
	Owner        string // "admin:<user>" or "ext:<number>"
	CredentialID string // the credential ID, base64url
	Name         string // the name that the user gave, for example "Laptop"
	Data         string // the credential, as JSON
	Created      time.Time
	LastUsed     time.Time // zero if never used
}

// passkeySelect reads the columns of scanPasskey.
const passkeySelect = "SELECT id, owner, credential_id, name, data, created, last_used FROM pbx_passkeys"

// scanPasskey reads one row of passkeySelect.
func scanPasskey(row interface{ Scan(...any) error }) (Passkey, error) {
	var p Passkey
	var used sql.NullTime
	err := row.Scan(&p.ID, &p.Owner, &p.CredentialID, &p.Name, &p.Data, &p.Created, &used)
	p.LastUsed = used.Time
	return p, err
}

// ListPasskeys returns the passkeys of an owner, the oldest first.
//
//   - tenant: the tenant id.
//   - owner: "admin:<user>" or "ext:<number>".
func (s *Store) ListPasskeys(ctx context.Context, tenant int64, owner string) ([]Passkey, error) {
	rows, err := s.Query(ctx, passkeySelect+" WHERE tenant_id = ? AND owner = ? ORDER BY created, id", tenant, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PasskeyByCredential returns the passkey with a credential ID, or
// ErrNotFound.
//
//   - tenant: the tenant id.
//   - credentialID: the credential ID, base64url.
func (s *Store) PasskeyByCredential(ctx context.Context, tenant int64, credentialID string) (Passkey, error) {
	return notFound(scanPasskey(s.QueryRow(ctx, passkeySelect+" WHERE tenant_id = ? AND credential_id = ?", tenant, credentialID)))
}

// AddPasskey adds a passkey and returns its id.
//
//   - tenant: the tenant id.
//   - p: the passkey; its ID, Created and LastUsed are not used.
func (s *Store) AddPasskey(ctx context.Context, tenant int64, p Passkey) (int64, error) {
	return s.Insert(ctx, "pbx_passkeys", []string{"tenant_id", "owner", "credential_id", "name", "data", "created"},
		tenant, p.Owner, p.CredentialID, p.Name, p.Data, time.Now().UTC())
}

// UsePasskey writes the credential after a log-in (its new signature
// counter) and the time of the log-in.
//
//   - tenant: the tenant id.
//   - id: the passkey id.
//   - data: the credential, as JSON.
func (s *Store) UsePasskey(ctx context.Context, tenant, id int64, data string) error {
	return s.update(ctx, "pbx_passkeys", tenant, id, []string{"data", "last_used"}, []any{data, time.Now().UTC()})
}

// DeletePasskey removes a passkey of an owner. It returns ErrNotFound
// if the owner has no passkey with the id.
//
//   - tenant: the tenant id.
//   - owner: the owner of the passkey.
//   - id: the passkey id.
func (s *Store) DeletePasskey(ctx context.Context, tenant int64, owner string, id int64) error {
	res, err := s.Exec(ctx, "DELETE FROM pbx_passkeys WHERE id = ? AND tenant_id = ? AND owner = ?", id, tenant, owner)
	return oneRow(res, err)
}
