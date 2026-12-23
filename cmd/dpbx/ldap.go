package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/service/voicemail"
)

// ldapCache keeps the users of the last good read of the directory. A
// reload while the directory server is down uses them, so that the
// phones of the directory users keep working.
var ldapCache struct {
	sync.Mutex
	users []ldapdir.User
}

// loadLDAP reads the users of the directory and adds them to cfg: the
// SIP password of each user that has one, a phonebook contact, and a
// voicemail box with the email address. A user of the directory
// replaces a SIP user of the file or the store with the same number. A
// voicemail box of the file keeps its settings; it gets only the
// address, if it has none.
//
//   - ctx: the time limit of the read.
//   - cfg: the configuration. loadLDAP changes it.
func loadLDAP(ctx context.Context, cfg *fileConfig, log *slog.Logger) error {
	d, err := ldapdir.New(*cfg.LDAP)
	if err != nil {
		return err
	}
	users, err := d.Users(ctx)
	ldapCache.Lock()
	if err != nil {
		users = ldapCache.users
		log.Warn("dpbx: the directory cannot be read; the users of the last read stay", "err", err, "users", len(users))
	} else {
		ldapCache.users = users
	}
	ldapCache.Unlock()
	n, err := mergeLDAP(cfg, users, d.Voicemail())
	if err != nil {
		return err
	}
	log.Info("dpbx: users from the directory", "users", len(users), "with a number", n)
	return nil
}

// mergeLDAP adds the users of the directory to cfg, as loadLDAP tells.
// It returns the number of users with a number.
//
//   - cfg: the configuration. mergeLDAP changes it.
//   - users: the users of the directory.
//   - boxes: give each user with an email address a voicemail box.
func mergeLDAP(cfg *fileConfig, users []ldapdir.User, boxes bool) (int, error) {
	var sc sip.Config
	if len(cfg.SIP) > 0 {
		if err := json.Unmarshal(cfg.SIP, &sc); err != nil {
			return 0, fmt.Errorf("sip: %w", err)
		}
	}
	n := 0
	for _, u := range users {
		if u.Number == "" {
			continue
		}
		n++
		if u.SIPSecret != "" {
			if sc.Users == nil {
				sc.Users = make(map[string]string)
			}
			sc.Users[u.Number] = u.SIPSecret
		}
		if u.Name != "" {
			cfg.storeContacts = append(cfg.storeContacts, module.Contact{Name: u.Name, Number: u.Number})
		}
		if boxes && u.Email != "" {
			if cfg.Voicemail == nil {
				cfg.Voicemail = &voicemail.Config{}
			}
			if cfg.Voicemail.Boxes == nil {
				cfg.Voicemail.Boxes = make(map[string]voicemail.Box)
			}
			b := cfg.Voicemail.Boxes[u.Number]
			if b.Email == "" {
				b.Email = u.Email
			}
			cfg.Voicemail.Boxes[u.Number] = b
		}
	}
	if sc.Users != nil {
		raw, err := json.Marshal(sc)
		if err != nil {
			return 0, err
		}
		cfg.SIP = raw
	}
	return n, nil
}

// ldapLogin returns a function that checks a log-in of the web GUI or
// the console against the admin group of the directory, or nil if the
// configuration has no directory.
//
//   - cfg: the configuration.
func ldapLogin(cfg *fileConfig, log *slog.Logger) func(ctx context.Context, user, password string) bool {
	if cfg.LDAP == nil {
		return nil
	}
	d, err := ldapdir.New(*cfg.LDAP)
	if err != nil {
		return nil
	}
	return func(ctx context.Context, user, password string) bool {
		_, err := d.Login(ctx, user, password)
		if err != nil && err != ldapdir.ErrDenied {
			log.Warn("dpbx: directory log-in", "user", user, "err", err)
		}
		return err == nil
	}
}
