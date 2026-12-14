package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// LockRepository provides data access for managed locks.
type LockRepository struct {
	BaseRepository
}

// NewLockRepository creates a new lock repository.
func NewLockRepository(db *DB) *LockRepository {
	return &LockRepository{
		BaseRepository: NewBaseRepository(db),
	}
}

// Create inserts a new managed lock.
func (r *LockRepository) Create(ctx context.Context, lock *models.ManagedLock) error {
	lock.ID = GenerateID()
	lock.CreatedAt = r.Now()
	lock.UpdatedAt = r.Now()

	_, err := r.DB().ExecContext(ctx, `
		INSERT INTO managed_locks (
			id, entity_id, name, protocol, total_slots, guest_slots, static_slots,
			online, state, battery_level, last_seen_at, direct_integration, created_at, updated_at, guest_enabled
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`,
		lock.ID, lock.EntityID, lock.Name, lock.Protocol,
		lock.TotalSlots, lock.GuestSlots, lock.StaticSlots,
		lock.Online, lock.State, lock.BatteryLevel, lock.LastSeenAt,
		lock.DirectIntegration, lock.CreatedAt, lock.UpdatedAt,
	)

	if err != nil {
		return fmt.Errorf("inserting lock: %w", err)
	}

	return nil
}

// GetByID retrieves a lock by its ID.
func (r *LockRepository) GetByID(ctx context.Context, id string) (*models.ManagedLock, error) {
	lock := &models.ManagedLock{}

	err := r.DB().QueryRowContext(ctx, `
		SELECT id, entity_id, name, protocol, total_slots, guest_slots, static_slots,
			   online, state, battery_level, last_seen_at, direct_integration, created_at, updated_at,
			   pin_length, COALESCE(pin_length_source, '')
		FROM managed_locks WHERE id = ?
	`, id).Scan(
		&lock.ID, &lock.EntityID, &lock.Name, &lock.Protocol,
		&lock.TotalSlots, &lock.GuestSlots, &lock.StaticSlots,
		&lock.Online, &lock.State, &lock.BatteryLevel, &lock.LastSeenAt,
		&lock.DirectIntegration, &lock.CreatedAt, &lock.UpdatedAt,
		&lock.PinLength, &lock.PinLengthSource,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("querying lock: %w", err)
	}

	return lock, nil
}

// GetByEntityID retrieves a lock by its Home Assistant entity ID.
func (r *LockRepository) GetByEntityID(ctx context.Context, entityID string) (*models.ManagedLock, error) {
	lock := &models.ManagedLock{}

	err := r.DB().QueryRowContext(ctx, `
		SELECT id, entity_id, name, protocol, total_slots, guest_slots, static_slots,
			   online, state, battery_level, last_seen_at, direct_integration, created_at, updated_at,
			   pin_length, COALESCE(pin_length_source, '')
		FROM managed_locks WHERE entity_id = ?
	`, entityID).Scan(
		&lock.ID, &lock.EntityID, &lock.Name, &lock.Protocol,
		&lock.TotalSlots, &lock.GuestSlots, &lock.StaticSlots,
		&lock.Online, &lock.State, &lock.BatteryLevel, &lock.LastSeenAt,
		&lock.DirectIntegration, &lock.CreatedAt, &lock.UpdatedAt,
		&lock.PinLength, &lock.PinLengthSource,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("querying lock: %w", err)
	}

	return lock, nil
}

// List retrieves all managed locks.
func (r *LockRepository) List(ctx context.Context) ([]models.ManagedLock, error) {
	rows, err := r.DB().QueryContext(ctx, `
		SELECT id, entity_id, name, protocol, total_slots, guest_slots, static_slots,
			   online, state, battery_level, last_seen_at, direct_integration, created_at, updated_at,
			   pin_length, COALESCE(pin_length_source, '')
		FROM managed_locks
		ORDER BY name
	`)
	if err != nil {
		return nil, fmt.Errorf("querying locks: %w", err)
	}
	defer rows.Close()

	var locks []models.ManagedLock
	for rows.Next() {
		var lock models.ManagedLock
		if err := rows.Scan(
			&lock.ID, &lock.EntityID, &lock.Name, &lock.Protocol,
			&lock.TotalSlots, &lock.GuestSlots, &lock.StaticSlots,
			&lock.Online, &lock.State, &lock.BatteryLevel, &lock.LastSeenAt,
			&lock.DirectIntegration, &lock.CreatedAt, &lock.UpdatedAt,
			&lock.PinLength, &lock.PinLengthSource,
		); err != nil {
			return nil, fmt.Errorf("scanning lock: %w", err)
		}
		locks = append(locks, lock)
	}

	return locks, rows.Err()
}

