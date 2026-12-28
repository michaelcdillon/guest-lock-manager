package lock

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// Manager orchestrates lock operations and PIN synchronization.
type Manager struct {
	db           *storage.DB
	lockRepo     *storage.LockRepository
	guestPINRepo *storage.GuestPINRepository
	haClient     *HAClient
	zwaveClient  *ZWaveJSUIClient
	notifier     PINNotifier

	// Batching for battery efficiency
	pendingOps  map[string][]PINOperation
	batchMu     sync.Mutex
	batchWindow time.Duration
	batchTimer  *time.Timer

	// unconfirmed counts writes per lock that the lock never confirmed on
	// read-back, since the last confirmed one (see WriteWarning).
	healthMu    sync.Mutex
	unconfirmed map[string]*unconfirmedWrites
}

type unconfirmedWrites struct {
	count int
	last  time.Time
}

// WriteWarning describes a lock that stopped confirming code changes, or ""
// when its last write was confirmed. A Z-Wave lock that has lost its secure
// (S0/S2) session still acknowledges writes but ignores them and never
// answers reads, so its codes and Z-Wave JS's cached values go stale.
func (m *Manager) WriteWarning(lockID string) string {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	u := m.unconfirmed[lockID]
	if u == nil {
		return ""
	}
	return fmt.Sprintf("Not confirming code changes: %d write(s) since %s got no answer when read back, so codes may not be on the lock and the slots shown may be out of date. Try the code at the keypad; pulling the batteries for 30 seconds, or re-including the lock with security in Z-Wave JS, usually fixes it.",
		u.count, u.last.Local().Format("Jan 2 15:04"))
}

// noteWrite records whether a direct write to a lock was confirmed.
func (m *Manager) noteWrite(lockID string, err error) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	switch {
	case err == nil:
		delete(m.unconfirmed, lockID)
	case errors.Is(err, ErrUnconfirmed):
		if m.unconfirmed == nil {
			m.unconfirmed = map[string]*unconfirmedWrites{}
		}
		u := m.unconfirmed[lockID]
		if u == nil {
			u = &unconfirmedWrites{}
			m.unconfirmed[lockID] = u
		}
		u.count++
		u.last = time.Now()
	}
}

// PINOperation represents a pending PIN operation on a lock.
type PINOperation struct {
	LockID     string
	PINCode    string
	SlotNumber int
	Operation  string // "set" or "clear"
	GuestPINID string
	// Started, if set, is called just before the operation is sent to the lock.
	Started func()
	// Done, if set, is called after the operation was attempted (err == nil on success).
	Done func(err error)
}

// Queue adds an operation to the batch queue.
func (m *Manager) Queue(op PINOperation) {
	m.queueOperation(op)
}

// NewManager creates a new lock manager.
func NewManager(db *storage.DB, lockRepo *storage.LockRepository, guestPINRepo *storage.GuestPINRepository, batchWindowSeconds int) *Manager {
	config := DefaultConfig()
	haClient := NewHAClient(config)
	zwaveClient := NewZWaveJSUIClient()

	if batchWindowSeconds <= 0 {
		batchWindowSeconds = 30
	}

	return &Manager{
		db:           db,
		lockRepo:     lockRepo,
		guestPINRepo: guestPINRepo,
		haClient:     haClient,
		zwaveClient:  zwaveClient,
		pendingOps:   make(map[string][]PINOperation),
		batchWindow:  time.Duration(batchWindowSeconds) * time.Second,
	}
}

// pinWriter abstracts how PIN operations are sent (HA API or direct protocol).
type pinWriter interface {
	Set(ctx context.Context, slot int, code string) error
	Clear(ctx context.Context, slot int) error
	Name() string
}

type haPinWriter struct {
	client   *HAClient
	entityID string
	// zwave sends the Z-Wave JS integration's services instead of the
	// generic lock.* ones, which Home Assistant core does not provide.
	zwave bool
}

func (w haPinWriter) Set(ctx context.Context, slot int, code string) error {
	if w.zwave {
		return w.client.SetZWaveUserCode(ctx, w.entityID, slot, code)
	}
	return w.client.SetUserCode(ctx, w.entityID, slot, code)
}

func (w haPinWriter) Clear(ctx context.Context, slot int) error {
	if w.zwave {
		return w.client.ClearZWaveUserCode(ctx, w.entityID, slot)
	}
	return w.client.ClearUserCode(ctx, w.entityID, slot)
}

