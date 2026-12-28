package lock

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"
)

// Locks are battery powered: every write, and every read-back that verifies
// it, wakes the radio. The schedulers re-queue a failed write on every pass
// (static PINs each minute, guest codes every 5 minutes), so without a limit
// a lock that stopped answering would be written and read several times a
// minute until its batteries die. All writes go through the Manager, which
// spaces out attempts to anything that keeps failing:
//
//   - A write the lock doesn't confirm (ErrUnconfirmed) pauses ALL writes and
//     reads to that lock: the lock as a whole isn't answering.
//   - Any other failure pauses only that slot (e.g. the lock refused a code).
//
// Each consecutive failure lengthens the pause: 5 min, 15 min, 45 min,
// 2h15, then every 6 h. When a pause ends a single write goes through as a
// probe; if it is confirmed the pause is lifted. A user asking to retry
// (refresh, retry, rewrite) lifts it at once.

// ErrWritesPaused means an operation wasn't sent because recent writes to the
// lock (or slot) failed and the next attempt isn't due yet.
var ErrWritesPaused = errors.New("not sent: recent writes failed")

const (
	backoffBase = 5 * time.Minute
	backoffMax  = 6 * time.Hour
)

type writeBackoff struct {
	fails int       // consecutive failures
	first time.Time // first failure in this run
	until time.Time // no attempt before this time
}

// backoffDelay is the pause after n consecutive failures.
func backoffDelay(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n; i++ {
		d *= 3
		if d >= backoffMax {
			return backoffMax
		}
	}
	return d
}

func lockKey(lockID string) string           { return lockID }
func slotKey(lockID string, slot int) string { return lockID + "|" + strconv.Itoa(slot) }

// pausedUntil reports when an operation on lockID's slot may next be sent
// (zero time if it may be sent now). slot 0 checks only the lock.
func (m *Manager) pausedUntil(lockID string, slot int, now time.Time) (time.Time, bool) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if b := m.backoff[lockKey(lockID)]; b != nil && now.Before(b.until) {
		return b.until, true
	}
	if slot > 0 {
		if b := m.backoff[slotKey(lockID, slot)]; b != nil && now.Before(b.until) {
			return b.until, false
		}
	}
	return time.Time{}, false
}

// noteWrite records the result of an operation that was sent to a lock.
func (m *Manager) noteWrite(lockID string, slot int, err error) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if m.backoff == nil {
		m.backoff = map[string]*writeBackoff{}
	}
	now := time.Now()
	bump := func(key, what string) {
		b := m.backoff[key]
		if b == nil {
			b = &writeBackoff{first: now}
			m.backoff[key] = b
		}
		b.fails++
		b.until = now.Add(backoffDelay(b.fails))
		log.Printf("Lock %s: %s failed %d time(s) in a row; not trying again until %s", lockID, what, b.fails, b.until.Local().Format("Jan 2 15:04"))
	}
	switch {
	case err == nil:
		delete(m.backoff, lockKey(lockID))
		delete(m.backoff, slotKey(lockID, slot))
	case errors.Is(err, ErrUnconfirmed):
		bump(lockKey(lockID), "confirming writes")
	default:
		bump(slotKey(lockID, slot), fmt.Sprintf("slot %d", slot))
	}
}

// ResetWriteBackoff lifts the pauses on a lock and its slots, for when the
// user asks to retry. The next write is sent at once.
func (m *Manager) ResetWriteBackoff(lockID string) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	for k := range m.backoff {
		if k == lockID || len(k) > len(lockID) && k[:len(lockID)+1] == lockID+"|" {
			delete(m.backoff, k)
		}
	}
}

// WriteWarning describes a lock that stopped confirming code changes, or ""
// when its last write was confirmed. A Z-Wave lock that has lost its secure
// (S0/S2) session still acknowledges writes but ignores them and never
// answers reads, so its codes and Z-Wave JS's cached values go stale.
func (m *Manager) WriteWarning(lockID string) string {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	b := m.backoff[lockKey(lockID)]
	if b == nil {
		return ""
	}
	return fmt.Sprintf("Not confirming code changes: %d write(s) in a row since %s got no answer when read back, so codes may not be on the lock and the slots shown may be out of date. To save its batteries, writes to this lock are paused until %s, then tried once. Try the code at the keypad; pulling the batteries for 30 seconds, or re-including the lock with security in Z-Wave JS, usually fixes it. Refreshing the lock retries at once.",
		b.fails, b.first.Local().Format("Jan 2 15:04"), b.until.Local().Format("Jan 2 15:04"))
}
