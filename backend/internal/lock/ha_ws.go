package lock

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// haWebsocketURL is Home Assistant's websocket API address for BaseURL:
// http://supervisor/core -> ws://supervisor/core/websocket (add-on), and
// http://host:8123 -> ws://host:8123/api/websocket (development).
func (c *HAClient) haWebsocketURL() string {
	base := strings.TrimRight(c.config.BaseURL, "/")
	u := strings.Replace(strings.Replace(base, "https://", "wss://", 1), "http://", "ws://", 1)
	if strings.HasSuffix(base, "/core") {
		return u + "/websocket"
	}
	return u + "/api/websocket"
}

// haWS runs commands on Home Assistant's websocket API, in order, and returns
// their results. Each command is a map with "type" and its fields; ids are added.
func (c *HAClient) haWS(ctx context.Context, cmds ...map[string]any) ([]json.RawMessage, error) {
	if c.config.AuthToken() == "" {
		return nil, fmt.Errorf("no Home Assistant token")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := d.DialContext(ctx, c.haWebsocketURL(), nil)
	if err != nil {
		return nil, fmt.Errorf("Home Assistant websocket: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
		_ = conn.SetWriteDeadline(dl)
	}

	var msg struct {
		ID      int             `json:"id"`
		Type    string          `json:"type"`
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := conn.ReadJSON(&msg); err != nil {
		return nil, fmt.Errorf("Home Assistant websocket greeting: %w", err)
	}
	if msg.Type == "auth_required" {
		if err := conn.WriteJSON(map[string]any{"type": "auth", "access_token": c.config.AuthToken()}); err != nil {
			return nil, err
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return nil, err
		}
		if msg.Type != "auth_ok" {
			return nil, fmt.Errorf("Home Assistant websocket: %s", msg.Type)
		}
	}

	out := make([]json.RawMessage, 0, len(cmds))
	for i, cmd := range cmds {
		id := i + 1
		m := map[string]any{"id": id}
		for k, v := range cmd {
			m[k] = v
		}
		if err := conn.WriteJSON(m); err != nil {
			return nil, err
		}
		for {
			msg.ID, msg.Success, msg.Result, msg.Error = 0, false, nil, nil
			if err := conn.ReadJSON(&msg); err != nil {
				return nil, fmt.Errorf("%v: %w", cmd["type"], err)
			}
			if msg.ID == id && msg.Type == "result" {
				break
			}
		}
		if !msg.Success {
			reason := "failed"
			if msg.Error != nil {
				reason = msg.Error.Code + ": " + msg.Error.Message
			}
			return nil, fmt.Errorf("%v: %s", cmd["type"], reason)
		}
		out = append(out, msg.Result)
	}
	return out, nil
}

// ZWaveServerURL asks Home Assistant's Z-Wave JS integration which server it
// is connected to (its ws_server_url). This works for any Z-Wave JS or Z-Wave
// JS UI add-on, whatever its hostname, and for servers outside Home Assistant.
func (c *HAClient) ZWaveServerURL(ctx context.Context) (string, error) {
	res, err := c.haWS(ctx, map[string]any{"type": "config_entries/get", "domain": "zwave_js"})
	if err != nil {
		return "", err
	}
	var entries []struct {
		EntryID string `json:"entry_id"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(res[0], &entries); err != nil {
		return "", fmt.Errorf("config_entries/get: %w", err)
	}
	var tried []string
	for _, e := range entries {
		if e.State != "loaded" {
			tried = append(tried, e.EntryID+" ("+e.State+")")
			continue
		}
		res, err := c.haWS(ctx, map[string]any{"type": "zwave_js/network_status", "entry_id": e.EntryID})
		if err != nil {
			tried = append(tried, e.EntryID+": "+err.Error())
			continue
		}
		var st struct {
			Client struct {
				URL string `json:"ws_server_url"`
			} `json:"client"`
		}
		if json.Unmarshal(res[0], &st) == nil && st.Client.URL != "" {
			return st.Client.URL, nil
		}
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("the Z-Wave JS integration isn't set up in Home Assistant")
	}
	return "", fmt.Errorf("no loaded Z-Wave JS integration reported a server URL (%s)", strings.Join(tried, "; "))
}
