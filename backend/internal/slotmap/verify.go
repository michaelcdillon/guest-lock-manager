package slotmap

import (
	"context"
	"fmt"
	"log"
	"strings"
)

// VerifyResult is what a static PIN refresh found on one lock.
type VerifyResult struct {
	LockID   string `json:"lock_id"`
	LockName string `json:"lock_name"`
	Slot     int    `json:"slot_number"`
	// Result: ok, empty_ok (correctly empty outside the schedule), hidden (slot holds a code the lock won't show), missing,
	// different, should_be_empty, not_written, unreadable.
	Result string `json:"result"`
	Detail string `json:"detail"`
	// Mismatch is true when the lock is now marked for a re-write.
	Mismatch bool `json:"mismatch"`
}

// VerifyStaticPIN reads each of a static PIN's slots back from its locks
// (this wakes them) and records any lock that doesn't hold what was written.
func (s *Service) VerifyStaticPIN(ctx context.Context, pinID string) ([]VerifyResult, error) {
	var code string
	if err := s.db.QueryRowContext(ctx, `SELECT pin_code FROM static_pins WHERE id = ?`, pinID).Scan(&code); err != nil {
		return nil, fmt.Errorf("static PIN not found")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT spl.lock_id, COALESCE(ml.name, spl.lock_id), spl.slot_number, COALESCE(spl.applied_state, '')
		FROM static_pin_locks spl LEFT JOIN managed_locks ml ON ml.id = spl.lock_id
		WHERE spl.static_pin_id = ? AND spl.removing = 0 ORDER BY ml.name`, pinID)
	if err != nil {
		return nil, err
	}
	type asg struct {
		lockID, name, applied string
		slot                  int
	}
	var list []asg
	for rows.Next() {
		var a asg
		if rows.Scan(&a.lockID, &a.name, &a.slot, &a.applied) == nil {
			list = append(list, a)
		}
	}
	rows.Close()

	out := []VerifyResult{}
	for _, a := range list {
		r := VerifyResult{LockID: a.lockID, LockName: a.name, Slot: a.slot}
		op := strings.SplitN(a.applied, ":", 2)[0]
		sl, answered, err := s.locks.ReadSlot(ctx, a.lockID, a.slot)
		switch {
		case err != nil:
			r.Result, r.Detail = "unreadable", "Couldn't read the slot: "+err.Error()
		case !answered:
			r.Result, r.Detail = "unreadable", "The lock didn't answer; try again (battery locks can be slow to wake)"
		case op != "set" && op != "clear":
			r.Result, r.Detail = "not_written", "Not written to this lock yet"
		case op == "set" && !sl.InUse():
			r.Result, r.Detail = "missing", fmt.Sprintf("Slot %d is empty on the lock", a.slot)
		case op == "set" && sl.Masked():
			r.Result, r.Detail = "hidden", fmt.Sprintf("Slot %d holds a code (this lock hides codes, so it can't confirm which)", a.slot)
		case op == "set" && sl.Code == code:
			r.Result, r.Detail = "ok", fmt.Sprintf("Slot %d holds this PIN", a.slot)
		case op == "set":
			r.Result, r.Detail = "different", fmt.Sprintf("Slot %d holds a different code", a.slot)
		case sl.InUse():
			r.Result, r.Detail = "should_be_empty", fmt.Sprintf("Slot %d should be empty (the PIN is outside its schedule) but holds a code", a.slot)
		default:
			r.Result, r.Detail = "empty_ok", fmt.Sprintf("Slot %d is empty, as expected: the PIN is outside its schedule", a.slot)
		}
		switch r.Result {
		case "missing", "different", "should_be_empty":
			r.Mismatch = true
			if s.notifier != nil {
				var name string
				_ = s.db.QueryRowContext(ctx, `SELECT name FROM static_pins WHERE id = ?`, pinID).Scan(&name)
				s.notifier.Failure("Static PIN mismatch", fmt.Sprintf("Static PIN %q on %s: %s. Re-write it from the Static PINs page.", name, a.name, r.Detail))
			}
			_, err = s.db.ExecContext(ctx, `UPDATE static_pin_locks SET mismatch = ?, sync_status = 'failed', last_error = ?
				WHERE static_pin_id = ? AND lock_id = ?`, r.Detail, "Refresh: "+r.Detail, pinID, a.lockID)
		case "ok", "hidden", "empty_ok":
			_, err = s.db.ExecContext(ctx, `UPDATE static_pin_locks SET mismatch = NULL, sync_status = 'synced', last_error = NULL,
				last_synced_at = CURRENT_TIMESTAMP WHERE static_pin_id = ? AND lock_id = ?`, pinID, a.lockID)
		}
		if err != nil {
			log.Printf("Verify static PIN %s on %s: %v", pinID, a.lockID, err)
		}
		log.Printf("Verify static PIN %s on %s slot %d: %s", pinID, a.name, a.slot, r.Result)
		out = append(out, r)
	}
	return out, nil
}

// RewriteStatic clears a refresh mismatch and has the scheduler write the
// slot again (overwriting whatever is there, as the user confirmed).
func (s *Service) RewriteStatic(ctx context.Context, pinID, lockID string) error {
	s.locks.ResetWriteBackoff(lockID)
	var slot int
	var applied, code string
	err := s.db.QueryRowContext(ctx, `
		SELECT spl.slot_number, COALESCE(spl.applied_state, ''), sp.pin_code
		FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id
		WHERE spl.static_pin_id = ? AND spl.lock_id = ?`, pinID, lockID).Scan(&slot, &applied, &code)
	if err != nil {
		return fmt.Errorf("assignment not found")
	}
	// Forget what was written so the scheduler writes again. When the slot
	// should be empty, record it as set so the scheduler clears it.
	newApplied := ""
	if strings.HasPrefix(applied, "clear:") {
		newApplied = fmt.Sprintf("set:%d:%s", slot, code)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE static_pin_locks SET mismatch = NULL, applied_state = NULLIF(?, ''),
		overwrite_ok = 1, sync_status = 'pending', last_error = NULL
		WHERE static_pin_id = ? AND lock_id = ?`, newApplied, pinID, lockID); err != nil {
		return err
	}
	log.Printf("Static PIN %s: re-write on lock %s slot %d requested", pinID, lockID, slot)
	if s.sync != nil {
		s.sync.ForceEvaluate()
	}
	return nil
}

