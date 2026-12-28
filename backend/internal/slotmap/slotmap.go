// Package slotmap builds a per-lock view of every user code slot (what the
// lock holds, per the Z-Wave JS cache, and what the add-on has assigned to
// it), and previews and applies user decisions such as importing existing
// codes as static PINs, reserving slots, and moving PINs between slots.
//
// Preview and apply share one engine, so the "after" view the user approves
// is exactly what gets written.
package slotmap

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/pin"
	"github.com/guest-lock-manager/backend/internal/storage"
)

// LockReader reads user code state from the locks.
type LockReader interface {
	UserCodeStates(ctx context.Context, lockIDs []string, progress func(string)) (map[string]*lock.UserCodeState, map[string]error)
	ReadSlot(ctx context.Context, lockID string, slot int) (lock.UserCodeSlot, bool, error)
	// Queue batches a write to a lock (see lock.Manager.Queue).
	Queue(op lock.PINOperation)
	// SetPinLength writes the lock's user code length setting.
	SetPinLength(ctx context.Context, lockID string, length int) (int, error)
	// WriteWarning describes a lock that stopped confirming code changes.
	WriteWarning(lockID string) string
	// ResetWriteBackoff lifts a lock's failure pauses (the user asked to retry).
	ResetWriteBackoff(lockID string)
}

// StaticSync is the part of the static PIN scheduler the slot map needs.
type StaticSync interface {
	ForceEvaluate()
	Phase(pinID, lockID string) (pin.Phase, bool)
}

// Service serves the slot map.
type Service struct {
	db    *storage.DB
	locks LockReader
	sync  StaticSync

	scanMu sync.Mutex
	scans  map[string]*scan

	progMu sync.Mutex
	prog   Progress

	notifier FailureNotifier

	clearMu  sync.Mutex
	clearing map[string]bool // lockID|slot queued or writing
}

// Progress describes the slot map load in progress, for the UI.
type Progress struct {
	Active bool   `json:"active"`
	Step   int    `json:"step"`
	Total  int    `json:"total"`
	Text   string `json:"text"`
}

const loadSteps = 5

func (s *Service) setProgress(step int, text string) {
	s.progMu.Lock()
	s.prog = Progress{Active: step < loadSteps, Step: step, Total: loadSteps, Text: text}
	s.progMu.Unlock()
}

// CurrentProgress returns what the latest load is doing.
func (s *Service) CurrentProgress() Progress {
	s.progMu.Lock()
	defer s.progMu.Unlock()
	return s.prog
}

// New creates the slot map service.
// FailureNotifier is told about failures worth a notification.
type FailureNotifier interface {
	Failure(title, message string)
}

// SetNotifier sets who is told about failed clears and check mismatches.
func (s *Service) SetNotifier(n FailureNotifier) { s.notifier = n }

func New(db *storage.DB, locks LockReader, sync StaticSync) *Service {
	return &Service{db: db, locks: locks, sync: sync, scans: map[string]*scan{}, clearing: map[string]bool{}}
}

// ---------------------------------------------------------------------------
// Response types

// Map is the whole slot map.
type Map struct {
	Locks []LockMap `json:"locks"`
	// GuestRange is the shared guest slot range (each lock uses the part of
	// it that fits).
	GuestRange  storage.GuestRange `json:"guest_range"`
	Fingerprint string             `json:"fingerprint"`
}

// LockMap is one lock's slots.
type LockMap struct {
	LockID     string `json:"lock_id"`
	Name       string `json:"name"`
	EntityID   string `json:"entity_id"`
	Protocol   string `json:"protocol"`
	TotalSlots int    `json:"total_slots"`
	// TotalSlotsSource: "lock" (reported by the lock, read-only) or "user".
	TotalSlotsSource string `json:"total_slots_source,omitempty"`
	// GuestEnabled: calendar guest codes go to this lock.
	GuestEnabled bool   `json:"guest_enabled"`
	GuestStart   int    `json:"guest_slot_start"`
	GuestEnd     int    `json:"guest_slot_end"`
	Readable     bool   `json:"readable"`
	ReadError    string `json:"read_error,omitempty"`
	// WriteWarning: recent writes to this lock got no answer on read-back,
	// so its codes (and the cached slots shown) may be out of date.
	WriteWarning string `json:"write_warning,omitempty"`
	KnownSlots   int    `json:"known_slots"`
	HidesCodes   bool   `json:"hides_codes"`
	// PinLength is the configured code length (0 = unknown); PinLengthSource
	// says where it came from: "config" (lock setting) or "codes" (every
	// readable code on the lock has this length).
	PinLength       int    `json:"pin_length"`
	PinLengthSource string `json:"pin_length_source,omitempty"`
	// HasPinLengthParam: the lock has a length setting Z-Wave JS hasn't read.
	HasPinLengthParam bool `json:"has_pin_length_param"`
	storage.LockEligibility
	// GuestPinLength is the shared guest code length (0 = Settings range).
	GuestPinLength int         `json:"guest_pin_length"`
	Scan           *ScanStatus `json:"scan,omitempty"`
	Cells          []Cell      `json:"cells"`
	GuestIssues    int         `json:"guest_range_issues"`
	UnknownSlots   int         `json:"unknown_slots"`
}

// Cell is one slot.
type Cell struct {
	Slot int `json:"slot"`
	// Kind is what the UI draws: empty, guestfree, guest, static, unimported,
	// hidden, reserved, unknown.
	Kind string `json:"kind"`
	// LockState is what the lock holds: empty, code, hidden, unknown, unreadable.
	LockState    string      `json:"lock_state"`
	Code         string      `json:"code,omitempty"` // only with reveal
	InGuestRange bool        `json:"in_guest_range"`
	Owner        *Owner      `json:"owner,omitempty"`
	Next         *GuestBrief `json:"next,omitempty"`
	// Badge qualifies a static cell: "on lock", "will write", "overwrites",
	// "pending", "writing", "queued", "failed", "clearing".
	Badge    string `json:"badge,omitempty"`
	Conflict string `json:"conflict,omitempty"`
	Warning  string `json:"warning,omitempty"`
	// Write is true when applying will write or clear this slot.
	Write bool `json:"write,omitempty"`
}

