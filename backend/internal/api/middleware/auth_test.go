package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/auth"
	"github.com/guest-lock-manager/backend/internal/storage"
)

func TestAuth(t *testing.T) {
	db, err := storage.NewDB(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	store := auth.NewStore(db)
	ctx := context.Background()
	read, _, _ := store.Create(ctx, "dash", auth.ScopeRead, 0)
	lock, _, _ := store.Create(ctx, "ha", auth.ScopeLock, 0)
	full, _, _ := store.Create(ctx, "admin", auth.ScopeFull, 0)
	old, _, _ := store.Create(ctx, "old", auth.ScopeFull, time.Nanosecond)
	time.Sleep(time.Millisecond)

	r := mux.NewRouter()
	api := r.PathPrefix("/api").Subrouter()
	api.Use(Auth(store))
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"name":"x","pin_code":"123456","locks":[{"code":"999999"}]}]`))
	}
	api.HandleFunc("/health", ok).Methods("GET")
	api.HandleFunc("/guest-pins", ok).Methods("GET")
	api.HandleFunc("/static-pins", ok).Methods("POST")
	api.HandleFunc("/locks/{id}/lock", ok).Methods("POST")
	api.HandleFunc("/tokens", ok).Methods("GET")

	do := func(method, path, ip, token string) (int, string) {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = ip + ":5555"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	lan := "192.168.1.50"
	cases := []struct {
		name, method, path, ip, token string
		want                          int
		masked                        bool
	}{
		{"health open", "GET", "/api/health", lan, "", 200, false},
		{"ingress no token", "POST", "/api/static-pins", IngressProxyIP, "", 200, false},
		{"ingress tokens", "GET", "/api/tokens", IngressProxyIP, "", 200, false},
		{"lan no token", "GET", "/api/guest-pins", lan, "", 401, false},
		{"lan bad token", "GET", "/api/guest-pins", lan, "glm_nope_nope_nope_nope", 401, false},
		{"expired", "GET", "/api/guest-pins", lan, old, 401, false},
		{"read get masked", "GET", "/api/guest-pins", lan, read, 200, true},
		{"read post", "POST", "/api/static-pins", lan, read, 403, false},
		{"read lock", "POST", "/api/locks/1/lock", lan, read, 403, false},
		{"lock lock", "POST", "/api/locks/1/lock", lan, lock, 200, false},
		{"lock post", "POST", "/api/static-pins", lan, lock, 403, false},
		{"full post", "POST", "/api/static-pins", lan, full, 200, false},
		{"full get unmasked", "GET", "/api/guest-pins", lan, full, 200, false},
		{"full tokens", "GET", "/api/tokens", lan, full, 403, false},
		{"spoofed header", "GET", "/api/guest-pins", lan, "", 401, false},
	}
	for _, c := range cases {
		code, body := do(c.method, c.path, c.ip, c.token)
		if code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, code, c.want, body)
			continue
		}
		if code == 200 && strings.Contains(c.path, "guest-pins") {
			hasCode := strings.Contains(body, "123456") || strings.Contains(body, "999999")
			if c.masked == hasCode {
				t.Errorf("%s: masked=%v but body %s", c.name, c.masked, body)
			}
		}
	}
	// Revoked tokens stop working.
	list, _ := store.List(ctx)
	for _, tk := range list {
		if tk.Name == "admin" {
			_ = store.Revoke(ctx, tk.ID)
		}
	}
	if code, _ := do("GET", "/api/guest-pins", lan, full); code != 401 {
		t.Errorf("revoked token: %d", code)
	}
}
