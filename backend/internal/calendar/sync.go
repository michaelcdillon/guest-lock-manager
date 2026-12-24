package calendar

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/pin"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// SyncService handles calendar synchronization and PIN generation.
type SyncService struct {
	db           *storage.DB
	calendarRepo *storage.CalendarRepository
	guestPINRepo *storage.GuestPINRepository
	lockRepo     *storage.LockRepository
	parser       *Parser
	checkinTime  string // Format: "15:04"
	checkoutTime string
	slots        SlotChecker
	// onChange is called after guest PINs change, so their codes are
	// written to or cleared from the locks promptly.
	onChange      func()
	notify        func(title, message string)
	notifyFailure func(title, message string)
	warned        map[string]bool
	warnMu        sync.Mutex
}

// SetNotifyFailure sets how problems (e.g. no free guest slot) are announced.
func (s *SyncService) SetNotifyFailure(f func(title, message string)) { s.notifyFailure = f }

// warnOnce reports whether key hasn't been warned about yet.
func (s *SyncService) warnOnce(key string) bool {
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	if s.warned[key] {
		return false
	}
	s.warned[key] = true
	return true
}

// SetOnChange sets the hook run after guest PINs change.
func (s *SyncService) SetOnChange(f func()) { s.onChange = f }

// SetNotify sets how guest code changes (e.g. early check-in) are announced.
func (s *SyncService) SetNotify(f func(title, message string)) { s.notify = f }

// Changed runs the guest PIN change hook (e.g. after a code was edited).
func (s *SyncService) Changed() { s.changed() }

func (s *SyncService) changed() {
	if s.onChange != nil {
		s.onChange()
	}
}

// SlotChecker reports which slots of a lock hold a code right now (from the
// Z-Wave JS cache). Optional; without it only the database is consulted.
type SlotChecker interface {
	SlotsInUse(ctx context.Context, lockID string) (map[int]bool, error)
}

// SetSlotChecker lets guest slot allocation see what is on the locks.
func (s *SyncService) SetSlotChecker(c SlotChecker) { s.slots = c }

// generatorFor returns a PIN generator for a guest PIN going to lockIDs, and
// the locks that may take it. Guests get one code for every lock: its length
// is the shortest PIN length known among all managed locks (see
// storage.LoadGuestPolicy); locks using another length are skipped. Without
// any known lock length, the Settings min/max PIN length applies.
func (s *SyncService) generatorFor(ctx context.Context, lockIDs []string) (*pin.Generator, []string) {
	policy, err := storage.LoadGuestPolicy(ctx, s.db)
	if err != nil {
		log.Printf("Guest PIN policy: %v; using Settings PIN length", err)
		minLen, maxLen := s.pinLengthSettings(ctx)
		return pin.NewGenerator(minLen, maxLen), lockIDs
	}
	var fits []string
	for _, id := range lockIDs {
		if e, ok := policy.Locks[id]; ok && !e.Guest {
			log.Printf("Guest PIN: skipping lock %s: %s", id, e.Reason)
			continue
		}
		fits = append(fits, id)
	}
	if policy.Length > 0 {
		return pin.NewGenerator(policy.Length, policy.Length), fits
	}
	minLen, maxLen := s.pinLengthSettings(ctx)
	return pin.NewGenerator(minLen, maxLen), fits
}

// pinLengthSettings reads the min/max guest PIN length from Settings.
func (s *SyncService) pinLengthSettings(ctx context.Context) (int, int) {
	var minStr, maxStr string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'min_pin_length'`).Scan(&minStr)
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'max_pin_length'`).Scan(&maxStr)
	return pin.ParsePINSettings(minStr, maxStr)
}

