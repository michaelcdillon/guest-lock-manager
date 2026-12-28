package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// zwaveConn keeps one websocket to the Z-Wave JS server open for the whole
// add-on, instead of dialing, greeting and negotiating the schema for every
// command. A reader goroutine routes each result to the command waiting for
// it (by messageId) and every event to the subscribers. Pings keep the
// connection alive and detect a dead one; it reconnects with backoff, and in
// automatic mode re-discovers the server address when it stops answering.
// Nothing here talks to a lock: only commands that callers send do.
type zwaveConn struct {
	apiKey string

	startOnce sync.Once
	ctx       context.Context
	cancel    context.CancelFunc

	mu      sync.Mutex
	conn    *websocket.Conn
	url     string
	hello   zwaveServerMessage
	up      chan struct{} // closed while connected; replaced when the connection drops
	down    chan struct{} // closed when the current connection drops
	pending map[string]chan zwaveServerMessage
	subs    map[chan []byte]struct{}
	gen     uint64 // zwaveURLGen when connected

	writeMu sync.Mutex
}

// errConnLost is returned to commands in flight when the connection drops.
var errConnLost = errors.New("connection to Z-Wave JS server lost")

const (
	zwavePingEvery    = 30 * time.Second
	zwavePongWait     = 75 * time.Second
	zwaveCheckEvery   = 5 * time.Second
	zwaveMaxBackoff   = 30 * time.Second
	zwaveRediscoverAt = 3 // failed dials in a row before re-discovering (auto mode)
	zwaveEventBuffer  = 512
)

// liveConns are the shared connections in this process, so availability
// checks can answer from them instead of opening a probe connection.
var (
	liveConnsMu sync.Mutex
	liveConns   []*zwaveConn
)

// sharedConnectionUp reports whether a shared connection is up, and its address.
func sharedConnectionUp() (bool, string) {
	liveConnsMu.Lock()
	defer liveConnsMu.Unlock()
	for _, z := range liveConns {
		if ok, u := z.connected(); ok {
			return true, u
		}
	}
	return false, ""
}

func newZWaveConn(apiKey string) *zwaveConn {
	ctx, cancel := context.WithCancel(context.Background())
	z := &zwaveConn{
		ctx:     ctx,
		cancel:  cancel,
		apiKey:  apiKey,
		up:      make(chan struct{}),
		down:    make(chan struct{}),
		pending: map[string]chan zwaveServerMessage{},
		subs:    map[chan []byte]struct{}{},
	}
	liveConnsMu.Lock()
	liveConns = append(liveConns, z)
	liveConnsMu.Unlock()
	return z
}

// start runs the connection loop once, on first use, for the life of the process.
func (z *zwaveConn) start() {
	z.startOnce.Do(func() { go z.run(z.ctx) })
}

// close stops the connection for good (the add-on never does; tests and
// one-shot tools do).
func (z *zwaveConn) close() {
	z.cancel()
	liveConnsMu.Lock()
	defer liveConnsMu.Unlock()
	for i, c := range liveConns {
		if c == z {
			liveConns = append(liveConns[:i], liveConns[i+1:]...)
			break
		}
	}
}

func (z *zwaveConn) run(ctx context.Context) {
	backoff := time.Second
	fails := 0
	for ctx.Err() == nil {
		if ZWaveJSUIURLIsAuto() && (fails >= zwaveRediscoverAt || discoveredZWaveURL.Load().(string) == "") {
			if _, err := DiscoverZWaveJSUIURL(ctx); err != nil && fails%10 == zwaveRediscoverAt {
				log.Printf("Z-Wave JS: %v", err)
			}
		}
		started := time.Now()
		err := z.connectAndServe(ctx)
		if time.Since(started) > time.Minute {
			backoff, fails = time.Second, 0 // it was up for a while: retry quickly
		} else {
			fails++
		}
		if ctx.Err() != nil {
			return
		}
		if fails == 1 || fails%10 == 0 {
			log.Printf("Z-Wave JS: %v; reconnecting in %s", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < zwaveMaxBackoff {
			backoff *= 2
		}
	}
}

// connectAndServe dials, greets, sets the schema, then serves the
// connection until it fails or the configured URL changes.
func (z *zwaveConn) connectAndServe(ctx context.Context) error {
	url, gen := GetZWaveJSUIURL(), zwaveURLGen.Load()
	header := http.Header{}
	if z.apiKey != "" {
		header.Set("Authorization", "Bearer "+z.apiKey)
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, _, err := websocket.DefaultDialer.DialContext(dctx, url, header)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", url, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	hello, err := readHello(conn, url)
	if err != nil {
		conn.Close()
		return err
	}
	// Schema negotiation happens before the reader runs, inline.
	if err := conn.WriteJSON(map[string]any{"messageId": "glm-schema", "command": "set_api_schema", "schemaVersion": hello.MaxSchemaVersion}); err != nil {
		conn.Close()
		return fmt.Errorf("set_api_schema: %w", err)
	}
	for {
		var m zwaveServerMessage
		if err := conn.ReadJSON(&m); err != nil {
			conn.Close()
			return fmt.Errorf("set_api_schema: %w", err)
		}
		if m.Type == "result" && m.MessageID == "glm-schema" {
			if !m.Success {
				conn.Close()
				return fmt.Errorf("set_api_schema(%d) refused: %s", hello.MaxSchemaVersion, m.ErrorCode)
			}
			break
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(zwavePongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(zwavePongWait)) })

	z.mu.Lock()
	z.conn, z.url, z.hello, z.gen = conn, url, hello, gen
	down := z.down
	close(z.up)
	z.mu.Unlock()
	log.Printf("Z-Wave JS: connected to %s (server %s, driver %s, schema %d)", url, hello.ServerVersion, hello.DriverVersion, hello.MaxSchemaVersion)

	readErr := make(chan error, 1)
	go func() { readErr <- z.readLoop(conn) }()

	ping := time.NewTicker(zwavePingEvery)
	check := time.NewTicker(zwaveCheckEvery)
	defer ping.Stop()
	defer check.Stop()
	var reason error
loop:
	for {
		select {
		case err := <-readErr:
			reason = err
			break loop
		case <-ping.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
				reason = fmt.Errorf("ping: %w", err)
				break loop
			}
		case <-check.C:
			if zwaveURLGen.Load() != gen && GetZWaveJSUIURL() != url {
				reason = fmt.Errorf("server address changed to %s", GetZWaveJSUIURL())
				break loop
			}
		case <-ctx.Done():
			reason = ctx.Err()
			break loop
		}
	}
	conn.Close()
	z.dropped(down)
	return reason
}

// readLoop routes results to waiting commands and events to subscribers.
func (z *zwaveConn) readLoop(conn *websocket.Conn) error {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		var head struct {
			Type      string `json:"type"`
			MessageID string `json:"messageId"`
		}
		if json.Unmarshal(data, &head) != nil {
			continue
		}
		switch head.Type {
		case "result":
			var m zwaveServerMessage
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			z.mu.Lock()
			ch := z.pending[m.MessageID]
			delete(z.pending, m.MessageID)
			z.mu.Unlock()
			if ch != nil {
				ch <- m // buffered
			}
		case "event":
			z.mu.Lock()
			for ch := range z.subs {
				select {
				case ch <- data:
				default:
					// A subscriber that can't keep up has missed events: drop
					// it so it resynchronises from a fresh state.
					delete(z.subs, ch)
					close(ch)
					log.Printf("Z-Wave JS: an event subscriber fell behind; it will resynchronise")
				}
			}
			z.mu.Unlock()
		}
	}
}

// dropped fails commands in flight and ends subscriptions of the lost connection.
func (z *zwaveConn) dropped(down chan struct{}) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.conn = nil
	z.up = make(chan struct{})
	close(down)
	z.down = make(chan struct{})
	for id, ch := range z.pending {
		delete(z.pending, id)
		ch <- zwaveServerMessage{Type: "lost"}
	}
	for ch := range z.subs {
		delete(z.subs, ch)
		close(ch)
	}
}