// Update updates an existing lock.
func (r *LockRepository) Update(ctx context.Context, lock *models.ManagedLock) error {
	lock.UpdatedAt = r.Now()

	result, err := r.DB().ExecContext(ctx, `
		UPDATE managed_locks SET
			name = ?, protocol = ?, total_slots = ?, guest_slots = ?, static_slots = ?,
			online = ?, state = ?, battery_level = ?, last_seen_at = ?, direct_integration = ?,
			updated_at = ?
		WHERE id = ?
	`,
		lock.Name, lock.Protocol, lock.TotalSlots, lock.GuestSlots, lock.StaticSlots,
		lock.Online, lock.State, lock.BatteryLevel, lock.LastSeenAt, lock.DirectIntegration,
		lock.UpdatedAt, lock.ID,
	)

	if err != nil {
		return fmt.Errorf("updating lock: %w", err)
	}

	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return fmt.Errorf("lock not found: %s", lock.ID)
	}

	return nil
}

// Delete removes a lock by ID.
func (r *LockRepository) Delete(ctx context.Context, id string) error {
	result, err := r.DB().ExecContext(ctx, "DELETE FROM managed_locks WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("deleting lock: %w", err)
	}

	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return fmt.Errorf("lock not found: %s", id)
	}

	return nil
}

// UpdateStatus updates the online status and battery level of a lock.
func (r *LockRepository) UpdateStatus(ctx context.Context, id string, online bool, batteryLevel *int) error {
	now := time.Now().UTC()

	_, err := r.DB().ExecContext(ctx, `
		UPDATE managed_locks SET
			online = ?, battery_level = ?, last_seen_at = ?, updated_at = ?
		WHERE id = ?
	`, online, batteryLevel, now, now, id)

	if err != nil {
		return fmt.Errorf("updating lock status: %w", err)
	}

	return nil
}