// allocateGuestSlot picks the first free slot in a lock's guest range: not
// held by a static PIN, a reservation or another current/upcoming guest, and
// (when the lock can be read) empty on the lock. Returns 0 if none is free.
func (s *SyncService) allocateGuestSlot(ctx context.Context, lockID, guestPINID string) (int, error) {
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT total_slots FROM managed_locks WHERE id = ?`, lockID).Scan(&total); err != nil {
		return 0, err
	}
	lo, hi, ok := storage.LoadGuestRange(ctx, s.db).For(total)
	if !ok {
		return 0, nil
	}

	used := map[int]bool{}
	collect := func(q string, args ...any) error {
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n int
			if rows.Scan(&n) == nil {
				used[n] = true
			}
		}
		return rows.Err()
	}
	if err := collect(`SELECT slot_number FROM static_pin_locks WHERE lock_id = ?`, lockID); err != nil {
		return 0, err
	}
	if err := collect(`SELECT slot_number FROM lock_slot_reservations WHERE lock_id = ?`, lockID); err != nil {
		return 0, err
	}
	if err := collect(`
		SELECT gpl.slot_number FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		WHERE gpl.lock_id = ? AND gpl.guest_pin_id != ? AND gpl.sync_status != 'removed'
		  AND (gp.status != 'expired' OR gpl.applied_code IS NOT NULL)`,
		lockID, guestPINID); err != nil {
		return 0, err
	}
	var onLock map[int]bool
	if s.slots != nil {
		if m, err := s.slots.SlotsInUse(ctx, lockID); err == nil {
			onLock = m
		}
	}
	for slot := lo; slot <= hi; slot++ {
		if !used[slot] && !onLock[slot] {
			return slot, nil
		}
	}
	return 0, nil
}

// NewSyncService creates a new calendar sync service.
func NewSyncService(
	db *storage.DB,
	calendarRepo *storage.CalendarRepository,
	guestPINRepo *storage.GuestPINRepository,
	lockRepo *storage.LockRepository,
	checkinTime, checkoutTime string,
) *SyncService {
	return &SyncService{
		db:           db,
		calendarRepo: calendarRepo,
		guestPINRepo: guestPINRepo,
		lockRepo:     lockRepo,
		parser:       NewParser(),
		checkinTime:  checkinTime,
		checkoutTime: checkoutTime,
	}
}

// SyncCalendar synchronizes a single calendar and returns the result.
func (s *SyncService) SyncCalendar(ctx context.Context, calendarID string) (*models.CalendarSyncResult, error) {
	// Get calendar details
	calendar, err := s.calendarRepo.GetByID(ctx, calendarID)
	if err != nil {
		return nil, fmt.Errorf("getting calendar: %w", err)
	}
	if calendar == nil {
		return nil, fmt.Errorf("calendar not found: %s", calendarID)
	}

	result := &models.CalendarSyncResult{
		CalendarID:   calendar.ID,
		CalendarName: calendar.Name,
		SyncedAt:     time.Now().UTC(),
	}

	// Update status to syncing
	if err := s.calendarRepo.UpdateSyncStatus(ctx, calendarID, models.SyncStatusSyncing, nil); err != nil {
		log.Printf("Failed to update sync status: %v", err)
	}

	// Fetch and parse the calendar
	events, err := s.parser.FetchAndParse(calendar.URL)
	if err != nil {
		errMsg := err.Error()
		s.calendarRepo.UpdateSyncStatus(ctx, calendarID, models.SyncStatusError, &errMsg)
		result.Error = err
		return result, err
	}

	result.EventsFound = len(events)

	// Filter to future events only
	now := time.Now().UTC()
	events = FilterFutureEvents(events, now)

	// Airbnb/VRBO feeds also list blocked dates ("Airbnb (Not available)",
	// "Blocked"): those aren't guests. Drop them, and any PINs made for them
	// that never reached a lock.
	var bookings []models.CalendarEvent
	for _, e := range events {
		if IsBlockedDates(e.Summary) {
			if res, err := s.db.ExecContext(ctx, `DELETE FROM guest_pins WHERE calendar_id = ? AND event_uid = ?
				AND NOT EXISTS (SELECT 1 FROM guest_pin_locks WHERE guest_pin_id = guest_pins.id AND applied_code IS NOT NULL)`,
				calendar.ID, e.UID); err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					log.Printf("Removed guest PIN made for blocked dates %q", e.Summary)
				}
			}
			continue
		}
		bookings = append(bookings, e)
	}
	events = bookings

	// Get locks assigned to this calendar
	// All calendars share one group of locks: every guest gets one code on
	// every managed lock that can take it (see generatorFor).
	var lockIDs []string
	if locks, err := s.lockRepo.List(ctx); err != nil {
		log.Printf("Failed to list locks: %v", err)
	} else {
		for _, l := range locks {
			lockIDs = append(lockIDs, l.ID)
		}
	}

	// Process each event
	for _, event := range events {
		created, updated, err := s.processEvent(ctx, calendar.ID, event, lockIDs)
		if err != nil {
			log.Printf("Error processing event %s: %v", event.UID, err)
			continue
		}
		if created {
			result.PINsCreated++
		} else if updated {
			result.PINsUpdated++
		}
	}

	// Mark expired PINs
	removed, err := s.markExpiredPINs(ctx, calendarID, events)
	if err != nil {
		log.Printf("Error marking expired PINs: %v", err)
	}
	result.PINsRemoved = removed

	// Update calendar status to success
	if err := s.calendarRepo.UpdateSyncStatus(ctx, calendarID, models.SyncStatusSuccess, nil); err != nil {
		log.Printf("Failed to update sync status: %v", err)
	}

	return result, nil
}

// localDate is the booking date of t in the add-on's time zone.
func localDate(t time.Time) string { return t.In(time.Local).Format("2006-01-02") }

// codeLength is the guest code length: the locks' shared length, else the
// Settings minimum.
func (s *SyncService) codeLength(ctx context.Context) int {
	if policy, err := storage.LoadGuestPolicy(ctx, s.db); err == nil && policy.Length > 0 {
		return policy.Length
	}
	min, _ := s.pinLengthSettings(ctx)
	if min < 4 {
		min = 4
	}
	return min
}

// chooseCode makes a booking's code by method, falling back to a random code
// (with a note why) when the method can't make one or its code is taken.
func (s *SyncService) chooseCode(ctx context.Context, method string, from, until time.Time, info BookingInfo, n int, excludeID string) (code, source, note string) {
	c, ok, why := codeByMethod(method, from, until, info, n)
	if ok && !s.codeInUse(ctx, c, excludeID) {
		return c, method, ""
	}
	if ok {
		note = fmt.Sprintf("The %s code is already used by another guest or a static PIN, so a random code is used", MethodLabel(method))
	} else {
		note = fmt.Sprintf("%s%s, so a random code is used", strings.ToUpper(why[:1]), why[1:])
	}
	return s.uniqueCode(ctx, pin.RandomDigits(n), excludeID), CodeMethodRandom, note
}

type codeMeta struct{ method, source, note string }

func (s *SyncService) loadCodeMeta(ctx context.Context, id string) codeMeta {
	var m codeMeta
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(code_method, ''), COALESCE(code_source, ''), COALESCE(code_note, '') FROM guest_pins WHERE id = ?`, id).
		Scan(&m.method, &m.source, &m.note)
	return m
}

