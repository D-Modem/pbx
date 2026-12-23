package imap

import (
	"context"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/imap/imaptest"
)

// TestClient checks the log-in, the search of unseen messages, a fetch
// with a literal, and the \Seen flag.
func TestClient(t *testing.T) {
	s := imaptest.New(t, "fax", `p"w\x`)
	a := s.Add("Subject: one\n\nfirst\n")
	b := s.Add("Subject: two\n\nsecond {5}\n")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Dial(ctx, Config{Addr: s.Addr, Plain: true, User: "fax", Password: "bad"}); err == nil {
		t.Fatal("a bad password logs in")
	}
	c, err := Dial(ctx, Config{Addr: s.Addr, Plain: true, User: "fax", Password: `p"w\x`})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uids, err := c.Unseen()
	if err != nil || len(uids) != 2 || uids[0] != a || uids[1] != b {
		t.Fatalf("unseen %v %v", uids, err)
	}
	msg, err := c.Fetch(b)
	if err != nil || string(msg) != "Subject: two\r\n\r\nsecond {5}\r\n" {
		t.Fatalf("fetch %q %v", msg, err)
	}
	if s.Seen(b) {
		t.Error("fetch set \\Seen")
	}
	if err := c.MarkSeen(b); err != nil || !s.Seen(b) {
		t.Fatalf("mark seen: %v", err)
	}
	if uids, _ := c.Unseen(); len(uids) != 1 || uids[0] != a {
		t.Fatalf("unseen after: %v", uids)
	}
}
