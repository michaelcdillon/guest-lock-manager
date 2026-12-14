package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"github.com/guest-lock-manager/backend/internal/api/middleware"
	"github.com/guest-lock-manager/backend/internal/auth"
)

// ListTokens returns API tokens (never their secrets) and how the caller is
// signed in.
func ListTokens(store *auth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := store.List(r.Context())
		if err != nil {
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to list tokens")
			return
		}
		writeJSON(w, http.StatusOK, list)
	}
}

// CreateToken makes a token; its secret is in the response only this once.
func CreateToken(store *auth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name          string `json:"name"`
			Scope         string `json:"scope"`
			ExpiresInDays int    `json:"expires_in_days"` // 0 = never
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrBadRequest, "Invalid request body")
			return
		}
		if req.ExpiresInDays < 0 || req.ExpiresInDays > 3660 {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, "expires_in_days must be 0 (never) to 3660")
			return
		}
		raw, tok, err := store.Create(r.Context(), req.Name, req.Scope, time.Duration(req.ExpiresInDays)*24*time.Hour)
		if err != nil {
			middleware.WriteError(w, http.StatusBadRequest, middleware.ErrValidation, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"token": raw, "info": tok})
	}
}

// RevokeToken deletes a token.
func RevokeToken(store *auth.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := store.Revoke(r.Context(), mux.Vars(r)["id"]); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				middleware.WriteError(w, http.StatusNotFound, middleware.ErrNotFound, "Token not found")
				return
			}
			middleware.WriteError(w, http.StatusInternalServerError, middleware.ErrInternalError, "Failed to revoke token")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// WhoAmI tells the UI whether it's in the HA sidebar or using a token.
func WhoAmI() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := middleware.PrincipalFrom(r.Context())
		out := map[string]any{"ingress": false}
		if p != nil {
			out = map[string]any{"ingress": p.Ingress, "scope": p.Scope, "token_name": p.TokenName}
		}
		writeJSON(w, http.StatusOK, out)
	}
}