func (s *SyncService) saveCodeMeta(ctx context.Context, id string, m codeMeta, info BookingInfo) {
	if _, err := s.db.ExecContext(ctx, `UPDATE guest_pins SET code_method = ?, code_source = ?, code_note = NULLIF(?, ''),
		confirmation_code = NULLIF(?, ''), reservation_url = NULLIF(?, ''), phone_last4 = NULLIF(?, '') WHERE id = ?`,
		m.method, m.source, m.note, info.Confirmation, info.URL, info.PhoneLast4, id); err != nil {
		log.Printf("Guest PIN %s: saving code details: %v", id, err)
	}
}

// calendarCodeMethod is the code method a calendar uses.
func (s *SyncService) calendarCodeMethod(ctx context.Context, calendarID string) string {
	m := CodeMethodPhone
	_ = s.db.QueryRowContext(ctx, `SELECT code_method FROM calendar_subscriptions WHERE id = ?`, calendarID).Scan(&m)
	if !ValidCodeMethod(m) {
		m = CodeMethodRandom
	}
	return m
}

// processEvent processes a single calendar event, creating or updating the PIN.
func (s *SyncService) processEvent(ctx context.Context, calendarID string, event models.CalendarEvent, lockIDs []string) (created, updated bool, err error) {
	existing, err := s.guestPINRepo.GetByEventUID(ctx, calendarID, event.UID)
	if err != nil {
		return false, false, fmt.Errorf("checking existing PIN: %w", err)
	}

	_ = lockIDs // lock slots are assigned shortly before check-in (AssignUpcoming)
	defIn, defOut := storage.StayTimes(ctx, s.db)
	inDate, outDate := localDate(event.Start), localDate(event.End)
	info := ParseBookingInfo(event.Description)
	method := s.calendarCodeMethod(ctx, calendarID)
	n := s.codeLength(ctx)

	if existing != nil {
		var early, late *string
		early, late = existing.EarlyCheckin, existing.LateCheckout
		from, until, werr := storage.StayWindow(inDate, outDate, early, late, defIn, defOut)
		if werr != nil {
			// The booking moved so the early/late times no longer fit; drop them.
			early, late = nil, nil
			from, until, werr = storage.StayWindow(inDate, outDate, nil, nil, defIn, defOut)
			if werr != nil {
				return false, false, fmt.Errorf("event %s: %w", event.UID, werr)
			}
		}
		meta := s.loadCodeMeta(ctx, existing.ID)
		newMeta := meta
		code := existing.PINCode
		// Bookings that haven't started follow the calendar's method (and
		// changed dates/phone); started stays and codes set by hand keep theirs.
		notStarted := !existing.Cancelled && time.Now().Before(from) && time.Now().Before(existing.ValidFrom)
		if notStarted && meta.source != CodeSourceCustom && !(meta.method == method && meta.source == method && method == CodeMethodRandom) {
			c, src, note := s.chooseCode(ctx, method, from, until, info, n, existing.ID)
			if meta.method == method && meta.source == CodeMethodRandom && src == CodeMethodRandom {
				// Still falling back: keep the random code it already has.
				c, src, note = code, meta.source, meta.note
			}
			code, newMeta = c, codeMeta{method: method, source: src, note: note}
		}
		if meta.method == "" {
			newMeta.method = method
			if newMeta.source == "" {
				newMeta.source = CodeMethodRandom
			}
		}
		codeChanged := code != existing.PINCode
		datesChanged := existing.CheckinDate != inDate || existing.CheckoutDate != outDate
		if codeChanged || !existing.ValidFrom.Equal(from) || !existing.ValidUntil.Equal(until) || datesChanged ||
			existing.Cancelled || existing.EventSummary == nil || *existing.EventSummary != event.Summary {
			existing.ValidFrom, existing.ValidUntil = from, until
			existing.CheckinDate, existing.CheckoutDate = inDate, outDate
			existing.EarlyCheckin, existing.LateCheckout = early, late
			existing.EventSummary = &event.Summary
			if existing.Cancelled {
				log.Printf("Booking %q is back on its calendar", event.Summary)
				existing.Cancelled = false
			}
			if codeChanged {
				existing.PINCode = code
				existing.GenerationMethod = legacyMethod(newMeta.source)
				log.Printf("Booking %s: new code (%s)", existing.ID, MethodLabel(newMeta.source))
			}
			existing.Status = statusFor(existing, time.Now())
			if err := s.guestPINRepo.Update(ctx, existing); err != nil {
				return false, false, fmt.Errorf("updating PIN: %w", err)
			}
			updated = true
		}
		s.saveCodeMeta(ctx, existing.ID, newMeta, info)
		if updated {
			s.changed()
		}
		return false, updated, nil
	}

	from, until, err := storage.StayWindow(inDate, outDate, nil, nil, defIn, defOut)
	if err != nil {
		return false, false, fmt.Errorf("event %s: %w", event.UID, err)
	}
	code, src, note := s.chooseCode(ctx, method, from, until, info, n, "")
	guestPIN := &models.GuestPIN{
		CalendarID:           calendarID,
		EventUID:             event.UID,
		EventSummary:         &event.Summary,
		PINCode:              code,
		GenerationMethod:     legacyMethod(src),
		ValidFrom:            from,
		ValidUntil:           until,
		RegenerationEligible: true,
		CheckinDate:          inDate,
		CheckoutDate:         outDate,
	}
	guestPIN.Status = statusFor(guestPIN, time.Now())
	if err := s.guestPINRepo.Create(ctx, guestPIN); err != nil {
		return false, false, fmt.Errorf("creating PIN: %w", err)
	}
	s.saveCodeMeta(ctx, guestPIN.ID, codeMeta{method: method, source: src, note: note}, info)
	s.changed()
	return true, false, nil
}

