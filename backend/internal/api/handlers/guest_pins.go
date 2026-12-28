package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/guest-lock-manager/backend/internal/calendar"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/websocket"
)

// GuestPinResponse represents a guest PIN in API responses.
type GuestPinResponse struct {
	ID                   string  `json:"id"`
	CalendarID           string  `json:"calendar_id"`
	EventUID             string  `json:"event_uid"`
	EventSummary         *string `json:"event_summary,omitempty"`
	PinCode              string  `json:"pin_code"`
	GenerationMethod     string  `json:"generation_method"`
	CustomPin            *string `json:"custom_pin,omitempty"`
	ValidFrom            string  `json:"valid_from"`
	ValidUntil           string  `json:"valid_until"`
	Status               string  `json:"status"`
	RegenerationEligible bool    `json:"regeneration_eligible"`
}

// GuestLockInfo is one lock a guest's code is assigned to.
type GuestLockInfo struct {
	LockID     string  `json:"lock_id"`
	LockName   string  `json:"lock_name"`
	Slot       int     `json:"slot_number"`
	SyncStatus string  `json:"sync_status"`
	OnLock     bool    `json:"on_lock"` // the current code was confirmed on the lock
	Error      *string `json:"error,omitempty"`
}

// GuestResponse is a booking with its code, times and locks.
type GuestResponse struct {
	ID               string               `json:"id"`
	CalendarID       string               `json:"calendar_id"`
	CalendarName     string               `json:"calendar_name"`
	EventSummary     *string              `json:"event_summary,omitempty"`
	PinCode          string               `json:"pin_code"`
	GenerationMethod string               `json:"generation_method"`
	ValidFrom        string               `json:"valid_from"`
	ValidUntil       string               `json:"valid_until"`
	Status           string               `json:"status"`
	Cancelled        bool                 `json:"cancelled"`
	CheckinDate      string               `json:"checkin_date"`
	CheckoutDate     string               `json:"checkout_date"`
	EarlyCheckin     *string              `json:"early_checkin,omitempty"`
	LateCheckout     *string              `json:"late_checkout,omitempty"`
	DefaultCheckin   string               `json:"default_checkin"`
	DefaultCheckout  string               `json:"default_checkout"`
	Locks            []GuestLockInfo      `json:"locks"`
	Limits           *calendar.StayLimits `json:"limits,omitempty"`
	// How the code was made (phone, dates, confirmation, random, custom),
	// the calendar's method, and why it differs (fallback).
	CodeSource       string  `json:"code_source"`
	CodeMethod       string  `json:"code_method"`
	CodeNote         *string `json:"code_note,omitempty"`
	ConfirmationCode *string `json:"confirmation_code,omitempty"`
	ReservationURL   *string `json:"reservation_url,omitempty"`
	PhoneLast4       *string `json:"phone_last4,omitempty"`
}

