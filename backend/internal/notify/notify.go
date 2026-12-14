// Package notify sends Home Assistant notifications when PIN codes are put on
// or taken off locks, and when lock writes fail. Messages never contain codes.
package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
)

// Event kinds a target can subscribe to.
const (
	EventGuest   = "guest"   // guest code ready / removed
	EventStatic  = "static"  // static PIN added / removed
	EventFailure = "failure" // a write or clear failed, or a check found a mismatch
)

// Sender delivers notifications through Home Assistant.
type Sender interface {
	NotifyServices(ctx context.Context) ([]string, error)
	Notify(ctx context.Context, service, title, message string) error
}

// Target is one Home Assistant notify service and the events it receives.
type Target struct {
	Service string   `json:"service"`
	Events  []string `json:"events"`
}

func (t Target) wants(ev string) bool {
	for _, e := range t.Events {
		if e == ev {
			return true
		}
	}
	return false
}

// quiet is how long a PIN's group waits for more locks before sending.
const quiet = 2 * time.Minute

type result struct {
	lock string
	err  error
}

type group struct {
	kind, pinID, op string
	expected        int
	results         map[string]result // by lock id
	timer           *time.Timer
}

// Notifier groups per-lock results into one message per PIN.
type Notifier struct {
	db     *storage.DB
	sender Sender

	mu     sync.Mutex
	groups map[string]*group
	sent   map[string]time.Time // group key -> when sent (dedupes repeats)
	failed map[string]bool      // kind|pin|lock|op that already sent a failure
}

// New creates a notifier.
func New(db *storage.DB, sender Sender) *Notifier {
	return &Notifier{db: db, sender: sender, groups: map[string]*group{}, sent: map[string]time.Time{}, failed: map[string]bool{}}
}

const settingsKey = "notify_targets"

// Targets returns the configured notification targets.
func (n *Notifier) Targets(ctx context.Context) []Target {
	var raw string
	_ = n.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settingsKey).Scan(&raw)
	out := []Target{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

// SaveTargets stores the notification targets.
func (n *Notifier) SaveTargets(ctx context.Context, targets []Target) error {
	clean := []Target{}
	for _, t := range targets {
		t.Service = strings.TrimSpace(t.Service)
		if t.Service == "" || strings.ContainsAny(t.Service, "/. ") {
			return fmt.Errorf("invalid notify service %q", t.Service)
		}
		if len(t.Events) > 0 {
			clean = append(clean, t)
		}
	}
	b, _ := json.Marshal(clean)
	_, err := n.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, settingsKey, string(b))
	return err
}

// Services lists Home Assistant's notify services.
func (n *Notifier) Services(ctx context.Context) ([]string, error) {
	return n.sender.NotifyServices(ctx)
}

// Test sends a test notification to one service.
func (n *Notifier) Test(ctx context.Context, service string) error {
	return n.sender.Notify(ctx, service, "Guest Lock Manager", "Test notification: you'll be notified here about lock codes.")
}

// send delivers to every target subscribed to ev (and, when also is set, to
// those subscribed to it), each target at most once.
func (n *Notifier) send(title, message string, events ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, t := range n.Targets(ctx) {
		for _, ev := range events {
			if t.wants(ev) {
				if err := n.sender.Notify(ctx, t.Service, title, message); err != nil {
					log.Printf("Notify %s failed: %v", t.Service, err)
				} else {
					log.Printf("Notified %s: %s", t.Service, title)
				}
				break
			}
		}
	}
}

// Send delivers a message (in the background) to targets subscribed to any of events.
func (n *Notifier) Send(title, message string, events ...string) {
	go n.send(title, message, events...)
}

// Failure sends a failure notification.
func (n *Notifier) Failure(title, message string) {
	go n.send(title, message, EventFailure)
}

