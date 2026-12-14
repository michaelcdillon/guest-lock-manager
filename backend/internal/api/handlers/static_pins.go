package handlers

import (
	"time"

	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/guest-lock-manager/backend/internal/storage/models"
	"net/http"
	"regexp"
	"strings"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/pin"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/websocket"
)

// StaticPINSync is the part of the static PIN scheduler the handlers need.
type StaticPINSync interface {
	// ForceEvaluate reconciles all static PINs with the locks soon.
	ForceEvaluate()
	// Phase reports an in-progress lock write for an assignment.
	Phase(pinID, lockID string) (pin.Phase, bool)
}

// StaticPinResponse represents a static PIN in API responses.
type StaticPinResponse struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	PinCode      string              `json:"pin_code"`
	Enabled      bool                `json:"enabled"`
	AlwaysActive bool                `json:"always_active"`
	SlotNumber   int                 `json:"slot_number,omitempty"`
	Deleting     bool                `json:"deleting"`
	Schedules    []PinSchedule       `json:"schedules"`
	LockIDs      []string            `json:"lock_ids"`
	Locks        []StaticPinLockInfo `json:"locks"`
	// ActiveNow: the schedule says the code should be on the locks right now
	// (outside the schedule the add-on clears it from the locks).
	ActiveNow bool `json:"active_now"`
}

// StaticPinLockInfo describes one lock a static PIN is assigned to.
type StaticPinLockInfo struct {
	LockID       string  `json:"lock_id"`
	LockName     string  `json:"lock_name"`
	SlotNumber   int     `json:"slot_number"`
	SyncStatus   string  `json:"sync_status"`
	LastSyncedAt *string `json:"last_synced_at,omitempty"`
	LastError    *string `json:"last_error,omitempty"`
	// Removing: the lock was unassigned and the code is being cleared.
	Removing bool `json:"removing"`
	// Mismatch: a refresh found the lock doesn't hold what was written.
	Mismatch *string `json:"mismatch,omitempty"`
	// Phase of an in-progress write: "queued" (waiting for the batch
	// window) or "writing"; empty when idle.
	Phase      string  `json:"phase,omitempty"`
	PhaseOp    string  `json:"phase_op,omitempty"`
	PhaseSince *string `json:"phase_since,omitempty"`
}

// PinSchedule represents a day/time schedule.
type PinSchedule struct {
	ID        string `json:"id"`
	DayOfWeek int    `json:"day_of_week"`
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
}

var pinCodeRe = regexp.MustCompile(`^[0-9]{4,8}$`)

// loadStaticPinDetails fills schedules and lock assignments for a PIN.
func loadStaticPinDetails(ctx context.Context, db *storage.DB, sync StaticPINSync, p *StaticPinResponse) {
	p.Schedules = []PinSchedule{}
	p.LockIDs = []string{}
	p.Locks = []StaticPinLockInfo{}

	if rows, err := db.QueryContext(ctx, `
		SELECT id, day_of_week, start_time, end_time
		FROM static_pin_schedules WHERE static_pin_id = ? ORDER BY day_of_week
	`, p.ID); err == nil {
		for rows.Next() {
			var s PinSchedule
			if rows.Scan(&s.ID, &s.DayOfWeek, &s.StartTime, &s.EndTime) == nil {
				p.Schedules = append(p.Schedules, s)
			}
		}
		rows.Close()
	}
	{
		m := &models.StaticPINWithSchedules{}
		m.Enabled, m.AlwaysActive = p.Enabled, p.AlwaysActive
		for _, s := range p.Schedules {
			m.Schedules = append(m.Schedules, models.StaticPINSchedule{DayOfWeek: s.DayOfWeek, StartTime: s.StartTime, EndTime: s.EndTime})
		}
		p.ActiveNow = pin.NewScheduleEvaluator().IsStaticPINActive(m, time.Now()) && !p.Deleting
	}

	if rows, err := db.QueryContext(ctx, `
		SELECT spl.lock_id, COALESCE(ml.name, spl.lock_id), spl.slot_number, spl.sync_status,
		       CAST(spl.last_synced_at AS TEXT), spl.last_error, spl.removing, spl.mismatch
		FROM static_pin_locks spl
		LEFT JOIN managed_locks ml ON ml.id = spl.lock_id
		WHERE spl.static_pin_id = ?
		ORDER BY ml.name
	`, p.ID); err == nil {
		for rows.Next() {
			var l StaticPinLockInfo
			var last, lastErr, mismatch sql.NullString
			if rows.Scan(&l.LockID, &l.LockName, &l.SlotNumber, &l.SyncStatus, &last, &lastErr, &l.Removing, &mismatch) == nil {
				if mismatch.Valid {
					l.Mismatch = &mismatch.String
				}
				if last.Valid {
					l.LastSyncedAt = &last.String
				}
				if lastErr.Valid {
					l.LastError = &lastErr.String
				}
				if sync != nil {
					if ph, ok := sync.Phase(p.ID, l.LockID); ok {
						since := ph.Since.UTC().Format("2006-01-02T15:04:05Z")
						l.Phase, l.PhaseOp, l.PhaseSince = ph.State, ph.Op, &since
					}
				}
				p.LockIDs = append(p.LockIDs, l.LockID)
				p.Locks = append(p.Locks, l)
			}
		}
		rows.Close()
	}
}

