package lock

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// zwaveURLSource, when set, names the server Home Assistant's Z-Wave JS
// integration uses (see HAClient.ZWaveServerURL). It is tried first.
var zwaveURLSource func(ctx context.Context) (string, error)

// SetZWaveURLSource sets where discovery first asks for the server address.
func SetZWaveURLSource(f func(ctx context.Context) (string, error)) { zwaveURLSource = f }

// zwaveCandidates are fallback addresses when Home Assistant can't say:
// ZWAVE_JS_UI_CANDIDATES (comma separated), the official Z-Wave JS add-on's
// fixed hostname, then a server port exposed on the host. Other add-ons (such
// as Z-Wave JS UI) have an install-specific hostname, so they are found
// through Home Assistant.
func zwaveCandidates() []string {
	var out []string
	for _, u := range strings.Split(getEnv("ZWAVE_JS_UI_CANDIDATES", ""), ",") {
		if u = strings.TrimSpace(u); u != "" {
			out = append(out, u)
		}
	}
	return append(out,
		"ws://core-zwave-js:3000", // Z-Wave JS (official add-on)
		"ws://localhost:3000",     // server port exposed on the host
	)
}

// probeZWaveServer reports whether url answers like a zwave-js-server: it
// accepts a websocket and greets with {"type":"version"}. No command is sent,
// so no lock is contacted.
func probeZWaveServer(ctx context.Context, url, apiKey string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	header := http.Header{}
	if apiKey != "" {
		header.Set("Authorization", "Bearer "+apiKey)
	}
	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, _, err := d.DialContext(ctx, url, header)
	if err != nil {
		return false
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
	}
	_, err = readHello(conn, url)
	// Close politely so the server doesn't log an abnormal close (1006).
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	return err == nil
}

// DiscoverZWaveJSUIURL finds the Z-Wave JS server: the address Home
// Assistant's Z-Wave JS integration uses, else the fallback addresses (probed
// at once). It returns the first in that order that answers as a Z-Wave JS
// server and remembers it for GetZWaveJSUIURL. It does nothing to an
// explicit URL.
func DiscoverZWaveJSUIURL(ctx context.Context) (string, error) {
	cands := zwaveCandidates()
	if zwaveURLSource != nil {
		if u, err := zwaveURLSource(ctx); err == nil && u != "" {
			cands = append([]string{u}, cands...)
		} else if err != nil {
			log.Printf("Z-Wave JS: couldn't get the server address from Home Assistant (%v); trying the usual addresses", err)
		}
	}
	ok := make([]bool, len(cands))
	apiKey := getEnv("ZWAVE_JS_UI_API_KEY", "")
	var wg sync.WaitGroup
	for i, u := range cands {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			ok[i] = probeZWaveServer(ctx, u, apiKey)
		}(i, u)
	}
	wg.Wait()
	for i, u := range cands {
		if ok[i] {
			if discoveredZWaveURL.Load().(string) != u {
				log.Printf("Z-Wave JS: discovered server at %s", u)
			}
			setDiscoveredZWaveURL(u)
			return u, nil
		}
	}
	return "", fmt.Errorf("no Z-Wave JS server answered at %s; check that the Z-Wave JS integration is set up in Home Assistant, or set zwave_js_ui_ws_url in the add-on configuration", strings.Join(cands, ", "))
}