// Owner says who the add-on has assigned a slot to.
type Owner struct {
	Type       string  `json:"type"` // static, guest, reserved, import
	ID         string  `json:"id,omitempty"`
	Name       string  `json:"name"`
	SyncStatus string  `json:"sync_status,omitempty"`
	LastError  string  `json:"last_error,omitempty"`
	Note       string  `json:"note,omitempty"`
	ValidFrom  *string `json:"valid_from,omitempty"`
	ValidUntil *string `json:"valid_until,omitempty"`
}

// GuestBrief is an upcoming guest assigned to a slot.
type GuestBrief struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ValidFrom string `json:"valid_from"`
}

// ---------------------------------------------------------------------------
// Decisions

// Decisions is what the user chose on the map.
type Decisions struct {
	Imports    []Import  `json:"imports"`
	Reserves   []SlotRef `json:"reserves"`
	Unreserves []SlotRef `json:"unreserves"`
	// Clears empties slots on the lock: a code the add-on doesn't manage
	// (known or hidden) is deleted; a static PIN is removed from that lock.
	Clears         []SlotRef   `json:"clears"`
	Moves          []Move      `json:"moves"`
	AllowOverwrite []AssignRef `json:"allow_overwrite"`
}

// SlotRef names one slot on one lock.
type SlotRef struct {
	LockID string `json:"lock_id"`
	Slot   int    `json:"slot"`
	Note   string `json:"note,omitempty"`
}

// Import turns a code found on a lock into a static PIN.
type Import struct {
	Name   string  `json:"name"`
	Source SlotRef `json:"source"`
	// Code is required only when the source lock hides its codes (the user
	// types it in); otherwise the code is taken from the lock.
	Code    string    `json:"code,omitempty"`
	Targets []SlotRef `json:"targets"` // other locks to program; may be empty
}

// Move changes the slot of a static PIN on one lock.
type Move struct {
	StaticPinID string `json:"static_pin_id"`
	LockID      string `json:"lock_id"`
	Slot        int    `json:"slot"`
}

// AssignRef names a static PIN's assignment to a lock.
type AssignRef struct {
	StaticPinID string `json:"static_pin_id"`
	LockID      string `json:"lock_id"`
}

// Preview is the result of applying decisions on paper.
type Preview struct {
	Now         *Map           `json:"now"`
	After       *Map           `json:"after"`
	Summary     Summary        `json:"summary"`
	Conflicts   []ConflictInfo `json:"conflicts"`
	Errors      []string       `json:"errors"`
	Fingerprint string         `json:"fingerprint"`
}

// Summary counts what applying would do.
type Summary struct {
	Created       int `json:"static_pins_created"`
	Reserved      int `json:"slots_reserved"`
	Unreserved    int `json:"slots_unreserved"`
	Cleared       int `json:"slots_cleared"`
	Writes        int `json:"lock_writes"`
	Conflicts     int `json:"conflicts"`
	UnknownSlots  int `json:"unknown_slots"`
	GuestRangeBad int `json:"guest_range_issues"`
}

// ConflictInfo is one blocking problem.
type ConflictInfo struct {
	LockID      string `json:"lock_id"`
	Slot        int    `json:"slot"`
	Name        string `json:"name"`
	Reason      string `json:"reason"`
	StaticPinID string `json:"static_pin_id,omitempty"`
	CanMove     bool   `json:"can_move"`
	CanOverride bool   `json:"can_overwrite"`
}

// ---------------------------------------------------------------------------
// Loading

type staticRef struct {
	PinID, Name, Code string
	LockID            string
	Slot              int
	Applied           string
	SyncStatus        string
	LastError         string
	Removing          bool
	Deleting          bool
	OverwriteOK       bool
}

func (r staticRef) appliedSlot() (string, int) {
	parts := strings.SplitN(r.Applied, ":", 3)
	if len(parts) < 2 {
		return "", 0
	}
	var n int
	fmt.Sscanf(parts[1], "%d", &n)
	return parts[0], n
}

// offBySchedule: the PIN was cleared from (or never put in) this slot because
// it is outside its schedule.
func (r staticRef) offBySchedule(slot int) bool {
	return r.Applied == fmt.Sprintf("clear:%d", slot) && !r.Removing && !r.Deleting
}

func (r staticRef) onLockAt(slot int) bool {
	return r.Applied == fmt.Sprintf("set:%d:%s", slot, r.Code)
}

type guestRef struct {
	ID, Name, Code      string
	Slot                int
	ValidFrom, ValidEnd time.Time
}

type lockData struct {
	ID, Name, EntityID, Protocol string
	Total, GuestStart, GuestEnd  int
	TotalSource                  string
	GuestEnabled                 bool
	Readable                     bool
	ReadErr                      string
	PinLength                    int
	PinLengthSource              string
	HasPinLengthParam            bool
	storedPinLen                 int
	storedPinSrc                 string
	cache                        map[int]lock.UserCodeSlot
	statics                      []staticRef
	guestsNow                    map[int]guestRef
	guestsNext                   map[int]guestRef
	pendingClears                map[int]pendingClear
	reserved                     map[int]string
}

func (l *lockData) inGuestRange(slot int) bool { return slot >= l.GuestStart && slot <= l.GuestEnd }

// lockState returns empty, code, hidden, unknown or unreadable.
func (l *lockData) lockState(slot int) (string, string) {
	if !l.Readable {
		return "unreadable", ""
	}
	sl, ok := l.cache[slot]
	if !ok || sl.Status == nil {
		return "unknown", ""
	}
	if !sl.InUse() {
		return "empty", ""
	}
	if sl.Masked() || sl.Code == "" {
		return "hidden", ""
	}
	return "code", sl.Code
}