// ListGuestPins returns bookings: by default current and upcoming ones plus
// those that ended in the last 2 days; ?scope=all for every one; ?status= to
// filter by status.
func ListGuestPins(db *storage.DB, sync *calendar.SyncService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := `SELECT gp.id FROM guest_pins gp WHERE 1=1`
		var args []any
		if c := r.URL.Query().Get("calendar_id"); c != "" {
			q += " AND gp.calendar_id = ?"
			args = append(args, c)
		}
		if st := r.URL.Query().Get("status"); st != "" {
			q += " AND gp.status = ?"
			args = append(args, st)
		}
		if r.URL.Query().Get("scope") != "all" {
			// Cancelled bookings (dropped from the feed) only show under
			// "Show past bookings".
			q += " AND gp.valid_until > ? AND gp.cancelled = 0"
			args = append(args, time.Now().Add(-48*time.Hour).UTC())
		}
		q += " ORDER BY gp.valid_from"
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to query guest PINs")
			return
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		out := []GuestResponse{}
		for _, id := range ids {
			if g, err := loadGuest(r.Context(), db, sync, id); err == nil {
				out = append(out, *g)
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// loadGuest builds a booking's API view.
func loadGuest(ctx context.Context, db *storage.DB, sync *calendar.SyncService, id string) (*GuestResponse, error) {
	repo := storage.NewGuestPINRepository(db)
	p, err := repo.GetByID(ctx, id)
	if err != nil || p == nil {
		return nil, fmt.Errorf("guest PIN not found")
	}
	g := &GuestResponse{
		ID: p.ID, CalendarID: p.CalendarID, EventSummary: p.EventSummary, PinCode: p.PINCode,
		GenerationMethod: p.GenerationMethod, Status: p.Status, Cancelled: p.Cancelled,
		ValidFrom: p.ValidFrom.Format(time.RFC3339), ValidUntil: p.ValidUntil.Format(time.RFC3339),
		CheckinDate: p.CheckinDate, CheckoutDate: p.CheckoutDate, EarlyCheckin: p.EarlyCheckin, LateCheckout: p.LateCheckout,
		Locks: []GuestLockInfo{},
	}
	g.DefaultCheckin, g.DefaultCheckout = storage.StayTimes(ctx, db)
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(code_source, ''), COALESCE(code_method, ''), code_note, confirmation_code, reservation_url, phone_last4
		FROM guest_pins WHERE id = ?`, p.ID).Scan(&g.CodeSource, &g.CodeMethod, &g.CodeNote, &g.ConfirmationCode, &g.ReservationURL, &g.PhoneLast4)
	_ = db.QueryRowContext(ctx, `SELECT name FROM calendar_subscriptions WHERE id = ?`, p.CalendarID).Scan(&g.CalendarName)
	rows, err := db.QueryContext(ctx, `
		SELECT gpl.lock_id, COALESCE(ml.name, gpl.lock_id), gpl.slot_number, gpl.sync_status,
		       COALESCE(gpl.applied_code, '') = ?, gpl.error_message
		FROM guest_pin_locks gpl LEFT JOIN managed_locks ml ON ml.id = gpl.lock_id
		WHERE gpl.guest_pin_id = ? ORDER BY ml.name`, p.PINCode, p.ID)
	if err == nil {
		for rows.Next() {
			var l GuestLockInfo
			if rows.Scan(&l.LockID, &l.LockName, &l.Slot, &l.SyncStatus, &l.OnLock, &l.Error) == nil {
				g.Locks = append(g.Locks, l)
			}
		}
		rows.Close()
	}
	if sync != nil && !p.Cancelled && time.Now().Before(p.ValidUntil) && p.CheckinDate != "" {
		lim := sync.Limits(ctx, p)
		g.Limits = &lim
	}
	return g, nil
}

// SetGuestTimes sets a booking's early check-in / late checkout (HH:MM, or
// "" for the default).
func SetGuestTimes(db *storage.DB, sync *calendar.SyncService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			EarlyCheckin string `json:"early_checkin"`
			LateCheckout string `json:"late_checkout"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		id := mux.Vars(r)["id"]
		if _, err := sync.SetStayTimes(r.Context(), id, strings.TrimSpace(req.EarlyCheckin), strings.TrimSpace(req.LateCheckout)); err != nil {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, err.Error())
			return
		}
		g, err := loadGuest(r.Context(), db, sync, id)
		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, g)
	}
}

// GetGuestPin returns a single guest PIN by ID.
func GetGuestPin(db *storage.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		ctx := r.Context()

		var p GuestPinResponse
		err := db.QueryRowContext(ctx, `
			SELECT id, calendar_id, event_uid, event_summary, pin_code, generation_method,
			       custom_pin, valid_from, valid_until, status, regeneration_eligible
			FROM guest_pins WHERE id = ?
		`, id).Scan(&p.ID, &p.CalendarID, &p.EventUID, &p.EventSummary, &p.PinCode,
			&p.GenerationMethod, &p.CustomPin, &p.ValidFrom, &p.ValidUntil, &p.Status, &p.RegenerationEligible)

		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Guest PIN not found")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	}
}

