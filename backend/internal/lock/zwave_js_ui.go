package lock

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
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
type ZWaveJSUIClient struct {
	apiKey  string
	timeout time.Duration
	seq     atomic.Uint64
}

// NewZWaveJSUIClient builds a client using environment defaults.
// ZWAVE_JS_UI_API_KEY optionally sets an Authorization bearer token.
func NewZWaveJSUIClient() *ZWaveJSUIClient {
	return &ZWaveJSUIClient{
		apiKey: getEnv("ZWAVE_JS_UI_API_KEY", ""),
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

// run opens one session and tries the primary command, falling back to the
// alternate shape if the server doesn't understand the first.
func (c *ZWaveJSUIClient) run(ctx context.Context, nodeID int, op string, slot int, primary, fallback map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	start := time.Now()
	conn, wsURL, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	err = c.send(ctx, conn, primary)
	var cmdErr *zwaveCommandError
	if err != nil && fallback != nil && asCmdErr(err, &cmdErr) &&
		(cmdErr.Code == "unknown_command" || cmdErr.Code == "schema_incompatible") {
		log.Printf("Z-Wave JS UI: %s not supported (%s); retrying with %s", primary["command"], cmdErr.Code, fallback["command"])
		err = c.send(ctx, conn, fallback)
	}
	if err != nil {
		return fmt.Errorf("user code %s node=%d slot=%d via %s: %w", op, nodeID, slot, wsURL, err)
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

// connect dials the server, consumes the version greeting and negotiates the API schema.
func (c *ZWaveJSUIClient) connect(ctx context.Context) (*websocket.Conn, string, error) {
	wsURL := GetZWaveJSUIURL()

	header := http.Header{}
	if c.apiKey != "" {
		header.Set("Authorization", "Bearer "+c.apiKey)
	}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, header)
	if err != nil {
		return nil, wsURL, fmt.Errorf("connect to Z-Wave JS UI (%s): %w", wsURL, err)
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
		_ = conn.SetWriteDeadline(dl)
	}

	hello, err := readHello(conn, wsURL)
	if err != nil {
		conn.Close()
		return nil, wsURL, err
	}
	log.Printf("Z-Wave JS UI connected: server=%s driver=%s schema=%d-%d",
		hello.ServerVersion, hello.DriverVersion, hello.MinSchemaVersion, hello.MaxSchemaVersion)

	if err := c.send(ctx, conn, map[string]any{
		"command":       "set_api_schema",
		"schemaVersion": hello.MaxSchemaVersion,
	}); err != nil {
		conn.Close()
		return nil, wsURL, fmt.Errorf("set_api_schema(%d): %w", hello.MaxSchemaVersion, err)
	}

	return conn, wsURL, nil
}

// send writes a command with a fresh messageId and waits for its matching result.
func (c *ZWaveJSUIClient) send(ctx context.Context, conn *websocket.Conn, cmd map[string]any) error {
	_, err := c.sendResult(ctx, conn, cmd)
	return err
}

// sendResult is send but also returns the raw "result" payload.
func (c *ZWaveJSUIClient) sendResult(ctx context.Context, conn *websocket.Conn, cmd map[string]any) (json.RawMessage, error) {
	id := fmt.Sprintf("glm-%d", c.seq.Add(1))
	msg := make(map[string]any, len(cmd)+1)
	for k, v := range cmd {
		msg[k] = v
	}
	msg["messageId"] = id

	if err := conn.WriteJSON(msg); err != nil {
		return nil, fmt.Errorf("send %v: %w", cmd["command"], err)
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("waiting for %v result: %w", cmd["command"], err)
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			return nil, fmt.Errorf("read %v result: %w", cmd["command"], err)
		}
		var resp zwaveServerMessage
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}
		if resp.Type != "result" || resp.MessageID != id {
			// Events or unrelated messages; keep waiting for our result.
			continue
		}
		if !resp.Success {
			code := resp.ErrorCode
			if code == "" {
				code = "unknown"
			}
			return nil, &zwaveCommandError{Code: code, Raw: strings.TrimSpace(string(data))}
		}
		return resp.Result, nil
	}
}

// ServerInfo connects and returns the server's version greeting details.
func (c *ZWaveJSUIClient) ServerInfo(ctx context.Context) (server, driver string, minSchema, maxSchema int, err error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	conn, hello, err := c.dialHello(ctx)
	if err != nil {
		return "", "", 0, 0, err
	}
	conn.Close()
	return hello.ServerVersion, hello.DriverVersion, hello.MinSchemaVersion, hello.MaxSchemaVersion, nil
}

// Invoke runs a single raw command (messageId is added) and returns its result payload.
func (c *ZWaveJSUIClient) Invoke(ctx context.Context, cmd map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	conn, _, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return c.sendResult(ctx, conn, cmd)
}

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

// dialHello dials and reads the greeting without negotiating a schema.
func (c *ZWaveJSUIClient) dialHello(ctx context.Context) (*websocket.Conn, zwaveServerMessage, error) {
	wsURL := GetZWaveJSUIURL()
	header := http.Header{}
	if c.apiKey != "" {
		header.Set("Authorization", "Bearer "+c.apiKey)
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, header)
	if err != nil {
		return nil, zwaveServerMessage{}, fmt.Errorf("connect to Z-Wave JS UI (%s): %w", wsURL, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
	}
	hello, err := readHello(conn, wsURL)
	if err != nil {
		conn.Close()
		return nil, hello, err
	}
	return conn, hello, nil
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

// CachedUserCodes returns the user code slots Z-Wave JS has cached for a node,
// without any radio traffic. Slots it has never read are absent.
func (c *ZWaveJSUIClient) CachedUserCodes(ctx context.Context, nodeID int) (map[int]UserCodeSlot, error) {
	res, err := c.Invoke(ctx, map[string]any{"command": "start_listening"})
	if err != nil {
		return nil, err
	}
	var out struct {
		State struct {
			Nodes []struct {
				NodeID int `json:"nodeId"`
				Values []struct {
					CommandClass int             `json:"commandClass"`
					Property     any             `json:"property"`
					PropertyKey  any             `json:"propertyKey"`
					Value        json.RawMessage `json:"value"`
				} `json:"values"`
			} `json:"nodes"`
		} `json:"state"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, fmt.Errorf("decode Z-Wave JS state: %w", err)
	}
	slots := map[int]UserCodeSlot{}
	for _, n := range out.State.Nodes {
		if n.NodeID != nodeID {
			continue
		}
		for _, v := range n.Values {
			key, ok := v.PropertyKey.(float64)
			if v.CommandClass != ccUserCode || !ok {
				continue
			}
			sl := slots[int(key)]
			switch fmt.Sprint(v.Property) {
			case "userIdStatus":
				var st int
				if json.Unmarshal(v.Value, &st) == nil {
					sl.Status = &st
				}
			case "userCode":
				_ = json.Unmarshal(v.Value, &sl.Code)
			}
			slots[int(key)] = sl
		}
		return slots, nil
	}
	return nil, fmt.Errorf("node %d not found in Z-Wave JS", nodeID)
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

// verifyUserCode reads a slot back after a write. want == "" means the slot
// should be empty. Locks can accept a Set at the Z-Wave level and still
// refuse it (Schlage rejects a code already used in another slot), so a
// mismatch is an error. If the lock never answers the read, the write is
// accepted with a warning rather than failed.
func (c *ZWaveJSUIClient) verifyUserCode(ctx context.Context, nodeID, slot int, want string) error {
	for attempt := 0; attempt < 3; attempt++ {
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
	log.Printf("Z-Wave JS UI: could not read back node %d slot %d to verify; assuming the write took", nodeID, slot)
	return nil
}