func (w haPinWriter) Name() string {
	return "home_assistant"
}

type zwavePinWriter struct {
	client *ZWaveJSUIClient
	nodeID int
}

func (w zwavePinWriter) Set(ctx context.Context, slot int, code string) error {
	return w.client.SetUserCode(ctx, w.nodeID, slot, code)
}

func (w zwavePinWriter) Clear(ctx context.Context, slot int) error {
	return w.client.ClearUserCode(ctx, w.nodeID, slot)
}

func (w zwavePinWriter) Name() string {
	return "zwave_js_ui"
}

// SetPIN queues a PIN to be set on a lock.
func (m *Manager) SetPIN(ctx context.Context, lockID, pinCode string, slotNumber int, guestPINID string) error {
	op := PINOperation{
		LockID:     lockID,
		PINCode:    pinCode,
		SlotNumber: slotNumber,
		Operation:  "set",
		GuestPINID: guestPINID,
	}

	m.queueOperation(op)
	return nil
}

// ClearPIN queues a PIN to be cleared from a lock.
func (m *Manager) ClearPIN(ctx context.Context, lockID string, slotNumber int, guestPINID string) error {
	op := PINOperation{
		LockID:     lockID,
		SlotNumber: slotNumber,
		Operation:  "clear",
		GuestPINID: guestPINID,
	}

	m.queueOperation(op)
	return nil
}

// queueOperation adds an operation to the batch queue.
func (m *Manager) queueOperation(op PINOperation) {
	m.batchMu.Lock()
	defer m.batchMu.Unlock()

	m.pendingOps[op.LockID] = append(m.pendingOps[op.LockID], op)

	// Start or reset the batch timer
	if m.batchTimer == nil {
		m.batchTimer = time.AfterFunc(m.batchWindow, m.flushBatch)
	}
}

// flushBatch executes all pending operations.
func (m *Manager) flushBatch() {
	m.batchMu.Lock()
	ops := m.pendingOps
	m.pendingOps = make(map[string][]PINOperation)
	m.batchTimer = nil
	m.batchMu.Unlock()

	if len(ops) == 0 {
		return
	}

	ctx := context.Background()
	log.Printf("Flushing PIN batch: %d locks with pending ops", len(ops))

	// Preload current lock states so we can fetch node_ids for direct writes.
	stateMap := make(map[string]LockEntity)
	if haLocks, err := m.haClient.GetLocks(ctx); err == nil {
		for _, l := range haLocks {
			stateMap[l.EntityID] = l
		}
	} else {
		log.Printf("Warning: failed to fetch HA lock states for direct integration: %v", err)
	}

	if len(stateMap) == 0 {
		log.Printf("Warning: HA lock state map is empty; direct node_id lookups will be skipped")
	}

	for lockID, lockOps := range ops {
		lock, err := m.lockRepo.GetByID(ctx, lockID)
		if err != nil || lock == nil {
			log.Printf("Lock not found: %s", lockID)
			for _, op := range lockOps {
				if op.Done != nil {
					op.Done(fmt.Errorf("lock %s not found", lockID))
				}
			}
			continue
		}

		haWriter := haPinWriter{client: m.haClient, entityID: lock.EntityID}
		primary := pinWriter(haWriter)
		var fallback pinWriter

		// A node_id only comes from a zwave_js device in the HA registry, so it
		// alone marks the lock as Z-Wave. The stored protocol is a guess from
		// entity names and can be "unknown" for a Z-Wave lock (for example
		// lock.back_door_2 whose node status sensor is sensor.back_door_node_status);
		// reads already go by node_id alone, so writes do too.
		if entity, ok := stateMap[lock.EntityID]; ok && entity.Attributes.NodeID != nil {
			haWriter.zwave = true
			primary = zwavePinWriter{client: m.zwaveClient, nodeID: *entity.Attributes.NodeID}
			fallback = haWriter
			log.Printf("Lock %s (%s): using direct zwave_js_ui with node_id=%d (stored protocol=%s, fallback=home_assistant zwave_js)", lockID, lock.EntityID, *entity.Attributes.NodeID, lock.Protocol)
		} else if lock.DirectIntegration != nil && *lock.DirectIntegration == string(models.DirectZWaveJSUI) {
			log.Printf("Direct integration requested but node_id missing for lock %s (%s); using HA", lockID, lock.EntityID)
		}

		for _, op := range lockOps {
			// Last line of defence: never send a code the lock's length
			// setting would reject (or a lock too short for the add-on).
			if op.Operation == "set" {
				if msg := storage.PinLengthCheck(ctx, m.db, lockID, op.PINCode); msg != "" {
					log.Printf("Not writing slot %d on lock %s: %s", op.SlotNumber, lockID, msg)
					if op.Done != nil {
						op.Done(errors.New(msg))
					}
					continue
				}
			}
			if op.Started != nil {
				op.Started()
			}
			var err error
			// The Home Assistant fallback can't help a lock that took the
			// write but didn't confirm it: it sends the same command with no
			// read-back, and would wrongly report success.
			if op.Operation == "set" {
				err = primary.Set(ctx, op.SlotNumber, op.PINCode)
				if err != nil && fallback != nil && !errors.Is(err, ErrUnconfirmed) {
					log.Printf("Direct PIN set failed via %s for lock %s slot %d; falling back: %v", primary.Name(), lockID, op.SlotNumber, err)
					err = fallback.Set(ctx, op.SlotNumber, op.PINCode)
				}
			} else {
				err = primary.Clear(ctx, op.SlotNumber)
				if err != nil && fallback != nil && !errors.Is(err, ErrUnconfirmed) {
					log.Printf("Direct PIN clear failed via %s for lock %s slot %d; falling back: %v", primary.Name(), lockID, op.SlotNumber, err)
					err = fallback.Clear(ctx, op.SlotNumber)
				}
			}

			if primary.Name() == "zwave_js_ui" {
				m.noteWrite(lockID, err)
			}
			if err == nil {
				log.Printf("PIN %s succeeded via %s on lock %s slot %d", op.Operation, primary.Name(), lockID, op.SlotNumber)
			}

			// Update sync status
			status := models.LockSyncSynced
			var errMsg *string
			if err != nil {
				status = models.LockSyncFailed
				msg := err.Error()
				errMsg = &msg
				log.Printf("Failed to %s PIN on lock %s slot %d: %v", op.Operation, lockID, op.SlotNumber, err)
			}

			if op.GuestPINID != "" {
				m.guestPINRepo.UpdateLockSyncStatus(ctx, op.GuestPINID, lockID, status, errMsg)
				if m.notifier != nil {
					m.notifier.PINResult("guest", op.GuestPINID, lockID, op.Operation, err)
				}
			}
			if op.Done != nil {
				op.Done(err)
			}
		}
	}
}

