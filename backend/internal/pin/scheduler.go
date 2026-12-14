package pin

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
	"github.com/guest-lock-manager/backend/internal/websocket"
	"github.com/robfig/cron/v3"
)

// StatusScheduler keeps guest PINs' statuses and the codes on the locks in
// step with each stay's window. Every pass it works out, for every lock slot
// a guest PIN is assigned to, which code should be there (the PIN's code
// while the stay is active, nothing otherwise) and queues a write or clear
// wherever that differs from the code last confirmed there (applied_code).
// That one rule covers check-in, checkout, early check-in / late checkout,
// code changes and cancelled bookings.
type StatusScheduler struct {
	cron         *cron.Cron
	guestPINRepo *storage.GuestPINRepository
	lockManager  *lock.Manager
	broadcaster  *websocket.EventBroadcaster

	mu       sync.Mutex // one pass at a time
	flightMu sync.Mutex
	inflight map[string]string    // pin|lock -> code being written ("" = clear)
	failedAt map[string]time.Time // pin|lock -> last failure, for backoff
	assign   func(ctx context.Context) (int, error)
}

// SetAssigner sets the function that gives bookings about to start their
// lock slots (run at the start of each pass).
func (s *StatusScheduler) SetAssigner(f func(ctx context.Context) (int, error)) { s.assign = f }

// failBackoff is how long a failed write waits before it is retried.
const failBackoff = 5 * time.Minute

// NewStatusScheduler creates a new PIN status scheduler.
func NewStatusScheduler(
	guestPINRepo *storage.GuestPINRepository,
	lockManager *lock.Manager,
	hub *websocket.Hub,
) *StatusScheduler {
	var broadcaster *websocket.EventBroadcaster
	if hub != nil {
		broadcaster = websocket.NewEventBroadcaster(hub)
	}
	return &StatusScheduler{
		cron:         cron.New(cron.WithSeconds()),
		guestPINRepo: guestPINRepo,
		lockManager:  lockManager,
		broadcaster:  broadcaster,
		inflight:     map[string]string{},
		failedAt:     map[string]time.Time{},
	}
}

// Start begins the PIN status scheduler.
func (s *StatusScheduler) Start() {
	log.Println("Starting guest PIN reconciler...")
	s.cron.AddFunc("@every 30s", s.Reconcile)
	s.cron.Start()
	go s.Reconcile()
}

// Stop gracefully shuts down the scheduler.
func (s *StatusScheduler) Stop() {
	ctx := s.cron.Stop()
	<-ctx.Done()
}

// Trigger runs a pass now (after a guest PIN changed).
func (s *StatusScheduler) Trigger() { go s.Reconcile() }

// statusFor is a guest PIN's status from its window.
func statusFor(cancelled bool, from, until, now time.Time) string {
	switch {
	case cancelled || !now.Before(until):
		return models.PINStatusExpired
	case !now.Before(from):
		return models.PINStatusActive
	}
	return models.PINStatusPending
}

