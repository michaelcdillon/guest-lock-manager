package lock

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWriteWarningTracksUnconfirmedWrites(t *testing.T) {
	m := &Manager{}
	if w := m.WriteWarning("L1"); w != "" {
		t.Fatalf("new lock has a warning: %q", w)
	}
	unconfirmed := fmt.Errorf("slot 22: %w", ErrUnconfirmed)
	m.noteWrite("L1", unconfirmed)
	m.noteWrite("L1", unconfirmed)
	if w := m.WriteWarning("L1"); !strings.Contains(w, "2 write(s)") {
		t.Errorf("after 2 unconfirmed writes: %q", w)
	}
	// Other failures (a lock that refused a code) say nothing about the
	// lock answering, and other locks are unaffected.
	m.noteWrite("L1", errors.New("lock rejected the code"))
	if w := m.WriteWarning("L1"); !strings.Contains(w, "2 write(s)") {
		t.Errorf("a rejected write changed the count: %q", w)
	}
	if w := m.WriteWarning("L2"); w != "" {
		t.Errorf("other lock has a warning: %q", w)
	}
	// A confirmed write clears it.
	m.noteWrite("L1", nil)
	if w := m.WriteWarning("L1"); w != "" {
		t.Errorf("confirmed write left a warning: %q", w)
	}
}
