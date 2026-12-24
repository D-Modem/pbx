package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
)

// TestCluster starts two servers in a cluster. A phone registers with
// the active server; the standby server gets the registration. When the
// active server stops, the standby server becomes active.
func TestCluster(t *testing.T) {
	names := []string{"pbx1", "pbx2"}
	links := []string{freePort(t), freePort(t)}
	sipAddrs := []string{freeUDP(t), freeUDP(t)}
	apis := []string{freePort(t), freePort(t)}
	stops := make([]func(), 2)
	for i := range 2 {
		other := 1 - i
		stops[i] = startServe(t, fmt.Sprintf(`{"sip": {"addr": %q, "users": {"205": "pw205"}}, "routes": {"600": {"app": "app.echo"}},
			"api": {"addr": %q, "tokens": [%q]},
			"cluster": {"node": %q, "listen": %q, "key": "0123456789abcdef-key", "priority": %d,
				"interval": 0.05, "dead": 0.3, "peers": [{"name": %q, "addr": %q}]}}`,
			sipAddrs[i], apis[i], clusterTokenHash, names[i], links[i], 10-i, names[other], links[other]))
	}
	waitTrue(t, "pbx1 active", func() bool {
		return strings.Contains(apiGet(apis[1], "/api/v1/cluster"), `"name":"pbx1","self":false,"up":true,"active":true`)
	})
	if code := registerAt(t, sipAddrs[0], "205", "pw205"); code != 200 {
		t.Fatalf("REGISTER as 205: %d", code)
	}
	waitTrue(t, "pbx2 has 205", func() bool { return strings.Contains(apiGet(apis[1], "/api/v1/registrations"), `"user":"205"`) })

	stops[0]()
	waitTrue(t, "pbx2 active", func() bool {
		return strings.Contains(apiGet(apis[1], "/api/v1/cluster"), `"name":"pbx2","self":true,"up":true,"active":true`)
	})
}

// TestBranchSurvival starts a head office server and a branch node of
// the site "north". The branch refuses the phones while the head
// office runs, and gets only the registrations of its site. When the
// head office stops (the WAN link is cut), the branch serves the phones
// of its site.
func TestBranchSurvival(t *testing.T) {
	links := []string{freePort(t), freePort(t)}
	sipAddrs := []string{freeUDP(t), freeUDP(t)}
	apis := []string{freePort(t), freePort(t)}
	const common = `"sip": {"addr": %q, "users": {"301": "pw301", "401": "pw401"}}, "routes": {"600": {"app": "app.echo"}},
		"api": {"addr": %q, "tokens": [%q]}, "sites": {"north": {"users": ["301"]}},`
	stopHQ := startServe(t, fmt.Sprintf(`{`+common+`
		"cluster": {"node": "hq", "listen": %q, "key": "0123456789abcdef-key",
			"interval": 0.05, "dead": 0.3, "peers": [{"name": "br", "addr": %q, "site": "north"}]}}`,
		sipAddrs[0], apis[0], clusterTokenHash, links[0], links[1]))
	startServe(t, fmt.Sprintf(`{`+common+`
		"cluster": {"node": "br", "listen": %q, "key": "0123456789abcdef-key", "role": "branch", "site": "north",
			"survive": 0.5, "check": [%q], "interval": 0.05, "dead": 0.3, "peers": [{"name": "hq", "addr": %q}]}}`,
		sipAddrs[1], apis[1], clusterTokenHash, links[1], sipAddrs[0], links[0]))
	waitTrue(t, "hq active", func() bool {
		return strings.Contains(apiGet(apis[1], "/api/v1/cluster"), `"name":"hq","self":false,"up":true,"active":true`)
	})
	if code := registerAt(t, sipAddrs[1], "301", "pw301"); code != 503 {
		t.Fatalf("REGISTER at the idle branch: %d, want 503", code)
	}
	for _, u := range []string{"301", "401"} {
		if code := registerAt(t, sipAddrs[0], u, "pw"+u); code != 200 {
			t.Fatalf("REGISTER %s at the head office: %d", u, code)
		}
	}
	waitTrue(t, "the branch has 301", func() bool { return strings.Contains(apiGet(apis[1], "/api/v1/registrations"), `"user":"301"`) })
	if regs := apiGet(apis[1], "/api/v1/registrations"); strings.Contains(regs, `"user":"401"`) {
		t.Errorf("the branch has a user of another site: %s", regs)
	}

	stopHQ() // the WAN link is cut
	waitTrue(t, "the branch serves", func() bool {
		return strings.Contains(apiGet(apis[1], "/api/v1/cluster"), `"name":"br","self":true,"up":true,"active":true`)
	})
	if code := registerAt(t, sipAddrs[1], "301", "pw301"); code != 200 {
		t.Fatalf("REGISTER at the branch that serves: %d", code)
	}
}

// clusterToken is the API token of the cluster tests, and
// clusterTokenHash its hash in the configuration.
const clusterToken = "cluster-test-token"

var clusterTokenHash = func() string {
	sum := sha256.Sum256([]byte(clusterToken))
	return hex.EncodeToString(sum[:])
}()

// startServe runs serve with a configuration file until the test ends.
// It returns a function that stops the server; a second call does
// nothing.
func startServe(t *testing.T, file string) func() {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dpbx.json")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// apiGet returns the body of a GET request to the control API; empty
// on an error.
func apiGet(addr, path string) string {
	req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
	req.Header.Set("Authorization", "Bearer "+clusterToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// waitTrue waits up to 5 seconds for cond.
func waitTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

// registerAt registers a user at a SIP server, with the digest
// password, and returns the final status code; 0 on an error.
func registerAt(t *testing.T, addr, user, password string) int {
	t.Helper()
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	cli, _ := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	req := sipmsg.NewRequest(sipmsg.REGISTER, sipmsg.Uri{User: user, Host: host, Port: p})
	req.AppendHeader(sipmsg.NewHeader("Contact", "<sip:"+user+"@127.0.0.1:5999>"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, err := cli.Do(ctx, req)
	if err == nil && r.StatusCode == 401 {
		r, err = cli.DoDigestAuth(ctx, req, r, sipgo.DigestAuth{Username: user, Password: password})
	}
	if err != nil {
		return 0
	}
	return r.StatusCode
}
