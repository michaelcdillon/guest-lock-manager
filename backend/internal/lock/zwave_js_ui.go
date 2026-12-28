package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// ZWaveJSUIClient provides direct PIN operations over the zwave-js-server
// websocket API exposed by Z-Wave JS UI (default port 3000).
// This bypasses Home Assistant for battery-efficient writes when available.
//
// Protocol summary (zwave-js-server):
//  1. On connect the server sends {"type":"version", "minSchemaVersion", "maxSchemaVersion", ...}.
//  2. Client sends {"messageId", "command":"set_api_schema", "schemaVersion"}.
//  3. Every command carries a client-chosen messageId; the server replies with
//     {"type":"result", "messageId", "success", "result"|"errorCode"...}.
//
// All commands share one long-lived connection (see zwave_conn.go).
type ZWaveJSUIClient struct {
	apiKey  string
	timeout time.Duration
	seq     atomic.Uint64
	zw      *zwaveConn
}

// NewZWaveJSUIClient builds a client using environment defaults.
// ZWAVE_JS_UI_API_KEY optionally sets an Authorization bearer token.
func NewZWaveJSUIClient() *ZWaveJSUIClient {
	apiKey := getEnv("ZWAVE_JS_UI_API_KEY", "")
	return &ZWaveJSUIClient{
		apiKey: apiKey,
		zw:     newZWaveConn(apiKey),
		// Locks are FLiRS devices; a supervised write can take several seconds.
		timeout: 20 * time.Second,
	}
}

// User Code CC constants.
const (
	ccUserCode          = 99
	userIDStatusAvail   = 0
	userIDStatusEnabled = 1
)

// SetUserCode writes a user code directly via Z-Wave JS UI.
func (c *ZWaveJSUIClient) SetUserCode(ctx context.Context, nodeID, slot int, code string) error {
	primary := map[string]any{
		"command":      "endpoint.invoke_cc_api",
		"nodeId":       nodeID,
		"endpoint":     0,
		"commandClass": ccUserCode,
		"methodName":   "set",
		"args":         []any{slot, userIDStatusEnabled, code},
	}
	fallback := map[string]any{
		"command": "node.set_value",
		"nodeId":  nodeID,
		"valueId": map[string]any{
			"commandClass": ccUserCode,
			"endpoint":     0,
			"property":     "userCode",
			"propertyKey":  slot,
		},
		"value": code,
	}
	if err := c.run(ctx, nodeID, "set", slot, primary, fallback); err != nil {
		return err
	}
	return c.verifyUserCode(ctx, nodeID, slot, code)
}

// ClearUserCode removes a user code directly via Z-Wave JS UI.
func (c *ZWaveJSUIClient) ClearUserCode(ctx context.Context, nodeID, slot int) error {
	primary := map[string]any{
		"command":      "endpoint.invoke_cc_api",
		"nodeId":       nodeID,
		"endpoint":     0,
		"commandClass": ccUserCode,
		"methodName":   "clear",
		"args":         []any{slot},
	}
	fallback := map[string]any{
		"command": "node.set_value",
		"nodeId":  nodeID,
		"valueId": map[string]any{
			"commandClass": ccUserCode,
			"endpoint":     0,
			"property":     "userIdStatus",
			"propertyKey":  slot,
		},
		"value": userIDStatusAvail,
	}
	if err := c.run(ctx, nodeID, "clear", slot, primary, fallback); err != nil {
		return err
	}
	return c.verifyUserCode(ctx, nodeID, slot, "")
}

type zwaveServerMessage struct {
	Type             string          `json:"type"`
	MessageID        string          `json:"messageId"`
	Success          bool            `json:"success"`
	ErrorCode        string          `json:"errorCode"`
	Message          string          `json:"message"`
	ZWaveErrorCode   *int            `json:"zwaveErrorCode"`
	ZWaveErrorMsg    string          `json:"zwaveErrorMessage"`
	Result           json.RawMessage `json:"result"`
	MinSchemaVersion int             `json:"minSchemaVersion"`
	MaxSchemaVersion int             `json:"maxSchemaVersion"`
	ServerVersion    string          `json:"serverVersion"`
	DriverVersion    string          `json:"driverVersion"`
}

// zwaveCommandError is returned when the server answers a command with success=false.
type zwaveCommandError struct {
	Code string
	Raw  string
}

func (e *zwaveCommandError) Error() string {
	return fmt.Sprintf("zwave_js_ui error %s: %s", e.Code, e.Raw)
}