// FlushNow immediately executes all pending operations.
func (m *Manager) FlushNow() {
	m.batchMu.Lock()
	if m.batchTimer != nil {
		m.batchTimer.Stop()
	}
	m.batchMu.Unlock()

	m.flushBatch()
}

// SyncGuestPINs synchronizes all pending guest PIN changes to locks.
func (m *Manager) SyncGuestPINs(ctx context.Context) error {
	// Get all active PINs with pending sync status
	rows, err := m.db.QueryContext(ctx, `
		SELECT gpl.guest_pin_id, gpl.lock_id, gpl.slot_number, gp.pin_code, gp.status
		FROM guest_pin_locks gpl
		JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		WHERE gpl.sync_status = 'pending'
	`)
	if err != nil {
		return fmt.Errorf("querying pending syncs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var guestPINID, lockID, pinCode, status string
		var slotNumber int
		if err := rows.Scan(&guestPINID, &lockID, &slotNumber, &pinCode, &status); err != nil {
			continue
		}

		if status == models.PINStatusActive {
			m.SetPIN(ctx, lockID, pinCode, slotNumber, guestPINID)
		} else if status == models.PINStatusExpired {
			m.ClearPIN(ctx, lockID, slotNumber, guestPINID)
		}
	}

	return rows.Err()
}

// SyncStaticPINs synchronizes all pending static PIN changes to locks.
func (m *Manager) SyncStaticPINs(ctx context.Context) error {
	// Get all enabled static PINs with pending sync status
	rows, err := m.db.QueryContext(ctx, `
		SELECT spl.static_pin_id, spl.lock_id, spl.slot_number, sp.pin_code, sp.enabled
		FROM static_pin_locks spl
		JOIN static_pins sp ON sp.id = spl.static_pin_id
		WHERE spl.sync_status = 'pending'
	`)
	if err != nil {
		return fmt.Errorf("querying pending static syncs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var staticPINID, lockID, pinCode string
		var slotNumber int
		var enabled bool
		if err := rows.Scan(&staticPINID, &lockID, &slotNumber, &pinCode, &enabled); err != nil {
			continue
		}

		if enabled {
			m.SetPIN(ctx, lockID, pinCode, slotNumber, "")
		} else {
			m.ClearPIN(ctx, lockID, slotNumber, "")
		}
	}

	return rows.Err()
}

// RefreshLockStatus updates the status of all managed locks.
func (m *Manager) RefreshLockStatus(ctx context.Context) error {
	locks, err := m.lockRepo.List(ctx)
	if err != nil {
		return fmt.Errorf("listing locks: %w", err)
	}

	// Get current states from HA
	haLocks, err := m.haClient.GetLocks(ctx)
	if err != nil {
		return fmt.Errorf("getting HA locks: %w", err)
	}

	// Build map of entity states
	stateMap := make(map[string]LockEntity)
	for _, l := range haLocks {
		stateMap[l.EntityID] = l
	}

	// Update each managed lock
	for _, lock := range locks {
		if state, ok := stateMap[lock.EntityID]; ok {
			online := state.State != "unavailable"
			m.lockRepo.UpdateStatus(ctx, lock.ID, online, state.Attributes.Battery)
		} else {
			m.lockRepo.UpdateStatus(ctx, lock.ID, false, nil)
		}
	}

	return nil
}

// SetStaticPIN queues a static PIN to be set on a lock.
func (m *Manager) SetStaticPIN(ctx context.Context, lockID, pinCode string, slotNumber int, staticPINID string) error {
	op := PINOperation{
		LockID:     lockID,
		PINCode:    pinCode,
		SlotNumber: slotNumber,
		Operation:  "set",
		// Note: GuestPINID is repurposed here for staticPINID tracking
	}

	log.Printf("Queueing static PIN set: lock=%s slot=%d", lockID, slotNumber)
	m.queueOperation(op)
	return nil
}

// ClearStaticPIN queues a static PIN to be cleared from a lock.
func (m *Manager) ClearStaticPIN(ctx context.Context, lockID string, slotNumber int, staticPINID string) error {
	op := PINOperation{
		LockID:     lockID,
		SlotNumber: slotNumber,
		Operation:  "clear",
	}

	log.Printf("Queueing static PIN clear: lock=%s slot=%d", lockID, slotNumber)
	m.queueOperation(op)
	return nil
}

// NodeIDForLock resolves a managed lock's Z-Wave node ID via Home Assistant.
func (m *Manager) NodeIDForLock(ctx context.Context, lockID string) (int, error) {
	lk, err := m.lockRepo.GetByID(ctx, lockID)
	if err != nil || lk == nil {
		return 0, fmt.Errorf("lock %s not found", lockID)
	}
	haLocks, err := m.haClient.GetLocks(ctx)
	if err != nil {
		return 0, fmt.Errorf("getting HA locks: %w", err)
	}
	for _, l := range haLocks {
		if l.EntityID == lk.EntityID && l.Attributes.NodeID != nil {
			return *l.Attributes.NodeID, nil
		}
	}
	return 0, fmt.Errorf("lock %s (%s) has no Z-Wave node ID", lockID, lk.EntityID)
}

// CachedUserCodes returns the user code slots Z-Wave JS has cached for a
// managed lock, without waking it.
func (m *Manager) CachedUserCodes(ctx context.Context, lockID string) (map[int]UserCodeSlot, error) {
	nodeID, err := m.NodeIDForLock(ctx, lockID)
	if err != nil {
		return nil, err
	}
	return m.zwaveClient.CachedUserCodes(ctx, nodeID)
}

// UserCodeState returns Z-Wave JS's cached user code state for a managed lock.
func (m *Manager) UserCodeState(ctx context.Context, lockID string) (*UserCodeState, error) {
	nodeID, err := m.NodeIDForLock(ctx, lockID)
	if err != nil {
		return nil, err
	}
	st, err := m.zwaveClient.CachedUserCodeState(ctx, nodeID)
	if err == nil && st.NotReady {
		return nil, fmt.Errorf("node %d: %w", nodeID, ErrNodeNotReady)
	}
	return st, err
}

// ReadSlot reads one user code slot from a managed lock (wakes the lock).
func (m *Manager) ReadSlot(ctx context.Context, lockID string, slot int) (UserCodeSlot, bool, error) {
	nodeID, err := m.NodeIDForLock(ctx, lockID)
	if err != nil {
		return UserCodeSlot{}, false, err
	}
	return m.zwaveClient.ReadUserCode(ctx, nodeID, slot)
}

// SlotsInUse reports which user code slots of a lock hold a code, per the
// Z-Wave JS cache (slots it has never read are not included).
func (m *Manager) SlotsInUse(ctx context.Context, lockID string) (map[int]bool, error) {
	st, err := m.UserCodeState(ctx, lockID)
	if err != nil {
		return nil, err
	}
	out := map[int]bool{}
	for n, sl := range st.Slots {
		if sl.InUse() {
			out[n] = true
		}
	}
	return out, nil
}

// ErrNodeNotReady means Z-Wave JS is interviewing the lock and has no values
// for it yet; callers should wait rather than assume anything about its slots.
var ErrNodeNotReady = errors.New("Z-Wave JS is interviewing this lock; try again when it finishes")

// UserCodeStates reads the cached user code state of several managed locks
// with one Home Assistant lookup and one Z-Wave JS state dump. Locks that
// can't be read get an entry in errs instead. progress, if set, is told what
// is happening.
func (m *Manager) UserCodeStates(ctx context.Context, lockIDs []string, progress func(string)) (states map[string]*UserCodeState, errs map[string]error) {
	states, errs = map[string]*UserCodeState{}, map[string]error{}
	say := func(s string) {
		if progress != nil {
			progress(s)
		}
	}
	failAll := func(err error) (map[string]*UserCodeState, map[string]error) {
		for _, id := range lockIDs {
			errs[id] = err
		}
		return states, errs
	}

	say("Asking Home Assistant which Z-Wave node each lock is")
	haLocks, err := m.haClient.GetLocks(ctx)
	if err != nil {
		return failAll(fmt.Errorf("getting HA locks: %w", err))
	}
	nodeByEntity := map[string]int{}
	for _, l := range haLocks {
		if l.Attributes.NodeID != nil {
			nodeByEntity[l.EntityID] = *l.Attributes.NodeID
		}
	}
	nodeOf := map[string]int{}
	var nodes []int
	for _, id := range lockIDs {
		lk, err := m.lockRepo.GetByID(ctx, id)
		if err != nil || lk == nil {
			errs[id] = fmt.Errorf("lock %s not found", id)
			continue
		}
		n, ok := nodeByEntity[lk.EntityID]
		if !ok {
			errs[id] = fmt.Errorf("%s has no Z-Wave node ID", lk.EntityID)
			continue
		}
		nodeOf[id] = n
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		return states, errs
	}

	say("Reading cached user codes from Z-Wave JS")
	byNode, err := m.zwaveClient.CachedUserCodeStates(ctx, nodes)
	if err != nil {
		for id := range nodeOf {
			errs[id] = err
		}
		return states, errs
	}
	for id, n := range nodeOf {
		if st, ok := byNode[n]; ok && st.NotReady {
			errs[id] = fmt.Errorf("node %d: %w", n, ErrNodeNotReady)
		} else if ok {
			states[id] = st
		} else {
			errs[id] = fmt.Errorf("node %d not found in Z-Wave JS", n)
		}
	}
	return states, errs
}

// SetPinLength writes a lock's user code length setting and returns the length
// the lock reports afterwards. On Schlage/Allegion locks this deletes every
// user code on the lock.
func (m *Manager) SetPinLength(ctx context.Context, lockID string, length int) (int, error) {
	st, err := m.UserCodeState(ctx, lockID)
	if err != nil {
		return 0, err
	}
	if !st.HasPinLengthParam || st.PinLengthParam == 0 {
		return 0, fmt.Errorf("this lock has no PIN length setting")
	}
	nodeID, err := m.NodeIDForLock(ctx, lockID)
	if err != nil {
		return 0, err
	}
	return m.zwaveClient.SetConfigParam(ctx, nodeID, st.PinLengthParam, length)
}

// PINNotifier is told when a PIN write or clear on a lock finishes.
// kind is "guest" or "static"; op is "set" or "clear".
type PINNotifier interface {
	PINResult(kind, pinID, lockID, op string, err error)
	Failure(title, message string)
}

// SetNotifier sets who is told about guest PIN writes.
func (m *Manager) SetNotifier(n PINNotifier) { m.notifier = n }

// NotifyServices lists Home Assistant's notify services.
func (m *Manager) NotifyServices(ctx context.Context) ([]string, error) {
	return m.haClient.NotifyServices(ctx)
}

// Notify sends a Home Assistant notification.
func (m *Manager) Notify(ctx context.Context, service, title, message string) error {
	return m.haClient.Notify(ctx, service, title, message)
}