// UpdateGuestPin updates a guest PIN (e.g., set custom PIN or status).
func UpdateGuestPin(db *storage.DB, hub *websocket.Hub, sync *calendar.SyncService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		ctx := r.Context()

		var req struct {
			CustomPin *string `json:"custom_pin"`
			Status    *string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}

		// If custom PIN is provided, update it
		if req.CustomPin != nil {
			code := strings.TrimSpace(*req.CustomPin)
			if !isDigits(code) || len(code) < 4 || len(code) > 8 {
				middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "PIN code must be 4-8 digits")
				return
			}
			// Each lock the guest PIN is on must accept this length.
			if rows, err := db.QueryContext(ctx, `SELECT lock_id FROM guest_pin_locks WHERE guest_pin_id = ? AND sync_status != 'removed'`, id); err == nil {
				var lockIDs []string
				for rows.Next() {
					var l string
					if rows.Scan(&l) == nil {
						lockIDs = append(lockIDs, l)
					}
				}
				rows.Close()
				for _, l := range lockIDs {
					if msg := storage.PinLengthCheck(ctx, db, l, code); msg != "" {
						middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, msg)
						return
					}
				}
			}
			// A lock silently refuses a code that is in another slot.
			var dup int
			_ = db.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM guest_pins WHERE pin_code = ? AND id != ? AND status != 'expired' AND cancelled = 0) +
				(SELECT COUNT(*) FROM static_pins WHERE pin_code = ?)`, code, id, code).Scan(&dup)
			if dup > 0 {
				middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, "Another current guest or a static PIN already uses this code")
				return
			}
			req.CustomPin = &code
			_, err := db.ExecContext(ctx, `
				UPDATE guest_pins SET
					custom_pin = ?,
					pin_code = ?,
					generation_method = 'custom',
					code_source = 'custom',
					code_note = NULL,
					updated_at = CURRENT_TIMESTAMP
				WHERE id = ?
			`, req.CustomPin, req.CustomPin, id)

			if err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update guest PIN")
				return
			}
		}

		// If status is provided, update it (for manual activation/deactivation)
		if req.Status != nil {
			validStatuses := map[string]bool{"pending": true, "active": true, "expired": true}
			if !validStatuses[*req.Status] {
				middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "Invalid status. Must be: pending, active, or expired")
				return
			}

			_, err := db.ExecContext(ctx, `
				UPDATE guest_pins SET
					status = ?,
					updated_at = CURRENT_TIMESTAMP
				WHERE id = ?
			`, req.Status, id)

			if err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update guest PIN status")
				return
			}

			// Broadcast status change
			if hub != nil {
				broadcaster := websocket.NewEventBroadcaster(hub)
				broadcaster.BroadcastPINStatusChanged(id, "guest", "manual", *req.Status, "")
			}
		}

		if sync != nil {
			sync.Changed()
		}

		// Return updated PIN
		var p GuestPinResponse
		err := db.QueryRowContext(ctx, `
			SELECT id, calendar_id, event_uid, event_summary, pin_code, generation_method,
			       custom_pin, valid_from, valid_until, status, regeneration_eligible
			FROM guest_pins WHERE id = ?
		`, id).Scan(&p.ID, &p.CalendarID, &p.EventUID, &p.EventSummary, &p.PinCode,
			&p.GenerationMethod, &p.CustomPin, &p.ValidFrom, &p.ValidUntil, &p.Status, &p.RegenerationEligible)

		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Guest PIN not found")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p)
	}
}

// RegenerateGuestPin gives a booking a new random code.
func RegenerateGuestPin(db *storage.DB, sync *calendar.SyncService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		if _, err := sync.Regenerate(r.Context(), id); err != nil {
			middleware.WriteError(w, http.StatusConflict, middleware.ErrConflict, err.Error())
			return
		}
		g, err := loadGuest(r.Context(), db, sync, id)
		if err != nil {
			middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, g)
	}
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
