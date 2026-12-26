package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// TestRun sends the log-in, a lock, an unlock and the log-out, and no
// "alive" while the screen is locked.
func TestRun(t *testing.T) {
	var mu sync.Mutex
	var events []string
	locked := false
	a := agent{every: 5 * time.Millisecond, alive: 20 * time.Millisecond, log: log.New(io.Discard, "", 0),
		locked: func() (bool, error) { mu.Lock(); defer mu.Unlock(); return locked, nil },
		send: func(_ context.Context, e string) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, e)
			return nil
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.run(ctx); close(done) }()
	set := func(v bool) { mu.Lock(); locked = v; mu.Unlock(); time.Sleep(60 * time.Millisecond) }
	set(false)
	set(true)
	mu.Lock()
	n := len(events)
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	set(false)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	want := []string{"login", "lock", "unlock", "logout"}
	var got []string
	for _, e := range events {
		if e != "alive" {
			got = append(got, e)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("events %v", events)
	}
	if !slices.Contains(events, "alive") {
		t.Error("no alive")
	}
	if i := slices.Index(events, "unlock"); slices.Contains(events[n:i], "alive") {
		t.Errorf("alive while locked: %v", events)
	}
}

// TestPost sends the token and the body, and reads an error.
func TestPost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/desk/agent" || r.Header.Get("Authorization") != "Bearer tok" || string(b) != `{"event":"login","user":"ada"}` {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"the token is not correct"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	a := agent{url: srv.URL + "/", token: "tok", user: "ada"}
	if err := a.post(context.Background(), "login"); err != nil {
		t.Error(err)
	}
	a.token = "bad"
	if err := a.post(context.Background(), "login"); err == nil || err.Error() != "401 Unauthorized: the token is not correct" {
		t.Errorf("%v", err)
	}
}
