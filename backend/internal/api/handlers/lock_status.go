package handlers

import (
	"log"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/lock"
)

// GetLockStatuses returns live state, battery, alerts and last activity for
// every managed lock.
func GetLockStatuses(mon *lock.Monitor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := mon.Status(r.Context())
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to read lock status: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	}
}

// GetLockEvents returns a lock's recent activity (?limit=, default 20).
func GetLockEvents(mon *lock.Monitor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 200 {
			limit = 20
		}
		ev, err := mon.Events(r.Context(), mux.Vars(r)["id"], limit)
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to read lock events: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ev)
	}
}

// LockCommand locks (lock=true) or unlocks a lock through Home Assistant.
//
// SECURITY: unauthenticated until API security lands; see lock.Monitor.Command.
func LockCommand(mon *lock.Monitor, doLock bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := mux.Vars(r)["id"]
		what := "unlock"
		if doLock {
			what = "lock"
		}
		log.Printf("Lock command: %s lock %s (from %s)", what, id, r.RemoteAddr)
		if err := mon.Command(r.Context(), id, doLock); err != nil {
			middleware.WriteError(w, http.StatusBadGateway, middleware.ErrInternalError, "Failed to "+what+": "+err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// RefreshLock asks a lock for its current state (wakes it) and returns the
// refresh result with every lock's status.
func RefreshLock(mon *lock.Monitor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := mon.Refresh(r.Context(), mux.Vars(r)["id"])
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Failed to refresh: "+err.Error())
			return
		}
		st, _ := mon.Status(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"result": res, "status": st})
	}
}