// checkSlotConflicts returns a message if slot is already used on any of the
// given locks by another static PIN or by a guest PIN, or if code is already
// programmed in another slot of one of those locks (Schlage and other locks
// silently reject a duplicate code).
func checkSlotConflicts(ctx context.Context, db *storage.DB, pinID string, code string, targets []lockSlot) (string, error) {
	policy, err := storage.LoadGuestPolicy(ctx, db)
	if err != nil {
		return "", err
	}
	for _, ls := range targets {
		if e, ok := policy.Locks[ls.LockID]; ok && !e.Static {
			var name string
			_ = db.QueryRowContext(ctx, `SELECT name FROM managed_locks WHERE id = ?`, ls.LockID).Scan(&name)
			return fmt.Sprintf("%s: %s", name, e.Reason), nil
		}
		lockID, slot := ls.LockID, ls.Slot
		var lockName string
		var total int
		if err := db.QueryRowContext(ctx, `SELECT name, total_slots FROM managed_locks WHERE id = ?`, lockID).Scan(&lockName, &total); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Sprintf("Lock %s does not exist", lockID), nil
			}
			return "", err
		}
		if slot < 1 || slot > total {
			return fmt.Sprintf("%s has slots 1-%d", lockName, total), nil
		}
		if msg := storage.PinLengthCheck(ctx, db, lockID, code); msg != "" {
			return msg, nil
		}
		var already, clearing int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM static_pin_locks WHERE static_pin_id = ? AND lock_id = ? AND slot_number = ?`, pinID, lockID, slot).Scan(&already)
		if already == 0 {
			// A new slot for this PIN must not be in the guest range.
			if gs, ge, ok := storage.LoadGuestRange(ctx, db).For(total); ok && slot >= gs && slot <= ge {
				return fmt.Sprintf("Slot %d on %s is in the guest range (%d-%d); pick a slot outside it", slot, lockName, gs, ge), nil
			}
			_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lock_slot_clears WHERE lock_id = ? AND slot_number = ?`, lockID, slot).Scan(&clearing)
			if clearing > 0 {
				return fmt.Sprintf("Slot %d on %s is still being cleared; try again once that finishes", slot, lockName), nil
			}
		}
		var reserved int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lock_slot_reservations WHERE lock_id = ? AND slot_number = ?`, lockID, slot).Scan(&reserved); err != nil {
			return "", err
		}
		if reserved > 0 {
			return fmt.Sprintf("Slot %d on %s is reserved on the slot map", slot, lockName), nil
		}

		var other string
		var leaving bool
		err := db.QueryRowContext(ctx, `
			SELECT sp.name, (sp.deleting = 1 OR spl.removing = 1) FROM static_pin_locks spl
			JOIN static_pins sp ON sp.id = spl.static_pin_id
			WHERE spl.lock_id = ? AND spl.slot_number = ? AND spl.static_pin_id != ?
			LIMIT 1
		`, lockID, slot, pinID).Scan(&other, &leaving)
		if err == nil {
			if leaving {
				return fmt.Sprintf("Slot %d on %s is still being cleared for static PIN %q; try again once that finishes", slot, lockName, other), nil
			}
			return fmt.Sprintf("Slot %d on %s is already used by static PIN %q", slot, lockName, other), nil
		} else if err != sql.ErrNoRows {
			return "", err
		}

		var guestCount int
		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM guest_pin_locks
			WHERE lock_id = ? AND slot_number = ? AND sync_status != 'removed'
		`, lockID, slot).Scan(&guestCount); err != nil {
			return "", err
		}
		if guestCount > 0 {
			return fmt.Sprintf("Slot %d on %s is used by a guest PIN", slot, lockName), nil
		}

		var dupName string
		var dupSlot int
		err = db.QueryRowContext(ctx, `
			SELECT sp.name, spl.slot_number FROM static_pin_locks spl
			JOIN static_pins sp ON sp.id = spl.static_pin_id
			WHERE spl.lock_id = ? AND sp.pin_code = ? AND spl.static_pin_id != ?
			LIMIT 1
		`, lockID, code, pinID).Scan(&dupName, &dupSlot)
		if err == nil {
			return fmt.Sprintf("Code is already used by static PIN %q in slot %d on %s; a lock can't hold the same code twice", dupName, dupSlot, lockName), nil
		} else if err != sql.ErrNoRows {
			return "", err
		}
		var guestDup int
		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM guest_pin_locks gpl
			JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
			WHERE gpl.lock_id = ? AND gp.pin_code = ? AND gpl.sync_status != 'removed'
		`, lockID, code).Scan(&guestDup); err != nil {
			return "", err
		}
		if guestDup > 0 {
			return fmt.Sprintf("Code is already used by a guest PIN on %s; a lock can't hold the same code twice", lockName), nil
		}
	}
	return "", nil
}

// lockSlot is one lock a static PIN is assigned to, and its slot there.
type lockSlot struct {
	LockID string `json:"lock_id"`
	Slot   int    `json:"slot_number"`
}

func dedupeLockSlots(in []lockSlot, defaultSlot int) []lockSlot {
	seen := map[string]bool{}
	out := []lockSlot{}
	for _, ls := range in {
		ls.LockID = strings.TrimSpace(ls.LockID)
		if ls.LockID == "" || seen[ls.LockID] {
			continue
		}
		if ls.Slot <= 0 {
			ls.Slot = defaultSlot
		}
		seen[ls.LockID] = true
		out = append(out, ls)
	}
	return out
}

func allLockIDs(ctx context.Context, db *storage.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM managed_locks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func dedupe(ids []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func validateSchedules(schedules []PinSchedule) string {
	for _, s := range schedules {
		if s.DayOfWeek < 0 || s.DayOfWeek > 6 {
			return "day_of_week must be 0-6"
		}
		if len(s.StartTime) != 5 || len(s.EndTime) != 5 || s.StartTime > s.EndTime {
			return "schedule times must be HH:MM with start before end"
		}
	}
	return ""
}

// ListStaticPins returns all static PINs.
func ListStaticPins(db *storage.DB, sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		rows, err := db.QueryContext(ctx, `
			SELECT id, name, pin_code, enabled, always_active, slot_number, deleting
			FROM static_pins ORDER BY name COLLATE NOCASE
		`)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to query static PINs")
			return
		}
		pins := []StaticPinResponse{}
		for rows.Next() {
			var p StaticPinResponse
			if rows.Scan(&p.ID, &p.Name, &p.PinCode, &p.Enabled, &p.AlwaysActive, &p.SlotNumber, &p.Deleting) == nil {
				pins = append(pins, p)
			}
		}
		rows.Close()

		for i := range pins {
			loadStaticPinDetails(ctx, db, sync, &pins[i])
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(pins)
	}
}

// CreateStaticPin creates a new static PIN.
// lock_ids selects the locks; when omitted the PIN goes to every managed lock.
func CreateStaticPin(db *storage.DB, hub *websocket.Hub, sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		var req struct {
			Name         string        `json:"name"`
			PinCode      string        `json:"pin_code"`
			Enabled      *bool         `json:"enabled"`
			AlwaysActive bool          `json:"always_active"`
			SlotNumber   int           `json:"slot_number"`
			Schedules    []PinSchedule `json:"schedules"`
			LockIDs      *[]string     `json:"lock_ids"`
			Locks        *[]lockSlot   `json:"locks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}

		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" || req.PinCode == "" {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "Name and PIN code are required")
			return
		}
		if !pinCodeRe.MatchString(req.PinCode) {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "PIN code must be 4-8 digits (and the length each lock is set to)")
			return
		}
		if msg := validateSchedules(req.Schedules); msg != "" {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, msg)
			return
		}
		if req.SlotNumber <= 0 {
			req.SlotNumber = 1
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}

		var targets []lockSlot
		switch {
		case req.Locks != nil:
			targets = dedupeLockSlots(*req.Locks, req.SlotNumber)
		case req.LockIDs != nil:
			for _, l := range dedupe(*req.LockIDs) {
				targets = append(targets, lockSlot{LockID: l, Slot: req.SlotNumber})
			}
		default:
			ids, err := allLockIDs(ctx, db)
			if err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to list locks")
				return
			}
			for _, l := range ids {
				targets = append(targets, lockSlot{LockID: l, Slot: req.SlotNumber})
			}
		}

		var existingCount int
		if err := db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM static_pins WHERE LOWER(name) = LOWER(?)
		`, req.Name).Scan(&existingCount); err == nil && existingCount > 0 {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, "A static PIN with this name already exists")
			return
		}

		id := storage.GenerateID()
		if msg, err := checkSlotConflicts(ctx, db, id, req.PinCode, targets); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to check slot conflicts")
			return
		} else if msg != "" {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, msg)
			return
		}

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to create static PIN")
			return
		}
		defer tx.Rollback()

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO static_pins (id, name, pin_code, enabled, always_active, slot_number)
			VALUES (?, ?, ?, ?, ?, ?)
		`, id, req.Name, req.PinCode, enabled, req.AlwaysActive, req.SlotNumber); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to create static PIN")
			return
		}
		for _, s := range req.Schedules {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO static_pin_schedules (id, static_pin_id, day_of_week, start_time, end_time)
				VALUES (?, ?, ?, ?, ?)
			`, storage.GenerateID(), id, s.DayOfWeek, s.StartTime, s.EndTime); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to save schedule")
				return
			}
		}
		for _, t := range targets {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO static_pin_locks (static_pin_id, lock_id, slot_number, sync_status)
				VALUES (?, ?, ?, 'pending')
			`, id, t.LockID, t.Slot); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to assign lock")
				return
			}
		}
		if err := tx.Commit(); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to create static PIN")
			return
		}

		if sync != nil {
			sync.ForceEvaluate()
		}

		resp := StaticPinResponse{ID: id, Name: req.Name, PinCode: req.PinCode, Enabled: enabled,
			AlwaysActive: req.AlwaysActive, SlotNumber: req.SlotNumber}
		loadStaticPinDetails(ctx, db, sync, &resp)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(resp)
	}
}

