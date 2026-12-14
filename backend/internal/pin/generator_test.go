package pin

import (
	"testing"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage/models"
)

func event(desc string) models.CalendarEvent {
	return models.CalendarEvent{
		UID:         "uid-1",
		Description: desc,
		Start:       time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
		End:         time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
	}
}

func TestGenerateMatchesFixedLockLength(t *testing.T) {
	for _, n := range []int{4, 5, 6, 7, 8} {
		g := NewGenerator(n, n)
		for _, desc := range []string{"Last 4 Digits: 4567", "Reservation HM123", ""} {
			r := g.GenerateFromEvent(event(desc), "")
			if len(r.PINCode) != n {
				t.Errorf("length %d, desc %q: got %q (%s)", n, desc, r.PINCode, r.Method)
			}
		}
	}
}

func TestPhoneLast4OnlyWhenFourDigitsAllowed(t *testing.T) {
	r := NewGenerator(4, 6).GenerateFromEvent(event("Last 4 Digits: 4567"), "")
	if r.PINCode != "4567" || r.Method != models.GenerationMethodPhoneLast4 {
		t.Errorf("4-6 digits: got %q (%s), want phone last 4", r.PINCode, r.Method)
	}
	r = NewGenerator(6, 6).GenerateFromEvent(event("Last 4 Digits: 4567"), "")
	if r.Method == models.GenerationMethodPhoneLast4 {
		t.Errorf("6-digit lock: phone last 4 must not be used, got %q", r.PINCode)
	}
}

func TestCustomPINMustFitLength(t *testing.T) {
	r := NewGenerator(6, 6).GenerateFromEvent(event(""), "1234")
	if r.Method == models.GenerationMethodCustom {
		t.Errorf("a 4-digit custom PIN must not be used for a 6-digit lock")
	}
}
