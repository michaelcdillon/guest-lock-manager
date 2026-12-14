package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/auth"
)

// IngressProxyIP is where Home Assistant's ingress proxy (the Supervisor)
// connects from. Requests from it were already authenticated by HA.
var IngressProxyIP = func() string {
	if v := os.Getenv("GLM_INGRESS_PROXY_IP"); v != "" {
		return v
	}
	return "172.30.32.2"
}()

// Principal is who is making a request.
type Principal struct {
	Ingress   bool   // through the HA sidebar (HA login)
	TokenID   string // else the API token used
	TokenName string
	Scope     string
}

type principalKey struct{}

// PrincipalFrom returns the request's principal, if any.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// RemoteIP is the request's peer address (proxy headers are not trusted).
func RemoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// requiredScope is what a route needs from a token: "" means open,
// "ingress" means only through the HA sidebar.
func requiredScope(method, path string) string {
	switch {
	case path == "/api/health":
		return ""
	case strings.HasPrefix(path, "/api/tokens"):
		return "ingress"
	case method == http.MethodPost && (strings.HasSuffix(path, "/lock") || strings.HasSuffix(path, "/unlock") || strings.HasSuffix(path, "/refresh")) &&
		strings.HasPrefix(path, "/api/locks/{id}"):
		return auth.ScopeLock
	case method == http.MethodGet || method == http.MethodHead:
		return auth.ScopeRead
	}
	return auth.ScopeFull
}

// tokenFrom reads a token from Authorization: Bearer, X-API-Key, or (for the
// WebSocket, where browsers can't set headers) ?token=.
func tokenFrom(r *http.Request, allowQuery bool) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if h := r.Header.Get("X-API-Key"); h != "" {
		return strings.TrimSpace(h)
	}
	if allowQuery {
		return r.URL.Query().Get("token")
	}
	return ""
}

// denials rate-limits denial logging per IP.
var (
	denyMu  sync.Mutex
	denyLog = map[string]time.Time{}
)

func logDenied(ip, path, why string) {
	denyMu.Lock()
	defer denyMu.Unlock()
	if time.Since(denyLog[ip]) < time.Minute {
		return
	}
	denyLog[ip] = time.Now()
	log.Printf("API access denied from %s to %s: %s", ip, path, why)
}

// Auth lets ingress requests through and requires a token with enough scope
// for everything else. Tokens below full scope get PIN codes masked.
func Auth(store *auth.Store) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tmpl := r.URL.Path
			if route := mux.CurrentRoute(r); route != nil {
				if t, err := route.GetPathTemplate(); err == nil {
					tmpl = t
				}
			}
			need := requiredScope(r.Method, tmpl)
			ip := RemoteIP(r)
			if ip == IngressProxyIP {
				ctx := context.WithValue(r.Context(), principalKey{}, &Principal{Ingress: true, Scope: auth.ScopeFull})
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			if need == "" {
				next.ServeHTTP(w, r)
				return
			}
			if need == "ingress" {
				logDenied(ip, tmpl, "token management is only available from the Home Assistant sidebar")
				WriteError(w, http.StatusForbidden, "forbidden", "API tokens can only be managed from the Home Assistant sidebar")
				return
			}
			raw := tokenFrom(r, tmpl == "/api/ws")
			if raw == "" {
				logDenied(ip, tmpl, "no token")
				w.Header().Set("WWW-Authenticate", `Bearer realm="guest-lock-manager"`)
				WriteError(w, http.StatusUnauthorized, "unauthorized", "An API token is required. Create one in Settings → API tokens (from the Home Assistant sidebar).")
				return
			}
			tok, err := store.Authenticate(r.Context(), raw, ip)
			if err != nil {
				logDenied(ip, tmpl, err.Error())
				w.Header().Set("WWW-Authenticate", `Bearer realm="guest-lock-manager", error="invalid_token"`)
				WriteError(w, http.StatusUnauthorized, "unauthorized", "The API token is invalid, expired or revoked")
				return
			}
			if !auth.Allows(tok.Scope, need) {
				logDenied(ip, tmpl, "token "+tok.Name+" has scope "+tok.Scope+", needs "+need)
				WriteError(w, http.StatusForbidden, "forbidden", "This token's scope ("+tok.Scope+") doesn't allow this; it needs "+need)
				return
			}
			ctx := context.WithValue(r.Context(), principalKey{}, &Principal{TokenID: tok.ID, TokenName: tok.Name, Scope: tok.Scope})
			r = r.WithContext(ctx)
			if tok.Scope == auth.ScopeFull || tmpl == "/api/ws" {
				next.ServeHTTP(w, r)
				return
			}
			// Mask PIN codes (and calendar feed URLs, which are secrets).
			rec := &bufferWriter{header: http.Header{}, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			body := rec.buf.Bytes()
			if strings.Contains(rec.header.Get("Content-Type"), "json") {
				body = maskJSON(body, strings.HasPrefix(tmpl, "/api/calendars"))
			}
			for k, v := range rec.header {
				w.Header()[k] = v
			}
			w.Header().Del("Content-Length")
			w.WriteHeader(rec.status)
			_, _ = w.Write(body)
		})
	}
}

type bufferWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (b *bufferWriter) Header() http.Header         { return b.header }
func (b *bufferWriter) WriteHeader(s int)           { b.status = s }
func (b *bufferWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }

// secretKeys are JSON fields masked for tokens below full scope.
var secretKeys = map[string]bool{"pin_code": true, "custom_pin": true, "code": true, "applied_code": true, "phone_last4": true}

func maskJSON(body []byte, calendars bool) []byte {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return body
	}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && (secretKeys[k] || (calendars && k == "url")) {
					if s != "" {
						t[k] = "••••"
					}
					continue
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return append(out, '\n')
}
