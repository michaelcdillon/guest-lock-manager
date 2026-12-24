package calendar

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// feed serves an iCal feed whose events can be changed between syncs.
type feed struct {
	mu     sync.Mutex
	events []string
}

func (f *feed) set(ev ...string) { f.mu.Lock(); f.events = ev; f.mu.Unlock() }
func (f *feed) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fmt.Fprint(w, "BEGIN:VCALENDAR\r\n"+strings.Join(f.events, "")+"END:VCALENDAR\r\n")
}

func booking(uid string, in, out time.Time) string {
	return fmt.Sprintf("BEGIN:VEVENT\r\nDTSTART;VALUE=DATE:%s\r\nDTEND;VALUE=DATE:%s\r\nUID:%s\r\nSUMMARY:%s\r\n"+
		"DESCRIPTION:Reservation URL: https://www.airbnb.com/hosting/reservations/details/HM%s0000\\nPhone Number (Last 4 Digits): 55%02d\r\nEND:VEVENT\r\n",
		in.Format("20060102"), out.Format("20060102"), uid, uid, uid, in.Day())
}

func TestSyncTimesAndCancellation(t *testing.T) {
	ctx := context.Background()
	db, err := storage.NewDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO managed_locks (id, entity_id, name, protocol, total_slots, pin_length, pin_length_source, guest_enabled)
		VALUES ('L1', 'lock.front', 'Front', 'zwave', 30, 6, 'config', 1)`); err != nil {
		t.Fatal(err)
	}

	f := &feed{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	day := time.Now().AddDate(0, 0, 10)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	// Same-day turnover: A leaves the day B arrives.
	f.set(booking("A", day, day.AddDate(0, 0, 3)), booking("B", day.AddDate(0, 0, 3), day.AddDate(0, 0, 5)),
		strings.Replace(booking("X", day.AddDate(0, 0, 6), day.AddDate(0, 0, 8)), "SUMMARY:X", "SUMMARY:Airbnb (Not available)", 1))

	calRepo := storage.NewCalendarRepository(db)
	cal := &models.CalendarSubscription{Name: "Airbnb", URL: srv.URL, SyncIntervalMin: 15, Enabled: true}
	if err := calRepo.Create(ctx, cal); err != nil {
		t.Fatal(err)
	}
	guests := storage.NewGuestPINRepository(db)
	s := NewSyncService(db, calRepo, guests, storage.NewLockRepository(db), "15:00", "11:00")
	changed := 0
	s.SetOnChange(func() { changed++ })

	if _, err := s.SyncCalendar(ctx, cal.ID); err != nil {
		t.Fatal(err)
	}
	a, _ := guests.GetByEventUID(ctx, cal.ID, "A")
	b, _ := guests.GetByEventUID(ctx, cal.ID, "B")
	if a == nil || b == nil {
		t.Fatal("bookings not created")
	}
	if x, _ := guests.GetByEventUID(ctx, cal.ID, "X"); x != nil {
		t.Error("blocked dates became a guest PIN")
	}
	if want := fmt.Sprintf("%02d55%02d", day.Day(), day.Day()); a.PINCode != want {
		t.Errorf("A's phone code = %q, want check-in day + phone last 4 %q", a.PINCode, want)
	}
	var conf string
	_ = db.QueryRow(`SELECT COALESCE(confirmation_code, '') FROM guest_pins WHERE id = ?`, a.ID).Scan(&conf)
	if conf != "HMA0000" {
		t.Errorf("confirmation code %q", conf)
	}
	if len(a.PINCode) != 6 || a.PINCode == b.PINCode {
		t.Errorf("codes %q %q: want 6 digits and different", a.PINCode, b.PINCode)
	}
	if got := a.ValidFrom.In(time.Local).Format("2006-01-02 15:04"); got != day.Format("2006-01-02")+" 15:00" {
		t.Errorf("A starts %s", got)
	}
	var slots int
	if _, err := s.AssignUpcoming(ctx); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM guest_pin_locks WHERE lock_id = 'L1'`).Scan(&slots)
	if slots != 0 {
		t.Errorf("bookings 10 days out got %d slots; want none until a day before", slots)
	}

	// B can't check in before A checks out (11:00) ...
	if _, err := s.SetStayTimes(ctx, b.ID, "10:00", ""); err == nil || !strings.Contains(err.Error(), "A checks out") {
		t.Errorf("early check-in over A's stay: err = %v", err)
	}
	// ... but 11:30 is fine.
	if _, err := s.SetStayTimes(ctx, b.ID, "11:30", ""); err != nil {
		t.Fatalf("early check-in 11:30: %v", err)
	}
	// Now A can't stay past 11:30.
	if _, err := s.SetStayTimes(ctx, a.ID, "", "12:00"); err == nil || !strings.Contains(err.Error(), "B checks in") {
		t.Errorf("late checkout over B's early check-in: err = %v", err)
	}
	if _, err := s.SetStayTimes(ctx, a.ID, "", "11:30"); err != nil {
		t.Errorf("late checkout up to B's check-in: %v", err)
	}
	if changed < 2 {
		t.Errorf("change hook ran %d times, want at least 2", changed)
	}

	// A re-sync keeps the times.
	if _, err := s.SyncCalendar(ctx, cal.ID); err != nil {
		t.Fatal(err)
	}
	b, _ = guests.GetByEventUID(ctx, cal.ID, "B")
	if b.EarlyCheckin == nil || *b.EarlyCheckin != "11:30" || b.ValidFrom.In(time.Local).Format("15:04") != "11:30" {
		t.Errorf("early check-in lost on re-sync: %v %v", b.EarlyCheckin, b.ValidFrom)
	}

	// An empty feed doesn't cancel everything.
	f.set()
	_, _ = s.SyncCalendar(ctx, cal.ID)
	b, _ = guests.GetByEventUID(ctx, cal.ID, "B")
	if b.Cancelled {
		t.Error("empty feed cancelled bookings")
	}

	// B disappears: cancelled; A stays.
	f.set(booking("A", day, day.AddDate(0, 0, 3)))
	_, _ = s.SyncCalendar(ctx, cal.ID)
	a, _ = guests.GetByEventUID(ctx, cal.ID, "A")
	b, _ = guests.GetByEventUID(ctx, cal.ID, "B")
	if !b.Cancelled || b.Status != models.PINStatusExpired || a.Cancelled {
		t.Errorf("after B removed: A cancelled=%v, B cancelled=%v status=%s", a.Cancelled, b.Cancelled, b.Status)
	}

	// Switching the calendar to dates re-codes A (not started).
	if err := s.SetCodeMethod(ctx, cal.ID, CodeMethodDates); err != nil {
		t.Fatal(err)
	}
	_, _ = s.SyncCalendar(ctx, cal.ID)
	a, _ = guests.GetByEventUID(ctx, cal.ID, "A")
	if want := fmt.Sprintf("%02d%02d%02d", int(day.Month()), day.Day(), day.AddDate(0, 0, 3).Day()); a.PINCode != want {
		t.Errorf("after switching to dates A = %q, want %q", a.PINCode, want)
	}

	// Regenerate gives a different 6-digit code kept across syncs.
	old := a.PINCode
	a2, err := s.Regenerate(ctx, a.ID)
	if err != nil || a2.PINCode == old || len(a2.PINCode) != 6 {
		t.Fatalf("regenerate: %v %q", err, a2.PINCode)
	}
	_, _ = s.SyncCalendar(ctx, cal.ID)
	a, _ = guests.GetByEventUID(ctx, cal.ID, "A")
	if a.PINCode != a2.PINCode {
		t.Error("sync replaced the regenerated code")
	}
	// ... even after the method changes again.
	_ = s.SetCodeMethod(ctx, cal.ID, CodeMethodRandom)
	_, _ = s.SyncCalendar(ctx, cal.ID)
	a, _ = guests.GetByEventUID(ctx, cal.ID, "A")
	if a.PINCode != a2.PINCode {
		t.Error("method change replaced a code set by hand")
	}
}

