// Package api provides HTTP routing and handlers for the REST API.
package api

import (
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/handlers"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/auth"
	"github.com/guest-lock-manager/backend/internal/calendar"
	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/notify"
	"github.com/guest-lock-manager/backend/internal/slotmap"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/websocket"
)

// NewRouter creates and configures the HTTP router with all API routes.
// This is a convenience wrapper that creates a router without sync services.
func NewRouter(db *storage.DB, hub *websocket.Hub, staticDir string) *mux.Router {
	return NewRouterWithServices(db, hub, staticDir, nil, nil, nil, nil, nil, nil, auth.NewStore(db))
}

// NewRouterWithServices creates and configures the HTTP router with all API routes
// and injects the sync service and scheduler for calendar sync operations.
func NewRouterWithServices(
	db *storage.DB,
	hub *websocket.Hub,
	staticDir string,
	syncService *calendar.SyncService,
	calendarScheduler *calendar.Scheduler,
	staticSync handlers.StaticPINSync,
	slotMap *slotmap.Service,
	monitor *lock.Monitor,
	notifier *notify.Notifier,
	tokens *auth.Store,
) *mux.Router {
	r := mux.NewRouter()

	// Apply global middleware
	r.Use(middleware.Logging)
	r.Use(middleware.ErrorRecovery)

	// API subrouter
	api := r.PathPrefix("/api").Subrouter()
	// Through the HA sidebar (ingress) HA has logged the user in; anything
	// else needs an API token.
	api.Use(middleware.Auth(tokens))
	api.HandleFunc("/whoami", handlers.WhoAmI()).Methods("GET")
	api.HandleFunc("/tokens", handlers.ListTokens(tokens)).Methods("GET")
	api.HandleFunc("/tokens", handlers.CreateToken(tokens)).Methods("POST")
	api.HandleFunc("/tokens/{id}", handlers.RevokeToken(tokens)).Methods("DELETE")

	// Health and status endpoints
	api.HandleFunc("/health", handlers.HealthCheck(db)).Methods("GET")
	api.HandleFunc("/status", handlers.Status(db, hub)).Methods("GET")
	api.HandleFunc("/dashboard", handlers.GetDashboard(db, monitor)).Methods("GET")

	// WebSocket endpoint
	api.HandleFunc("/ws", handlers.WebSocketUpgrade(hub)).Methods("GET")

	// Calendar endpoints
	api.HandleFunc("/calendars", handlers.ListCalendars(db)).Methods("GET")
	api.HandleFunc("/calendars", handlers.CreateCalendar(db, calendarScheduler)).Methods("POST")
	api.HandleFunc("/calendars/{id}", handlers.GetCalendar(db)).Methods("GET")
	api.HandleFunc("/calendars/{id}", handlers.UpdateCalendar(db, calendarScheduler)).Methods("PUT")
	api.HandleFunc("/calendars/{id}", handlers.DeleteCalendar(db, calendarScheduler)).Methods("DELETE")
	api.HandleFunc("/calendars/{id}/sync", handlers.SyncCalendar(db, hub, syncService)).Methods("POST")
	if syncService != nil {
		api.HandleFunc("/calendars/{id}/code-method", handlers.SetCalendarCodeMethod(syncService)).Methods("PUT")
	}
	api.HandleFunc("/calendars/{id}/locks", handlers.GetCalendarLocks(db)).Methods("GET")
	api.HandleFunc("/calendars/{id}/locks", handlers.UpdateCalendarLocks(db)).Methods("PUT")

	// Lock endpoints
	api.HandleFunc("/locks", handlers.ListLocks(db)).Methods("GET")
	api.HandleFunc("/locks/discover", handlers.DiscoverLocks(db)).Methods("POST")
	if notifier != nil {
		api.HandleFunc("/notifications", handlers.GetNotifications(notifier)).Methods("GET")
		api.HandleFunc("/notifications", handlers.SaveNotifications(notifier)).Methods("PUT")
		api.HandleFunc("/notifications/test", handlers.TestNotification(notifier)).Methods("POST")
	}
	if monitor != nil {
		// Before /locks/{id}, which would otherwise take "status" as an id.
		api.HandleFunc("/locks/status", handlers.GetLockStatuses(monitor)).Methods("GET")
	}
	api.HandleFunc("/locks/{id}", handlers.GetLock(db)).Methods("GET")
	api.HandleFunc("/locks/{id}", handlers.UpdateLock(db)).Methods("PUT")
	api.HandleFunc("/locks/{id}", handlers.DeleteLock(db)).Methods("DELETE")
	api.HandleFunc("/locks/{id}/pins", handlers.GetLockPins(db)).Methods("GET")

	// Guest PIN endpoints
	api.HandleFunc("/guest-pins", handlers.ListGuestPins(db, syncService)).Methods("GET")
	api.HandleFunc("/guest-pins/{id}", handlers.GetGuestPin(db)).Methods("GET")
	api.HandleFunc("/guest-pins/{id}", handlers.UpdateGuestPin(db, hub, syncService)).Methods("PATCH")
	if syncService != nil {
		api.HandleFunc("/guest-pins/{id}/regenerate", handlers.RegenerateGuestPin(db, syncService)).Methods("POST")
		api.HandleFunc("/guest-pins/{id}/times", handlers.SetGuestTimes(db, syncService)).Methods("PUT")
	}

	// Static PIN endpoints
	api.HandleFunc("/static-pins", handlers.ListStaticPins(db, staticSync)).Methods("GET")
	api.HandleFunc("/static-pins", handlers.CreateStaticPin(db, hub, staticSync)).Methods("POST")
	api.HandleFunc("/static-pins/{id}", handlers.GetStaticPin(db, staticSync)).Methods("GET")
	api.HandleFunc("/static-pins/{id}", handlers.UpdateStaticPin(db, hub, staticSync)).Methods("PUT")
	api.HandleFunc("/static-pins/{id}", handlers.DeleteStaticPin(db, hub, staticSync)).Methods("DELETE")
	api.HandleFunc("/static-pins/{id}/retry", handlers.RetryStaticPinSync(staticSync)).Methods("POST")

	// Live lock status and lock/unlock (need the lock monitor)
	if monitor != nil {
		api.HandleFunc("/locks/{id}/events", handlers.GetLockEvents(monitor)).Methods("GET")
		api.HandleFunc("/locks/{id}/refresh", handlers.RefreshLock(monitor)).Methods("POST")
		api.HandleFunc("/locks/{id}/lock", handlers.LockCommand(monitor, true)).Methods("POST")
		api.HandleFunc("/locks/{id}/unlock", handlers.LockCommand(monitor, false)).Methods("POST")
	}

	// Slot map (needs the lock manager; absent in NewRouter)
	if slotMap != nil {
		var assigner slotmap.GuestAssigner
		if syncService != nil {
			assigner = syncService
		}
		api.HandleFunc("/slot-map", handlers.GetSlotMap(slotMap)).Methods("GET")
		api.HandleFunc("/slot-map/progress", handlers.SlotMapProgress(slotMap)).Methods("GET")
		api.HandleFunc("/slot-map/preview", handlers.PreviewSlotMap(slotMap)).Methods("POST")
		api.HandleFunc("/slot-map/apply", handlers.ApplySlotMap(slotMap)).Methods("POST")
		api.HandleFunc("/locks/{id}/scan", handlers.StartLockScan(slotMap)).Methods("POST")
		api.HandleFunc("/locks/{id}/scan", handlers.CancelLockScan(slotMap)).Methods("DELETE")
		api.HandleFunc("/slot-map/guest-range", handlers.SetGuestRange(slotMap, assigner)).Methods("PUT")
		api.HandleFunc("/slot-map/suggest-static", handlers.SuggestStaticSlots(slotMap)).Methods("GET")
		api.HandleFunc("/locks/{id}/guest-codes", handlers.SetLockGuestEnabled(slotMap, assigner)).Methods("PUT")
		api.HandleFunc("/static-pins/{id}/verify", handlers.VerifyStaticPin(slotMap)).Methods("POST")
		api.HandleFunc("/static-pins/{id}/locks/{lock_id}/rewrite", handlers.RewriteStaticPin(slotMap)).Methods("POST")
		api.HandleFunc("/locks/{id}/total-slots", handlers.SetLockTotalSlots(slotMap)).Methods("PUT")
		api.HandleFunc("/locks/{id}/pin-length", handlers.ChangeLockPinLength(slotMap)).Methods("PUT")
		api.HandleFunc("/slot-map/clears/retry", handlers.RetrySlotClear(slotMap)).Methods("POST")
		api.HandleFunc("/slot-map/clears/cancel", handlers.CancelSlotClear(slotMap)).Methods("POST")
	}

	// Settings endpoints
	var zwState handlers.ZWaveConnState
	if monitor != nil {
		zwState = monitor
	}
	api.HandleFunc("/settings", handlers.GetSettings(db, zwState)).Methods("GET")
	api.HandleFunc("/settings", handlers.UpdateSettings(db, zwState)).Methods("PUT")

	// Serve static frontend files
	r.PathPrefix("/").Handler(cacheHeaders(http.FileServer(http.Dir(staticDir))))

	return r
}

// cacheHeaders makes the UI update reliably inside the Home Assistant ingress
// iframe, where a browser hard refresh does not reach. Vite's hashed bundles
// under /assets/ never change, so they can be cached for good; everything
// else (index.html) must be revalidated so it picks up new bundle names.
func cacheHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}
