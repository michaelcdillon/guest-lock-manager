package slotmap

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/storage"
)

// ProcessClears queues a clear for every pending lock_slot_clears row. Each
// clear is read back by the Z-Wave client; on success the row is deleted, on
// failure it is kept as 'failed' with the error.
func (s *Service) ProcessClears(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `SELECT lock_id, slot_number FROM lock_slot_clears WHERE status = 'pending'`)
	if err != nil {
		log.Printf("slotmap: reading pending clears: %v", err)
		return
	}
	type ref struct {
		lockID string
		slot   int
	}
	var todo []ref
	for rows.Next() {
		var r ref
		if rows.Scan(&r.lockID, &r.slot) == nil {
			todo = append(todo, r)
		}
	}
	rows.Close()

	for _, r := range todo {
		key := fmt.Sprintf("%s|%d", r.lockID, r.slot)
		s.clearMu.Lock()
		busy := s.clearing[key]
		s.clearing[key] = true
		s.clearMu.Unlock()
		if busy {
			continue
		}
		r := r
		s.locks.Queue(lock.PINOperation{
			LockID: r.lockID, SlotNumber: r.slot, Operation: "clear",
			Done: func(err error) {
				ctx := context.Background()
				if err != nil {
					log.Printf("slotmap: clearing slot %d on lock %s failed: %v", r.slot, r.lockID, err)
					_, _ = s.db.ExecContext(ctx, `UPDATE lock_slot_clears SET status = 'failed', last_error = ? WHERE lock_id = ? AND slot_number = ?`, err.Error(), r.lockID, r.slot)
					if s.notifier != nil {
						var name string
						_ = s.db.QueryRowContext(ctx, `SELECT name FROM managed_locks WHERE id = ?`, r.lockID).Scan(&name)
						s.notifier.Failure("Lock slot not cleared", fmt.Sprintf("Slot %d on %s couldn't be cleared (%v). Retry it on Lock PIN Management.", r.slot, name, err))
					}
				} else {
					log.Printf("slotmap: cleared slot %d on lock %s", r.slot, r.lockID)
					_, _ = s.db.ExecContext(ctx, `DELETE FROM lock_slot_clears WHERE lock_id = ? AND slot_number = ?`, r.lockID, r.slot)
				}
				s.clearMu.Lock()
				delete(s.clearing, key)
				s.clearMu.Unlock()
				if s.sync != nil {
					// A static PIN may be waiting for this slot.
					s.sync.ForceEvaluate()
				}
			},
		})
	}
}

// RetryClear puts a failed clear back in the queue.
func (s *Service) RetryClear(ctx context.Context, lockID string, slot int) error {
	s.locks.ResetWriteBackoff(lockID)
	res, err := s.db.ExecContext(ctx, `UPDATE lock_slot_clears SET status = 'pending', last_error = NULL WHERE lock_id = ? AND slot_number = ? AND status = 'failed'`, lockID, slot)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no failed clear for that slot")
	}
	go s.ProcessClears(context.Background())
	return nil
}

// CancelClear forgets a failed clear (the code stays on the lock).
func (s *Service) CancelClear(ctx context.Context, lockID string, slot int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM lock_slot_clears WHERE lock_id = ? AND slot_number = ? AND status = 'failed'`, lockID, slot)
	return err
}

// ChangePinLength writes a lock's user code length setting. Schlage/Allegion
// locks delete every user code when it changes, so afterwards the add-on
// forgets what it had written to that lock, re-reads every slot, and then
// lets the schedulers write their PINs again (at the new length).
//
// confirm must equal the lock's name: the caller has acknowledged that every
// code on the lock is deleted.
func (s *Service) ChangePinLength(ctx context.Context, lockID string, length int, confirm string) (int, error) {
	if length < 4 || length > 8 {
		return 0, fmt.Errorf("PIN length must be 4-8 digits")
	}
	var name string
	if err := s.db.QueryRowContext(ctx, `SELECT name FROM managed_locks WHERE id = ?`, lockID).Scan(&name); err != nil {
		return 0, fmt.Errorf("lock not found")
	}
	if strings.TrimSpace(confirm) != name {
		return 0, fmt.Errorf("type the lock's name (%s) to confirm that every code on it will be deleted", name)
	}
	if sc := s.scanStatus(lockID); sc != nil && sc.Running {
		return 0, fmt.Errorf("a scan of this lock is running; wait for it to finish")
	}

	log.Printf("slotmap: changing PIN length of %s to %d (deletes every code on the lock)", name, length)
	got, err := s.locks.SetPinLength(ctx, lockID, length)
	if err != nil {
		return 0, err
	}
	if got != length {
		return got, fmt.Errorf("the lock reports a PIN length of %d after the change", got)
	}

	// The lock no longer holds any code we wrote.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return got, err
	}
	defer tx.Rollback()
	stmts := []string{
		`UPDATE managed_locks SET pin_length = ?, pin_length_source = 'config', updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		`UPDATE static_pin_locks SET applied_state = NULL, sync_status = 'pending', last_error = NULL WHERE lock_id = ?`,
		`UPDATE guest_pin_locks SET sync_status = 'pending' WHERE lock_id = ? AND sync_status != 'removed'`,
		`DELETE FROM lock_slot_clears WHERE lock_id = ?`,
	}
	if _, err := tx.ExecContext(ctx, stmts[0], length, lockID); err != nil {
		return got, err
	}
	for _, q := range stmts[1:] {
		if _, err := tx.ExecContext(ctx, q, lockID); err != nil {
			return got, err
		}
	}
	// Static PINs being removed from this lock are gone already.
	if _, err := tx.ExecContext(ctx, `DELETE FROM static_pin_locks WHERE lock_id = ? AND removing = 1`, lockID); err != nil {
		return got, err
	}
	if err := tx.Commit(); err != nil {
		return got, err
	}

	// Z-Wave JS still caches the old codes: re-read every slot, then let the
	// schedulers write again.
	if _, err := s.startScan(ctx, lockID, true, func() {
		if s.sync != nil {
			s.sync.ForceEvaluate()
		}
	}); err != nil {
		log.Printf("slotmap: re-reading %s after the length change: %v", name, err)
	}
	return got, nil
}