func (s *Service) load(ctx context.Context) ([]*lockData, error) {
	s.setProgress(0, "Loading managed locks")
	defer s.setProgress(loadSteps, "Done")
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, entity_id, protocol, total_slots, COALESCE(total_slots_source, ''), guest_enabled,
		       COALESCE(pin_length, 0), COALESCE(pin_length_source, '')
		FROM managed_locks ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	var locks []*lockData
	byID := map[string]*lockData{}
	for rows.Next() {
		l := &lockData{guestsNow: map[int]guestRef{}, guestsNext: map[int]guestRef{}, reserved: map[int]string{}, pendingClears: map[int]pendingClear{}}
		if err := rows.Scan(&l.ID, &l.Name, &l.EntityID, &l.Protocol, &l.Total, &l.TotalSource, &l.GuestEnabled, &l.storedPinLen, &l.storedPinSrc); err != nil {
			rows.Close()
			return nil, err
		}
		locks = append(locks, l)
		byID[l.ID] = l
	}
	rows.Close()

	ids := make([]string, len(locks))
	for i, l := range locks {
		ids[i] = l.ID
	}
	step := 1
	states, readErrs := s.locks.UserCodeStates(ctx, ids, func(text string) {
		s.setProgress(step, text)
		step++
	})
	s.setProgress(3, "Loading static PINs, guest PINs and reservations")
	for _, l := range locks {
		st, err := states[l.ID], readErrs[l.ID]
		if st == nil {
			if err == nil {
				err = fmt.Errorf("no user code data")
			}
			l.ReadErr = err.Error()
			// Show what we last knew; it is not overwritten.
			if l.storedPinLen > 0 {
				l.PinLength, l.PinLengthSource = l.storedPinLen, l.storedPinSrc
			}
		} else {
			l.Readable = true
			l.cache = st.Slots
			l.HasPinLengthParam = st.HasPinLengthParam
			if st.PinLength > 0 {
				l.PinLength, l.PinLengthSource = st.PinLength, "config"
			} else if st.HasPinLengthParam && l.storedPinSrc == "config" && l.storedPinLen > 0 {
				// The setting's value is missing from the cache right now (e.g.
				// after a re-interview); keep what we read before.
				l.PinLength, l.PinLengthSource = l.storedPinLen, "config"
			} else {
				// Infer from the codes we can read, if they all agree.
				n := 0
				for _, sl := range st.Slots {
					if sl.InUse() && !sl.Masked() && sl.Code != "" {
						if n == 0 {
							n = len(sl.Code)
						} else if n != len(sl.Code) {
							n = -1
							break
						}
					}
				}
				if n > 0 {
					l.PinLength, l.PinLengthSource = n, "codes"
				}
			}
			// Remember it so PIN validation, the scheduler and guest PIN
			// generation can use it without reading Z-Wave JS.
			var pl any
			var src any
			if l.PinLength > 0 {
				pl, src = l.PinLength, l.PinLengthSource
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE managed_locks SET pin_length = ?, pin_length_source = ?
				WHERE id = ? AND (pin_length IS NOT ? OR pin_length_source IS NOT ?)`, pl, src, l.ID, pl, src); err != nil {
				log.Printf("slotmap: saving PIN length for %s: %v", l.Name, err)
			}
			if st.SupportedUsers > 0 && (st.SupportedUsers != l.Total || l.TotalSource != "lock") {
				// Trust the lock's own slot count.
				if _, err := s.db.ExecContext(ctx, `
					UPDATE managed_locks SET total_slots = ?, total_slots_source = 'lock',
						guest_slots = MIN(guest_slots, ?), static_slots = MIN(static_slots, ? - MIN(guest_slots, ?))
					WHERE id = ?`, st.SupportedUsers, st.SupportedUsers, st.SupportedUsers, st.SupportedUsers, l.ID); err == nil {
					l.Total, l.TotalSource = st.SupportedUsers, "lock"
				} else {
					log.Printf("slotmap: updating total_slots for %s: %v", l.ID, err)
				}
			}
		}
	}
	// One guest range for every lock, clipped to each lock's size.
	rng := storage.LoadGuestRange(ctx, s.db)
	for _, l := range locks {
		if gs, ge, ok := rng.For(l.Total); ok {
			l.GuestStart, l.GuestEnd = gs, ge
		} else {
			l.GuestStart, l.GuestEnd = 0, -1 // no guest slots on this lock
		}
	}

	rows, err = s.db.QueryContext(ctx, `
		SELECT spl.static_pin_id, sp.name, sp.pin_code, spl.lock_id, spl.slot_number,
		       COALESCE(spl.applied_state, ''), spl.sync_status, COALESCE(spl.last_error, ''),
		       spl.removing, sp.deleting, spl.overwrite_ok
		FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r staticRef
		if err := rows.Scan(&r.PinID, &r.Name, &r.Code, &r.LockID, &r.Slot, &r.Applied, &r.SyncStatus,
			&r.LastError, &r.Removing, &r.Deleting, &r.OverwriteOK); err != nil {
			continue
		}
		if l := byID[r.LockID]; l != nil {
			l.statics = append(l.statics, r)
		}
	}
	rows.Close()

	now := time.Now().UTC()
	rows, err = s.db.QueryContext(ctx, `
		SELECT gp.id, COALESCE(gp.event_summary, 'Guest'), gp.pin_code, gpl.lock_id, gpl.slot_number,
		       gp.valid_from, gp.valid_until
		FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		WHERE gpl.sync_status != 'removed' AND gp.status != 'expired'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var g guestRef
		var lockID string
		if err := rows.Scan(&g.ID, &g.Name, &g.Code, &lockID, &g.Slot, &g.ValidFrom, &g.ValidEnd); err != nil {
			continue
		}
		l := byID[lockID]
		if l == nil || !g.ValidEnd.After(now) {
			continue
		}
		if !g.ValidFrom.After(now) {
			l.guestsNow[g.Slot] = g
		} else if cur, ok := l.guestsNext[g.Slot]; !ok || g.ValidFrom.Before(cur.ValidFrom) {
			l.guestsNext[g.Slot] = g
		}
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT lock_id, slot_number, status, COALESCE(last_error, '') FROM lock_slot_clears`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var lockID string
		var slot int
		var pc pendingClear
		if rows.Scan(&lockID, &slot, &pc.Status, &pc.Error) == nil {
			if l := byID[lockID]; l != nil {
				l.pendingClears[slot] = pc
			}
		}
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT lock_id, slot_number, COALESCE(note, '') FROM lock_slot_reservations`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var lockID, note string
		var slot int
		if rows.Scan(&lockID, &slot, &note) == nil {
			if l := byID[lockID]; l != nil {
				l.reserved[slot] = note
			}
		}
	}
	rows.Close()

	return locks, nil
}

// ---------------------------------------------------------------------------
// The engine

// placement is a static code that should be in a slot after applying.
type placement struct {
	pinID, name, code string
	isImport          bool
	onLock            bool // already on the lock (no write)
	overwriteOK       bool
	movable           bool // an existing assignment the user can move
}

type pendingClear struct {
	Status, Error string
}

type plan struct {
	userClears map[string]map[int]bool // slots the user chose to clear now
	clearedN   int
	locks      []*lockData
	reserved   map[string]map[int]string // lock -> slot -> note (after)
	placements map[string]map[int][]placement
	clears     map[string]map[int]bool // slots whose (our) code will be cleared
	created    int
	reservedN  int
	unreserved int
	errors     []string
}

func newPlan(locks []*lockData) *plan {
	p := &plan{locks: locks, reserved: map[string]map[int]string{}, placements: map[string]map[int][]placement{}, clears: map[string]map[int]bool{}, userClears: map[string]map[int]bool{}}
	for _, l := range locks {
		p.reserved[l.ID] = map[int]string{}
		for k, v := range l.reserved {
			p.reserved[l.ID][k] = v
		}
		p.placements[l.ID] = map[int][]placement{}
		p.clears[l.ID] = map[int]bool{}
		p.userClears[l.ID] = map[int]bool{}
		for slot := range l.pendingClears {
			p.clears[l.ID][slot] = true
		}
	}
	return p
}

func (p *plan) lock(id string) *lockData {
	for _, l := range p.locks {
		if l.ID == id {
			return l
		}
	}
	return nil
}

func (p *plan) place(lockID string, slot int, pl placement) {
	p.placements[lockID][slot] = append(p.placements[lockID][slot], pl)
}

// build lays out existing assignments plus decisions.
func (s *Service) build(ctx context.Context, locks []*lockData, d Decisions) *plan {
	p := newPlan(locks)

	moves := map[string]int{}
	for _, m := range d.Moves {
		moves[m.StaticPinID+"|"+m.LockID] = m.Slot
	}
	allow := map[string]bool{}
	for _, a := range d.AllowOverwrite {
		allow[a.StaticPinID+"|"+a.LockID] = true
	}

	// Slots the user chose to clear.
	clearStatic := map[string]bool{}
	for _, c := range d.Clears {
		l := p.lock(c.LockID)
		if l == nil || c.Slot < 1 || c.Slot > l.Total {
			p.errors = append(p.errors, fmt.Sprintf("can't clear slot %d on lock %s", c.Slot, c.LockID))
			continue
		}
		where := fmt.Sprintf("slot %d on %s", c.Slot, l.Name)
		if _, ok := l.pendingClears[c.Slot]; ok {
			p.errors = append(p.errors, where+" is already being cleared")
			continue
		}
		if g, ok := l.guestsNow[c.Slot]; ok {
			p.errors = append(p.errors, fmt.Sprintf("%s holds guest PIN %q, which its calendar manages; it can't be cleared here", where, g.Name))
			continue
		}
		importing := false
		for _, im := range d.Imports {
			if im.Source.LockID == c.LockID && im.Source.Slot == c.Slot {
				importing = true
			}
		}
		if importing {
			p.errors = append(p.errors, where+" can't be both imported and cleared")
			continue
		}
		static := false
		for _, r := range l.statics {
			if r.Slot == c.Slot && !r.Removing && !r.Deleting {
				clearStatic[r.PinID+"|"+l.ID] = true
				static = true
			}
		}
		state, _ := l.lockState(c.Slot)
		if !static && state != "code" && state != "hidden" {
			p.errors = append(p.errors, where+" holds no code to clear")
			continue
		}
		p.clears[l.ID][c.Slot] = true
		p.userClears[l.ID][c.Slot] = true
		p.clearedN++
	}

	// Existing static assignments.
	for _, l := range locks {
		for _, r := range l.statics {
			op, aslot := r.appliedSlot()
			if r.Removing || r.Deleting || clearStatic[r.PinID+"|"+l.ID] {
				if op == "set" {
					p.clears[l.ID][aslot] = true
				}
				continue
			}
			slot := r.Slot
			if ms, ok := moves[r.PinID+"|"+l.ID]; ok && ms > 0 {
				slot = ms
			}
			if op == "set" && aslot != slot {
				p.clears[l.ID][aslot] = true
			}
			p.place(l.ID, slot, placement{
				pinID: r.PinID, name: r.Name, code: r.Code,
				onLock:      r.onLockAt(slot),
				overwriteOK: r.OverwriteOK || allow[r.PinID+"|"+l.ID],
				movable:     true,
			})
		}
	}

	// Reservations.
	for _, u := range d.Unreserves {
		if _, ok := p.reserved[u.LockID][u.Slot]; ok {
			delete(p.reserved[u.LockID], u.Slot)
			p.unreserved++
		}
	}
	for _, r := range d.Reserves {
		l := p.lock(r.LockID)
		if l == nil || r.Slot < 1 || r.Slot > l.Total {
			p.errors = append(p.errors, fmt.Sprintf("can't reserve slot %d on lock %s", r.Slot, r.LockID))
			continue
		}
		if _, ok := p.reserved[r.LockID][r.Slot]; !ok {
			p.reserved[r.LockID][r.Slot] = r.Note
			p.reservedN++
		}
	}

	// Imports.
	names := map[string]bool{}
	_ = s.forEachStaticName(ctx, func(n string) { names[strings.ToLower(n)] = true })
	for i, im := range d.Imports {
		name := strings.TrimSpace(im.Name)
		l := p.lock(im.Source.LockID)
		if name == "" || l == nil {
			p.errors = append(p.errors, fmt.Sprintf("import %d needs a name and a valid lock", i+1))
			continue
		}
		if names[strings.ToLower(name)] {
			p.errors = append(p.errors, fmt.Sprintf("a static PIN named %q already exists", name))
			continue
		}
		names[strings.ToLower(name)] = true
		state, code := l.lockState(im.Source.Slot)
		adopt := false
		switch state {
		case "code":
		case "hidden", "unreadable":
			if !validCode(im.Code) || (l.PinLengthSource == "config" && len(im.Code) != l.PinLength) {
				p.errors = append(p.errors, fmt.Sprintf("%q: this lock hides its codes; type the code to take it over", name))
				continue
			}
			code, adopt = im.Code, true
		default:
			p.errors = append(p.errors, fmt.Sprintf("%q: slot %d on %s holds no code to import", name, im.Source.Slot, l.Name))
			continue
		}
		p.created++
		p.place(l.ID, im.Source.Slot, placement{name: name, code: code, isImport: true, onLock: !adopt, overwriteOK: adopt})
		for _, t := range im.Targets {
			tl := p.lock(t.LockID)
			if tl == nil || t.LockID == l.ID {
				continue
			}
			if t.Slot < 1 || t.Slot > tl.Total {
				p.errors = append(p.errors, fmt.Sprintf("%q: slot %d doesn't exist on %s", name, t.Slot, tl.Name))
				continue
			}
			st, c := tl.lockState(t.Slot)
			p.place(tl.ID, t.Slot, placement{name: name, code: code, isImport: true, onLock: st == "code" && c == code})
		}
	}
	return p
}

func (s *Service) forEachStaticName(ctx context.Context, f func(string)) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM static_pins`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			f(n)
		}
	}
	return nil
}

func validCode(c string) bool {
	if len(c) < 4 || len(c) > 8 {
		return false
	}
	for _, r := range c {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// render turns lock data (and optionally a plan) into a Map. With a nil plan
// it renders the current state.
func (s *Service) render(locks []*lockData, p *plan, reveal bool) (*Map, []ConflictInfo, Summary) {
	m := &Map{}
	var conflicts []ConflictInfo
	policy, _ := storage.LoadGuestPolicy(context.Background(), s.db)
	var sum Summary
	if p != nil {
		sum.Created, sum.Reserved, sum.Unreserved, sum.Cleared = p.created, p.reservedN, p.unreserved, p.clearedN
	}

	for _, l := range locks {
		lm := LockMap{
			LockID: l.ID, Name: l.Name, EntityID: l.EntityID, Protocol: l.Protocol,
			TotalSlots: l.Total, TotalSlotsSource: l.TotalSource, GuestEnabled: l.GuestEnabled, GuestStart: l.GuestStart, GuestEnd: l.GuestEnd,
			Readable: l.Readable, ReadError: l.ReadErr, WriteWarning: s.locks.WriteWarning(l.ID), Scan: s.scanStatus(l.ID),
			PinLength: l.PinLength, PinLengthSource: l.PinLengthSource, HasPinLengthParam: l.HasPinLengthParam,
		}
		if policy != nil {
			lm.LockEligibility = policy.Locks[l.ID]
			lm.GuestPinLength = policy.Length
		}
		// Codes present on the lock after applying, for duplicate checks.
		codeSlots := map[string][]int{}

		for slot := 1; slot <= l.Total; slot++ {
			state, code := l.lockState(slot)
			if state == "hidden" {
				lm.HidesCodes = true
			}
			if state != "unknown" && state != "unreadable" {
				lm.KnownSlots++
			} else if state == "unknown" {
				lm.UnknownSlots++
			}
			c := Cell{Slot: slot, LockState: state, InGuestRange: l.inGuestRange(slot)}
			if reveal {
				c.Code = code
			}
			if g, ok := l.guestsNext[slot]; ok {
				c.Next = &GuestBrief{ID: g.ID, Name: g.Name, ValidFrom: g.ValidFrom.Format(time.RFC3339)}
			}

			if p == nil {
				s.renderNow(l, &c, state)
			} else {
				s.renderAfter(l, p, &c, state, code, &conflicts, &sum)
			}
			if c.Kind == "static" || c.Kind == "unimported" {
				k := cellCode(l, p, slot, code)
				if k != "" {
					codeSlots[k] = append(codeSlots[k], slot)
				}
			}
			if c.InGuestRange && (c.Kind == "static" || c.Kind == "unimported" || c.Kind == "hidden" || c.Kind == "unknown" || c.Kind == "reserved") {
				lm.GuestIssues++
			}
			lm.Cells = append(lm.Cells, c)
		}

		// Duplicate codes on one lock (locks refuse the second copy).
		if p != nil {
			for _, slots := range codeSlots {
				if len(slots) < 2 {
					continue
				}
				for _, sl := range slots {
					c := &lm.Cells[sl-1]
					if c.Write && c.Conflict == "" {
						others := []string{}
						for _, o := range slots {
							if o != sl {
								others = append(others, fmt.Sprint(o))
							}
						}
						c.Conflict = "The same code is already in slot " + strings.Join(others, ", ") + " on this lock; locks refuse duplicates"
						name := ""
						if c.Owner != nil {
							name = c.Owner.Name
						}
						conflicts = append(conflicts, ConflictInfo{LockID: l.ID, Slot: sl, Name: name, Reason: c.Conflict, StaticPinID: ownerID(c), CanMove: false})
					}
				}
			}
		}
		sum.UnknownSlots += lm.UnknownSlots
		sum.GuestRangeBad += lm.GuestIssues
		m.Locks = append(m.Locks, lm)
	}
	sum.Conflicts = len(conflicts)
	return m, conflicts, sum
}

func ownerID(c *Cell) string {
	if c.Owner != nil && c.Owner.Type == "static" {
		return c.Owner.ID
	}
	return ""
}

// cellCode is the code a static/unimported cell holds after applying.
func cellCode(l *lockData, p *plan, slot int, lockCode string) string {
	if p != nil {
		if pls := p.placements[l.ID][slot]; len(pls) == 1 {
			return pls[0].code
		}
		if p.clears[l.ID][slot] {
			return ""
		}
	} else {
		for _, r := range l.statics {
			if r.Slot == slot && !r.Removing && !r.Deleting {
				return r.Code
			}
		}
	}
	return lockCode
}

func (s *Service) renderNow(l *lockData, c *Cell, state string) {
	defer func() {
		if pc, ok := l.pendingClears[c.Slot]; ok {
			if pc.Status == "failed" {
				c.Badge = "clear failed"
				c.Warning = "Clearing failed: " + pc.Error
			} else {
				c.Badge = "clearing"
			}
		}
	}()
	slot := c.Slot
	if note, ok := l.reserved[slot]; ok {
		c.Kind = "reserved"
		c.Owner = &Owner{Type: "reserved", Name: "Reserved", Note: note}
		return
	}
	for _, r := range l.statics {
		op, aslot := r.appliedSlot()
		here := r.Slot == slot
		leaving := op == "set" && aslot == slot && (r.Slot != slot || r.Removing || r.Deleting)
		if !here && !leaving {
			continue
		}
		c.Kind = "static"
		c.Owner = &Owner{Type: "static", ID: r.PinID, Name: r.Name, SyncStatus: r.SyncStatus, LastError: r.LastError}
		switch {
		case leaving:
			c.Badge = "clearing"
		case r.onLockAt(slot):
			c.Badge = "on lock"
		case r.offBySchedule(slot) && r.SyncStatus != "failed":
			// A scheduled PIN outside its window: the slot is meant to be empty.
			c.Badge = "scheduled · off now"
		case r.SyncStatus == "failed":
			c.Badge = "failed"
		default:
			c.Badge = "pending"
		}
		if s.sync != nil {
			if ph, ok := s.sync.Phase(r.PinID, l.ID); ok {
				c.Badge = ph.State
			}
		}
		if !leaving && !r.onLockAt(slot) && (state == "code" || state == "hidden") {
			c.Warning = "The lock holds a different code in this slot"
		}
		return
	}
	if g, ok := l.guestsNow[slot]; ok {
		c.Kind = "guest"
		from, until := g.ValidFrom.Format(time.RFC3339), g.ValidEnd.Format(time.RFC3339)
		c.Owner = &Owner{Type: "guest", ID: g.ID, Name: g.Name, ValidFrom: &from, ValidUntil: &until}
		return
	}
	c.Kind = kindForLockState(state, c.InGuestRange)
}

func kindForLockState(state string, inGuest bool) string {
	switch state {
	case "code":
		return "unimported"
	case "hidden":
		return "hidden"
	case "unknown":
		return "unknown"
	}
	if inGuest {
		return "guestfree"
	}
	return "empty"
}

func (s *Service) renderAfter(l *lockData, p *plan, c *Cell, state, code string, conflicts *[]ConflictInfo, sum *Summary) {
	slot := c.Slot
	pls := p.placements[l.ID][slot]
	note, reserved := p.reserved[l.ID][slot]
	clearing := p.clears[l.ID][slot]
	_, wasReserved := l.reserved[slot]

	addConflict := func(pl placement, reason string, canOverride bool) {
		c.Conflict = reason
		*conflicts = append(*conflicts, ConflictInfo{
			LockID: l.ID, Slot: slot, Name: pl.name, Reason: reason, StaticPinID: pl.pinID,
			CanMove: pl.movable, CanOverride: canOverride && pl.pinID != "",
		})
	}

	userClear := p.userClears[l.ID][slot]
	if len(pls) == 0 {
		switch {
		case reserved:
			c.Kind = "reserved"
			c.Owner = &Owner{Type: "reserved", Name: "Reserved", Note: note}
			if userClear {
				c.Write = true
				c.Badge = "will clear"
				sum.Writes++
			}
		case clearing:
			c.Kind = kindForLockState("empty", c.InGuestRange)
			if _, pending := l.pendingClears[slot]; pending && !userClear {
				c.Badge = "clearing"
				break
			}
			c.Write = true
			c.Badge = "will clear"
			sum.Writes++
		default:
			if g, ok := l.guestsNow[slot]; ok {
				c.Kind = "guest"
				from, until := g.ValidFrom.Format(time.RFC3339), g.ValidEnd.Format(time.RFC3339)
				c.Owner = &Owner{Type: "guest", ID: g.ID, Name: g.Name, ValidFrom: &from, ValidUntil: &until}
			} else {
				c.Kind = kindForLockState(state, c.InGuestRange)
			}
		}
		if wasReserved && !reserved {
			c.Warning = "Reservation removed"
		}
		return
	}

	pl := pls[0]
	c.Kind = "static"
	ownerType := "static"
	if pl.isImport {
		ownerType = "import"
	}
	c.Owner = &Owner{Type: ownerType, ID: pl.pinID, Name: pl.name}
	if pl.code != "" && c.Code != "" {
		c.Code = pl.code
	}

	if len(pls) > 1 {
		names := []string{}
		for _, o := range pls {
			names = append(names, o.name)
		}
		sort.Strings(names)
		addConflict(pl, "More than one PIN wants this slot: "+strings.Join(names, ", "), false)
		return
	}
	if reserved {
		addConflict(pl, "This slot is reserved", false)
		return
	}
	if userClear {
		addConflict(pl, "This slot is being cleared; apply the clear first, then put a PIN here", false)
		return
	}
	if _, pending := l.pendingClears[slot]; pending {
		addConflict(pl, "This slot is still being cleared; wait for it to finish", false)
		return
	}
	if pl.onLock {
		c.Badge = "on lock"
		return
	}
	if g, ok := l.guestsNow[slot]; ok {
		addConflict(pl, "A guest PIN ("+g.Name+") uses this slot", false)
		return
	}
	switch state {
	case "empty", "unreadable":
		c.Badge = "will write"
		if state == "unreadable" {
			c.Warning = "Can't read this lock to check the slot first"
		}
	case "code", "hidden":
		if code != "" && code == pl.code {
			c.Badge = "on lock"
			return
		}
		if clearing {
			c.Badge = "will write"
			break
		}
		if !pl.overwriteOK {
			what := "a code the add-on doesn't manage"
			if state == "hidden" {
				what = "a code the lock hides"
			}
			addConflict(pl, "Slot holds "+what+"; writing would overwrite it", true)
			return
		}
		c.Badge = "overwrites"
	case "unknown":
		addConflict(pl, "Slot hasn't been read yet; scan the lock first", false)
		return
	}
	if l.PinLength > 0 && len(pl.code) != l.PinLength {
		if l.PinLengthSource == "config" {
			addConflict(pl, fmt.Sprintf("This lock only accepts %d-digit codes; this code has %d digits", l.PinLength, len(pl.code)), false)
			return
		}
		c.Warning = fmt.Sprintf("Codes on this lock are %d digits; this one has %d and may be rejected", l.PinLength, len(pl.code))
	}
	if c.InGuestRange && c.Warning == "" {
		c.Warning = "Static PIN inside the guest range"
	}
	c.Write = true
	sum.Writes++
}

// ---------------------------------------------------------------------------
// Public operations

// Refresh re-reads every lock from the Z-Wave JS cache (no radio traffic),
// updating stored slot counts and PIN lengths.
func (s *Service) Refresh(ctx context.Context) error {
	_, err := s.load(ctx)
	return err
}

// Get returns the current map.
func (s *Service) Get(ctx context.Context, reveal bool) (*Map, error) {
	locks, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	m, _, _ := s.render(locks, nil, reveal)
	m.Fingerprint = fingerprint(locks)
	m.GuestRange = storage.LoadGuestRange(ctx, s.db)
	return m, nil
}

// Preview applies decisions on paper.
func (s *Service) Preview(ctx context.Context, d Decisions, reveal bool) (*Preview, error) {
	locks, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	now, _, _ := s.render(locks, nil, reveal)
	p := s.build(ctx, locks, d)
	after, conflicts, sum := s.render(locks, p, reveal)
	fp := fingerprint(locks)
	now.Fingerprint, after.Fingerprint = fp, fp
	rng := storage.LoadGuestRange(ctx, s.db)
	now.GuestRange, after.GuestRange = rng, rng
	if conflicts == nil {
		conflicts = []ConflictInfo{}
	}
	errs := p.errors
	if errs == nil {
		errs = []string{}
	}
	return &Preview{Now: now, After: after, Summary: sum, Conflicts: conflicts, Errors: errs, Fingerprint: fp}, nil
}

// ErrStale is returned by Apply when the locks changed since the preview.
var ErrStale = fmt.Errorf("the locks changed since this preview; review it again")

// ErrBlocked is returned by Apply when the preview still has conflicts or errors.
type ErrBlocked struct{ Preview *Preview }

func (e *ErrBlocked) Error() string { return "resolve the conflicts before applying" }

// Apply records the decisions. Nothing is written to a lock here: imported
// codes are recorded as already on their lock, and the static PIN scheduler
// performs the remaining writes.
func (s *Service) Apply(ctx context.Context, d Decisions, fp string) (*Preview, error) {
	pv, err := s.Preview(ctx, d, false)
	if err != nil {
		return nil, err
	}
	if fp != "" && fp != pv.Fingerprint {
		return pv, ErrStale
	}
	if len(pv.Conflicts) > 0 || len(pv.Errors) > 0 {
		return pv, &ErrBlocked{Preview: pv}
	}
	locks, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]*lockData{}
	for _, l := range locks {
		byID[l.ID] = l
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	for _, c := range d.Clears {
		// A static PIN in this slot: unlink it from this lock right away (it
		// keeps its other locks). The slot clear below deletes its code, and
		// any copy left in an old slot it was moving from.
		slots := map[int]bool{c.Slot: true}
		var unlinked []string
		rows, err := tx.QueryContext(ctx, `
			SELECT spl.static_pin_id, COALESCE(spl.applied_state, '')
			FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id
			WHERE spl.lock_id = ? AND spl.slot_number = ? AND spl.removing = 0 AND sp.deleting = 0`, c.LockID, c.Slot)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var pinID, applied string
			if rows.Scan(&pinID, &applied) == nil {
				unlinked = append(unlinked, pinID)
				if op, slot := (staticRef{Applied: applied}).appliedSlot(); op == "set" && slot > 0 {
					slots[slot] = true
				}
			}
		}
		rows.Close()
		for _, pinID := range unlinked {
			if _, err := tx.ExecContext(ctx, `DELETE FROM static_pin_locks WHERE static_pin_id = ? AND lock_id = ?`, pinID, c.LockID); err != nil {
				return nil, err
			}
			log.Printf("slotmap: unlinked static PIN %s from lock %s (slot %d cleared)", pinID, c.LockID, c.Slot)
		}
		for slot := range slots {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO lock_slot_clears (lock_id, slot_number) VALUES (?, ?)`, c.LockID, slot); err != nil {
				return nil, err
			}
			log.Printf("slotmap: clearing slot %d on lock %s", slot, c.LockID)
		}
	}
	for _, u := range d.Unreserves {
		if _, err := tx.ExecContext(ctx, `DELETE FROM lock_slot_reservations WHERE lock_id = ? AND slot_number = ?`, u.LockID, u.Slot); err != nil {
			return nil, err
		}
	}
	for _, r := range d.Reserves {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO lock_slot_reservations (lock_id, slot_number, note) VALUES (?, ?, ?)`, r.LockID, r.Slot, r.Note); err != nil {
			return nil, err
		}
	}
	for _, m := range d.Moves {
		if _, err := tx.ExecContext(ctx, `UPDATE static_pin_locks SET slot_number = ?, sync_status = 'pending' WHERE static_pin_id = ? AND lock_id = ?`, m.Slot, m.StaticPinID, m.LockID); err != nil {
			return nil, err
		}
	}
	for _, a := range d.AllowOverwrite {
		if _, err := tx.ExecContext(ctx, `UPDATE static_pin_locks SET overwrite_ok = 1, sync_status = 'pending', last_error = NULL WHERE static_pin_id = ? AND lock_id = ?`, a.StaticPinID, a.LockID); err != nil {
			return nil, err
		}
	}
	for _, im := range d.Imports {
		src := byID[im.Source.LockID]
		state, code := src.lockState(im.Source.Slot)
		adopt := state != "code"
		if adopt {
			code = im.Code
		}
		id := storage.GenerateID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO static_pins (id, name, pin_code, enabled, always_active, slot_number)
			VALUES (?, ?, ?, 1, 1, ?)`, id, strings.TrimSpace(im.Name), code, im.Source.Slot); err != nil {
			return nil, err
		}
		if err := insertAssignment(ctx, tx, id, src.ID, im.Source.Slot, code, !adopt, adopt); err != nil {
			return nil, err
		}
		for _, t := range im.Targets {
			tl := byID[t.LockID]
			if tl == nil || t.LockID == src.ID {
				continue
			}
			st, c := tl.lockState(t.Slot)
			if err := insertAssignment(ctx, tx, id, tl.ID, t.Slot, code, st == "code" && c == code, false); err != nil {
				return nil, err
			}
		}
		log.Printf("slotmap: imported %q from %s slot %d (%d other locks)", im.Name, src.Name, im.Source.Slot, len(im.Targets))
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.sync != nil {
		s.sync.ForceEvaluate()
	}
	go s.ProcessClears(context.Background())
	return pv, nil
}

func insertAssignment(ctx context.Context, tx *sql.Tx, pinID, lockID string, slot int, code string, onLock, overwriteOK bool) error {
	if onLock {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO static_pin_locks (static_pin_id, lock_id, slot_number, sync_status, applied_state, last_synced_at, overwrite_ok)
			VALUES (?, ?, ?, 'synced', ?, ?, 0)`, pinID, lockID, slot, fmt.Sprintf("set:%d:%s", slot, code), time.Now().UTC())
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO static_pin_locks (static_pin_id, lock_id, slot_number, sync_status, overwrite_ok)
		VALUES (?, ?, ?, 'pending', ?)`, pinID, lockID, slot, overwriteOK)
	return err
}

// SetGuestRange sets the guest slot range shared by every lock.
func (s *Service) SetGuestRange(ctx context.Context, start, end int) error {
	var maxTotal int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(total_slots), 0) FROM managed_locks`).Scan(&maxTotal)
	if maxTotal <= 0 {
		maxTotal = 250
	}
	if start < 1 || end > maxTotal || start > end {
		return fmt.Errorf("guest range must be within 1-%d with start <= end", maxTotal)
	}
	return storage.SaveGuestRange(ctx, s.db, start, end)
}

// SetTotalSlots sets the slot count of a lock that doesn't report one.
func (s *Service) SetTotalSlots(ctx context.Context, lockID string, total int) error {
	if total < 1 || total > 250 {
		return fmt.Errorf("total slots must be 1-250")
	}
	var src string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(total_slots_source, '') FROM managed_locks WHERE id = ?`, lockID).Scan(&src); err != nil {
		return fmt.Errorf("lock not found")
	}
	if src == "lock" {
		return fmt.Errorf("this lock reports its own slot count")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE managed_locks SET total_slots = ?, total_slots_source = 'user',
		guest_slots = MIN(guest_slots, ?), static_slots = MIN(static_slots, ? - MIN(guest_slots, ?)),
		updated_at = CURRENT_TIMESTAMP WHERE id = ?`, total, total, total, total, lockID)
	return err
}