// Reconcile updates statuses, then brings each lock slot in line.
func (s *StatusScheduler) Reconcile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	db := s.guestPINRepo.DB()
	now := time.Now()

	// 1. Statuses.
	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(event_summary, ''), status, cancelled, valid_from, valid_until
		FROM guest_pins WHERE status != 'expired' OR cancelled = 1`)
	if err != nil {
		log.Printf("Guest reconcile: %v", err)
		return
	}
	type change struct{ id, name, from, to string }
	var changes []change
	for rows.Next() {
		var id, name, status string
		var cancelled bool
		var from, until time.Time
		if rows.Scan(&id, &name, &status, &cancelled, &from, &until) != nil {
			continue
		}
		if want := statusFor(cancelled, from, until, now); want != status {
			changes = append(changes, change{id, name, status, want})
		}
	}
	rows.Close()
	for _, c := range changes {
		if err := s.guestPINRepo.UpdateStatus(ctx, c.id, c.to); err != nil {
			log.Printf("Guest PIN %s: status %s -> %s failed: %v", c.id, c.from, c.to, err)
			continue
		}
		log.Printf("Guest %q: %s -> %s", c.name, c.from, c.to)
		if s.broadcaster != nil {
			s.broadcaster.BroadcastPINStatusChanged(c.id, "guest", c.from, c.to, c.name)
		}
	}

	// 2. Slots for bookings about to start.
	if s.assign != nil {
		if _, err := s.assign(ctx); err != nil {
			log.Printf("Guest slot assignment: %v", err)
		}
	}

	// 3. Lock slots.
	rows, err = db.QueryContext(ctx, `
		SELECT gpl.guest_pin_id, gpl.lock_id, gpl.slot_number, gpl.sync_status, COALESCE(gpl.applied_code, ''),
		       gp.pin_code, gp.status, COALESCE(gp.event_summary, '')
		FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		WHERE gpl.sync_status != 'removed'`)
	if err != nil {
		log.Printf("Guest reconcile: %v", err)
		return
	}
	type slotRow struct {
		pinID, lockID, sync, applied, code, status, name string
		slot                                             int
	}
	var list []slotRow
	for rows.Next() {
		var r slotRow
		if rows.Scan(&r.pinID, &r.lockID, &r.slot, &r.sync, &r.applied, &r.code, &r.status, &r.name) == nil {
			list = append(list, r)
		}
	}
	rows.Close()

	for _, r := range list {
		want := ""
		if r.status == models.PINStatusActive {
			want = r.code
		}
		key := r.pinID + "|" + r.lockID
		if want == r.applied {
			switch {
			case want == "" && r.status == models.PINStatusExpired:
				// Nothing of ours is on the lock: the slot is free again.
				_, _ = db.ExecContext(ctx, `UPDATE guest_pin_locks SET sync_status = 'removed' WHERE guest_pin_id = ? AND lock_id = ?`, r.pinID, r.lockID)
			case want != "" && r.sync != models.LockSyncSynced:
				_, _ = db.ExecContext(ctx, `UPDATE guest_pin_locks SET sync_status = 'synced', error_message = NULL WHERE guest_pin_id = ? AND lock_id = ?`, r.pinID, r.lockID)
			}
			continue
		}

		s.flightMu.Lock()
		cur, busy := s.inflight[key]
		failed, hasFailed := s.failedAt[key]
		s.flightMu.Unlock()
		if busy && cur == want {
			continue
		}
		if hasFailed && r.sync == models.LockSyncFailed && time.Since(failed) < failBackoff {
			continue
		}

		op := lock.PINOperation{LockID: r.lockID, SlotNumber: r.slot, Operation: "clear", GuestPINID: r.pinID}
		if want != "" {
			op.Operation, op.PINCode = "set", want
		}
		s.flightMu.Lock()
		s.inflight[key] = want
		s.flightMu.Unlock()
		r, want, opName := r, want, op.Operation
		op.Done = func(err error) {
			s.flightMu.Lock()
			if s.inflight[key] == want {
				delete(s.inflight, key)
			}
			if err != nil {
				s.failedAt[key] = time.Now()
			} else {
				delete(s.failedAt, key)
			}
			s.flightMu.Unlock()
			ctx := context.Background()
			if err != nil {
				log.Printf("Guest %q: %s on lock %s slot %d failed (retry in %s): %v", r.name, opName, r.lockID, r.slot, failBackoff, err)
				_, _ = db.ExecContext(ctx, `UPDATE guest_pin_locks SET sync_status = 'failed', error_message = ? WHERE guest_pin_id = ? AND lock_id = ?`,
					err.Error(), r.pinID, r.lockID)
				return
			}
			status := models.LockSyncSynced
			if want == "" {
				status = models.LockSyncPending // waiting for the stay (or, once ended, marked removed next pass)
			}
			_, _ = db.ExecContext(ctx, `UPDATE guest_pin_locks SET applied_code = NULLIF(?, ''), sync_status = ?, error_message = NULL,
				last_synced_at = CURRENT_TIMESTAMP WHERE guest_pin_id = ? AND lock_id = ?`, want, status, r.pinID, r.lockID)
			s.Trigger()
		}
		log.Printf("Guest %q: queueing %s on lock %s slot %d", r.name, opName, r.lockID, r.slot)
		if r.sync != models.LockSyncFailed {
			_, _ = db.ExecContext(ctx, `UPDATE guest_pin_locks SET sync_status = 'pending' WHERE guest_pin_id = ? AND lock_id = ?`, r.pinID, r.lockID)
		}
		s.lockManager.Queue(op)
	}
}
