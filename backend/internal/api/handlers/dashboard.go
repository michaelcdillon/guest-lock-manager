package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/storage"
)

// DashStay is a booking as the dashboard shows it.
type DashStay struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	CalendarName     string    `json:"calendar_name"`
	ConfirmationCode *string   `json:"confirmation_code,omitempty"`
	ReservationURL   *string   `json:"reservation_url,omitempty"`
	PINCode          string    `json:"pin_code"`
	CodeSource       string    `json:"code_source"`
	ValidFrom        time.Time `json:"valid_from"`
	ValidUntil       time.Time `json:"valid_until"`
	CheckinDate      string    `json:"checkin_date"`
	CheckoutDate     string    `json:"checkout_date"`
	EarlyCheckin     *string   `json:"early_checkin,omitempty"`
	LateCheckout     *string   `json:"late_checkout,omitempty"`
	LocksAssigned    int       `json:"locks_assigned"` // locks with a slot for this stay
	LocksOn          int       `json:"locks_on"`       // locks the code is on
	GuestLocks       int       `json:"guest_locks"`    // locks that take guest codes
}

// Attention is something that needs the owner's look.
type Attention struct {
	Severity string `json:"severity"` // danger, warning
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Page     string `json:"page"` // where it's fixed
}

// DashEvent is a lock event with its lock's name.
type DashEvent struct {
	lock.LockEvent
	LockID   string `json:"lock_id"`
	LockName string `json:"lock_name"`
}

// Dashboard is everything the dashboard shows apart from live lock status.
type Dashboard struct {
	Current   *DashStay   `json:"current,omitempty"`
	Next      *DashStay   `json:"next,omitempty"`
	Upcoming  []DashStay  `json:"upcoming"`
	Attention []Attention `json:"attention"`
	Events    []DashEvent `json:"events"`
	Calendars int         `json:"calendars"`
}

const stayCols = `gp.id, COALESCE(gp.event_summary, 'Guest'), COALESCE(c.name, ''), gp.confirmation_code, gp.reservation_url,
	gp.pin_code, COALESCE(gp.code_source, ''), gp.valid_from, gp.valid_until, COALESCE(gp.checkin_date, ''), COALESCE(gp.checkout_date, ''),
	gp.early_checkin, gp.late_checkout,
	(SELECT COUNT(*) FROM guest_pin_locks x WHERE x.guest_pin_id = gp.id AND x.sync_status != 'removed'),
	(SELECT COUNT(*) FROM guest_pin_locks x WHERE x.guest_pin_id = gp.id AND x.applied_code IS NOT NULL AND x.applied_code = gp.pin_code)`

func scanStays(rows *sql.Rows, guestLocks int) ([]DashStay, error) {
	defer rows.Close()
	out := []DashStay{}
	for rows.Next() {
		var s DashStay
		if err := rows.Scan(&s.ID, &s.Name, &s.CalendarName, &s.ConfirmationCode, &s.ReservationURL, &s.PINCode, &s.CodeSource,
			&s.ValidFrom, &s.ValidUntil, &s.CheckinDate, &s.CheckoutDate, &s.EarlyCheckin, &s.LateCheckout, &s.LocksAssigned, &s.LocksOn); err != nil {
			return nil, err
		}
		s.GuestLocks = guestLocks
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetDashboard returns the current and upcoming stays, things needing
// attention, and recent lock activity.
func GetDashboard(db *storage.DB, monitor *lock.Monitor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		d, err := buildDashboard(ctx, db, monitor)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, d)
	}
}

func buildDashboard(ctx context.Context, db *storage.DB, monitor *lock.Monitor) (*Dashboard, error) {
	now := time.Now().UTC()
	d := &Dashboard{Upcoming: []DashStay{}, Attention: []Attention{}, Events: []DashEvent{}}
	var guestLocks int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM managed_locks WHERE guest_enabled = 1`).Scan(&guestLocks)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_subscriptions`).Scan(&d.Calendars)

	rows, err := db.QueryContext(ctx, `SELECT `+stayCols+` FROM guest_pins gp LEFT JOIN calendar_subscriptions c ON c.id = gp.calendar_id
		WHERE gp.cancelled = 0 AND gp.valid_from <= ? AND gp.valid_until > ? ORDER BY gp.valid_from LIMIT 1`, now, now)
	if err != nil {
		return nil, err
	}
	cur, err := scanStays(rows, guestLocks)
	if err != nil {
		return nil, err
	}
	if len(cur) > 0 {
		d.Current = &cur[0]
	}
	rows, err = db.QueryContext(ctx, `SELECT `+stayCols+` FROM guest_pins gp LEFT JOIN calendar_subscriptions c ON c.id = gp.calendar_id
		WHERE gp.cancelled = 0 AND gp.valid_from > ? ORDER BY gp.valid_from LIMIT 5`, now)
	if err != nil {
		return nil, err
	}
	if d.Upcoming, err = scanStays(rows, guestLocks); err != nil {
		return nil, err
	}
	if len(d.Upcoming) > 0 {
		n := d.Upcoming[0]
		d.Next = &n
	}

	d.Attention = attention(ctx, db, now, d, guestLocks)

	if monitor != nil {
		lrows, err := db.QueryContext(ctx, `SELECT id, name FROM managed_locks`)
		if err == nil {
			type l struct{ id, name string }
			var locks []l
			for lrows.Next() {
				var x l
				if lrows.Scan(&x.id, &x.name) == nil {
					locks = append(locks, x)
				}
			}
			lrows.Close()
			for _, x := range locks {
				evs, err := monitor.Events(ctx, x.id, 10)
				if err != nil {
					continue
				}
				for _, e := range evs {
					d.Events = append(d.Events, DashEvent{LockEvent: e, LockID: x.id, LockName: x.name})
				}
			}
			sort.Slice(d.Events, func(i, j int) bool { return d.Events[i].At.After(d.Events[j].At) })
			if len(d.Events) > 10 {
				d.Events = d.Events[:10]
			}
		}
	}
	return d, nil
}

