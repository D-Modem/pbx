package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Device is a row of pbx_devices: a phone, an ATA or a gateway that
// fetches its configuration from D-PBX (package provision).
type Device struct {
	ID          int64
	Tenant      int64  // the tenant id; read only
	MAC         string // 12 lower-case hex digits, with no separators
	Profile     string // the profile name, for example "grandstream-dp75x"
	Model       string // the model, for example "DP752"; empty if the profile has one model
	Name        string
	AdminUser   string // the user of the device web page or SSH
	AdminSecret string
	Token       string            // the secret in the provisioning URL (column "prov_token")
	Settings    map[string]string // the profile settings, for example "tz"
	TFTPSecrets bool              // the sysop permits SIP passwords over TFTP
	IP          string            // the address of the last fetch, or the address that the sysop set
	LastFetch   time.Time         // zero if the device never fetched a file
	UserAgent   string            // the HTTP user agent of the last fetch
	Enabled     bool
}

// DeviceLine is a row of pbx_device_lines with its extension: one port,
// handset or account of a device.
type DeviceLine struct {
	Port      int // 1 to the line count of the profile
	Extension Extension
	Settings  map[string]string // the line settings, for example "ipei"
}

// PendingDevice is a row of pbx_device_pending: an unknown device that
// asked for a file.
type PendingDevice struct {
	ID        int64
	MAC       string
	Profile   string // the profile whose file name matched; empty if unknown
	IP        string
	UserAgent string
	File      string // the file that it asked for
	FirstSeen time.Time
	LastSeen  time.Time
}

// The columns that AddDevice and UpdateDevice write, in the order of
// deviceArgs. The sysop can set ip (for a device that is found by its
// address); TouchDevice writes it and the other fetch columns.
var deviceCols = []string{"mac", "profile", "model", "name", "admin_user", "admin_secret", "prov_token", "settings", "tftp_secrets", "ip", "enabled"}

// deviceArgs returns the values of deviceCols.
func deviceArgs(d Device) ([]any, error) {
	settings, err := encodeSettings(d.Settings)
	if err != nil {
		return nil, err
	}
	return []any{d.MAC, d.Profile, nullString(d.Model), d.Name, nullString(d.AdminUser), nullString(d.AdminSecret),
		d.Token, settings, d.TFTPSecrets, nullString(d.IP), d.Enabled}, nil
}

// deviceSelect is the SELECT of one device row, for scanDevice.
const deviceSelect = `SELECT id, tenant_id, mac, profile, model, name, admin_user, admin_secret, prov_token, settings,
	tftp_secrets, ip, last_fetch, user_agent, enabled FROM pbx_devices`

// scanDevice reads one row of deviceSelect.
func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var model, adminUser, adminSecret, settings, ip, ua sql.NullString
	var last sql.NullTime
	err := row.Scan(&d.ID, &d.Tenant, &d.MAC, &d.Profile, &model, &d.Name, &adminUser, &adminSecret, &d.Token, &settings,
		&d.TFTPSecrets, &ip, &last, &ua, &d.Enabled)
	if err != nil {
		return d, err
	}
	d.Model, d.AdminUser, d.AdminSecret = model.String, adminUser.String, adminSecret.String
	d.IP, d.UserAgent, d.LastFetch = ip.String, ua.String, last.Time
	d.Settings, err = decodeSettings(settings.String)
	return d, err
}

