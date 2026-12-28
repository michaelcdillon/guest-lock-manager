package lock

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBackoffDelay(t *testing.T) {
	want := []time.Duration{5 * time.Minute, 15 * time.Minute, 45 * time.Minute, 135 * time.Minute, 6 * time.Hour, 6 * time.Hour}
	for i, w := range want {
		if got := backoffDelay(i + 1); got != w {
			t.Errorf("backoffDelay(%d) = %s, want %s", i+1, got, w)
		}
	}
}

// A lock that doesn't confirm writes is paused as a whole, with growing
// pauses, so it isn't woken every time a scheduler re-queues a write.
func TestUnconfirmedWritesPauseTheLock(t *testing.T) {
	m := &Manager{}
	now := time.Now()
	if until, _ := m.pausedUntil("L1", 3, now); !until.IsZero() {
		t.Fatal("new lock is paused")
	}
	unconfirmed := fmt.Errorf("slot 3: %w", ErrUnconfirmed)

	m.noteWrite("L1", 3, unconfirmed)
	until, wholeLock := m.pausedUntil("L1", 7, now) // another slot on the same lock
	if until.IsZero() || !wholeLock {
		t.Fatal("unconfirmed write didn't pause the whole lock")
	}
	if d := until.Sub(now); d < 4*time.Minute || d > 6*time.Minute {
		t.Errorf("first pause %s, want ~5m", d)
	}
	if !strings.Contains(m.WriteWarning("L1"), "1 write(s)") {
		t.Errorf("warning: %q", m.WriteWarning("L1"))
	}
	if until, _ := m.pausedUntil("L2", 3, now); !until.IsZero() {
		t.Error("another lock is paused")
	}

	m.noteWrite("L1", 3, unconfirmed)
	until, _ = m.pausedUntil("L1", 3, now)
	if d := until.Sub(now); d < 14*time.Minute || d > 16*time.Minute {
		t.Errorf("second pause %s, want ~15m", d)
	}

	// A confirmed write (the probe after a pause) lifts it.
	m.noteWrite("L1", 3, nil)
	if until, _ := m.pausedUntil("L1", 3, now); !until.IsZero() {
		t.Error("confirmed write left the lock paused")
	}
	if w := m.WriteWarning("L1"); w != "" {
		t.Errorf("confirmed write left a warning: %q", w)
	}
}

// Other failures (the lock refused a code, Z-Wave JS unreachable) pause only
// that slot.
func TestOtherFailuresPauseOnlyTheSlot(t *testing.T) {
	m := &Manager{}
	now := time.Now()
	m.noteWrite("L1", 4, errors.New("lock rejected the code"))
	if until, wholeLock := m.pausedUntil("L1", 4, now); until.IsZero() || wholeLock {
		t.Error("failed slot isn't paused on its own")
	}
	if until, _ := m.pausedUntil("L1", 5, now); !until.IsZero() {
		t.Error("another slot is paused")
	}
	if m.WriteWarning("L1") != "" {
		t.Error("a refused code raised the not-confirming warning")
	}
}

func TestResetWriteBackoff(t *testing.T) {
	m := &Manager{}
	now := time.Now()
	m.noteWrite("L1", 3, ErrUnconfirmed)
	m.noteWrite("L1", 4, errors.New("refused"))
	m.noteWrite("L10", 4, errors.New("refused")) // prefix of another lock id
	m.ResetWriteBackoff("L1")
	if until, _ := m.pausedUntil("L1", 4, now); !until.IsZero() {
		t.Error("reset left L1 paused")
	}
	if until, _ := m.pausedUntil("L10", 4, now); until.IsZero() {
		t.Error("reset of L1 also reset L10")
	}
}
