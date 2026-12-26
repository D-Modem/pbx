package script

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/lookup"
	"github.com/D-Modem/pbx/service/otp"
	"github.com/D-Modem/pbx/service/pin"

	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// templateDir is the folder of the self-service templates.
const templateDir = "../../examples/selfservice"

// step presses keys when the script says a text with a part.
type step struct {
	when string // a part of the text
	keys string // the keys; "" presses nothing
}

// ivrHost is a host with the templates, the sample sources, and a
// caller that presses keys at the texts of the steps.
type ivrHost struct {
	set  *lookup.Set
	call *moduletest.MediaCall

	mu    sync.Mutex
	steps []step
	texts []string
}

func (*ivrHost) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }
func (h *ivrHost) Decode(v any) error {
	b, _ := json.Marshal(Config{Dir: templateDir, MaxTime: 60})
	return json.Unmarshal(b, v)
}

// Speak records the text, and presses the keys of the next step if the
// text has its part.
func (h *ivrHost) Speak(_ context.Context, text string) ([]int16, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.texts = append(h.texts, text)
	if len(h.steps) > 0 && strings.Contains(text, h.steps[0].when) {
		keys := h.steps[0].keys
		h.steps = h.steps[1:]
		if keys != "" {
			c := h.call
			go func() { time.Sleep(20 * time.Millisecond); press(c, keys) }()
		}
	}
	return make([]int16, 160), nil
}

// Lookup reads the sample sources (module.Lookups).
func (h *ivrHost) Lookup(ctx context.Context, source, key string) (map[string]string, error) {
	return h.set.Lookup(ctx, source, key)
}

// Store writes to the sample sources (module.Lookups).
func (h *ivrHost) Store(ctx context.Context, source string, r map[string]string) error {
	return h.set.Store(ctx, source, r)
}

