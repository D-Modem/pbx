package at

import (
	"bufio"
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

// modem answers commands on the far end of a pipe with a script: each
// command gives the text to send back.
func modem(t *testing.T, script map[string]string) (*Port, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	p := New(a)
	t.Cleanup(func() { p.Close(); b.Close() })
	go func() {
		r := bufio.NewReader(b)
		for {
			cmd, err := r.ReadString('\r')
			if err != nil {
				return
			}
			cmd = strings.TrimSpace(cmd)
			if strings.HasPrefix(cmd, "AT+CMGS") {
				b.Write([]byte("\r\n> "))
				data, err := r.ReadString('\x1a')
				if err != nil {
					return
				}
				b.Write([]byte("\r\n+CMGS: 7\r\n\r\nOK\r\n"))
				if data != "0011AA\x1a" {
					b.Write([]byte("\r\n+CMS ERROR: 304\r\n"))
				}
				continue
			}
			b.Write([]byte(script[cmd]))
		}
	}()
	return p, b
}

// TestCmd checks responses, errors, URCs between the lines and a
// quoted text over two lines.
func TestCmd(t *testing.T) {
	p, b := modem(t, map[string]string{
		"AT+CSQ":                 "\r\n+CSQ: 20,99\r\n\r\nOK\r\n",
		"AT+CPIN?":               "\r\nRING\r\n+CPIN: READY\r\n\r\nOK\r\n",
		"AT+BAD":                 "\r\n+CME ERROR: 3\r\n",
		"ATD123;":                "\r\nBUSY\r\n",
		"AT+CLCC":                "\r\nNO CARRIER\r\n+CLCC: 1,0,0,0,0,\"123\",129\r\nOK\r\n",
		"AT+CUSD=1,\"*100#\",15": "\r\nOK\r\n\r\n+CUSD: 0,\"Balance:\r\n5.00\",15\r\n",
		"AT":                     "",
	})
	ctx := context.Background()
	l, err := p.Cmd(ctx, "AT+CSQ", 0)
	if err != nil || !reflect.DeepEqual(l, []string{"+CSQ: 20,99"}) {
		t.Fatalf("CSQ: %q %v", l, err)
	}
	l, err = p.Cmd(ctx, "AT+CPIN?", 0)
	if err != nil || !reflect.DeepEqual(l, []string{"+CPIN: READY"}) {
		t.Fatalf("CPIN: %q %v", l, err)
	}
	if u := <-p.URCs(); u != "RING" {
		t.Fatalf("URC %q", u)
	}
	var e *Error
	if _, err := p.Cmd(ctx, "AT+BAD", 0); !errors.As(err, &e) || e.Result != "+CME ERROR: 3" {
		t.Fatalf("error: %v", err)
	}
	if _, err := p.Cmd(ctx, "ATD123;", 0); !errors.As(err, &e) || e.Result != "BUSY" {
		t.Fatalf("ATD: %v", err)
	}
	// NO CARRIER during AT+CLCC is a URC.
	l, err = p.Cmd(ctx, "AT+CLCC", 0)
	if err != nil || len(l) != 1 {
		t.Fatalf("CLCC: %q %v", l, err)
	}
	if u := <-p.URCs(); u != "NO CARRIER" {
		t.Fatalf("URC %q", u)
	}
	if _, err := p.Cmd(ctx, `AT+CUSD=1,"*100#",15`, 0); err != nil {
		t.Fatal(err)
	}
	if u := <-p.URCs(); u != "+CUSD: 0,\"Balance:\n5.00\",15" {
		t.Fatalf("CUSD %q", u)
	}
	if f := Field(`+CUSD: 0,"a, b",15`); !reflect.DeepEqual(f, []string{"0", "a, b", "15"}) {
		t.Fatalf("fields %q", f)
	}
	// The prompt of AT+CMGS.
	if l, err := p.CmdPrompt(ctx, "AT+CMGS=2", "0011AA", 0); err != nil || l[0] != "+CMGS: 7" {
		t.Fatalf("CMGS: %q %v", l, err)
	}
	// No answer.
	if _, err := p.Cmd(ctx, "AT", 50*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	b.Close()
	<-p.Done()
	if _, err := p.Cmd(ctx, "AT+CSQ", 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed: %v", err)
	}
}

// TestResponsePrefix checks the prefixes of the information lines.
func TestResponsePrefix(t *testing.T) {
	for cmd, want := range map[string]string{
		"AT+CPIN?": "+CPIN:", "AT+CMGL=4": "+CMGL:", "AT^DDSETEX=2": "^DDSETEX:", "ATA": "", "AT+CLCC": "+CLCC:",
	} {
		if got := responsePrefix(cmd); got != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
}
