package handlers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// A booking cancelled on Airbnb (dropped from the feed, so the sync marks it
// cancelled) must not stay on the Guests page next to its rebooking.
func TestListGuestPinsHidesCancelled(t *testing.T) {
	ctx := context.Background()
	db, err := storage.NewDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	cal := &models.CalendarSubscription{Name: "Airbnb", URL: "http://x", SyncIntervalMin: 15, Enabled: true}
	if err := storage.NewCalendarRepository(db).Create(ctx, cal); err != nil {
		t.Fatal(err)
	}
	repo := storage.NewGuestPINRepository(db)
	in := time.Now().AddDate(0, 0, 5)
	mk := func(uid, code string, cancelled bool) {
		p := &models.GuestPIN{CalendarID: cal.ID, EventUID: uid, PINCode: code, GenerationMethod: "description_random",
			ValidFrom: in, ValidUntil: in.AddDate(0, 0, 2), Status: models.PINStatusPending,
			CheckinDate: in.Format("2006-01-02"), CheckoutDate: in.AddDate(0, 0, 2).Format("2006-01-02")}
		if err := repo.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		if cancelled {
			p.Cancelled, p.Status = true, models.PINStatusExpired
			if err := repo.Update(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("cancelled", "111111", true)
	mk("rebooked", "222222", false)

	list := func(query string) []GuestResponse {
		w := httptest.NewRecorder()
		ListGuestPins(db, nil)(w, httptest.NewRequest("GET", "/api/guest-pins"+query, nil))
		var out []GuestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %q: %v", w.Body.String(), err)
		}
		return out
	}
	if got := list(""); len(got) != 1 || got[0].Cancelled {
		t.Errorf("default list: got %d bookings (want only the live rebooking)", len(got))
	}
	if got := list("?scope=all"); len(got) != 2 {
		t.Errorf("scope=all: got %d bookings, want 2 (cancelled ones stay visible under Show past bookings)", len(got))
	}
}