// GuestOnLock is a guest code currently assigned to a lock.
type GuestOnLock struct {
	GuestPINID string `json:"guest_pin_id"`
	Name       string `json:"name"`
	Slot       int    `json:"slot_number"`
}

// GuestAssigner assigns existing guests to a lock that was opted in.
type GuestAssigner interface {
	AssignExistingGuests(ctx context.Context, lockID string) (int, error)
}

// SetGuestEnabled turns calendar guest codes on or off for a lock. Off
// clears the lock's guest codes now; on assigns current and upcoming guests.
func (s *Service) SetGuestEnabled(ctx context.Context, lockID string, enabled bool, assigner GuestAssigner) (removed []GuestOnLock, added int, err error) {
	res, err := s.db.ExecContext(ctx, `UPDATE managed_locks SET guest_enabled = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, enabled, lockID)
	if err != nil {
		return nil, 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, 0, fmt.Errorf("lock not found")
	}
	if enabled {
		if assigner != nil {
			added, err = assigner.AssignExistingGuests(ctx, lockID)
		}
		return nil, added, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT gpl.guest_pin_id, COALESCE(gp.event_summary, ''), gpl.slot_number, gpl.sync_status, gp.status
		FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		WHERE gpl.lock_id = ? AND gpl.sync_status != 'removed'`, lockID)
	if err != nil {
		return nil, 0, err
	}
	type row struct {
		g              GuestOnLock
		sync, pinState string
	}
	var list []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.g.GuestPINID, &r.g.Name, &r.g.Slot, &r.sync, &r.pinState) == nil {
			list = append(list, r)
		}
	}
	rows.Close()
	removed = []GuestOnLock{}
	for _, r := range list {
		// The code may be on the lock unless the guest isn't active yet and
		// it was never written: clear the slot through the slot-clear queue
		// (retried, shown on Lock PIN Management) and drop the assignment.
		written := !(r.pinState != "active" && r.sync == "pending")
		if written {
			if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO lock_slot_clears (lock_id, slot_number, status) VALUES (?, ?, 'pending')`,
				lockID, r.g.Slot); err != nil {
				return removed, 0, err
			}
			removed = append(removed, r.g)
		}
		_, _ = s.db.ExecContext(ctx, `DELETE FROM guest_pin_locks WHERE guest_pin_id = ? AND lock_id = ?`, r.g.GuestPINID, lockID)
	}
	log.Printf("Guest codes turned off for lock %s: clearing %d slot(s)", lockID, len(removed))
	go s.ProcessClears(context.Background())
	return removed, 0, nil
}