// ListDevices returns all devices of a tenant, in name order.
func (s *Store) ListDevices(ctx context.Context, tenant int64) ([]Device, error) {
	rows, err := s.Query(ctx, deviceSelect+" WHERE tenant_id = ? ORDER BY name, mac", tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDevice returns one device of a tenant, or ErrNotFound.
func (s *Store) GetDevice(ctx context.Context, tenant, id int64) (Device, error) {
	return notFound(scanDevice(s.QueryRow(ctx, deviceSelect+" WHERE id = ? AND tenant_id = ?", id, tenant)))
}

// DeviceByMAC returns the device with a MAC address, or ErrNotFound. A
// MAC address is unique in all tenants, because a device that asks for
// a file does not tell its tenant.
//
//   - mac: 12 lower-case hex digits.
func (s *Store) DeviceByMAC(ctx context.Context, mac string) (Device, error) {
	return notFound(scanDevice(s.QueryRow(ctx, deviceSelect+" WHERE mac = ?", mac)))
}

// DeviceByIP returns the enabled device whose last fetch came from an
// address, or ErrNotFound. Profiles that cannot send their MAC address
// (Cisco IOS autoinstall) use it.
//
//   - ip: the address, with no port.
func (s *Store) DeviceByIP(ctx context.Context, ip string) (Device, error) {
	return notFound(scanDevice(s.QueryRow(ctx, deviceSelect+" WHERE ip = ? AND enabled = ?", ip, true)))
}

// AddDevice adds a device and returns its id.
//
//   - tenant: the tenant id.
//   - d: the device; its ID and fetch fields are not used. An empty
//     Token or AdminSecret gets a random value.
func (s *Store) AddDevice(ctx context.Context, tenant int64, d Device) (int64, error) {
	// A device gets a random token and admin password if it has none:
	// 26 base32 characters, 130 bits each.
	if d.Token == "" {
		d.Token = rand.Text()
	}
	if d.AdminSecret == "" {
		d.AdminSecret = rand.Text()
	}
	args, err := deviceArgs(d)
	if err != nil {
		return 0, err
	}
	cols := append([]string{"tenant_id", "created"}, deviceCols...)
	return s.Insert(ctx, "pbx_devices", cols, append([]any{tenant, time.Now().UTC()}, args...)...)
}

// UpdateDevice writes the fields of a device that the sysop sets.
//
//   - tenant: the tenant id.
//   - d: the device, with its ID.
func (s *Store) UpdateDevice(ctx context.Context, tenant int64, d Device) error {
	args, err := deviceArgs(d)
	if err != nil {
		return err
	}
	return s.update(ctx, "pbx_devices", tenant, d.ID, deviceCols, args)
}

// DeleteDevice removes a device and its lines. The extensions of the
// lines stay.
func (s *Store) DeleteDevice(ctx context.Context, tenant, id int64) error {
	if _, err := s.GetDevice(ctx, tenant, id); err != nil {
		return err
	}
	if _, err := s.Exec(ctx, "DELETE FROM pbx_device_lines WHERE device_id = ?", id); err != nil {
		return err
	}
	return s.delete(ctx, "pbx_devices", tenant, id)
}

// TouchDevice records a fetch of a file.
//
//   - id: the device id.
//   - ip: the source address, with no port.
//   - userAgent: the HTTP user agent; empty for TFTP.
func (s *Store) TouchDevice(ctx context.Context, id int64, ip, userAgent string) error {
	_, err := s.Exec(ctx, "UPDATE pbx_devices SET ip = ?, last_fetch = ?, user_agent = ? WHERE id = ?",
		ip, time.Now().UTC(), nullString(userAgent), id)
	return err
}

// DeviceLines returns the lines of a device with their extensions, in
// port order.
func (s *Store) DeviceLines(ctx context.Context, id int64) ([]DeviceLine, error) {
	rows, err := s.Query(ctx, `SELECT l.port, l.settings, e.id, e.number, e.name, e.sip_user, e.sip_secret, e.profile,
		e.modem_safe, e.enabled FROM pbx_device_lines l JOIN pbx_extensions e ON e.id = l.extension_id
		WHERE l.device_id = ? ORDER BY l.port`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceLine
	for rows.Next() {
		var l DeviceLine
		var settings sql.NullString
		e := &l.Extension
		if err := rows.Scan(&l.Port, &settings, &e.ID, &e.Number, &e.Name, &e.SIPUser, &e.SIPSecret, &e.Profile,
			&e.ModemSafe, &e.Enabled); err != nil {
			return nil, err
		}
		if l.Settings, err = decodeSettings(settings.String); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// SetDeviceLines replaces the lines of a device in one transaction.
//
//   - tenant: the tenant id; the device and each extension must be in it.
//   - id: the device id.
//   - lines: the new lines; only Port, Extension.ID and Settings are used.
func (s *Store) SetDeviceLines(ctx context.Context, tenant, id int64, lines []DeviceLine) error {
	if _, err := s.GetDevice(ctx, tenant, id); err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d := s.Dialect
	if _, err := tx.ExecContext(ctx, d.Rebind("DELETE FROM pbx_device_lines WHERE device_id = ?"), id); err != nil {
		return err
	}
	for _, l := range lines {
		// The extension must be in the tenant of the device.
		var n int
		err := tx.QueryRowContext(ctx, d.Rebind("SELECT COUNT(*) FROM pbx_extensions WHERE id = ? AND tenant_id = ?"),
			l.Extension.ID, tenant).Scan(&n)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		settings, err := encodeSettings(l.Settings)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, d.Rebind("INSERT INTO pbx_device_lines (device_id, port, extension_id, settings) VALUES (?, ?, ?, ?)"),
			id, l.Port, l.Extension.ID, settings)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NotePending records a file request of an unknown device. A second
// request of the same MAC address updates its row.
//
//   - p: the request; ID, FirstSeen and LastSeen are not used.
func (s *Store) NotePending(ctx context.Context, p PendingDevice) error {
	now := time.Now().UTC()
	res, err := s.Exec(ctx, "UPDATE pbx_device_pending SET profile = ?, ip = ?, user_agent = ?, file = ?, last_seen = ? WHERE mac = ?",
		nullString(p.Profile), p.IP, nullString(p.UserAgent), p.File, now, p.MAC)
	if err = oneRow(res, err); !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err = s.Insert(ctx, "pbx_device_pending", []string{"mac", "profile", "ip", "user_agent", "file", "first_seen", "last_seen"},
		p.MAC, nullString(p.Profile), p.IP, nullString(p.UserAgent), p.File, now, now)
	return err
}

// ListPending returns the unknown devices, the newest first.
func (s *Store) ListPending(ctx context.Context) ([]PendingDevice, error) {
	rows, err := s.Query(ctx, `SELECT id, mac, profile, ip, user_agent, file, first_seen, last_seen
		FROM pbx_device_pending ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingDevice
	for rows.Next() {
		var p PendingDevice
		var profile, ua sql.NullString
		if err := rows.Scan(&p.ID, &p.MAC, &profile, &p.IP, &ua, &p.File, &p.FirstSeen, &p.LastSeen); err != nil {
			return nil, err
		}
		p.Profile, p.UserAgent = profile.String, ua.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePending removes an unknown device, for example after the sysop
// adopts it.
//
//   - mac: 12 lower-case hex digits.
func (s *Store) DeletePending(ctx context.Context, mac string) error {
	_, err := s.Exec(ctx, "DELETE FROM pbx_device_pending WHERE mac = ?", mac)
	return err
}

// encodeSettings returns a settings map as a JSON column value: NULL for
// an empty map.
func encodeSettings(m map[string]string) (any, error) {
	if len(m) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(m)
	return string(b), err
}

// decodeSettings reads a JSON settings column. An empty value gives nil.
func decodeSettings(s string) (map[string]string, error) {
	if s == "" {
		return nil, nil
	}
	var m map[string]string
	return m, json.Unmarshal([]byte(s), &m)
}

// notFound changes sql.ErrNoRows to ErrNotFound.
func notFound[T any](v T, err error) (T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}