// statusFor is a guest PIN's status from its window.
func statusFor(p *models.GuestPIN, now time.Time) string {
	switch {
	case p.Cancelled || !now.Before(p.ValidUntil):
		return models.PINStatusExpired
	case !now.Before(p.ValidFrom):
		return models.PINStatusActive
	}
	return models.PINStatusPending
}

// StatusFor is exported for the guest PIN reconciler.
func StatusFor(p *models.GuestPIN, now time.Time) string { return statusFor(p, now) }

// uniqueCode returns code, or a random code of the same length when another
// current or upcoming guest, or a static PIN, already uses it: a lock
// silently refuses a code that is in another slot.
func (s *SyncService) uniqueCode(ctx context.Context, code, excludeID string) string {
	for i := 0; i < 50; i++ {
		if !s.codeInUse(ctx, code, excludeID) {
			return code
		}
		code = pin.RandomDigits(len(code))
	}
	return code
}

func (s *SyncService) codeInUse(ctx context.Context, code, excludeID string) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM guest_pins WHERE pin_code = ? AND id != ? AND status != 'expired' AND cancelled = 0) +
		(SELECT COUNT(*) FROM static_pins WHERE pin_code = ?)`, code, excludeID, code).Scan(&n)
	return n > 0
}

// markExpiredPINs cancels bookings that left the calendar before they ended;
// the reconciler then clears their codes from the locks.
func (s *SyncService) markExpiredPINs(ctx context.Context, calendarID string, currentEvents []models.CalendarEvent) (int, error) {
	pins, err := s.guestPINRepo.ListByCalendar(ctx, calendarID)
	if err != nil {
		return 0, fmt.Errorf("listing PINs: %w", err)
	}
	currentUIDs := make(map[string]bool)
	for _, e := range currentEvents {
		currentUIDs[e.UID] = true
	}
	now := time.Now()
	var gone []models.GuestPIN
	upcoming := 0
	for _, p := range pins {
		if p.Cancelled || !now.Before(p.ValidUntil) {
			continue
		}
		upcoming++
		if !currentUIDs[p.EventUID] {
			gone = append(gone, p)
		}
	}
	// A feed that suddenly lists nothing is more likely broken than every
	// booking cancelled at once.
	if len(currentEvents) == 0 && upcoming > 1 {
		log.Printf("Calendar %s returned no upcoming bookings; not cancelling %d upcoming guest PINs", calendarID, upcoming)
		return 0, nil
	}
	for i := range gone {
		p := &gone[i]
		p.Cancelled = true
		p.Status = models.PINStatusExpired
		if err := s.guestPINRepo.Update(ctx, p); err != nil {
			log.Printf("Failed to cancel PIN %s: %v", p.ID, err)
			continue
		}
		name := "a guest"
		if p.EventSummary != nil {
			name = *p.EventSummary
		}
		log.Printf("Booking %q is no longer on its calendar; its code will be removed from the locks", name)
	}
	return len(gone), nil
}

// SyncAllEnabled synchronizes all enabled calendars.
func (s *SyncService) SyncAllEnabled(ctx context.Context) ([]models.CalendarSyncResult, error) {
	calendars, err := s.calendarRepo.ListEnabled(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing enabled calendars: %w", err)
	}

	var results []models.CalendarSyncResult
	for _, cal := range calendars {
		result, err := s.SyncCalendar(ctx, cal.ID)
		if err != nil {
			log.Printf("Error syncing calendar %s: %v", cal.ID, err)
			if result == nil {
				result = &models.CalendarSyncResult{
					CalendarID:   cal.ID,
					CalendarName: cal.Name,
					Error:        err,
					SyncedAt:     time.Now().UTC(),
				}
			}
		}
		results = append(results, *result)
	}

	return results, nil
}

// UpdatePINStatuses updates PIN statuses based on current time.
func (s *SyncService) UpdatePINStatuses(ctx context.Context) error {
	// Statuses and lock writes are handled together by the guest PIN
	// reconciler; flipping statuses here as well raced with it and could
	// leave codes on locks after checkout.
	return nil
}

// IsBlockedDates reports whether a calendar event is blocked dates rather
// than a booking (Airbnb: "Airbnb (Not available)", VRBO/others: "Blocked").
func IsBlockedDates(summary string) bool {
	s := strings.ToLower(summary)
	return strings.Contains(s, "not available") || strings.Contains(s, "blocked") || strings.Contains(s, "unavailable")
}

// SlotLead is how long before check-in a booking gets its lock slots.
const SlotLead = 24 * time.Hour

// AssignUpcoming gives every booking that starts within SlotLead (or has
// started) a slot on each lock that takes guest codes, and releases slots
// held by bookings far in the future that were never written. Returns how
// many slots were assigned. The guest PIN reconciler calls it every pass.
func (s *SyncService) AssignUpcoming(ctx context.Context) (int, error) {
	now := time.Now()
	// Release unwritten slots of bookings well beyond the lead time.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM guest_pin_locks WHERE applied_code IS NULL AND sync_status != 'removed'
		AND guest_pin_id IN (SELECT id FROM guest_pins WHERE valid_from > ?)`, now.Add(2*SlotLead).UTC())

	policy, err := storage.LoadGuestPolicy(ctx, s.db)
	if err != nil {
		return 0, err
	}
	locks, err := s.lockRepo.List(ctx)
	if err != nil {
		return 0, err
	}
	s.releaseStaleSlots(ctx, policy, locks)
	rows, err := s.db.QueryContext(ctx, `SELECT id, pin_code, COALESCE(event_summary, '') FROM guest_pins
		WHERE cancelled = 0 AND status != 'expired' AND valid_from <= ? AND valid_until > ? ORDER BY valid_from`,
		now.Add(SlotLead).UTC(), now.UTC())
	if err != nil {
		return 0, err
	}
	type g struct{ id, code, name string }
	var list []g
	for rows.Next() {
		var x g
		if rows.Scan(&x.id, &x.code, &x.name) == nil {
			list = append(list, x)
		}
	}
	rows.Close()

	added := 0
	for _, l := range locks {
		if e, ok := policy.Locks[l.ID]; ok && !e.Guest {
			continue
		}
		pinLen := 0
		if l.PinLength != nil {
			pinLen = *l.PinLength
		}
		for _, x := range list {
			var n int
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM guest_pin_locks WHERE guest_pin_id = ? AND lock_id = ?`, x.id, l.ID).Scan(&n)
			if n > 0 {
				continue
			}
			if pinLen > 0 && len(x.code) != pinLen {
				log.Printf("Guest %q: code length %d doesn't fit %s (%d digits); not assigned", x.name, len(x.code), l.Name, pinLen)
				continue
			}
			slot, err := s.allocateGuestSlot(ctx, l.ID, x.id)
			if err != nil || slot == 0 {
				log.Printf("Guest %q: no free guest slot on %s; widen the guest range or free a slot on Lock PIN Management", x.name, l.Name)
				if s.notifyFailure != nil && s.warnOnce("noslot|"+x.id+"|"+l.ID) {
					s.notifyFailure("No guest slot free", fmt.Sprintf("%s's code can't go on %s: no free slot in the guest range. Free one on Lock PIN Management.", x.name, l.Name))
				}
				continue
			}
			if err := s.guestPINRepo.AssignToLock(ctx, x.id, l.ID, slot); err != nil {
				log.Printf("Guest %q: assigning to %s: %v", x.name, l.Name, err)
				continue
			}
			log.Printf("Guest %q: slot %d on %s", x.name, slot, l.Name)
			added++
		}
	}
	return added, nil
}

// releaseStaleSlots drops slot assignments that no longer fit the guest
// settings so AssignUpcoming can give them a fitting slot: the slot is
// outside the lock's guest range (the range was changed), or the lock no
// longer takes guest codes. Only assignments of stays that haven't started
// and were never written are released; a code on a lock, or one being
// written for an active stay, stays where it is.
func (s *SyncService) releaseStaleSlots(ctx context.Context, policy *storage.GuestPolicy, locks []models.ManagedLock) {
	rng := storage.LoadGuestRange(ctx, s.db)
	for _, l := range locks {
		var res sql.Result
		var err error
		lo, hi, inRange := rng.For(l.TotalSlots)
		eligible := true
		if e, ok := policy.Locks[l.ID]; ok && !e.Guest {
			eligible = false
		}
		const unwritten = `DELETE FROM guest_pin_locks WHERE lock_id = ? AND applied_code IS NULL AND sync_status != 'removed'
			AND guest_pin_id IN (SELECT id FROM guest_pins WHERE status = 'pending')`
		if !eligible || !inRange {
			res, err = s.db.ExecContext(ctx, unwritten, l.ID)
		} else {
			res, err = s.db.ExecContext(ctx, unwritten+` AND (slot_number < ? OR slot_number > ?)`, l.ID, lo, hi)
		}
		if err != nil {
			log.Printf("Guest slots on %s: releasing slots outside the guest range: %v", l.Name, err)
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			if eligible && inRange {
				log.Printf("Guest slots on %s: released %d unwritten slot(s) outside guest range %d-%d; reassigning", l.Name, n, lo, hi)
			} else {
				log.Printf("Guest slots on %s: released %d unwritten slot(s); the lock no longer takes guest codes", l.Name, n)
			}
		}
	}
}

// AssignExistingGuests is called when a lock is opted in to guest codes.
func (s *SyncService) AssignExistingGuests(ctx context.Context, lockID string) (int, error) {
	n, err := s.AssignUpcoming(ctx)
	s.changed()
	return n, err
}

// StayLimits is how far a booking's times can move without overlapping the
// bookings before and after it (all calendars share the locks).
type StayLimits struct {
	EarliestCheckin time.Time `json:"earliest_checkin"`
	LatestCheckout  time.Time `json:"latest_checkout"`
	// PrevGuest / NextGuest name the neighbouring bookings that set a limit.
	PrevGuest string `json:"prev_guest,omitempty"`
	NextGuest string `json:"next_guest,omitempty"`
}

// Limits returns the allowed range for a booking's early check-in and late
// checkout: within its check-in and checkout days, and not overlapping the
// neighbouring bookings.
func (s *SyncService) Limits(ctx context.Context, p *models.GuestPIN) StayLimits {
	lim := StayLimits{}
	if d, err := time.ParseInLocation("2006-01-02", p.CheckinDate, time.Local); err == nil {
		lim.EarliestCheckin = d
	}
	if d, err := time.ParseInLocation("2006-01-02", p.CheckoutDate, time.Local); err == nil {
		lim.LatestCheckout = d.Add(24*time.Hour - time.Minute)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(event_summary, ''), valid_from, valid_until FROM guest_pins
		WHERE id != ? AND cancelled = 0`, p.ID)
	if err != nil {
		return lim
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var from, until time.Time
		if rows.Scan(&name, &from, &until) != nil {
			continue
		}
		if !from.After(p.ValidFrom) && !until.Before(lim.EarliestCheckin) && until.After(lim.EarliestCheckin) {
			lim.EarliestCheckin, lim.PrevGuest = until, name
		}
		if !from.Before(p.ValidUntil) && from.Before(lim.LatestCheckout) {
			lim.LatestCheckout, lim.NextGuest = from, name
		}
	}
	return lim
}