// run tries the primary command, falling back to the alternate shape if the
// server doesn't understand the first.
func (c *ZWaveJSUIClient) run(ctx context.Context, nodeID int, op string, slot int, primary, fallback map[string]any) error {
	start := time.Now()
	_, err := c.Invoke(ctx, primary)
	var cmdErr *zwaveCommandError
	if err != nil && fallback != nil && asCmdErr(err, &cmdErr) &&
		(cmdErr.Code == "unknown_command" || cmdErr.Code == "schema_incompatible") {
		log.Printf("Z-Wave JS UI: %s not supported (%s); retrying with %s", primary["command"], cmdErr.Code, fallback["command"])
		_, err = c.Invoke(ctx, fallback)
	}
	if err != nil {
		return fmt.Errorf("user code %s node=%d slot=%d via %s: %w", op, nodeID, slot, GetZWaveJSUIURL(), err)
	}

	log.Printf("Z-Wave JS UI user code %s succeeded (node=%d slot=%d) in %v", op, nodeID, slot, time.Since(start))
	return nil
}

func asCmdErr(err error, target **zwaveCommandError) bool {
	e, ok := err.(*zwaveCommandError)
	if ok {
		*target = e
	}
	return ok
}

// ServerInfo returns the connected server's version greeting details.
func (c *ZWaveJSUIClient) ServerInfo(ctx context.Context) (server, driver string, minSchema, maxSchema int, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	hello, err := c.zw.info(ctx)
	if err != nil {
		return "", "", 0, 0, err
	}
	return hello.ServerVersion, hello.DriverVersion, hello.MinSchemaVersion, hello.MaxSchemaVersion, nil
}

// Invoke runs a single raw command on the shared connection (messageId is
// added) and returns its result payload.
func (c *ZWaveJSUIClient) Invoke(ctx context.Context, cmd map[string]any) (json.RawMessage, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	return c.zw.call(ctx, fmt.Sprintf("glm-%d", c.seq.Add(1)), cmd)
}

// Subscribe returns Z-Wave JS event messages (raw JSON) from the shared
// connection. The channel closes when the connection drops or the reader
// falls behind; call start_listening again after resubscribing.
func (c *ZWaveJSUIClient) Subscribe() (<-chan []byte, func()) { return c.zw.subscribe() }

// Close stops the shared connection for good.
func (c *ZWaveJSUIClient) Close() { c.zw.close() }

// Connected reports whether the shared connection is up, and its address.
func (c *ZWaveJSUIClient) Connected() (bool, string) { return c.zw.connected() }

// GetUserCode reads a slot's status and code from the lock (wakes the lock radio).
func (c *ZWaveJSUIClient) GetUserCode(ctx context.Context, nodeID, slot int) (json.RawMessage, error) {
	return c.Invoke(ctx, map[string]any{
		"command":      "endpoint.invoke_cc_api",
		"nodeId":       nodeID,
		"endpoint":     0,
		"commandClass": ccUserCode,
		"methodName":   "get",
		"args":         []any{slot},
	})
}

// SetTimeout overrides the per-operation timeout.
func (c *ZWaveJSUIClient) SetTimeout(d time.Duration) { c.timeout = d }

func readHello(conn *websocket.Conn, wsURL string) (zwaveServerMessage, error) {
	var hello zwaveServerMessage
	if err := conn.ReadJSON(&hello); err != nil {
		return hello, fmt.Errorf("read version greeting from %s: %w", wsURL, err)
	}
	if hello.Type != "version" {
		return hello, fmt.Errorf("unexpected greeting from %s: type=%q (is this the zwave-js-server port?)", wsURL, hello.Type)
	}
	return hello, nil
}

// UserCodeSlot is one User Code CC slot as Z-Wave JS knows it.
type UserCodeSlot struct {
	// Status is the userIdStatus: 0 available, 1 enabled, 2 disabled; nil if not cached.
	Status *int
	// Code is the cached code; locks that hide codes report asterisks.
	Code string
}

// InUse reports whether the slot holds a code.
func (s UserCodeSlot) InUse() bool { return s.Status != nil && *s.Status != 0 }

// Masked reports whether the lock hides this slot's code.
func (s UserCodeSlot) Masked() bool {
	return s.Code != "" && strings.Trim(s.Code, "*") == ""
}

// UserCodeState is everything Z-Wave JS has cached about a node's user codes.
type UserCodeState struct {
	// SupportedUsers is how many user code slots the lock has (0 if unknown).
	SupportedUsers int
	// Slots holds the cached slots; slots Z-Wave JS has never read are absent.
	Slots map[int]UserCodeSlot
	// PinLength is the lock's configured code length (a Configuration CC
	// parameter such as Schlage's "User Code PIN Length"); 0 if unknown.
	PinLength int
	// HasPinLengthParam is true when the lock has such a parameter, even if
	// Z-Wave JS hasn't read its value.
	HasPinLengthParam bool
	// PinLengthParam is the Configuration CC parameter number of that setting.
	PinLengthParam int
	// NotReady: Z-Wave JS is interviewing the node and has no values for it.
	NotReady bool
}

