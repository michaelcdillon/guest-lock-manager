package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/notify"
)

// GetNotifications returns HA's notify services and the configured targets.
func GetNotifications(n *notify.Notifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		services, err := n.Services(r.Context())
		resp := map[string]any{"services": services, "targets": n.Targets(r.Context())}
		if err != nil {
			resp["services"] = []string{}
			resp["error"] = "Couldn't list Home Assistant notify services: " + err.Error()
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// SaveNotifications stores the notification targets.
func SaveNotifications(n *notify.Notifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Targets []notify.Target `json:"targets"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if err := n.SaveTargets(r.Context(), req.Targets); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"targets": n.Targets(r.Context())})
	}
}

// TestNotification sends a test notification to one service.
func TestNotification(n *notify.Notifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Service string `json:"service"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Service == "" {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "service is required")
			return
		}
		if err := n.Test(r.Context(), req.Service); err != nil {
			middleware.WriteError(w, http.StatusBadGateway, middleware.ErrInternalError, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