// fingerprint hashes what the locks hold and what is assigned, so Apply can
// tell whether anything changed since the preview the user approved.
func fingerprint(locks []*lockData) string {
	type slotFP struct {
		S int    `json:"s"`
		L string `json:"l"`
		C string `json:"c"`
	}
	type lockFP struct {
		ID       string            `json:"id"`
		Slots    []slotFP          `json:"slots"`
		Statics  []string          `json:"statics"`
		Reserved map[int]string    `json:"reserved"`
		Guests   map[int]string    `json:"guests"`
		Extra    map[string]string `json:"extra"`
	}
	var out []lockFP
	for _, l := range locks {
		f := lockFP{ID: l.ID, Reserved: l.reserved, Guests: map[int]string{}}
		for slot := 1; slot <= l.Total; slot++ {
			st, code := l.lockState(slot)
			f.Slots = append(f.Slots, slotFP{S: slot, L: st, C: code})
		}
		for _, r := range l.statics {
			f.Statics = append(f.Statics, fmt.Sprintf("%s|%d|%s|%v|%v", r.PinID, r.Slot, r.Applied, r.Removing, r.Deleting))
		}
		sort.Strings(f.Statics)
		for k, g := range l.guestsNow {
			f.Guests[k] = g.ID
		}
		out = append(out, f)
	}
	b, _ := json.Marshal(out)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}