// SetStayTimes sets (or, with "", resets) a booking's early check-in and late
// checkout times. Times that overlap a neighbouring booking are refused.
func (s *SyncService) SetStayTimes(ctx context.Context, id string, early, late string) (*models.GuestPIN, error) {
	p, err := s.guestPINRepo.GetByID(ctx, id)
	if err != nil || p == nil {
		return nil, fmt.Errorf("guest PIN not found")
	}
	if p.Cancelled {
		return nil, fmt.Errorf("this booking was cancelled")
	}
	if p.CheckinDate == "" || p.CheckoutDate == "" {
		return nil, fmt.Errorf("this booking has no calendar dates yet; sync its calendar first")
	}
	if !time.Now().Before(p.ValidUntil) {
		return nil, fmt.Errorf("this stay has ended")
	}
	opt := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	defIn, defOut := storage.StayTimes(ctx, s.db)
	from, until, err := storage.StayWindow(p.CheckinDate, p.CheckoutDate, opt(early), opt(late), defIn, defOut)
	if err != nil {
		return nil, err
	}
	// Check against neighbours computed from the current window.
	lim := s.Limits(ctx, p)
	if from.Before(lim.EarliestCheckin) {
		who := ""
		if lim.PrevGuest != "" {
			who = fmt.Sprintf(" (%s checks out then)", lim.PrevGuest)
		}
		return nil, fmt.Errorf("check-in can't be before %s%s", lim.EarliestCheckin.Format("3:04 PM Mon Jan 2"), who)
	}
	if until.After(lim.LatestCheckout) {
		who := ""
		if lim.NextGuest != "" {
			who = fmt.Sprintf(" (%s checks in then)", lim.NextGuest)
		}
		return nil, fmt.Errorf("checkout can't be after %s%s", lim.LatestCheckout.Format("3:04 PM Mon Jan 2"), who)
	}
	oldFrom, oldUntil := p.ValidFrom, p.ValidUntil
	p.EarlyCheckin, p.LateCheckout = opt(early), opt(late)
	p.ValidFrom, p.ValidUntil = from, until
	p.Status = statusFor(p, time.Now())
	if err := s.guestPINRepo.Update(ctx, p); err != nil {
		return nil, err
	}
	name := "Guest"
	if p.EventSummary != nil && *p.EventSummary != "" {
		name = *p.EventSummary
	}
	var parts []string
	if !from.Equal(oldFrom) {
		what := "check-in"
		if p.EarlyCheckin != nil {
			what = "early check-in"
		}
		parts = append(parts, fmt.Sprintf("works from %s (%s)", from.Format("3:04 PM Mon Jan 2"), what))
	}
	if !until.Equal(oldUntil) {
		what := "checkout"
		if p.LateCheckout != nil {
			what = "late checkout"
		}
		parts = append(parts, fmt.Sprintf("until %s (%s)", until.Format("3:04 PM Mon Jan 2"), what))
	}
	if len(parts) > 0 {
		log.Printf("Guest %q: code now %s", name, strings.Join(parts, " and "))
		if s.notify != nil {
			s.notify("Guest times changed", fmt.Sprintf("%s's code now %s.", name, strings.Join(parts, " and ")))
		}
	}
	s.changed()
	return p, nil
}