// SlotSuggestion is a suggested static PIN slot on one lock.
type SlotSuggestion struct {
	LockID string `json:"lock_id"`
	// Slot is 0 when no slot outside the guest range is free.
	Slot int `json:"slot"`
	// Current is true when the PIN already uses this slot on the lock.
	Current bool   `json:"current"`
	Note    string `json:"note,omitempty"`
	// Taken lists the slots outside the guest range that are not free, with why.
	Taken map[int]string `json:"taken"`
}

// SuggestStaticSlots suggests, for each lock, the lowest free slot outside
// the guest range for a static PIN (pinID may be empty for a new PIN).
func (s *Service) SuggestStaticSlots(ctx context.Context, lockIDs []string, pinID string) ([]SlotSuggestion, error) {
	rng := storage.LoadGuestRange(ctx, s.db)
	states, errs := s.locks.UserCodeStates(ctx, lockIDs, nil)
	out := []SlotSuggestion{}
	for _, id := range lockIDs {
		sg := SlotSuggestion{LockID: id, Taken: map[int]string{}}
		var total int
		if err := s.db.QueryRowContext(ctx, `SELECT total_slots FROM managed_locks WHERE id = ?`, id).Scan(&total); err != nil {
			sg.Note = "Lock not found"
			out = append(out, sg)
			continue
		}
		take := func(q, why string, args ...any) {
			rows, err := s.db.QueryContext(ctx, q, args...)
			if err != nil {
				return
			}
			defer rows.Close()
			for rows.Next() {
				var n int
				var name string
				if rows.Scan(&n, &name) == nil {
					if _, ok := sg.Taken[n]; !ok {
						sg.Taken[n] = fmt.Sprintf(why, name)
					}
				}
			}
		}
		if pinID != "" {
			var cur int
			if s.db.QueryRowContext(ctx, `SELECT slot_number FROM static_pin_locks WHERE static_pin_id = ? AND lock_id = ? AND removing = 0`, pinID, id).Scan(&cur) == nil {
				sg.Slot, sg.Current = cur, true
			}
		}
		take(`SELECT spl.slot_number, sp.name FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id
			WHERE spl.lock_id = ? AND spl.static_pin_id != ?`, "static PIN %s", id, pinID)
		take(`SELECT gpl.slot_number, COALESCE(gp.event_summary, '') FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
			WHERE gpl.lock_id = ? AND gpl.sync_status != 'removed'`, "guest %s", id)
		take(`SELECT slot_number, COALESCE(note, '') FROM lock_slot_reservations WHERE lock_id = ?`, "reserved %s", id)
		take(`SELECT slot_number, '' FROM lock_slot_clears WHERE lock_id = ?`, "being cleared%s", id)
		if st := states[id]; st != nil {
			for n, sl := range st.Slots {
				if _, ok := sg.Taken[n]; !ok && sl.InUse() {
					sg.Taken[n] = "a code on the lock the add-on doesn't manage"
				}
			}
		} else if err := errs[id]; err != nil {
			sg.Note = "Couldn't read the lock's codes, so a suggested slot may hold an unknown code: " + err.Error()
		}
		gs, ge, inRange := rng.For(total)
		for n := range sg.Taken {
			if inRange && n >= gs && n <= ge {
				delete(sg.Taken, n)
			}
		}
		if !sg.Current {
			for n := 1; n <= total; n++ {
				if inRange && n >= gs && n <= ge {
					continue
				}
				if _, t := sg.Taken[n]; !t {
					sg.Slot = n
					break
				}
			}
			if sg.Slot == 0 && sg.Note == "" {
				sg.Note = "No free slot outside the guest range"
			}
		}
		out = append(out, sg)
	}
	return out, nil
}