func attention(ctx context.Context, db *storage.DB, now time.Time, d *Dashboard, guestLocks int) []Attention {
	out := []Attention{}
	add := func(sev, title, detail, page string) {
		out = append(out, Attention{Severity: sev, Title: title, Detail: detail, Page: page})
	}
	each := func(q string, args []any, f func(*sql.Rows)) {
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			f(rows)
		}
	}

	// Calendars that failed to sync.
	each(`SELECT name, COALESCE(sync_error, '') FROM calendar_subscriptions WHERE enabled = 1 AND sync_status = 'error'`, nil, func(r *sql.Rows) {
		var name, e string
		if r.Scan(&name, &e) == nil {
			add("danger", fmt.Sprintf("Calendar %q didn't sync", name), e, "calendars")
		}
	})
	// Static PIN problems: mismatch found by Check locks, or failed writes.
	each(`SELECT sp.name, ml.name, spl.slot_number, COALESCE(spl.mismatch, ''), COALESCE(spl.last_error, '')
		FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id JOIN managed_locks ml ON ml.id = spl.lock_id
		WHERE spl.mismatch IS NOT NULL OR spl.sync_status = 'failed' ORDER BY sp.name`, nil, func(r *sql.Rows) {
		var pin, lk, mismatch, e string
		var slot int
		if r.Scan(&pin, &lk, &slot, &mismatch, &e) != nil {
			return
		}
		if mismatch != "" {
			add("danger", fmt.Sprintf("%s doesn't match on %s (slot %d)", pin, lk, slot), "Check locks found "+mismatch+"; re-write it from Static PINs.", "static-pins")
		} else {
			add("danger", fmt.Sprintf("%s couldn't be written to %s (slot %d)", pin, lk, slot), e, "static-pins")
		}
	})
	// Guest code writes that failed.
	each(`SELECT COALESCE(gp.event_summary, 'Guest'), ml.name, gpl.slot_number, COALESCE(gpl.error_message, '')
		FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id JOIN managed_locks ml ON ml.id = gpl.lock_id
		WHERE gpl.sync_status = 'failed'`, nil, func(r *sql.Rows) {
		var g, lk, e string
		var slot int
		if r.Scan(&g, &lk, &slot, &e) == nil {
			add("danger", fmt.Sprintf("%s's code isn't right on %s (slot %d)", g, lk, slot), e, "guests")
		}
	})
	// Slots waiting to be cleared.
	each(`SELECT ml.name, c.slot_number, c.status, COALESCE(c.last_error, '') FROM lock_slot_clears c JOIN managed_locks ml ON ml.id = c.lock_id`, nil, func(r *sql.Rows) {
		var lk, st, e string
		var slot int
		if r.Scan(&lk, &slot, &st, &e) != nil {
			return
		}
		sev, title := "warning", fmt.Sprintf("Slot %d on %s is waiting to be cleared", slot, lk)
		if st == "failed" {
			sev, title = "danger", fmt.Sprintf("Slot %d on %s couldn't be cleared", slot, lk)
		}
		add(sev, title, e, "slot-map")
	})
	// Guest codes with nowhere to go.
	if d.Calendars > 0 && guestLocks == 0 {
		add("warning", "No lock gets guest codes", "Turn on guest codes for a lock in Lock PIN Management.", "slot-map")
	}
	// A stay starting within a day (or under way) that isn't on every guest lock.
	for _, s := range []*DashStay{d.Current, d.Next} {
		if s == nil || guestLocks == 0 || s.ValidFrom.After(now.Add(24*time.Hour)) {
			continue
		}
		if s.LocksAssigned < guestLocks {
			add("danger", fmt.Sprintf("%s has no slot on %d of %d locks", s.Name, guestLocks-s.LocksAssigned, guestLocks),
				"No free slot in the guest range; free one in Lock PIN Management.", "slot-map")
		} else if !s.ValidFrom.After(now) && s.LocksOn < guestLocks && now.Sub(s.ValidFrom) > 5*time.Minute {
			add("warning", fmt.Sprintf("%s's code is on %d of %d locks", s.Name, s.LocksOn, guestLocks), "", "guests")
		}
	}
	return out
}
