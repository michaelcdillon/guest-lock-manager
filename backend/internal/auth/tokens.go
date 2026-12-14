// Package auth handles API tokens for direct (non-ingress) access.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
)

// Scopes, from least to most access.
const (
	ScopeRead = "read" // GET endpoints, codes masked
	ScopeLock = "lock" // read + lock/unlock/refresh
	ScopeFull = "full" // everything except token management
)

// TokenPrefix starts every token, so leaked tokens are easy to recognise.
const TokenPrefix = "glm_"

var rank = map[string]int{ScopeRead: 1, ScopeLock: 2, ScopeFull: 3}

// Allows reports whether scope grants need.
func Allows(scope, need string) bool { return rank[scope] >= rank[need] && rank[need] > 0 }

// ValidScope reports whether s is a token scope.
func ValidScope(s string) bool { return rank[s] > 0 }

// Token is a stored token (never the secret itself).
type Token struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scope      string     `json:"scope"`
	Prefix     string     `json:"prefix"` // first characters, to tell tokens apart
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	LastUsedIP *string    `json:"last_used_ip,omitempty"`
	Expired    bool       `json:"expired"`
}

// Store keeps tokens in the database.
type Store struct {
	db      *storage.DB
	mu      sync.Mutex
	touched map[string]time.Time // id -> last last_used write
}

// NewStore creates a token store.
func NewStore(db *storage.DB) *Store { return &Store{db: db, touched: map[string]time.Time{}} }

func hash(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// Create makes a token and returns its secret (shown once) and record.
func (s *Store) Create(ctx context.Context, name, scope string, ttl time.Duration) (string, *Token, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, errors.New("give the token a name")
	}
	if !ValidScope(scope) {
		return "", nil, fmt.Errorf("scope must be read, lock or full")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	raw := TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	idb := make([]byte, 8)
	_, _ = rand.Read(idb)
	t := &Token{ID: hex.EncodeToString(idb), Name: name, Scope: scope, Prefix: raw[:len(TokenPrefix)+4], CreatedAt: time.Now().UTC()}
	if ttl > 0 {
		e := t.CreatedAt.Add(ttl)
		t.ExpiresAt = &e
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens (id, name, scope, token_hash, prefix, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, t.Scope, hash(raw), t.Prefix, t.CreatedAt, t.ExpiresAt); err != nil {
		return "", nil, err
	}
	return raw, t, nil
}

// List returns all tokens, newest first.
func (s *Store) List(ctx context.Context) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, scope, prefix, created_at, expires_at, last_used_at, last_used_ip FROM api_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	now := time.Now()
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Name, &t.Scope, &t.Prefix, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.LastUsedIP); err != nil {
			return nil, err
		}
		t.Expired = t.ExpiresAt != nil && now.After(*t.ExpiresAt)
		out = append(out, t)
	}
	return out, rows.Err()
}

// Revoke deletes a token. It stops working immediately.
func (s *Store) Revoke(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ErrInvalid is returned for unknown, malformed or expired tokens.
var ErrInvalid = errors.New("invalid or expired API token")

// Authenticate checks a presented token and records its use.
func (s *Store) Authenticate(ctx context.Context, raw, ip string) (*Token, error) {
	if !strings.HasPrefix(raw, TokenPrefix) || len(raw) < 20 {
		return nil, ErrInvalid
	}
	var t Token
	err := s.db.QueryRowContext(ctx, `SELECT id, name, scope, prefix, created_at, expires_at FROM api_tokens WHERE token_hash = ?`, hash(raw)).
		Scan(&t.ID, &t.Name, &t.Scope, &t.Prefix, &t.CreatedAt, &t.ExpiresAt)
	if err != nil {
		return nil, ErrInvalid
	}
	if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
		return nil, ErrInvalid
	}
	// Record use at most once a minute per token.
	s.mu.Lock()
	due := time.Since(s.touched[t.ID]) > time.Minute
	if due {
		s.touched[t.ID] = time.Now()
	}
	s.mu.Unlock()
	if due {
		_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, time.Now().UTC(), ip, t.ID)
	}
	return &t, nil
}