// CachedUserCodes returns the user code slots Z-Wave JS has cached for a node,
// without any radio traffic. Slots it has never read are absent.
func (c *ZWaveJSUIClient) CachedUserCodes(ctx context.Context, nodeID int) (map[int]UserCodeSlot, error) {
	st, err := c.CachedUserCodeState(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return st.Slots, nil
}

const ccConfiguration = 112

// isPinLengthLabel matches Configuration CC parameters that set the user code
// length, e.g. Schlage/Allegion "User Code PIN Length".
func isPinLengthLabel(label string) bool {
	l := strings.ToLower(label)
	return (strings.Contains(l, "pin") || strings.Contains(l, "code")) && strings.Contains(l, "length")
}

// CachedUserCodeState is CachedUserCodes plus the lock's slot count.
func (c *ZWaveJSUIClient) CachedUserCodeState(ctx context.Context, nodeID int) (*UserCodeState, error) {
	all, err := c.CachedUserCodeStates(ctx, []int{nodeID})
	if err != nil {
		return nil, err
	}
	st, ok := all[nodeID]
	if !ok {
		return nil, fmt.Errorf("node %d not found in Z-Wave JS", nodeID)
	}
	return st, nil
}

// CachedUserCodeStates reads the cached user code state of several nodes with
// one state dump. Nodes Z-Wave JS doesn't know are absent from the result.
func (c *ZWaveJSUIClient) CachedUserCodeStates(ctx context.Context, nodeIDs []int) (map[int]*UserCodeState, error) {
	res, err := c.Invoke(ctx, map[string]any{"command": "start_listening"})
	if err != nil {
		return nil, err
	}
	var out struct {
		State struct {
			Nodes []struct {
				NodeID int   `json:"nodeId"`
				Ready  *bool `json:"ready"`
				Values []struct {
					CommandClass int             `json:"commandClass"`
					Property     any             `json:"property"`
					PropertyKey  any             `json:"propertyKey"`
					Value        json.RawMessage `json:"value"`
					Metadata     struct {
						Label string `json:"label"`
					} `json:"metadata"`
				} `json:"values"`
			} `json:"nodes"`
		} `json:"state"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, fmt.Errorf("decode Z-Wave JS state: %w", err)
	}
	want := map[int]bool{}
	for _, n := range nodeIDs {
		want[n] = true
	}
	result := map[int]*UserCodeState{}
	for _, n := range out.State.Nodes {
		if !want[n.NodeID] {
			continue
		}
		if n.Ready != nil && !*n.Ready {
			// Being (re-)interviewed: Z-Wave JS has dropped its values for now.
			result[n.NodeID] = &UserCodeState{NotReady: true}
			continue
		}
		st := &UserCodeState{Slots: map[int]UserCodeSlot{}}
		for _, v := range n.Values {
			if v.CommandClass == ccConfiguration && isPinLengthLabel(v.Metadata.Label) {
				st.HasPinLengthParam = true
				if p, ok := v.Property.(float64); ok {
					st.PinLengthParam = int(p)
				}
				var n int
				if json.Unmarshal(v.Value, &n) == nil && n > 0 {
					st.PinLength = n
				}
				continue
			}
			if v.CommandClass != ccUserCode {
				continue
			}
			prop := fmt.Sprint(v.Property)
			key, ok := v.PropertyKey.(float64)
			if !ok {
				if prop == "supportedUsers" {
					_ = json.Unmarshal(v.Value, &st.SupportedUsers)
				}
				continue
			}
			sl := st.Slots[int(key)]
			switch prop {
			case "userIdStatus":
				var s int
				if json.Unmarshal(v.Value, &s) == nil {
					sl.Status = &s
				}
			case "userCode":
				_ = json.Unmarshal(v.Value, &sl.Code)
			}
			st.Slots[int(key)] = sl
		}
		if st.SupportedUsers == 0 {
			// supportedUsers is an internal value: not in the state dump, but
			// readable from the value DB without radio traffic.
			if res, err := c.Invoke(ctx, map[string]any{
				"command": "node.get_value", "nodeId": n.NodeID,
				"valueId": map[string]any{"commandClass": ccUserCode, "endpoint": 0, "property": "supportedUsers"},
			}); err == nil {
				var v struct {
					Value int `json:"value"`
				}
				if json.Unmarshal(res, &v) == nil {
					st.SupportedUsers = v.Value
				}
			}
		}
		if st.SupportedUsers == 0 {
			// Fall back to the highest slot Z-Wave JS knows about.
			for k := range st.Slots {
				if k > st.SupportedUsers {
					st.SupportedUsers = k
				}
			}
		}
		result[n.NodeID] = st
	}
	return result, nil
}

// ReadUserCode reads one slot from the lock (wakes it). It also refreshes
// Z-Wave JS's cache for that slot. ok is false if the lock did not answer.
func (c *ZWaveJSUIClient) ReadUserCode(ctx context.Context, nodeID, slot int) (UserCodeSlot, bool, error) {
	status, code, err := c.readUserCode(ctx, nodeID, slot)
	if err != nil || status == nil {
		return UserCodeSlot{}, false, err
	}
	return UserCodeSlot{Status: status, Code: code}, true, nil
}

// readUserCode reads a slot from the lock (radio round trip).
func (c *ZWaveJSUIClient) readUserCode(ctx context.Context, nodeID, slot int) (status *int, code string, err error) {
	raw, err := c.GetUserCode(ctx, nodeID, slot)
	if err != nil {
		return nil, "", err
	}
	var r struct {
		Response *struct {
			UserIDStatus *int   `json:"userIdStatus"`
			UserCode     string `json:"userCode"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.Response == nil {
		return nil, "", nil // the lock did not answer this read
	}
	return r.Response.UserIDStatus, r.Response.UserCode, nil
}

// ErrUnconfirmed means a write was sent but the lock never answered the
// read-back, so the code can't be confirmed on the lock. User Code CC v1 over
// S0 has no supervision: the send only proves the radio delivered the frame,
// and a lock that has lost its secure session drops it silently.
var ErrUnconfirmed = errors.New("the lock didn't answer when the slot was read back, so the change can't be confirmed on the lock")

// verifyUserCode reads a slot back after a write. want == "" means the slot
// should be empty. Locks can accept a Set at the Z-Wave level and still
// refuse it (Schlage rejects a code already used in another slot), so a
// mismatch is an error. If the lock never answers the read, the write is
// unconfirmed (ErrUnconfirmed), not assumed to have worked.
func (c *ZWaveJSUIClient) verifyUserCode(ctx context.Context, nodeID, slot int, want string) error {
	// Two reads: a lock that answers does so the first time; each unanswered
	// read costs the lock a wake-up and Z-Wave JS its retransmissions.
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(1500 * time.Millisecond)
		}
		status, code, err := c.readUserCode(ctx, nodeID, slot)
		if err != nil || status == nil {
			continue
		}
		masked := code != "" && strings.Trim(code, "*") == ""
		if want == "" {
			if *status == userIDStatusAvail {
				return nil
			}
			return fmt.Errorf("slot %d still in use after clear (status %d)", slot, *status)
		}
		if *status == userIDStatusEnabled && (code == want || masked) {
			return nil
		}
		if *status == userIDStatusAvail {
			return fmt.Errorf("lock rejected the code for slot %d (slot reads empty); it may already be used in another slot on this lock", slot)
		}
		return fmt.Errorf("slot %d reads back status %d with a different code", slot, *status)
	}
	log.Printf("Z-Wave JS UI: node %d didn't answer the read-back of slot %d; the write is unconfirmed", nodeID, slot)
	return fmt.Errorf("slot %d: %w", slot, ErrUnconfirmed)
}

