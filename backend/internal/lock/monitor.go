package lock

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
)

// Monitor keeps a live view of each Z-Wave lock (battery and alarm values,
// recent activity) by holding a start_listening connection to Z-Wave JS, and
// combines it with Home Assistant's lock state on request.
type Monitor struct {
	mgr *Manager
	db  *storage.DB

	mu        sync.RWMutex
	nodes     map[int]*nodeSnap
	connected bool

	mapMu   sync.Mutex
	lockOf  map[int]string // node -> managed lock id
	mapTime time.Time
}

type nodeSnap struct {
	// status is Z-Wave JS's node status: unknown, asleep, awake, dead, alive.
	status string
	ready  bool
	// interviewing is set while Z-Wave JS (re-)interviews the node.
	interviewing bool
	// Door Lock CC: currentMode (255 secured, 0 unsecured, 254 unknown) and
	// the bolt sensor's own report.
	doorMode   *int
	boltStatus string
	battery    *int
	batteryLow bool
	// Notification CC values (e.g. "Access Control"/"Lock state") with the
	// labels of their states, from the value metadata.
	notif map[string]notifValue
}

type notifValue struct {
	label  string
	value  int
	states map[string]string
}

// NewMonitor creates a lock monitor.
func NewMonitor(mgr *Manager, db *storage.DB) *Monitor {
	return &Monitor{mgr: mgr, db: db, nodes: map[int]*nodeSnap{}, lockOf: map[int]string{}}
}

// Connected reports whether the shared Z-Wave JS connection is up, and its address.
func (m *Monitor) Connected() (bool, string) { return m.mgr.zwaveClient.Connected() }

// Run follows Z-Wave JS events until ctx ends. The shared connection
// reconnects by itself; after each drop the monitor resubscribes and reloads
// the state.
func (m *Monitor) Run(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := m.listen(ctx)
		m.mu.Lock()
		m.connected = false
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = 2 * time.Second
		}
		log.Printf("Lock monitor: Z-Wave JS events stopped (%v); resubscribing in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

type zwValue struct {
	CommandClass int             `json:"commandClass"`
	Property     any             `json:"property"`
	PropertyKey  any             `json:"propertyKey"`
	Value        json.RawMessage `json:"value"`
	NewValue     json.RawMessage `json:"newValue"`
	Metadata     struct {
		Label  string            `json:"label"`
		States map[string]string `json:"states"`
	} `json:"metadata"`
}

func (m *Monitor) listen(ctx context.Context) error {
	c := m.mgr.zwaveClient
	// Subscribe before asking for the state so no event falls in between.
	events, unsubscribe := c.Subscribe()
	defer unsubscribe()

	// Waits for the shared connection (which reconnects by itself).
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	res, err := c.Invoke(wctx, map[string]any{"command": "start_listening"})
	cancel()
	if err != nil {
		return fmt.Errorf("start_listening: %w", err)
	}
	var state struct {
		State struct {
			Nodes []struct {
				NodeID         int       `json:"nodeId"`
				Status         int       `json:"status"`
				Ready          bool      `json:"ready"`
				InterviewStage any       `json:"interviewStage"`
				Values         []zwValue `json:"values"`
			} `json:"nodes"`
		} `json:"state"`
	}
	if err := json.Unmarshal(res, &state); err != nil {
		return fmt.Errorf("decode state: %w", err)
	}
	m.mu.Lock()
	m.nodes = map[int]*nodeSnap{}
	for _, n := range state.State.Nodes {
		snap := &nodeSnap{notif: map[string]notifValue{}, status: nodeStatusName(n.Status), ready: n.Ready}
		snap.interviewing = !n.Ready && fmt.Sprint(n.InterviewStage) != "Complete"
		for _, v := range n.Values {
			applyValue(snap, v, v.Value, true)
		}
		m.nodes[n.NodeID] = snap
	}
	m.connected = true
	m.mu.Unlock()
	log.Printf("Lock monitor: listening to Z-Wave JS events (%d nodes)", len(state.State.Nodes))

	for {
		var data []byte
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-events:
			if !ok {
				return errConnLost
			}
			data = d
		}
		var msg struct {
			Type  string `json:"type"`
			Event struct {
				Source string          `json:"source"`
				Event  string          `json:"event"`
				NodeID int             `json:"nodeId"`
				CCID   int             `json:"ccId"`
				Args   json.RawMessage `json:"args"`
			} `json:"event"`
		}
		if json.Unmarshal(data, &msg) != nil || msg.Type != "event" || msg.Event.Source != "node" {
			continue
		}
		switch msg.Event.Event {
		case "value updated", "value added":
			var v zwValue
			if json.Unmarshal(msg.Event.Args, &v) == nil {
				m.mu.Lock()
				snap := m.nodes[msg.Event.NodeID]
				if snap == nil {
					snap = &nodeSnap{notif: map[string]notifValue{}}
					m.nodes[msg.Event.NodeID] = snap
				}
				applyValue(snap, v, v.NewValue, false)
				m.mu.Unlock()
			}
		case "notification":
			if msg.Event.CCID == 113 {
				m.recordNotification(ctx, msg.Event.NodeID, msg.Event.Args)
			}
		case "alive", "dead", "sleep", "wake up", "ready", "interview started", "interview completed", "interview failed":
			m.mu.Lock()
			snap := m.nodes[msg.Event.NodeID]
			if snap == nil {
				snap = &nodeSnap{notif: map[string]notifValue{}}
				m.nodes[msg.Event.NodeID] = snap
			}
			switch msg.Event.Event {
			case "alive":
				snap.status = "alive"
			case "dead":
				snap.status = "dead"
			case "sleep":
				snap.status = "asleep"
			case "wake up":
				snap.status = "awake"
			case "ready":
				snap.ready, snap.interviewing = true, false
			case "interview started":
				snap.ready, snap.interviewing = false, true
			case "interview completed", "interview failed":
				snap.interviewing = false
			}
			m.mu.Unlock()
			if msg.Event.Event == "dead" {
				if id := m.lockForNode(ctx, msg.Event.NodeID); id != "" {
					m.Record(id, "alarm", "Z-Wave node marked dead (not responding)", nil)
				}
			}
		}
	}
}

