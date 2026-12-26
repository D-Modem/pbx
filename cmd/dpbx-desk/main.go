// Command dpbx-desk is the desk agent of D-PBX. It runs in the session
// of the user on the computer of a desk pair. It tells D-PBX when the
// user logs in, locks the screen, unlocks it and logs out, so that the
// desk phone logs in and out with the user (docs/features.md#desk-pairs).
//
//	dpbx-desk -url https://pbx.example.com:8443 -token <token>
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"strings"
	"syscall"
	"time"
)

// agent sends the events of one session to D-PBX.
type agent struct {
	url    string        // the address of the web GUI
	token  string        // the token of the pair
	user   string        // the user name of the session
	every  time.Duration // how often to check the lock
	alive  time.Duration // how often to send "alive"
	locked func() (bool, error)
	send   func(ctx context.Context, event string) error
	log    *log.Logger
}

// main reads the flags and runs the agent until the session ends.
func main() {
	var a agent
	flag.StringVar(&a.url, "url", os.Getenv("DPBX_DESK_URL"), "the address of the D-PBX web GUI, for example https://pbx.example.com:8443")
	flag.StringVar(&a.token, "token", os.Getenv("DPBX_DESK_TOKEN"), "the agent token of the desk pair")
	flag.StringVar(&a.user, "user", "", "the user name to send; default: the user of the session")
	flag.DurationVar(&a.every, "every", 5*time.Second, "how often to check the lock of the screen")
	flag.Parse()
	a.log = log.New(os.Stderr, "dpbx-desk: ", log.LstdFlags)
	if a.url == "" || a.token == "" {
		a.log.Fatal("-url and -token are necessary")
	}
	if a.user == "" {
		u, err := user.Current()
		if err != nil {
			a.log.Fatal(err)
		}
		a.user = u.Username
	}
	a.alive = time.Minute
	a.locked = screenLocked
	a.send = a.post
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	a.run(ctx)
}

// run sends "login", then "lock" and "unlock" when the lock of the
// screen changes, and "alive" each minute. When ctx ends (the session
// ends or the agent stops), it sends "logout".
func (a *agent) run(ctx context.Context) {
	a.try(ctx, "login")
	locked := false
	check := time.NewTicker(a.every)
	defer check.Stop()
	alive := time.NewTicker(a.alive)
	defer alive.Stop()
	for {
		select {
		case <-ctx.Done():
			// The context ended: send the log-out with a short time of
			// its own.
			end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			a.try(end, "logout")
			cancel()
			return
		case <-check.C:
			now, err := a.locked()
			if err != nil {
				a.log.Print("the lock of the screen is not known: ", err)
				continue
			}
			if now != locked {
				locked = now
				a.try(ctx, map[bool]string{true: "lock", false: "unlock"}[now])
			}
		case <-alive.C:
			if !locked {
				a.try(ctx, "alive")
			}
		}
	}
}

// try sends an event and logs an error. A lost event is not fatal: the
// next "alive" or change sends the state again.
func (a *agent) try(ctx context.Context, event string) {
	if err := a.send(ctx, event); err != nil {
		a.log.Printf("%s: %v", event, err)
	}
}

// post sends one event to POST /desk/agent of the web GUI.
func (a *agent) post(ctx context.Context, event string) error {
	b, _ := json.Marshal(map[string]string{"event": event, "user": a.user})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.url, "/")+"/desk/agent", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(res.Body).Decode(&e)
		return fmt.Errorf("%s: %s", res.Status, e.Error)
	}
	return nil
}

// errNoLock tells that this system has no way to read the lock.
var errNoLock = errors.New("this system cannot tell if the screen is locked")
