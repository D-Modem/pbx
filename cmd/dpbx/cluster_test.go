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
	"testing"
	"time"

	"github.com/emiago/sipgo"
	sipmsg "github.com/emiago/sipgo/sip"
)

// TestCluster starts two servers in a cluster. A phone registers with
// the active server; the standby server gets the registration. When the
// active server stops, the standby server becomes active.
func TestCluster(t *testing.T) {
	const token = "cluster-test-token"
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	names := []string{"pbx1", "pbx2"}
	links := []string{freePort(t), freePort(t)}
	sipAddrs := []string{freeUDP(t), freeUDP(t)}
	apis := []string{freePort(t), freePort(t)}
	stops := make([]func(), 2)
	for i := range 2 {
		other := 1 - i
		file := fmt.Sprintf(`{"sip": {"addr": %q, "users": {"205": "pw205"}}, "routes": {"600": {"app": "app.echo"}},
			"api": {"addr": %q, "tokens": [%q]},
			"cluster": {"node": %q, "listen": %q, "key": "0123456789abcdef-key", "priority": %d,
				"interval": 0.05, "dead": 0.3, "peers": [{"name": %q, "addr": %q}]}}`,
			sipAddrs[i], apis[i], hash, names[i], links[i], 10-i, names[other], links[other])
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
		stopped := false
		stops[i] = func() {
			if stopped {
				return
			}
			stopped = true
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		t.Cleanup(stops[i])
	}
	get := func(i int, path string) string {
		req, _ := http.NewRequest("GET", "http://"+apis[i]+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return ""
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	wait := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if cond() {
				return
			}
		}
		t.Fatalf("timeout: %s", what)
	}
	wait("pbx1 active", func() bool {
		return strings.Contains(get(1, "/api/v1/cluster"), `"name":"pbx1","self":false,"up":true,"active":true`)
	})

	// Register 205 with pbx1.
	ua, _ := sipgo.NewUA()
	defer ua.Close()
	cli, _ := sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"))
	host, port, _ := net.SplitHostPort(sipAddrs[0])
	p, _ := strconv.Atoi(port)
	req := sipmsg.NewRequest(sipmsg.REGISTER, sipmsg.Uri{User: "205", Host: host, Port: p})
	req.AppendHeader(sipmsg.NewHeader("Contact", "<sip:205@127.0.0.1:5999>"))
	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	r, err := cli.Do(rctx, req)
	if err == nil && r.StatusCode == 401 {
		r, err = cli.DoDigestAuth(rctx, req, r, sipgo.DigestAuth{Username: "205", Password: "pw205"})
	}
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("REGISTER as 205: %v %v", r, err)
	}
	wait("pbx2 has 205", func() bool { return strings.Contains(get(1, "/api/v1/registrations"), `"user":"205"`) })

	stops[0]()
	wait("pbx2 active", func() bool {
		return strings.Contains(get(1, "/api/v1/cluster"), `"name":"pbx2","self":true,"up":true,"active":true`)
	})
}