// PinLengthCheck returns a message if code doesn't have the length the lock
// enforces (its own length setting), or "" if it fits or the length is unknown.
func PinLengthCheck(ctx context.Context, db *DB, lockID, code string) string {
	var name string
	var n sql.NullInt64
	var src sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT name, pin_length, pin_length_source FROM managed_locks WHERE id = ?`, lockID).
		Scan(&name, &n, &src); err != nil {
		return ""
	}
	if n.Valid && n.Int64 > 0 && n.Int64 < MinPinLength {
		return fmt.Sprintf("%s uses %d-digit codes; the add-on needs at least %d digits, so it can't program this lock", name, n.Int64, MinPinLength)
	}
	if n.Valid && src.String == "config" && int(n.Int64) != len(code) {
		return fmt.Sprintf("%s only accepts %d-digit codes (its User Code PIN Length setting); this code has %d digits", name, n.Int64, len(code))
	}
	return ""
}

// LockEligibility says which PINs a lock may receive.
type LockEligibility struct {
	Guest  bool   `json:"guest_eligible"`
	Static bool   `json:"static_eligible"`
	Reason string `json:"eligibility_note,omitempty"`
}

// GuestPolicy is how guest PIN length is chosen across all locks.
//
// Every calendar's guests get one code for all locks, so guest codes use the
// shortest PIN length (>= 4) known among the managed locks. A lock known to
// use a different length is not given guest PINs until its length matches. A
// lock whose codes are shorter than 4 digits gets no guest or static PINs.
// Locks of unknown length follow the shared length.
type GuestPolicy struct {
	// Length is the shared guest PIN length; 0 = no lock length is known, so
	// the Settings min/max apply.
	Length int
	Locks  map[string]LockEligibility
}

// MinPinLength is the shortest code the add-on will program.
const MinPinLength = 4

// LoadGuestPolicy computes the guest PIN length and each lock's eligibility.
func LoadGuestPolicy(ctx context.Context, db *DB) (*GuestPolicy, error) {
	rng := LoadGuestRange(ctx, db)
	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(pin_length, 0), COALESCE(pin_length_source, ''), total_slots, guest_enabled FROM managed_locks`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id    string
		n     int
		src   string
		total int
		on    bool
	}
	var all []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.id, &r.n, &r.src, &r.total, &r.on) == nil {
			all = append(all, r)
		}
	}
	rows.Close()

	p := &GuestPolicy{Locks: map[string]LockEligibility{}}
	// The guest code length comes from the locks that get guest codes.
	for _, r := range all {
		if r.on && r.n >= MinPinLength && (p.Length == 0 || r.n < p.Length) {
			p.Length = r.n
		}
	}
	for _, r := range all {
		e := LockEligibility{Guest: true, Static: true}
		how := "its length setting"
		if r.src == "codes" {
			how = "the codes on it"
		}
		switch {
		case r.n > 0 && r.n < MinPinLength:
			e = LockEligibility{Reason: fmt.Sprintf("Uses %d-digit codes (from %s); the add-on needs at least %d digits, so it gets no guest or static PINs", r.n, how, MinPinLength)}
		case r.n > 0 && p.Length > 0 && r.n != p.Length:
			e.Guest = false
			e.Reason = fmt.Sprintf("Uses %d-digit codes (from %s) but guest codes are %d digits, so it gets no guest PINs. Change its PIN length to %d to include it", r.n, how, p.Length, p.Length)
		case r.n == 0:
			e.Reason = "PIN length unknown; guest PINs follow the other locks"
		}
		if !r.on && e.Guest {
			e.Guest = false
			e.Reason = "Guest codes are turned off for this lock (Lock PIN Management)"
		}
		if _, _, ok := rng.For(r.total); !ok && e.Guest {
			e.Guest = false
			e.Reason = fmt.Sprintf("Has %d slots, so none of the guest range %d-%d fits; it gets no guest PINs", r.total, rng.Start, rng.End)
		}
		p.Locks[r.id] = e
	}
	return p, nil
}

// GuestRange is the slot range used for calendar guest PINs on every lock.
type GuestRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
	// Default is true when no range was set and it was derived from the locks.
	Default bool `json:"default"`
}

// For clips the shared range to a lock with total slots. ok is false when
// the lock has no slot in the range.
func (g GuestRange) For(total int) (start, end int, ok bool) {
	start, end = g.Start, g.End
	if end > total {
		end = total
	}
	return start, end, start >= 1 && start <= end
}

// LoadGuestRange returns the shared guest range: the one set by the user, or
// the top 10 slots of the smallest lock.
func LoadGuestRange(ctx context.Context, db *DB) GuestRange {
	var startStr, endStr string
	_ = db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'guest_slot_start'`).Scan(&startStr)
	_ = db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'guest_slot_end'`).Scan(&endStr)
	var g GuestRange
	if _, err := fmt.Sscanf(startStr, "%d", &g.Start); err == nil {
		if _, err := fmt.Sscanf(endStr, "%d", &g.End); err == nil && g.Start >= 1 && g.End >= g.Start {
			return g
		}
	}
	minTotal := 0
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(MIN(total_slots), 0) FROM managed_locks`).Scan(&minTotal)
	if minTotal <= 0 {
		minTotal = 30
	}
	g = GuestRange{Start: minTotal - 9, End: minTotal, Default: true}
	if g.Start < 1 {
		g.Start = 1
	}
	return g
}

// SaveGuestRange stores the shared guest range.
func SaveGuestRange(ctx context.Context, db *DB, start, end int) error {
	for k, v := range map[string]int{"guest_slot_start": start, "guest_slot_end": end} {
		if _, err := db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, fmt.Sprint(v)); err != nil {
			return err
		}
	}
	return nil
}
