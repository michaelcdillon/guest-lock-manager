package pin

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
	"github.com/guest-lock-manager/backend/internal/storage"
	"github.com/guest-lock-manager/backend/internal/storage/models"
	"github.com/guest-lock-manager/backend/internal/websocket"
	"github.com/robfig/cron/v3"
)

// StaticPINScheduler keeps locks in step with static PIN configuration.
//
// For every static PIN / lock assignment it compares the desired state (code
// set in the slot while the PIN is enabled and inside its schedule, otherwise
// cleared) with the applied state recorded in the database after the last
// successful lock write, and queues only the difference. Because applied
// state is persisted, restarts don't re-send codes, and edits (code, slot,
// schedule, enabled) converge on the next reconcile.
type StaticPINScheduler struct {
	cron          *cron.Cron
	staticPINRepo *storage.StaticPINRepository
	lockManager   *lock.Manager
	evaluator     *ScheduleEvaluator
	broadcaster   *websocket.EventBroadcaster
	notifier      lock.PINNotifier

	reconcileMu sync.Mutex
	inflightMu  sync.Mutex
	inflight    map[string]string                    // pinID|lockID -> desired state queued but not yet written
	phases      map[string]Phase                     // pinID|lockID -> where a queued write is
	blocked     map[string]string                    // pinID|lockID -> desired state found blocked (skip re-checks)
	slotCache   map[string]map[int]lock.UserCodeSlot // per reconcile run
	slotCacheOK map[string]bool
	lastActive  map[string]bool // pinID -> active at last reconcile (for broadcasts)
}

// NewStaticPINScheduler creates a new static PIN scheduler.
func NewStaticPINScheduler(
	staticPINRepo *storage.StaticPINRepository,
	lockManager *lock.Manager,
	hub *websocket.Hub,
) *StaticPINScheduler {
	var broadcaster *websocket.EventBroadcaster
	if hub != nil {
		broadcaster = websocket.NewEventBroadcaster(hub)
	}

	return &StaticPINScheduler{
		cron:          cron.New(cron.WithSeconds()),
		staticPINRepo: staticPINRepo,
		lockManager:   lockManager,
		evaluator:     NewScheduleEvaluator(),
		broadcaster:   broadcaster,
		inflight:      make(map[string]string),
		phases:        make(map[string]Phase),
		blocked:       make(map[string]string),
		lastActive:    make(map[string]bool),
	}
}

// Start begins the static PIN scheduler.
func (s *StaticPINScheduler) Start() {
	log.Println("Starting static PIN scheduler...")

	// Schedule windows are minute-granular; reconcile every minute.
	s.cron.AddFunc("@every 1m", s.reconcile)
	go func() {
		s.verifyApplied()
		s.reconcile()
	}()

	s.cron.Start()
	log.Println("Static PIN scheduler started")
}

// Stop gracefully shuts down the scheduler.
func (s *StaticPINScheduler) Stop() {
	log.Println("Stopping static PIN scheduler...")
	ctx := s.cron.Stop()
	<-ctx.Done()
	log.Println("Static PIN scheduler stopped")
}

// ForceEvaluate triggers an immediate reconcile, e.g. after an API change.
// Blocked assignments are checked against the lock again.
// SetNotifier sets who is told when static PINs are added, removed or fail.
func (s *StaticPINScheduler) SetNotifier(n lock.PINNotifier) { s.notifier = n }

func (s *StaticPINScheduler) ForceEvaluate() {
	s.inflightMu.Lock()
	s.blocked = make(map[string]string)
	s.inflightMu.Unlock()
	go s.reconcile()
}

// InitializeStates is kept for compatibility; applied state now lives in the database.
func (s *StaticPINScheduler) InitializeStates(ctx context.Context) error { return nil }

// Phase says where a queued lock write is.
type Phase struct {
	State string    // "queued" (waiting for the batch window) or "writing"
	Op    string    // "set" or "clear"
	Since time.Time // when it entered this state
}

// Phase reports the in-progress lock write for an assignment, if any.
func (s *StaticPINScheduler) Phase(pinID, lockID string) (Phase, bool) {
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	p, ok := s.phases[pinID+"|"+lockID]
	return p, ok
}