// PINResult records that a PIN's code was written to (op "set") or cleared
// from (op "clear") a lock, or failed to be. Results for one PIN are sent as
// one message once every lock has reported, or after a quiet period.
func (n *Notifier) PINResult(kind, pinID, lockID, op string, err error) {
	failKey := kind + "|" + pinID + "|" + lockID + "|" + op
	key := kind + "|" + pinID + "|" + op

	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil {
		// Retries fail the same way; tell the user once until it works.
		if n.failed[failKey] {
			return
		}
		n.failed[failKey] = true
	} else {
		delete(n.failed, failKey)
		// The same write can be confirmed twice (queued by two paths).
		if at, ok := n.sent[key]; ok && time.Since(at) < time.Hour {
			return
		}
	}
	g := n.groups[key]
	if g == nil {
		g = &group{kind: kind, pinID: pinID, op: op, results: map[string]result{}, expected: n.expected(kind, pinID)}
		n.groups[key] = g
	}
	g.results[lockID] = result{lock: n.lockName(lockID), err: err}
	if g.timer != nil {
		g.timer.Stop()
	}
	if len(g.results) >= g.expected {
		n.flushLocked(key)
		return
	}
	g.timer = time.AfterFunc(quiet, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.flushLocked(key)
	})
}

// flushLocked sends a group's message; n.mu is held.
func (n *Notifier) flushLocked(key string) {
	g := n.groups[key]
	if g == nil {
		return
	}
	delete(n.groups, key)
	var ok, bad []string
	var errs []string
	for _, r := range g.results {
		if r.err == nil {
			ok = append(ok, r.lock)
		} else {
			bad = append(bad, r.lock)
			errs = append(errs, fmt.Sprintf("%s: %v", r.lock, r.err))
		}
	}
	sort.Strings(ok)
	sort.Strings(bad)
	sort.Strings(errs)
	if len(bad) == 0 {
		n.sent[key] = time.Now()
		for k, at := range n.sent {
			if time.Since(at) > time.Hour {
				delete(n.sent, k)
			}
		}
	}

	who := n.describe(g.kind, g.pinID)
	ev := EventGuest
	noun := "Guest code"
	if g.kind == "static" {
		ev, noun = EventStatic, "Static PIN"
	}
	var title, msg string
	switch {
	case len(ok) > 0 && g.op == "set":
		title = noun + " ready"
		if g.kind == "static" {
			title = noun + " added"
		}
		msg = fmt.Sprintf("%s is ready to use on %s.", who, join(ok))
	case len(ok) > 0:
		title = noun + " removed"
		msg = fmt.Sprintf("%s was removed from %s.", who, join(ok))
	}
	if len(bad) > 0 {
		verb := "put on"
		if g.op == "clear" {
			verb = "removed from"
		}
		fail := fmt.Sprintf("%s couldn't be %s %s (%s).", who, verb, join(bad), strings.Join(errs, "; "))
		if title == "" {
			go n.send(noun+" problem", fail, EventFailure)
			return
		}
		msg += " " + fail
		go n.send(title+" (with problems)", msg, ev, EventFailure)
		return
	}
	go n.send(title, msg, ev)
}

// expected is how many locks a PIN is assigned to.
func (n *Notifier) expected(kind, pinID string) int {
	q := `SELECT COUNT(*) FROM guest_pin_locks WHERE guest_pin_id = ?`
	if kind == "static" {
		q = `SELECT COUNT(*) FROM static_pin_locks WHERE static_pin_id = ?`
	}
	c := 0
	_ = n.db.QueryRowContext(context.Background(), q, pinID).Scan(&c)
	if c < 1 {
		c = 1
	}
	return c
}

func (n *Notifier) lockName(lockID string) string {
	name := lockID
	_ = n.db.QueryRowContext(context.Background(), `SELECT name FROM managed_locks WHERE id = ?`, lockID).Scan(&name)
	return name
}

// describe names a PIN without its code: the guest and dates, or the static PIN's name.
func (n *Notifier) describe(kind, pinID string) string {
	ctx := context.Background()
	if kind == "static" {
		name := "A static PIN"
		if n.db.QueryRowContext(ctx, `SELECT name FROM static_pins WHERE id = ?`, pinID).Scan(&name) == nil {
			return fmt.Sprintf("Static PIN %q", name)
		}
		return name
	}
	var summary string
	var from, until time.Time
	if err := n.db.QueryRowContext(ctx, `SELECT COALESCE(event_summary, ''), valid_from, valid_until FROM guest_pins WHERE id = ?`, pinID).
		Scan(&summary, &from, &until); err != nil {
		return "A guest code"
	}
	if summary == "" {
		summary = "Guest"
	}
	return fmt.Sprintf("The code for %s (%s – %s)", summary,
		from.Local().Format("Mon Jan 2 3:04 PM"), until.Local().Format("Mon Jan 2 3:04 PM"))
}

func join(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