// batteryHealthyLevel is the Battery CC level at or above which a lock's
// "replace battery" notification is treated as stale.
const batteryHealthyLevel = 50

// isBatteryMaintenance reports whether a Notification CC value is a Power
// Management battery maintenance state ("Replace battery soon/now").
func isBatteryMaintenance(nv notifValue, text string) bool {
	l, t := strings.ToLower(nv.label), strings.ToLower(text)
	return strings.Contains(l, "battery maintenance") || strings.Contains(t, "replace battery")
}

func nodeStatusName(n int) string {
	switch n {
	case 1:
		return "asleep"
	case 2:
		return "awake"
	case 3:
		return "dead"
	case 4:
		return "alive"
	}
	return "unknown"
}

// applyValue folds a Battery CC or Notification CC value into a snapshot.
func applyValue(snap *nodeSnap, v zwValue, raw json.RawMessage, withMeta bool) {
	prop := fmt.Sprint(v.Property)
	switch v.CommandClass {
	case 128: // Battery
		switch prop {
		case "level":
			var n int
			if json.Unmarshal(raw, &n) == nil {
				snap.battery = &n
			}
		case "isLow":
			var b bool
			if json.Unmarshal(raw, &b) == nil {
				snap.batteryLow = b
			}
		}
	case 98: // Door Lock
		switch prop {
		case "currentMode":
			var n int
			if json.Unmarshal(raw, &n) == nil {
				snap.doorMode = &n
			}
		case "boltStatus":
			var b string
			if json.Unmarshal(raw, &b) == nil {
				snap.boltStatus = b
			}
		}
	case 113: // Notification
		key, ok := v.PropertyKey.(string)
		if !ok {
			return // alarmType/alarmLevel (v1) etc.
		}
		k := prop + "|" + key
		nv := snap.notif[k]
		if withMeta {
			nv.label = key
			nv.states = v.Metadata.States
		}
		if nv.label == "" {
			nv.label = key
		}
		var n int
		if json.Unmarshal(raw, &n) == nil {
			nv.value = n
		}
		snap.notif[k] = nv
	}
}

