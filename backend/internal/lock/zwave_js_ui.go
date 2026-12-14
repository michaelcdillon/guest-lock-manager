package lock

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// ZWaveJSUIClient provides direct PIN operations over the Z-Wave JS UI websocket API.
// This bypasses Home Assistant for battery-efficient writes when available.
type ZWaveJSUIClient struct {
	apiKey  string
	timeout time.Duration
}

// NewZWaveJSUIClient builds a client using environment defaults.
// ZWAVE_JS_UI_WS_URL defaults to ws://localhost:3000
// ZWAVE_JS_UI_API_KEY optionally sets an Authorization bearer token.
func NewZWaveJSUIClient() *ZWaveJSUIClient {
	return &ZWaveJSUIClient{
		apiKey:  getEnv("ZWAVE_JS_UI_API_KEY", ""),
		timeout: 5 * time.Second,
	}
}

// SetUserCode writes a user code directly via Z-Wave JS UI.
func (c *ZWaveJSUIClient) SetUserCode(ctx context.Context, nodeID, slot int, code string) error {
	return c.call(ctx, nodeID, []any{slot, code}, false)
}

// ClearUserCode removes a user code directly via Z-Wave JS UI.
func (c *ZWaveJSUIClient) ClearUserCode(ctx context.Context, nodeID, slot int) error {
	return c.call(ctx, nodeID, []any{slot}, true)
}

type zwaveJSUIResponse struct {
	Success   bool   `json:"success"`
	Error     string `json:"error"`
	MessageID string `json:"messageId"`
}

func (c *ZWaveJSUIClient) call(ctx context.Context, nodeID int, args []any, clear bool) error {
	// Try multiple command shapes to accommodate API differences.
	method := "setUserCode"
	if clear {
		method = "clearUserCode"
	}
	variants := []map[string]any{
		{
			"command":      "node.invoke_cc_api",
			"nodeId":       nodeID,
			"endpoint":     0,
			"commandClass": 99, // USER_CODE
			"methodName":   method,
			"args":         args,
		},
		{
			"command":      "node.execute_command",
			"nodeId":       nodeID,
			"endpoint":     0,
			"commandClass": 99,
			"methodName":   method,
			"args":         args,
		},
	}

	var lastErr error
	for idx, payload := range variants {
		if err := c.callOnce(ctx, payload, nodeID); err != nil {
			lastErr = err
			if strings.Contains(err.Error(), "unknown_command") {
				// try next variant
				continue
			}
			return err
		}
		if idx > 0 {
			log.Printf("Z-Wave JS UI command succeeded using fallback variant %d", idx+1)
		}
		return nil
	}
	return lastErr
}

func (c *ZWaveJSUIClient) callOnce(ctx context.Context, payload map[string]any, nodeID int) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	wsURL := GetZWaveJSUIURL()
	start := time.Now()

	header := http.Header{}
	if c.apiKey != "" {
		header.Set("Authorization", "Bearer "+c.apiKey)
	}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, header)
	if err != nil {
		return fmt.Errorf("connect to Z-Wave JS UI (%s): %w", wsURL, err)
	}
	defer conn.Close()

	deadline := time.Now().Add(c.timeout)

	// Read initial greeting (usually type=version); ignore errors.
	_ = conn.SetReadDeadline(time.Now().Add(1 * time.Second))
	_, _, _ = conn.ReadMessage()

	_ = conn.SetWriteDeadline(deadline)
	if err := conn.WriteJSON(payload); err != nil {
		return fmt.Errorf("send command to %s: %w", wsURL, err)
	}

	_ = conn.SetReadDeadline(deadline)

	_, data, err := conn.ReadMessage()
	if err != nil {
		return fmt.Errorf("read response from %s: %w", wsURL, err)
	}

	var resp zwaveJSUIResponse
	_ = json.Unmarshal(data, &resp)

	if !resp.Success {
		// Include raw response for diagnostics (no PIN code in response).
		return fmt.Errorf("zwave_js_ui error: %s response=%s", resp.Error, strings.TrimSpace(string(data)))
	}

	log.Printf("Z-Wave JS UI command success via %s in %v (node=%d payload=%v)", wsURL, time.Since(start), nodeID, payload)
	return nil
}