// GetStaticPin returns a single static PIN by ID.
func GetStaticPin(db *storage.DB, sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		ctx := r.Context()

		var p StaticPinResponse
		err := db.QueryRowContext(ctx, `
			SELECT id, name, pin_code, enabled, always_active, slot_number, deleting
			FROM static_pins WHERE id = ?
		`, id).Scan(&p.ID, &p.Name, &p.PinCode, &p.Enabled, &p.AlwaysActive, &p.SlotNumber, &p.Deleting)
		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Static PIN not found")
			return
		}
		loadStaticPinDetails(ctx, db, sync, &p)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	}
}

// UpdateStaticPin updates a static PIN. Omitted fields are left unchanged;
// lock_ids, when given, replaces the PIN's lock assignments.
func UpdateStaticPin(db *storage.DB, hub *websocket.Hub, sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		ctx := r.Context()

		var req struct {
			Name         *string       `json:"name"`
			PinCode      *string       `json:"pin_code"`
			Enabled      *bool         `json:"enabled"`
			AlwaysActive *bool         `json:"always_active"`
			SlotNumber   *int          `json:"slot_number"`
			Schedules    []PinSchedule `json:"schedules"`
			LockIDs      *[]string     `json:"lock_ids"`
			Locks        *[]lockSlot   `json:"locks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}

		var currentSlot int
		var deleting bool
		var currentCode string
		if err := db.QueryRowContext(ctx, `SELECT slot_number, deleting, pin_code FROM static_pins WHERE id = ?`, id).Scan(&currentSlot, &deleting, &currentCode); err != nil {
			if err == sql.ErrNoRows {
				middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Static PIN not found")
				return
			}
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to load static PIN")
			return
		}
		if deleting {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, "This static PIN is being deleted")
			return
		}

		if req.Name != nil {
			n := strings.TrimSpace(*req.Name)
			if n == "" {
				middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "Name cannot be empty")
				return
			}
			req.Name = &n
			var existingCount int
			if err := db.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM static_pins WHERE LOWER(name) = LOWER(?) AND id != ?
			`, n, id).Scan(&existingCount); err == nil && existingCount > 0 {
				middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, "A static PIN with this name already exists")
				return
			}
		}
		if req.PinCode != nil && !pinCodeRe.MatchString(*req.PinCode) {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "PIN code must be 4-8 digits (and the length each lock is set to)")
			return
		}
		if msg := validateSchedules(req.Schedules); msg != "" {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, msg)
			return
		}

		newCode := currentCode
		if req.PinCode != nil {
			newCode = *req.PinCode
		}
		newSlot := currentSlot
		if req.SlotNumber != nil {
			newSlot = *req.SlotNumber
			if newSlot <= 0 {
				newSlot = 1
			}
		}

		// Current assignments (lock -> slot), and the target set after this update.
		current := map[string]int{}
		if rows, err := db.QueryContext(ctx, `SELECT lock_id, slot_number FROM static_pin_locks WHERE static_pin_id = ?`, id); err == nil {
			for rows.Next() {
				var l string
				var sl int
				if rows.Scan(&l, &sl) == nil {
					current[l] = sl
				}
			}
			rows.Close()
		}
		slotFor := func(lockID string) int {
			if req.SlotNumber != nil {
				return newSlot
			}
			if sl, ok := current[lockID]; ok {
				return sl
			}
			return newSlot
		}
		var target []lockSlot
		switch {
		case req.Locks != nil:
			target = dedupeLockSlots(*req.Locks, newSlot)
		case req.LockIDs != nil:
			for _, l := range dedupe(*req.LockIDs) {
				target = append(target, lockSlot{LockID: l, Slot: slotFor(l)})
			}
		default:
			for l := range current {
				target = append(target, lockSlot{LockID: l, Slot: slotFor(l)})
			}
		}

		if msg, err := checkSlotConflicts(ctx, db, id, newCode, target); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to check slot conflicts")
			return
		} else if msg != "" {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, msg)
			return
		}

		targetSet := map[string]bool{}
		for _, t := range target {
			targetSet[t.LockID] = true
		}
		var removed []string
		for l := range current {
			if !targetSet[l] {
				removed = append(removed, l)
			}
		}

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update static PIN")
			return
		}
		defer tx.Rollback()

		query := "UPDATE static_pins SET updated_at = CURRENT_TIMESTAMP, slot_number = ?"
		args := []any{newSlot}
		if req.Name != nil {
			query += ", name = ?"
			args = append(args, *req.Name)
		}
		if req.PinCode != nil {
			query += ", pin_code = ?"
			args = append(args, *req.PinCode)
		}
		if req.Enabled != nil {
			query += ", enabled = ?"
			args = append(args, *req.Enabled)
		}
		if req.AlwaysActive != nil {
			query += ", always_active = ?"
			args = append(args, *req.AlwaysActive)
		}
		query += " WHERE id = ?"
		args = append(args, id)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update static PIN")
			return
		}

		if req.Schedules != nil {
			if _, err := tx.ExecContext(ctx, "DELETE FROM static_pin_schedules WHERE static_pin_id = ?", id); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update schedules")
				return
			}
			for _, s := range req.Schedules {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO static_pin_schedules (id, static_pin_id, day_of_week, start_time, end_time)
					VALUES (?, ?, ?, ?, ?)
				`, storage.GenerateID(), id, s.DayOfWeek, s.StartTime, s.EndTime); err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update schedules")
					return
				}
			}
		}

		// Unassigned locks are marked removing; the scheduler clears the code
		// and then deletes the row.
		for _, l := range removed {
			if _, err := tx.ExecContext(ctx, `UPDATE static_pin_locks SET removing = 1 WHERE static_pin_id = ? AND lock_id = ?`, id, l); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update lock assignments")
				return
			}
		}
		for _, t := range target {
			l := t.LockID
			if _, ok := current[l]; ok {
				// Existing assignment: move slot if needed; applied_state keeps the
				// old slot so the scheduler clears it.
				if _, err := tx.ExecContext(ctx, `
					UPDATE static_pin_locks SET slot_number = ?, removing = 0 WHERE static_pin_id = ? AND lock_id = ?
				`, t.Slot, id, l); err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update lock assignments")
					return
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO static_pin_locks (static_pin_id, lock_id, slot_number, sync_status)
				VALUES (?, ?, ?, 'pending')
			`, id, l, t.Slot); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update lock assignments")
				return
			}
		}

		if err := tx.Commit(); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update static PIN")
			return
		}

		if sync != nil {
			sync.ForceEvaluate()
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// DeleteStaticPin starts removing a static PIN: it is marked deleting, the
// scheduler clears its code from each lock, and the row is removed once every
// lock confirms. Responds 202 with the PIN. ?force=true removes it at once
// without touching the locks (for a lock that is gone or keeps failing).
func DeleteStaticPin(db *storage.DB, hub *websocket.Hub, sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		ctx := r.Context()

		var exists int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM static_pins WHERE id = ?`, id).Scan(&exists); err != nil || exists == 0 {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Static PIN not found")
			return
		}

		if r.URL.Query().Get("force") == "true" || sync == nil {
			if _, err := db.ExecContext(ctx, "DELETE FROM static_pins WHERE id = ?", id); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to delete static PIN")
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if _, err := db.ExecContext(ctx, "UPDATE static_pins SET deleting = 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?", id); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to delete static PIN")
			return
		}
		sync.ForceEvaluate()

		var p StaticPinResponse
		if err := db.QueryRowContext(ctx, `
			SELECT id, name, pin_code, enabled, always_active, slot_number, deleting
			FROM static_pins WHERE id = ?
		`, id).Scan(&p.ID, &p.Name, &p.PinCode, &p.Enabled, &p.AlwaysActive, &p.SlotNumber, &p.Deleting); err != nil {
			// Already purged (nothing was on any lock).
			w.WriteHeader(http.StatusNoContent)
			return
		}
		loadStaticPinDetails(ctx, db, sync, &p)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(p)
	}
}

// RetryStaticPinSync re-runs the reconcile now (after a failed lock write).
func RetryStaticPinSync(sync StaticPINSync) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if sync != nil {
			sync.ForceEvaluate()
		}
		w.WriteHeader(http.StatusAccepted)
	}
}