func (s *StaticPINScheduler) setPhase(key string, p *Phase) {
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	if p == nil {
		delete(s.phases, key)
	} else {
		s.phases[key] = *p
	}
}

func setState(slot int, code string) string { return fmt.Sprintf("set:%d:%s", slot, code) }
func clearState(slot int) string            { return fmt.Sprintf("clear:%d", slot) }

// parseState returns the operation ("set"/"clear"/"") and slot of an applied state.
func parseState(st string) (op string, slot int) {
	parts := strings.SplitN(st, ":", 3)
	if len(parts) < 2 {
		return "", 0
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", 0
	}
	return parts[0], n
}

func (s *StaticPINScheduler) reconcile() {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	ctx := context.Background()
	pins, err := s.staticPINRepo.List(ctx)
	if err != nil {
		log.Printf("Static PIN reconcile: list failed: %v", err)
		return
	}

	s.slotCache = map[string]map[int]lock.UserCodeSlot{}
	s.slotCacheOK = map[string]bool{}

	now := time.Now()
	for i := range pins {
		pin := &pins[i]
		active := s.evaluator.IsStaticPINActive(pin, now) && !pin.Deleting
		if !pin.Deleting {
			s.broadcastTransition(pin, active)
		}

		assignments, err := s.staticPINRepo.GetLockAssignments(ctx, pin.ID)
		if err != nil {
			log.Printf("Static PIN reconcile: assignments for %s failed: %v", pin.ID, err)
			continue
		}
		for _, a := range assignments {
			s.reconcileAssignment(ctx, pin, a, active && !a.Removing)
		}
		if pin.Deleting {
			if purged, _ := s.staticPINRepo.PurgeIfDeleting(ctx, pin.ID); purged {
				log.Printf("Static PIN %q deleted (codes cleared from all locks)", pin.Name)
			}
		}
	}
}