// sampleSources loads sample.sql into a new database, and opens the
// sources of dpbx-selfservice.json on it.
func sampleSources(t *testing.T) (*lookup.Set, *sql.DB) {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "selfservice.db")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	src, err := os.ReadFile(filepath.Join(templateDir, "sample.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(src)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(templateDir, "dpbx-selfservice.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Lookups lookup.Config `json:"lookups"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	for name, s := range file.Lookups.Sources {
		s.DSN = dsn
		file.Lookups.Sources[name] = s
	}
	if err := file.Lookups.Validate(); err != nil {
		t.Fatal(err)
	}
	set, err := lookup.New(context.Background(), file.Lookups, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { set.Close() })
	return set, db
}

// runTemplate runs a template for a caller and returns the texts and
// the result of the app.
//
//   - from: the caller number; it comes from a trunk.
//   - args: the route arguments, the file first.
//   - steps: the keys of the caller.
func runTemplate(t *testing.T, set *lookup.Set, from string, args []string, steps ...step) ([]string, error) {
	t.Helper()
	h := &ivrHost{set: set, steps: steps, call: moduletest.NewMediaCall()}
	h.call.From = &guard.Caller{User: from, Trunk: "pstn"}
	m, err := module.Load("app.starlark", h)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = m.(module.App).Run(ctx, h.call, args)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.steps) > 0 {
		t.Errorf("%s: steps left %v; said %q", args[0], h.steps, h.texts)
	}
	return h.texts, err
}

// has fails if no text has the part.
func has(t *testing.T, texts []string, part string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(s, part) {
			return
		}
	}
	t.Errorf("no text has %q: %q", part, texts)
}

// TestAccountTemplate: the account of the calling number with no keys,
// then another account by its phone number and PIN, with the lockout.
func TestAccountTemplate(t *testing.T) {
	pin.Default = pin.Checker{}
	set, _ := sampleSources(t)
	texts, err := runTemplate(t, set, "+15551230000", []string{"account.star", "0"},
		step{"For the balance", "1"},
		step{"For the balance", "3"},
		step{"phone number of the account", "15559870000#"},
		step{"PIN of the account", "8765#"},
		step{"For the balance", "2"},
		step{"For the balance", "0"})
	if g, ok := errors.AsType[*module.Goto](err); !ok || g.Exten != "0" {
		t.Fatalf("%v", err)
	}
	has(t, texts, "Hello Ada Lovelace.")
	has(t, texts, "is 42.50 dollars")
	has(t, texts, "Charles Babbage")
	has(t, texts, "75.25 dollars on November 28")

	// An unknown caller, and a wrong PIN three times.
	texts, err = runTemplate(t, set, "+15550000000", []string{"account.star"},
		step{"another account, press 3", "3"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "1111#"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "2222#"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "3333#"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "did not find an account")
	has(t, texts, "not correct")
	has(t, texts, "Goodbye")

	// Two more wrong PINs lock the account: then the right PIN fails.
	texts, _ = runTemplate(t, set, "+15550000000", []string{"account.star"},
		step{"another account, press 3", "3"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "4444#"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "5555#"},
		step{"phone number of the account", "15559870000#"}, step{"PIN of the account", "8765#"})
	for _, s := range texts {
		if strings.Contains(s, "Charles Babbage") {
			t.Error("a locked account opened")
		}
	}
}

func TestOrderStatusTemplate(t *testing.T) {
	set, _ := sampleSources(t)
	texts, err := runTemplate(t, set, "+15551230000", []string{"order-status.star", "orders"},
		step{"order number", "5001#"}, step{"For another number", "1"},
		step{"order number", "9999#"},
		step{"order number", "5002#"}, step{"For another number", "2"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "is shipped. The expected date is January 8.")
	has(t, texts, "We did not find")
	has(t, texts, "is in preparation.")
	texts, _ = runTemplate(t, set, "+15551230000", []string{"order-status.star", "tickets"},
		step{"ticket number", "7001#"}, step{"For another number", "2"})
	has(t, texts, "waiting for a technician")
}

func TestAppointmentsTemplate(t *testing.T) {
	set, db := sampleSources(t)
	texts, err := runTemplate(t, set, "+15551230000", []string{"appointments.star"},
		step{"To cancel it, press 1", "1"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "Monday, January 11 at 10 AM with Doctor Grace Hopper")
	has(t, texts, "is cancelled")
	texts, _ = runTemplate(t, set, "+15551230000", []string{"appointments.star"},
		step{"To book one, press 1", "1"}, step{"For Tuesday at 9 AM, press 1", "2"})
	has(t, texts, "booked for Tuesday at 2 PM")
	var phone string
	if err := db.QueryRow("SELECT phone FROM slots WHERE id = 's2' AND taken = 1").Scan(&phone); err != nil || phone != "+15551230000" {
		t.Errorf("booking: %v %q", err, phone)
	}
	// The booked slot is not offered again.
	texts, _ = runTemplate(t, set, "+15559870000", []string{"appointments.star"},
		step{"To book one, press 1", "1"}, step{"For Tuesday at 9 AM, press 1", "9"})
	for _, s := range texts {
		if strings.Contains(s, "Tuesday at 2 PM") {
			t.Error("a booked slot is offered")
		}
	}
}

func TestHoursTemplate(t *testing.T) {
	set, _ := sampleSources(t)
	texts, err := runTemplate(t, set, "+15551230000", []string{"hours.star"},
		step{"ZIP code", "11111"}, step{"ZIP code", "62702"}, step{"hear it again", "2"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "We have no location near")
	has(t, texts, "Springfield North is at 42 Oak Avenue. The hours are Monday to Saturday")
}

func TestOutageTemplate(t *testing.T) {
	set, _ := sampleSources(t)
	texts, err := runTemplate(t, set, "+15559870000", []string{"outage.star", "800"},
		step{"For more choices", "1"})
	if g, ok := errors.AsType[*module.Goto](err); !ok || g.Exten != "800" {
		t.Fatalf("%v", err)
	}
	has(t, texts, "service outage in your area")
	// No outage in the area of this caller: straight to the menu.
	texts, err = runTemplate(t, set, "+15551230000", []string{"outage.star", "800"})
	if g, ok := errors.AsType[*module.Goto](err); !ok || g.Exten != "800" || len(texts) != 0 {
		t.Fatalf("%v %q", err, texts)
	}
}

func TestPINResetTemplate(t *testing.T) {
	pin.Default = pin.Checker{}
	set, db := sampleSources(t)
	key, _ := otp.ParseSecret("JBSWY3DPEHPK3PXP")
	code := otp.TOTP(key, time.Now())
	texts, err := runTemplate(t, set, "+15551230000", []string{"pin-reset.star"},
		step{"account number", "1001#"}, step{"six digit code", "000000"},
		step{"account number", "1001#"}, step{"six digit code", code},
		step{"new PIN of four", "2468#"}, step{"new PIN again", "2468#"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "not correct")
	has(t, texts, "Your new PIN is set.")
	var p string
	if err := db.QueryRow("SELECT pin FROM accounts WHERE account = '1001'").Scan(&p); err != nil || p != "2468" {
		t.Errorf("pin %v %q", err, p)
	}
}

func TestCallbackTemplate(t *testing.T) {
	set, db := sampleSources(t)
	texts, err := runTemplate(t, set, "+15551230000", []string{"callback.star", "sales"},
		step{"To keep this number, press 1", "2"}, step{"phone number to call", "15554443333#"})
	if err != nil {
		t.Fatal(err)
	}
	has(t, texts, "We will call you back")
	var n, q string
	if err := db.QueryRow("SELECT number, queue FROM callbacks").Scan(&n, &q); err != nil || n != "15554443333" || q != "sales" {
		t.Errorf("%v %q %q", err, n, q)
	}
}