// A guest range change moves upcoming stays whose slots weren't written yet;
// a slot that already holds a code stays put.
func TestGuestRangeChangeMovesUnwrittenSlots(t *testing.T) {
	ctx := context.Background()
	db, err := storage.NewDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO managed_locks (id, entity_id, name, protocol, total_slots, pin_length, pin_length_source, guest_enabled)
		VALUES ('L1', 'lock.front', 'Front', 'zwave', 30, 6, 'config', 1)`); err != nil {
		t.Fatal(err)
	}
	f := &feed{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	day := time.Now().AddDate(0, 0, 10)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	f.set(booking("A", day, day.AddDate(0, 0, 2)), booking("B", day.AddDate(0, 0, 3), day.AddDate(0, 0, 5)))

	calRepo := storage.NewCalendarRepository(db)
	cal := &models.CalendarSubscription{Name: "Airbnb", URL: srv.URL, SyncIntervalMin: 15, Enabled: true}
	if err := calRepo.Create(ctx, cal); err != nil {
		t.Fatal(err)
	}
	guests := storage.NewGuestPINRepository(db)
	s := NewSyncService(db, calRepo, guests, storage.NewLockRepository(db), "15:00", "11:00")
	if _, err := s.SyncCalendar(ctx, cal.ID); err != nil {
		t.Fatal(err)
	}
	a, _ := guests.GetByEventUID(ctx, cal.ID, "A")
	b, _ := guests.GetByEventUID(ctx, cal.ID, "B")
	if a == nil || b == nil {
		t.Fatal("bookings not created")
	}
	// Both stays start within the slot lead time but haven't started.
	if _, err := db.Exec(`UPDATE guest_pins SET valid_from = ?, status = 'pending'`, time.Now().Add(time.Hour).UTC()); err != nil {
		t.Fatal(err)
	}
	slotOf := func(id string) int {
		var n int
		_ = db.QueryRow(`SELECT slot_number FROM guest_pin_locks WHERE guest_pin_id = ? AND lock_id = 'L1' AND sync_status != 'removed'`, id).Scan(&n)
		return n
	}

	if err := storage.SaveGuestRange(ctx, db, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AssignUpcoming(ctx); err != nil {
		t.Fatal(err)
	}
	if slotOf(a.ID) != 1 || slotOf(b.ID) != 2 {
		t.Fatalf("initial slots A=%d B=%d, want 1 and 2", slotOf(a.ID), slotOf(b.ID))
	}
	// B's code is already on the lock.
	if _, err := db.Exec(`UPDATE guest_pin_locks SET applied_code = '123456', sync_status = 'synced' WHERE guest_pin_id = ?`, b.ID); err != nil {
		t.Fatal(err)
	}

	if err := storage.SaveGuestRange(ctx, db, 21, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AssignUpcoming(ctx); err != nil {
		t.Fatal(err)
	}
	if got := slotOf(a.ID); got != 21 {
		t.Errorf("unwritten stay A is in slot %d after the range change, want 21", got)
	}
	if got := slotOf(b.ID); got != 2 {
		t.Errorf("written stay B moved to slot %d, want it to stay in 2", got)
	}
}