// waitUp waits for a connection and returns it with its "dropped" channel.
func (z *zwaveConn) waitUp(ctx context.Context) (*websocket.Conn, chan struct{}, error) {
	z.start()
	for {
		z.mu.Lock()
		conn, up, down := z.conn, z.up, z.down
		z.mu.Unlock()
		if conn != nil {
			return conn, down, nil
		}
		select {
		case <-up:
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("Z-Wave JS server not connected (%s): %w", GetZWaveJSUIURL(), ctx.Err())
		}
	}
}

// call sends one command and waits for its result.
func (z *zwaveConn) call(ctx context.Context, id string, cmd map[string]any) (json.RawMessage, error) {
	conn, _, err := z.waitUp(ctx)
	if err != nil {
		return nil, err
	}
	msg := make(map[string]any, len(cmd)+1)
	for k, v := range cmd {
		msg[k] = v
	}
	msg["messageId"] = id
	ch := make(chan zwaveServerMessage, 1)
	z.mu.Lock()
	if z.conn != conn {
		z.mu.Unlock()
		return nil, errConnLost
	}
	z.pending[id] = ch
	z.mu.Unlock()

	z.writeMu.Lock()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err = conn.WriteJSON(msg)
	z.writeMu.Unlock()
	if err != nil {
		z.forget(id)
		conn.Close() // the reader notices and reconnects
		return nil, fmt.Errorf("send %v: %w", cmd["command"], err)
	}

	select {
	case resp := <-ch:
		if resp.Type == "lost" {
			return nil, fmt.Errorf("%v: %w", cmd["command"], errConnLost)
		}
		if !resp.Success {
			code := resp.ErrorCode
			if code == "" {
				code = "unknown"
			}
			raw, _ := json.Marshal(resp)
			return nil, &zwaveCommandError{Code: code, Raw: string(raw)}
		}
		return resp.Result, nil
	case <-ctx.Done():
		z.forget(id)
		return nil, fmt.Errorf("waiting for %v result: %w", cmd["command"], ctx.Err())
	}
}

func (z *zwaveConn) forget(id string) {
	z.mu.Lock()
	delete(z.pending, id)
	z.mu.Unlock()
}

// subscribe returns a channel of raw event messages from the current (or
// next) connection. It is closed when that connection drops or the
// subscriber falls behind; resubscribe and resynchronise then.
func (z *zwaveConn) subscribe() (<-chan []byte, func()) {
	z.start()
	ch := make(chan []byte, zwaveEventBuffer)
	z.mu.Lock()
	z.subs[ch] = struct{}{}
	z.mu.Unlock()
	return ch, func() {
		z.mu.Lock()
		defer z.mu.Unlock()
		if _, ok := z.subs[ch]; ok {
			delete(z.subs, ch)
			close(ch)
		}
	}
}

// info returns the server greeting of the current connection.
func (z *zwaveConn) info(ctx context.Context) (zwaveServerMessage, error) {
	if _, _, err := z.waitUp(ctx); err != nil {
		return zwaveServerMessage{}, err
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.hello, nil
}

// connected reports whether the connection is up, and to which address.
func (z *zwaveConn) connected() (bool, string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.conn != nil, z.url
}