// Regenerate gives a booking a new random code (at the guest code length)
// that no other current guest or static PIN uses. The new code replaces the
// old one on the locks if the stay has started.
func (s *SyncService) Regenerate(ctx context.Context, id string) (*models.GuestPIN, error) {
	p, err := s.guestPINRepo.GetByID(ctx, id)
	if err != nil || p == nil {
		return nil, fmt.Errorf("guest PIN not found")
	}
	if p.Cancelled || !time.Now().Before(p.ValidUntil) {
		return nil, fmt.Errorf("this stay has ended or was cancelled")
	}
	n := len(p.PINCode)
	if policy, err := storage.LoadGuestPolicy(ctx, s.db); err == nil && policy.Length > 0 {
		n = policy.Length
	}
	code := s.uniqueCode(ctx, pin.RandomDigits(n), p.ID)
	p.PINCode = code
	// Kept as the owner's choice so calendar syncs don't replace it.
	p.GenerationMethod = models.GenerationMethodCustom
	p.CustomPIN = &code
	if err := s.guestPINRepo.Update(ctx, p); err != nil {
		return nil, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE guest_pins SET code_source = 'custom', code_note = NULL WHERE id = ?`, p.ID)
	log.Printf("Guest PIN %s: new code generated", p.ID)
	s.changed()
	return p, nil
}

// SetCodeMethod sets how a calendar makes its guests' codes. Bookings that
// haven't started get new codes at the next sync (run now).
func (s *SyncService) SetCodeMethod(ctx context.Context, calendarID, method string) error {
	if !ValidCodeMethod(method) {
		return fmt.Errorf("unknown code method %q", method)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE calendar_subscriptions SET code_method = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, method, calendarID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("calendar not found")
	}
	log.Printf("Calendar %s: guest codes now %s", calendarID, MethodLabel(method))
	return nil
}
