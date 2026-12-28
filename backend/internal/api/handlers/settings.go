package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/storage"
)

// SettingsResponse represents settings in API responses.
type SettingsResponse struct {
	DefaultSyncIntervalMin string `json:"default_sync_interval_min"`
	MinPinLength           string `json:"min_pin_length"`
	MaxPinLength           string `json:"max_pin_length"`
	CheckinTime            string `json:"checkin_time"`
	CheckoutTime           string `json:"checkout_time"`
	BatteryEfficientMode   string `json:"battery_efficient_mode"`
	BatchWindowSeconds     string `json:"batch_window_seconds"`
	ZWaveJSUIWSURL         string `json:"zwave_js_ui_ws_url"`
}

// ZWaveStatus is the Z-Wave JS server address in use and how it was chosen.
type ZWaveStatus struct {
	// URL is the address in use (configured or discovered).
	URL string `json:"zwave_js_ui_ws_url_effective"`
	// Auto: no URL is set, so it is discovered.
	Auto bool `json:"zwave_js_ui_ws_url_auto"`
	// FromOption: the add-on configuration sets the URL; Settings can't change it.
	FromOption bool `json:"zwave_js_ui_ws_url_from_option"`
	// Connected: the shared connection to the server is up.
	Connected bool `json:"zwave_connected"`
}

// settingsResponse is the stored settings plus the live Z-Wave JS status.
type settingsResponse struct {
	SettingsResponse
	ZWaveStatus
}

func zwaveStatus(zw ZWaveConnState) ZWaveStatus {
	st := ZWaveStatus{URL: lock.GetZWaveJSUIURL(), Auto: lock.ZWaveJSUIURLIsAuto(), FromOption: lock.ZWaveJSUIURLFromOption()}
	if zw != nil {
		st.Connected, _ = zw.Connected()
	}
	return st
}

// ZWaveConnState reports whether the shared Z-Wave JS connection is up.
type ZWaveConnState interface {
	Connected() (bool, string)
}

// GetSettings returns all settings.
func GetSettings(db *storage.DB, zw ZWaveConnState) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		rows, err := db.QueryContext(ctx, "SELECT key, value FROM settings")
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to query settings")
			return
		}
		defer rows.Close()

		settings := make(map[string]string)
		for rows.Next() {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				continue
			}
			settings[key] = value
		}

		response := SettingsResponse{
			DefaultSyncIntervalMin: settings["default_sync_interval_min"],
			MinPinLength:           settings["min_pin_length"],
			MaxPinLength:           settings["max_pin_length"],
			CheckinTime:            settings["checkin_time"],
			CheckoutTime:           settings["checkout_time"],
			BatteryEfficientMode:   settings["battery_efficient_mode"],
			BatchWindowSeconds:     settings["batch_window_seconds"],
			ZWaveJSUIWSURL:         settings["zwave_js_ui_ws_url"],
		}

		// zwave_js_ui_ws_url stays what Settings stores ("" = discover); the
		// address in use is reported separately so saving doesn't pin it.
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(settingsResponse{response, zwaveStatus(zw)})
	}
}

// UpdateSettings updates settings.
func UpdateSettings(db *storage.DB, zw ZWaveConnState) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		var req SettingsResponse
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}

		// Update each setting
		settings := map[string]string{
			"default_sync_interval_min": req.DefaultSyncIntervalMin,
			"min_pin_length":            req.MinPinLength,
			"max_pin_length":            req.MaxPinLength,
			"checkin_time":              req.CheckinTime,
			"checkout_time":             req.CheckoutTime,
			"battery_efficient_mode":    req.BatteryEfficientMode,
			"batch_window_seconds":      req.BatchWindowSeconds,
			"zwave_js_ui_ws_url":        req.ZWaveJSUIWSURL,
		}

		for key, value := range settings {
			if value != "" {
				_, err := db.ExecContext(ctx, `
					INSERT INTO settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
					ON CONFLICT(key) DO UPDATE SET value = ?, updated_at = CURRENT_TIMESTAMP
				`, key, value, value)
				if err != nil {
					middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update settings")
					return
				}
			}
		}

		// A blank Z-Wave JS URL means "discover": forget any saved one.
		req.ZWaveJSUIWSURL = strings.TrimSpace(req.ZWaveJSUIWSURL)
		if req.ZWaveJSUIWSURL == "" {
			if _, err := db.ExecContext(ctx, `DELETE FROM settings WHERE key = 'zwave_js_ui_ws_url'`); err != nil {
				middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to update settings")
				return
			}
		}
		// Takes effect now, unless the add-on configuration sets the URL.
		lock.SetZWaveJSUIURL(req.ZWaveJSUIWSURL)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(settingsResponse{req, zwaveStatus(zw)})
	}
}
