package lock

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeZWaveServer speaks enough of the zwave-js-server protocol: greeting,
// set_api_schema, an "echo" command that answers with its args after an
// optional delay, and "emit" that sends an event.
type fakeZWaveServer struct {
	srv     *httptest.Server
	conns   atomic.Int32
	mu      sync.Mutex
	current *websocket.Conn
}

func newFakeZWaveServer(t *testing.T) *fakeZWaveServer {
	f := &fakeZWaveServer{}
	up := websocket.Upgrader{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.conns.Add(1)
		f.mu.Lock()
		f.current = conn
		f.mu.Unlock()
		var wmu sync.Mutex
		write := func(v any) {
			wmu.Lock()
			defer wmu.Unlock()
			_ = conn.WriteJSON(v)
		}
		write(map[string]any{"type": "version", "serverVersion": "fake", "driverVersion": "fake", "minSchemaVersion": 0, "maxSchemaVersion": 35})
		for {
			var m map[string]any
			if err := conn.ReadJSON(&m); err != nil {
				return
			}
			id := m["messageId"]
			switch m["command"] {
			case "set_api_schema":
				write(map[string]any{"type": "result", "messageId": id, "success": true, "result": map[string]any{}})
			case "echo":
				go func(m map[string]any) {
					if d, ok := m["delayMs"].(float64); ok {
						time.Sleep(time.Duration(d) * time.Millisecond)
					}
					write(map[string]any{"type": "result", "messageId": m["messageId"], "success": true, "result": map[string]any{"n": m["n"]}})
				}(m)
			case "emit":
				write(map[string]any{"type": "event", "event": map[string]any{"source": "node", "event": "alive", "nodeId": m["n"]}})
				write(map[string]any{"type": "result", "messageId": id, "success": true, "result": map[string]any{}})
			default:
				write(map[string]any{"type": "result", "messageId": id, "success": false, "errorCode": "unknown_command"})
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeZWaveServer) url() string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") }

func (f *fakeZWaveServer) dropConnection() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current != nil {
		f.current.Close()
	}
}

func useURL(t *testing.T, u string) {
	t.Helper()
	SetZWaveJSUIURL(u)
	t.Cleanup(func() { SetZWaveJSUIURL("") })
}

func TestSharedConnectionReusedAndRoutesResults(t *testing.T) {
	f := newFakeZWaveServer(t)
	useURL(t, f.url())
	c := NewZWaveJSUIClient()
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Concurrent commands answered out of order still get their own result.
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, err := c.Invoke(ctx, map[string]any{"command": "echo", "n": i, "delayMs": (20 - i) * 5})
			if err != nil {
				errs <- err
				return
			}
			var r struct{ N int }
			if json.Unmarshal(raw, &r) != nil || r.N != i {
				errs <- fmt.Errorf("command %d got result %s", i, raw)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := f.conns.Load(); n != 1 {
		t.Errorf("%d connections for 20 commands, want 1", n)
	}

	var cmdErr *zwaveCommandError
	if _, err := c.Invoke(ctx, map[string]any{"command": "nope"}); !asCmdErr(err, &cmdErr) || cmdErr.Code != "unknown_command" {
		t.Errorf("unknown command: %v", err)
	}
}

func TestSharedConnectionEventsAndReconnect(t *testing.T) {
	f := newFakeZWaveServer(t)
	useURL(t, f.url())
	c := NewZWaveJSUIClient()
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	events, unsubscribe := c.Subscribe()
	defer unsubscribe()
	if _, err := c.Invoke(ctx, map[string]any{"command": "emit", "n": 7}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if !strings.Contains(string(ev), `"nodeId":7`) {
			t.Errorf("event %s", ev)
		}
	case <-ctx.Done():
		t.Fatal("no event")
	}

	// The server drops the connection: the subscription ends, and the next
	// command waits for the reconnect instead of failing.
	f.dropConnection()
	select {
	case _, ok := <-events:
		for ok {
			_, ok = <-events
		}
	case <-ctx.Done():
		t.Fatal("subscription not closed after the connection dropped")
	}
	if _, err := c.Invoke(ctx, map[string]any{"command": "echo", "n": 1}); err != nil {
		t.Fatalf("command after reconnect: %v", err)
	}
	if n := f.conns.Load(); n != 2 {
		t.Errorf("%d connections, want 2 (one reconnect)", n)
	}
	if ok, u := c.Connected(); !ok || u != f.url() {
		t.Errorf("Connected() = %v %q", ok, u)
	}
}

func TestDiscoverPicksFirstAnsweringServer(t *testing.T) {
	f := newFakeZWaveServer(t)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})) // not a websocket server
	defer plain.Close()
	dead := "ws://127.0.0.1:1"
	t.Setenv("ZWAVE_JS_UI_CANDIDATES", strings.Join([]string{dead, "ws" + strings.TrimPrefix(plain.URL, "http"), f.url()}, ","))
	SetZWaveJSUIURL("")
	t.Cleanup(func() { discoveredZWaveURL.Store("") })

	got, err := DiscoverZWaveJSUIURL(context.Background())
	if err != nil || got != f.url() {
		t.Fatalf("discovered %q, %v; want %q", got, err, f.url())
	}
	if !ZWaveJSUIURLIsAuto() || GetZWaveJSUIURL() != f.url() {
		t.Errorf("GetZWaveJSUIURL() = %q", GetZWaveJSUIURL())
	}
	// An explicit URL wins over the discovered one.
	SetZWaveJSUIURL("ws://example.invalid:3000")
	if GetZWaveJSUIURL() != "ws://example.invalid:3000" || ZWaveJSUIURLIsAuto() {
		t.Errorf("explicit URL not used: %q", GetZWaveJSUIURL())
	}
	SetZWaveJSUIURL("")
}