// SetConfigParam writes a Configuration CC parameter (wakes the lock) and
// reads it back. It returns the value the lock reports afterwards.
func (c *ZWaveJSUIClient) SetConfigParam(ctx context.Context, nodeID, param, value int) (int, error) {
	if _, err := c.Invoke(ctx, map[string]any{
		"command": "node.set_value", "nodeId": nodeID,
		"valueId": map[string]any{"commandClass": ccConfiguration, "endpoint": 0, "property": param},
		"value":   value,
	}); err != nil {
		return 0, fmt.Errorf("setting parameter %d: %w", param, err)
	}
	return c.GetConfigParam(ctx, nodeID, param)
}

// GetConfigParam reads a Configuration CC parameter from the lock (wakes it).
func (c *ZWaveJSUIClient) GetConfigParam(ctx context.Context, nodeID, param int) (int, error) {
	res, err := c.Invoke(ctx, map[string]any{
		"command": "endpoint.invoke_cc_api", "nodeId": nodeID, "endpoint": 0,
		"commandClass": ccConfiguration, "methodName": "get", "args": []any{param},
	})
	if err != nil {
		return 0, fmt.Errorf("reading parameter %d: %w", param, err)
	}
	var out struct {
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(res, &out); err != nil || len(out.Response) == 0 || string(out.Response) == "null" {
		return 0, fmt.Errorf("lock didn't report parameter %d", param)
	}
	var n int
	if json.Unmarshal(out.Response, &n) == nil {
		return n, nil
	}
	var obj struct {
		Value int `json:"value"`
	}
	if json.Unmarshal(out.Response, &obj) == nil {
		return obj.Value, nil
	}
	return 0, fmt.Errorf("unexpected reply for parameter %d: %s", param, out.Response)
}
