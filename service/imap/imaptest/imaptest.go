// Package imaptest is a fake IMAP server for tests: one mailbox, the
// commands of package imap, no TLS.
package imaptest

import (
	"bufio"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Server is a fake IMAP server with one mailbox.
type Server struct {
	Addr string // host:port

	mu       sync.Mutex
	user     string
	password string
	msgs     map[uint32][]byte
	seen     map[uint32]bool
	next     uint32
}

// New starts a server that takes one user. The test closes it.
func New(t testing.TB, user, password string) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &Server{Addr: ln.Addr().String(), user: user, password: password, msgs: map[uint32][]byte{}, seen: map[uint32]bool{}, next: 1}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

// Add puts a message in the mailbox and returns its UID.
func (s *Server) Add(msg string) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := s.next
	s.next++
	s.msgs[uid] = []byte(strings.ReplaceAll(strings.ReplaceAll(msg, "\r\n", "\n"), "\n", "\r\n"))
	return uid
}

// Seen tells if a message has the \Seen flag.
func (s *Server) Seen(uid uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[uid]
}

// serve handles one connection.
func (s *Server) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	fmt.Fprint(conn, "* OK fake IMAP ready\r\n")
	loggedIn := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		tag, cmd, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		upper := strings.ToUpper(cmd)
		ok := func() { fmt.Fprintf(conn, "%s OK done\r\n", tag) }
		switch {
		case strings.HasPrefix(upper, "LOGIN "):
			if cmd[6:] == strconv.Quote(s.user)+" "+strconv.Quote(s.password) {
				loggedIn = true
				ok()
			} else {
				fmt.Fprintf(conn, "%s NO [AUTHENTICATIONFAILED] bad log-in\r\n", tag)
			}
		case !loggedIn:
			fmt.Fprintf(conn, "%s BAD log in first\r\n", tag)
		case strings.HasPrefix(upper, "SELECT "):
			fmt.Fprint(conn, "* FLAGS (\\Seen)\r\n")
			ok()
		case upper == "UID SEARCH UNSEEN":
			s.mu.Lock()
			var uids []int
			for uid := range s.msgs {
				if !s.seen[uid] {
					uids = append(uids, int(uid))
				}
			}
			s.mu.Unlock()
			slices.Sort(uids)
			fmt.Fprint(conn, "* SEARCH")
			for _, u := range uids {
				fmt.Fprintf(conn, " %d", u)
			}
			fmt.Fprint(conn, "\r\n")
			ok()
		case strings.HasPrefix(upper, "UID FETCH "):
			uid := parseUID(cmd)
			s.mu.Lock()
			m, found := s.msgs[uid]
			s.mu.Unlock()
			if found {
				fmt.Fprintf(conn, "* 1 FETCH (UID %d BODY[] {%d}\r\n%s)\r\n", uid, len(m), m)
			}
			ok()
		case strings.HasPrefix(upper, "UID STORE "):
			uid := parseUID(cmd)
			s.mu.Lock()
			s.seen[uid] = true
			s.mu.Unlock()
			ok()
		case upper == "LOGOUT":
			fmt.Fprint(conn, "* BYE\r\n")
			ok()
			return
		default:
			fmt.Fprintf(conn, "%s BAD unknown\r\n", tag)
		}
	}
}

// parseUID returns the UID in a "UID FETCH" or "UID STORE" command, or 0
// when it is not a 32-bit number.
//
//   - cmd: the command with no tag, for example "UID FETCH 7 BODY.PEEK[]".
func parseUID(cmd string) uint32 {
	f := strings.Fields(cmd)
	if len(f) < 3 {
		return 0
	}
	uid, _ := strconv.ParseUint(f[2], 10, 32)
	return uint32(uid)
}