// recordNotification stores a lock notification (keypad unlock, jam, ...) as
// activity for the matching managed lock.
func (m *Monitor) recordNotification(ctx context.Context, nodeID int, args json.RawMessage) {
	var a struct {
		Type       int            `json:"type"`
		Label      string         `json:"label"`
		EventLabel string         `json:"eventLabel"`
		Parameters map[string]any `json:"parameters"`
	}
	if json.Unmarshal(args, &a) != nil {
		return
	}
	lockID := m.lockForNode(ctx, nodeID)
	if lockID == "" {
		return
	}
	kind := "alarm"
	switch a.Type {
	case 6:
		kind = "access"
	case 8:
		kind = "power"
	}
	label := a.EventLabel
	if label == "" {
		label = a.Label
	}
	var slot any
	if u, ok := a.Parameters["userId"].(float64); ok && u > 0 {
		slot = int(u)
	}
	m.Record(lockID, kind, label, slot)
}

// Record stores a lock event (and keeps the newest 200 per lock).
func (m *Monitor) Record(lockID, kind, label string, slot any) {
	ctx := context.Background()
	if _, err := m.db.ExecContext(ctx, `INSERT INTO lock_events (lock_id, at, kind, label, slot) VALUES (?, ?, ?, ?, ?)`,
		lockID, time.Now().UTC(), kind, label, slot); err != nil {
		log.Printf("Lock monitor: recording event: %v", err)
		return
	}
	_, _ = m.db.ExecContext(ctx, `DELETE FROM lock_events WHERE lock_id = ? AND id NOT IN
		(SELECT id FROM lock_events WHERE lock_id = ? ORDER BY at DESC LIMIT 200)`, lockID, lockID)
}

// lockForNode maps a Z-Wave node to a managed lock (via HA's node_id
// attribute), refreshing the mapping at most every 10 minutes or on a miss.
func (m *Monitor) lockForNode(ctx context.Context, nodeID int) string {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	if id, ok := m.lockOf[nodeID]; ok && time.Since(m.mapTime) < 10*time.Minute {
		return id
	}
	if time.Since(m.mapTime) < 30*time.Second {
		return m.lockOf[nodeID]
	}
	m.refreshMapLocked(ctx)
	return m.lockOf[nodeID]
}

func (m *Monitor) refreshMapLocked(ctx context.Context) {
	haLocks, err := m.mgr.haClient.GetLocks(ctx)
	if err != nil {
		return
	}
	locks, err := m.mgr.lockRepo.List(ctx)
	if err != nil {
		return
	}
	byEntity := map[string]string{}
	for _, l := range locks {
		byEntity[l.EntityID] = l.ID
	}
	m.lockOf = map[int]string{}
	for _, h := range haLocks {
		if h.Attributes.NodeID != nil {
			if id, ok := byEntity[h.EntityID]; ok {
				m.lockOf[*h.Attributes.NodeID] = id
			}
		}
	}
	m.mapTime = time.Now()
}

// LockEvent is one entry of a lock's activity.
type LockEvent struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Label   string    `json:"label"`
	Slot    *int      `json:"slot,omitempty"`
	PinName string    `json:"pin_name,omitempty"`
}

