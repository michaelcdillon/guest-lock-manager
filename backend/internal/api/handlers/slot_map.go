package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/slotmap"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// GetSlotMap returns every slot on every managed lock. ?reveal=1 includes codes.
func GetSlotMap(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m, err := svc.Get(r.Context(), r.URL.Query().Get("reveal") == "1")
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to build slot map: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, m)
	}
}

type slotMapRequest struct {
	Decisions   slotmap.Decisions `json:"decisions"`
	Reveal      bool              `json:"reveal"`
	Fingerprint string            `json:"fingerprint"`
}

// PreviewSlotMap returns the map before and after the given decisions.
func PreviewSlotMap(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req slotMapRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		pv, err := svc.Preview(r.Context(), req.Decisions, req.Reveal)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to preview: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, pv)
	}
}

// ApplySlotMap records the decisions if the locks haven't changed since the
// preview (fingerprint) and nothing conflicts.
func ApplySlotMap(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req slotMapRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		pv, err := svc.Apply(r.Context(), req.Decisions, req.Fingerprint)
		var blocked *slotmap.ErrBlocked
		switch {
		case errors.Is(err, slotmap.ErrStale):
			writeJSON(w, http.StatusConflict, map[string]any{"error": "stale", "message": err.Error(), "preview": pv})
		case errors.As(err, &blocked):
			writeJSON(w, http.StatusConflict, map[string]any{"error": "conflicts", "message": err.Error(), "preview": pv})
		case err != nil:
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to apply: "+err.Error())
		default:
			writeJSON(w, http.StatusOK, map[string]any{"applied": true, "summary": pv.Summary})
		}
	}
}

// StartLockScan starts reading a lock's unknown slots in the background.
func StartLockScan(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := svc.StartScan(r.Context(), mux.Vars(r)["id"])
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, st)
	}
}

// CancelLockScan stops a running scan.
func CancelLockScan(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svc.CancelScan(mux.Vars(r)["id"])
		w.WriteHeader(http.StatusNoContent)
	}
}

// SetGuestRange sets the slot range every lock uses for calendar guest PINs.
// Upcoming stays whose slots weren't written yet move into the new range now.
func SetGuestRange(svc *slotmap.Service, assigner slotmap.GuestAssigner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Start int `json:"start"`
			End   int `json:"end"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if err := svc.SetGuestRange(r.Context(), req.Start, req.End); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		if assigner != nil {
			if _, err := assigner.AssignExistingGuests(r.Context(), ""); err != nil {
				log.Printf("Guest range %d-%d: reassigning upcoming stays: %v", req.Start, req.End, err)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// SlotMapProgress reports what the slot map load in progress is doing.
func SlotMapProgress(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, svc.CurrentProgress())
	}
}

type slotRefRequest struct {
	LockID string `json:"lock_id"`
	Slot   int    `json:"slot"`
}

// RetrySlotClear re-queues a failed clear.
func RetrySlotClear(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req slotRefRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if err := svc.RetryClear(r.Context(), req.LockID, req.Slot); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// CancelSlotClear forgets a failed clear.
func CancelSlotClear(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req slotRefRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if err := svc.CancelClear(r.Context(), req.LockID, req.Slot); err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ChangeLockPinLength writes the lock's PIN length setting. This deletes every
// code on Schlage/Allegion locks; the body must repeat the lock's name.
func ChangeLockPinLength(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Length  int    `json:"length"`
			Confirm string `json:"confirm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		got, err := svc.ChangePinLength(r.Context(), mux.Vars(r)["id"], req.Length, req.Confirm)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"pin_length": got})
	}
}

// SetLockTotalSlots sets the slot count of a lock that doesn't report one.
func SetLockTotalSlots(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Total int `json:"total_slots"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if err := svc.SetTotalSlots(r.Context(), mux.Vars(r)["id"], req.Total); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// SuggestStaticSlots suggests a free slot per lock for a static PIN:
// GET ?locks=id1,id2&pin_id=...
func SuggestStaticSlots(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var ids []string
		for _, id := range strings.Split(r.URL.Query().Get("locks"), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		out, err := svc.SuggestStaticSlots(r.Context(), ids, r.URL.Query().Get("pin_id"))
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// SetLockGuestEnabled turns calendar guest codes on or off for a lock.
func SetLockGuestEnabled(svc *slotmap.Service, assigner slotmap.GuestAssigner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		removed, added, err := svc.SetGuestEnabled(r.Context(), mux.Vars(r)["id"], req.Enabled, assigner)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"removing": removed, "assigned": added})
	}
}

// VerifyStaticPin reads a static PIN's slots back from its locks.
func VerifyStaticPin(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := svc.VerifyStaticPIN(r.Context(), mux.Vars(r)["id"])
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// RewriteStaticPin has a static PIN written to a lock again after a mismatch.
func RewriteStaticPin(svc *slotmap.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := mux.Vars(r)
		if err := svc.RewriteStatic(r.Context(), v["id"], v["lock_id"]); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}