func (s *StaticPINScheduler) reconcileAssignment(ctx context.Context, pin *models.StaticPINWithSchedules, a models.StaticPINLock, active bool) {
	want := clearState(a.SlotNumber)
	if active {
		want = setState(a.SlotNumber, pin.PINCode)
	}

	removal := pin.Deleting || a.Removing
	appliedOp, _ := parseState(a.AppliedState)
	key := pin.ID + "|" + a.LockID

	s.inflightMu.Lock()
	_, busy := s.inflight[key]
	s.inflightMu.Unlock()

	// Being removed and nothing of ours is on (or on its way to) the lock:
	// drop the row now. If a write is still queued, wait for it; its Done
	// triggers another reconcile, which then clears the code.
	if removal && appliedOp != "set" && !busy {
		_ = s.staticPINRepo.PurgeAssignment(ctx, pin.ID, a.LockID)
		return
	}
	if a.AppliedState == want {
		return
	}
	// A refresh found the lock disagrees; wait for the user's re-write.
	if a.Mismatch != nil && !removal {
		return
	}
	// Never written and should be absent: assume the slot is empty rather
	// than waking the lock to clear it.
	if a.AppliedState == "" && !active {
		_ = s.staticPINRepo.MarkApplied(ctx, pin.ID, a.LockID, want)
		return
	}

	s.inflightMu.Lock()
	sameInFlight := s.inflight[key] == want
	wasBlocked := s.blocked[key] == want
	s.inflightMu.Unlock()
	if sameInFlight || (active && wasBlocked) {
		return
	}

	clearOldSlot := func() {
		if op, oldSlot := parseState(a.AppliedState); op == "set" && oldSlot != a.SlotNumber {
			log.Printf("Static PIN %q: slot moved %d -> %d on lock %s; clearing old slot", pin.Name, oldSlot, a.SlotNumber, a.LockID)
			s.lockManager.Queue(lock.PINOperation{LockID: a.LockID, SlotNumber: oldSlot, Operation: "clear"})
		}
	}

	// Before writing a code into a slot we haven't written, make sure the slot
	// is empty, already holds this code, or the user allowed an overwrite.
	if active {
		switch verdict, reason := s.checkSlot(ctx, a, pin.PINCode); verdict {
		case slotAlreadySet:
			log.Printf("Static PIN %q: lock %s slot %d already holds this code; recorded without writing", pin.Name, a.LockID, a.SlotNumber)
			clearOldSlot()
			_ = s.staticPINRepo.MarkApplied(ctx, pin.ID, a.LockID, want)
			return
		case slotWait:
			log.Printf("Static PIN %q: waiting to write lock %s slot %d: %s", pin.Name, a.LockID, a.SlotNumber, reason)
			return
		case slotBlocked:
			s.inflightMu.Lock()
			s.blocked[key] = want
			s.inflightMu.Unlock()
			log.Printf("Static PIN %q: not writing lock %s slot %d: %s", pin.Name, a.LockID, a.SlotNumber, reason)
			_ = s.staticPINRepo.MarkFailed(ctx, pin.ID, a.LockID, "blocked: "+reason)
			if s.notifier != nil {
				s.notifier.PINResult("static", pin.ID, a.LockID, "set", errors.New("not written: "+reason))
			}
			return
		}
	}

	s.inflightMu.Lock()
	s.inflight[key] = want
	s.inflightMu.Unlock()

	// If the PIN moved slots, clear the code from the old slot first.
	clearOldSlot()

	op := lock.PINOperation{LockID: a.LockID, SlotNumber: a.SlotNumber, Operation: "clear"}
	if active {
		op.Operation = "set"
		op.PINCode = pin.PINCode
	}
	pinID, lockID, name := pin.ID, a.LockID, pin.Name
	opName := op.Operation
	firstWrite := a.AppliedState == "" // added (not a schedule on/off)
	s.setPhase(key, &Phase{State: "queued", Op: opName, Since: time.Now()})
	op.Started = func() {
		s.setPhase(key, &Phase{State: "writing", Op: opName, Since: time.Now()})
	}
	op.Done = func(err error) {
		// Notify when the PIN is first put on a lock, when it's removed
		// (deleted/unassigned), and on failures; not on schedule on/off.
		if s.notifier != nil && (err != nil || (opName == "set" && firstWrite) || (opName == "clear" && removal)) {
			s.notifier.PINResult("static", pinID, lockID, opName, err)
		}
		s.inflightMu.Lock()
		if s.inflight[key] == want {
			delete(s.inflight, key)
			delete(s.phases, key)
		}
		s.inflightMu.Unlock()

		ctx := context.Background()
		if err != nil {
			log.Printf("Static PIN %q %s on lock %s slot %d failed: %v", name, opName, lockID, op.SlotNumber, err)
			_ = s.staticPINRepo.MarkFailed(ctx, pinID, lockID, err.Error())
			return
		}
		_ = s.staticPINRepo.MarkApplied(ctx, pinID, lockID, want)
		if removal {
			_ = s.staticPINRepo.PurgeAssignment(ctx, pinID, lockID)
			if purged, _ := s.staticPINRepo.PurgeIfDeleting(ctx, pinID); purged {
				log.Printf("Static PIN %q deleted (codes cleared from all locks)", name)
			}
		}
		// The config may have changed while this write was queued.
		s.ForceEvaluate()
	}

	log.Printf("Static PIN %q: queueing %s on lock %s slot %d", pin.Name, op.Operation, a.LockID, a.SlotNumber)
	_ = s.staticPINRepo.UpdateLockSyncStatus(ctx, pin.ID, a.LockID, models.StaticPINSyncPending)
	s.lockManager.Queue(op)
}

type slotVerdict int

const (
	slotFree slotVerdict = iota
	slotAlreadySet
	slotBlocked
	slotWait // can't check right now (lock being interviewed); retry later
)