// Events returns a lock's newest events, naming the PIN in a reported slot
// when the add-on manages it.
func (m *Monitor) Events(ctx context.Context, lockID string, limit int) ([]LockEvent, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT e.at, e.kind, e.label, e.slot,
		       COALESCE(
		         (SELECT sp.name FROM static_pin_locks spl JOIN static_pins sp ON sp.id = spl.static_pin_id
		           WHERE spl.lock_id = e.lock_id AND spl.slot_number = e.slot LIMIT 1),
		         (SELECT COALESCE(gp.event_summary, 'Guest') FROM guest_pin_locks gpl JOIN guest_pins gp ON gp.id = gpl.guest_pin_id
		           WHERE gpl.lock_id = e.lock_id AND gpl.slot_number = e.slot AND gpl.sync_status != 'removed'
		             AND e.at BETWEEN gp.valid_from AND gp.valid_until LIMIT 1),
		         '')
		FROM lock_events e WHERE e.lock_id = ? ORDER BY e.at DESC LIMIT ?`, lockID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LockEvent{}
	for rows.Next() {
		var e LockEvent
		if err := rows.Scan(&e.At, &e.Kind, &e.Label, &e.Slot, &e.PinName); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LockStatus is the live status of a managed lock.
type LockStatus struct {
	LockID       string     `json:"lock_id"`
	State        string     `json:"state"` // locked, unlocked, locking, unlocking, jammed, open, unavailable, unknown
	Online       bool       `json:"online"`
	BatteryLevel *int       `json:"battery_level,omitempty"`
	BatteryLow   bool       `json:"battery_low"`
	Alerts       []string   `json:"alerts"`
	LastActivity *LockEvent `json:"last_activity,omitempty"`
	// Live is true when battery/alerts come from a live Z-Wave JS connection.
	Live bool `json:"live"`
	// Z-Wave node details (absent for non-Z-Wave locks).
	NodeID       *int   `json:"node_id,omitempty"`
	NodeStatus   string `json:"node_status,omitempty"` // alive, dead, asleep, awake, unknown
	NodeReady    bool   `json:"node_ready"`
	Interviewing bool   `json:"interviewing"`
	// BoltStatus is the lock's bolt sensor (locked/unlocked), when reported.
	BoltStatus string `json:"bolt_status,omitempty"`
	// StateNote explains an unusual state, e.g. why it is "unknown".
	StateNote string `json:"state_note,omitempty"`
}

// Status returns the live status of every managed lock.
func (m *Monitor) Status(ctx context.Context) ([]LockStatus, error) {
	locks, err := m.mgr.lockRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	// One /api/states call for all lock states (no registry lookup).
	haStates := map[string]LockEntity{}
	if states, err := m.mgr.haClient.getStates(ctx); err == nil {
		for _, s := range states {
			haStates[s.EntityID] = s
		}
	}
	m.mapMu.Lock()
	if time.Since(m.mapTime) > 10*time.Minute {
		m.refreshMapLocked(ctx)
	}
	nodeOf := map[string]int{}
	for n, id := range m.lockOf {
		nodeOf[id] = n
	}
	m.mapMu.Unlock()

	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]LockStatus, 0, len(locks))
	for _, l := range locks {
		st := LockStatus{LockID: l.ID, State: "unknown", Alerts: []string{}}
		if h, ok := haStates[l.EntityID]; ok {
			st.State = h.State
			st.Online = h.State != "unavailable" && h.State != "unknown"
			st.BatteryLevel = firstBattery(h.Attributes)
		}
		if st.State == "jammed" {
			st.Alerts = append(st.Alerts, "Bolt jammed")
		}
		if n, ok := nodeOf[l.ID]; ok {
			n := n
			st.NodeID = &n
		}
		if n, ok := nodeOf[l.ID]; ok && m.connected {
			if snap := m.nodes[n]; snap != nil {
				st.Live = true
				st.NodeStatus, st.NodeReady, st.Interviewing = snap.status, snap.ready, snap.interviewing
				st.BoltStatus = snap.boltStatus
				// Reachability comes from Z-Wave, not from HA's lock state: a lock
				// in an "unknown" position still takes commands.
				switch snap.status {
				case "alive", "awake", "asleep":
					st.Online = true
				case "dead":
					st.Online = false
				}
				if snap.doorMode != nil && *snap.doorMode == 254 && (st.State == "unknown" || st.State == "") {
					st.StateNote = "The lock reports an undetermined position (Z-Wave mode 254): it can't confirm the bolt is fully thrown or retracted"
					if snap.boltStatus != "" {
						st.StateNote += "; its bolt sensor says " + snap.boltStatus
					}
					st.StateNote += ". Locking or unlocking it usually clears this; if it keeps happening, check the bolt isn't rubbing the strike plate."
				}
				if snap.status == "dead" {
					st.Alerts = append(st.Alerts, "Z-Wave node dead (not responding)")
				}
				if snap.battery != nil {
					st.BatteryLevel = snap.battery
				}
				st.BatteryLow = snap.batteryLow
				for _, nv := range snap.notif {
					if nv.value == 0 || strings.Contains(strings.ToLower(nv.label), "door state") {
						continue
					}
					text := nv.states[fmt.Sprint(nv.value)]
					if text == "" {
						// 0xFE is the Notification CC's "unknown event/state":
						// nothing to act on.
						if nv.value == 254 {
							continue
						}
						text = fmt.Sprintf("%s: %d", nv.label, nv.value)
					}
					// Z-Wave JS keeps a battery maintenance value ("Replace
					// battery soon/now") until the lock reports idle, and many
					// locks never do after new batteries go in. Trust the
					// Battery CC level over the stale notification.
					if isBatteryMaintenance(nv, text) && st.BatteryLevel != nil && *st.BatteryLevel >= batteryHealthyLevel {
						continue
					}
					if strings.Contains(strings.ToLower(text), "idle") {
						continue
					}
					st.Alerts = append(st.Alerts, text)
				}
			}
		}
		if st.BatteryLevel != nil && *st.BatteryLevel <= 20 {
			st.BatteryLow = true
		}
		if st.BatteryLow {
			st.Alerts = append(st.Alerts, "Battery low")
		}
		if m.mgr.WriteWarning(l.ID) != "" {
			st.Alerts = append(st.Alerts, "Not confirming code changes")
		}
		if ev, err := m.Events(ctx, l.ID, 1); err == nil && len(ev) > 0 {
			st.LastActivity = &ev[0]
		}
		// Keep the stored state/battery current for other views.
		_, _ = m.db.ExecContext(ctx, `UPDATE managed_locks SET state = ?, online = ?, battery_level = COALESCE(?, battery_level), last_seen_at = CASE WHEN ? THEN CURRENT_TIMESTAMP ELSE last_seen_at END
			WHERE id = ? AND (state IS NOT ? OR online IS NOT ? OR battery_level IS NOT ?)`,
			st.State, st.Online, st.BatteryLevel, st.Online, l.ID, st.State, st.Online, st.BatteryLevel)
		out = append(out, st)
	}
	return out, nil
}

// Command locks or unlocks a lock through Home Assistant.
//
// SECURITY: the API has no authentication yet; anyone who can reach the
// add-on's port can call this. The user accepted that until API security
// (ingress + LAN token) is added.
func (m *Monitor) Command(ctx context.Context, lockID string, lock bool) error {
	l, err := m.mgr.lockRepo.GetByID(ctx, lockID)
	if err != nil || l == nil {
		return fmt.Errorf("lock not found")
	}
	service, label := "unlock", "Unlocked from Guest Lock Manager"
	if lock {
		service, label = "lock", "Locked from Guest Lock Manager"
	}
	if err := m.mgr.haClient.callService(ctx, "lock", service, map[string]any{"entity_id": l.EntityID}); err != nil {
		return err
	}
	m.Record(lockID, "command", label, nil)
	return nil
}

// RefreshResult reports what an on-demand refresh found.
type RefreshResult struct {
	Responded bool     `json:"responded"`
	Errors    []string `json:"errors"`
}

// Refresh asks a lock for its current state: pings the Z-Wave node, then
// reads its battery and bolt state (this wakes the lock). The answers update
// Z-Wave JS, Home Assistant and the monitor through the event stream.
func (m *Monitor) Refresh(ctx context.Context, lockID string) (*RefreshResult, error) {
	// The user asked to contact the lock: queued writes may try it again too.
	m.mgr.ResetWriteBackoff(lockID)
	nodeID, err := m.mgr.NodeIDForLock(ctx, lockID)
	if err != nil {
		return nil, err
	}
	m.mapMu.Lock()
	m.lockOf[nodeID] = lockID
	m.mapMu.Unlock()

	c := m.mgr.zwaveClient
	res := &RefreshResult{Errors: []string{}}
	if raw, err := c.Invoke(ctx, map[string]any{"command": "node.ping", "nodeId": nodeID}); err != nil {
		res.Errors = append(res.Errors, "ping: "+err.Error())
	} else {
		var out struct {
			Responded bool `json:"responded"`
		}
		_ = json.Unmarshal(raw, &out)
		res.Responded = out.Responded
	}
	if !res.Responded {
		return res, nil
	}
	for _, q := range []struct {
		name string
		cc   int
	}{{"battery", 128}, {"bolt state", 98}} {
		if _, err := c.Invoke(ctx, map[string]any{
			"command": "endpoint.invoke_cc_api", "nodeId": nodeID, "endpoint": 0,
			"commandClass": q.cc, "methodName": "get", "args": []any{},
		}); err != nil {
			res.Errors = append(res.Errors, q.name+": "+err.Error())
		}
	}
	// HA updates its lock entity from the same report; give it a moment.
	time.Sleep(500 * time.Millisecond)
	return res, nil
}