// Home Assistant's Z-Wave JS integration is asked first, so a server with an
// install-specific hostname is found without guessing it.
func TestDiscoverAsksHomeAssistantFirst(t *testing.T) {
	f := newFakeZWaveServer(t)
	t.Setenv("ZWAVE_JS_UI_CANDIDATES", "ws://127.0.0.1:1")
	SetZWaveJSUIURL("")
	SetZWaveURLSource(func(context.Context) (string, error) { return f.url(), nil })
	t.Cleanup(func() { SetZWaveURLSource(nil); discoveredZWaveURL.Store("") })
	if got, err := DiscoverZWaveJSUIURL(context.Background()); err != nil || got != f.url() {
		t.Fatalf("discovered %q, %v; want %q", got, err, f.url())
	}
}

// fakeHA answers Home Assistant's websocket auth, config_entries/get and
// zwave_js/network_status.
func fakeHA(t *testing.T, wsServerURL string) *httptest.Server {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
			http.NotFound(w, r)
			return
		}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"type": "auth_required"})
		var m map[string]any
		if conn.ReadJSON(&m) != nil || m["access_token"] != "tok" {
			_ = conn.WriteJSON(map[string]any{"type": "auth_invalid"})
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "auth_ok"})
		for conn.ReadJSON(&m) == nil {
			switch m["type"] {
			case "config_entries/get":
				_ = conn.WriteJSON(map[string]any{"id": m["id"], "type": "result", "success": true, "result": []any{
					map[string]any{"entry_id": "old", "state": "not_loaded"},
					map[string]any{"entry_id": "e1", "state": "loaded"},
				}})
			case "zwave_js/network_status":
				if m["entry_id"] != "e1" {
					_ = conn.WriteJSON(map[string]any{"id": m["id"], "type": "result", "success": false, "error": map[string]any{"code": "not_found", "message": "x"}})
					continue
				}
				_ = conn.WriteJSON(map[string]any{"id": m["id"], "type": "result", "success": true, "result": map[string]any{
					"client": map[string]any{"ws_server_url": wsServerURL, "state": "connected"}}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestZWaveServerURLFromHomeAssistant(t *testing.T) {
	ha := fakeHA(t, "ws://1234abcd-zwavejs2mqtt:3000")
	c := NewHAClient(Config{BaseURL: ha.URL, Token: "tok", Timeout: 5 * time.Second})
	got, err := c.ZWaveServerURL(context.Background())
	if err != nil || got != "ws://1234abcd-zwavejs2mqtt:3000" {
		t.Fatalf("ZWaveServerURL = %q, %v", got, err)
	}
	if _, err := NewHAClient(Config{BaseURL: ha.URL, Token: "wrong", Timeout: 5 * time.Second}).ZWaveServerURL(context.Background()); err == nil {
		t.Error("bad token accepted")
	}
}

// While the shared connection is up, availability checks (status page, lock
// discovery) answer from it without opening another connection.
func TestAvailabilityUsesSharedConnection(t *testing.T) {
	f := newFakeZWaveServer(t)
	useURL(t, f.url())
	c := NewZWaveJSUIClient()
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.Invoke(ctx, map[string]any{"command": "echo", "n": 1}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if !IsZWaveJSUIAvailable(ctx) {
			t.Fatal("not available")
		}
	}
	if n := f.conns.Load(); n != 1 {
		t.Errorf("%d connections after 5 availability checks, want 1 (the shared one)", n)
	}
}

// fakeRegistry serves HA's entity and device registries over the add-on
// websocket path and counts how often they are downloaded.
func fakeRegistry(t *testing.T, fetches *atomic.Int32) *httptest.Server {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"type": "auth_required"})
		var m map[string]any
		if conn.ReadJSON(&m) != nil {
			return
		}
		_ = conn.WriteJSON(map[string]any{"type": "auth_ok"})
		for conn.ReadJSON(&m) == nil {
			switch m["type"] {
			case "config/entity_registry/list":
				fetches.Add(1)
				_ = conn.WriteJSON(map[string]any{"id": m["id"], "type": "result", "success": true, "result": []any{
					map[string]any{"entity_id": "lock.back_door_2", "device_id": "d16"}}})
			case "config/device_registry/list":
				_ = conn.WriteJSON(map[string]any{"id": m["id"], "type": "result", "success": true, "result": []any{
					map[string]any{"id": "d16", "identifiers": []any{[]any{"zwave_js", "4247086588-16"}}}}})
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The registries are read once and reused, until they expire or locks are
// discovered again.
func TestRegistryNodeIDsCached(t *testing.T) {
	var fetches atomic.Int32
	srv := fakeRegistry(t, &fetches)
	c := NewHAClient(Config{BaseURL: srv.URL + "/core", SupervisorToken: "tok", Timeout: 5 * time.Second})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if got := c.getRegistryNodeIDs(ctx); got["lock.back_door_2"] != 16 {
			t.Fatalf("node ids = %v", got)
		}
	}
	if n := fetches.Load(); n != 1 {
		t.Errorf("registry read %d times for 3 lookups, want 1", n)
	}
	InvalidateRegistryCache()
	c.getRegistryNodeIDs(ctx)
	if n := fetches.Load(); n != 2 {
		t.Errorf("registry read %d times after invalidation, want 2", n)
	}
}