// checkSlot decides whether a set may be written into an assignment's slot.
func (s *StaticPINScheduler) checkSlot(ctx context.Context, a models.StaticPINLock, code string) (slotVerdict, string) {
	if msg := s.staticPINRepo.PinLengthCheck(ctx, a.LockID, code); msg != "" {
		return slotBlocked, msg
	}
	if s.staticPINRepo.IsReserved(ctx, a.LockID, a.SlotNumber) {
		return slotBlocked, fmt.Sprintf("slot %d is reserved on the slot map", a.SlotNumber)
	}
	// Replacing our own code in the same slot (e.g. the PIN's code changed).
	if op, slot := parseState(a.AppliedState); op == "set" && slot == a.SlotNumber {
		return slotFree, ""
	}
	if a.OverwriteOK {
		return slotFree, ""
	}
	if !s.slotCacheOK[a.LockID] {
		if s.slotCache[a.LockID] == nil {
			st, err := s.lockManager.UserCodeState(ctx, a.LockID)
			if errors.Is(err, lock.ErrNodeNotReady) {
				return slotWait, err.Error()
			}
			if err != nil {
				// Not a lock we can read (e.g. not Z-Wave): write as before.
				s.slotCache[a.LockID] = map[int]lock.UserCodeSlot{}
				return slotFree, ""
			}
			s.slotCache[a.LockID] = st.Slots
			s.slotCacheOK[a.LockID] = true
		} else {
			return slotFree, ""
		}
	}
	sl, known := s.slotCache[a.LockID][a.SlotNumber]
	if !known || sl.Status == nil {
		read, ok, err := s.lockManager.ReadSlot(ctx, a.LockID, a.SlotNumber)
		if err != nil || !ok {
			return slotBlocked, fmt.Sprintf("couldn't read slot %d to check it's free; scan the lock on the slot map", a.SlotNumber)
		}
		sl = read
		s.slotCache[a.LockID][a.SlotNumber] = read
	}
	switch {
	case !sl.InUse():
		return slotFree, ""
	case sl.Code == code:
		return slotAlreadySet, ""
	case sl.Masked():
		return slotBlocked, fmt.Sprintf("slot %d holds a code the lock hides; move the PIN, reserve the slot, or allow an overwrite on the slot map", a.SlotNumber)
	default:
		return slotBlocked, fmt.Sprintf("slot %d holds a code the add-on doesn't manage; import it, move the PIN, or allow an overwrite on the slot map", a.SlotNumber)
	}
}

// verifyApplied compares what the database says was written with what
// Z-Wave JS has cached for each lock (no radio traffic). Where the cache
// shows the slot empty or holding another code, the applied state is reset
// so the next reconcile writes it again.
func (s *StaticPINScheduler) verifyApplied() {
	ctx := context.Background()
	pins, err := s.staticPINRepo.List(ctx)
	if err != nil {
		return
	}
	caches := map[string]map[int]lock.UserCodeSlot{}
	for _, pin := range pins {
		assignments, err := s.staticPINRepo.GetLockAssignments(ctx, pin.ID)
		if err != nil {
			continue
		}
		for _, a := range assignments {
			op, slot := parseState(a.AppliedState)
			if op != "set" || a.Mismatch != nil {
				continue
			}
			cache, ok := caches[a.LockID]
			if !ok {
				cache, err = s.lockManager.CachedUserCodes(ctx, a.LockID)
				if err != nil {
					log.Printf("Verify: can't read cached codes for lock %s: %v", a.LockID, err)
				}
				caches[a.LockID] = cache
			}
			sl, known := cache[slot]
			if !known || sl.Status == nil {
				continue
			}
			if sl.InUse() && (sl.Code == pin.PINCode || sl.Masked()) {
				continue
			}
			log.Printf("Verify: static PIN %q is recorded on lock %s slot %d, but the lock cache disagrees; will rewrite", pin.Name, a.LockID, slot)
			_ = s.staticPINRepo.ResetApplied(ctx, pin.ID, a.LockID)
		}
	}
}

func (s *StaticPINScheduler) broadcastTransition(pin *models.StaticPINWithSchedules, active bool) {
	was, known := s.lastActive[pin.ID]
	s.lastActive[pin.ID] = active
	if !known || was == active || s.broadcaster == nil {
		return
	}
	from, to := "inactive", "active"
	if !active {
		from, to = "active", "inactive"
	}
	s.broadcaster.BroadcastPINStatusChanged(pin.ID, "static", from, to, pin.Name)
}
