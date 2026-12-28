// Command zwtest exercises the Z-Wave JS server user-code path directly,
// without Home Assistant or the add-on, for fast protocol iteration.
//
//	zwtest discover                   # find the server (Home Assistant, then usual addresses); no lock traffic
//	zwtest [-url ws://host:3000] info # without -url the server is discovered
//	zwtest nodes                      # list nodes; marks ones with User Code CC (99)
//	zwtest codes <nodeId> [-show]     # user codes cached by Z-Wave JS (no radio traffic; masked unless -show)
//	zwtest get   <nodeId> <slot>      # read a slot (wakes the lock)
//	zwtest set   <nodeId> <slot> <code>   # WRITES to the lock
//	zwtest clear <nodeId> <slot>          # WRITES to the lock
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
)

func main() {
	url := flag.String("url", os.Getenv("ZWAVE_JS_UI_WS_URL"), "zwave-js-server websocket URL")
	timeout := flag.Duration("timeout", 30*time.Second, "per-operation timeout")
	flag.Parse()
	if *url != "" {
		lock.SetZWaveJSUIURL(*url)
	} else {
		// Ask Home Assistant's Z-Wave JS integration first (needs SUPERVISOR_TOKEN,
		// or HA_URL + HA_TOKEN).
		lock.SetZWaveURLSource(lock.NewHAClient(lock.DefaultConfig()).ZWaveServerURL)
	}
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	c := lock.NewZWaveJSUIClient()
	c.SetTimeout(*timeout)
	ctx := context.Background()

	var err error
	switch args[0] {
	case "discover":
		ha := lock.NewHAClient(lock.DefaultConfig())
		if u, herr := ha.ZWaveServerURL(ctx); herr != nil {
			fmt.Printf("home assistant: %v\n", herr)
		} else {
			fmt.Printf("home assistant: Z-Wave JS integration uses %s\n", u)
		}
		var found string
		found, err = lock.DiscoverZWaveJSUIURL(ctx)
		if err == nil {
			fmt.Printf("discovered: %s\n", found)
		}
	case "info":
		var srv, drv string
		var lo, hi int
		srv, drv, lo, hi, err = c.ServerInfo(ctx)
		if err == nil {
			fmt.Printf("url=%s server=%s driver=%s schema=%d..%d\n", lock.GetZWaveJSUIURL(), srv, drv, lo, hi)
		}
	case "nodes":
		err = listNodes(ctx, c)
	case "codes":
		need(args, 2)
		show := len(args) > 2 && args[2] == "-show"
		err = cachedCodes(ctx, c, atoi(args[1]), show)
	case "get":
		need(args, 3)
		var res json.RawMessage
		res, err = c.GetUserCode(ctx, atoi(args[1]), atoi(args[2]))
		if err == nil {
			fmt.Println(string(res))
		}
	case "set":
		need(args, 4)
		err = c.SetUserCode(ctx, atoi(args[1]), atoi(args[2]), args[3])
	case "clear":
		need(args, 3)
		err = c.ClearUserCode(ctx, atoi(args[1]), atoi(args[2]))
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func listNodes(ctx context.Context, c *lock.ZWaveJSUIClient) error {
	res, err := c.Invoke(ctx, map[string]any{"command": "start_listening"})
	if err != nil {
		return err
	}
	var out struct {
		State struct {
			Nodes []struct {
				NodeID       int    `json:"nodeId"`
				Name         string `json:"name"`
				Location     string `json:"location"`
				Status       int    `json:"status"`
				Manufacturer string `json:"manufacturer"`
				Label        string `json:"label"`
				DeviceConfig *struct {
					Manufacturer string `json:"manufacturer"`
					Label        string `json:"label"`
					Description  string `json:"description"`
				} `json:"deviceConfig"`
				Endpoints []struct {
					CommandClasses []struct {
						ID int `json:"id"`
					} `json:"commandClasses"`
				} `json:"endpoints"`
			} `json:"nodes"`
		} `json:"state"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return fmt.Errorf("decode state: %w", err)
	}
	status := map[int]string{0: "unknown", 1: "asleep", 2: "awake", 3: "dead", 4: "alive"}
	for _, n := range out.State.Nodes {
		label, mfr := n.Label, n.Manufacturer
		if n.DeviceConfig != nil {
			if label == "" {
				label = n.DeviceConfig.Label
			}
			if mfr == "" {
				mfr = n.DeviceConfig.Manufacturer
			}
		}
		userCode := ""
		for _, ep := range n.Endpoints {
			for _, cc := range ep.CommandClasses {
				if cc.ID == 99 {
					userCode = "  [USER_CODE]"
				}
			}
		}
		fmt.Printf("node %3d  %-7s  %-25q %s %s%s\n", n.NodeID, status[n.Status], n.Name, mfr, label, userCode)
	}
	return nil
}

func need(args []string, n int) {
	if len(args) < n {
		fmt.Fprintln(os.Stderr, "missing arguments")
		os.Exit(2)
	}
}

func atoi(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		fmt.Fprintf(os.Stderr, "not a number: %q\n", s)
		os.Exit(2)
	}
	return v
}

// cachedCodes prints the User Code CC values Z-Wave JS holds in its cache for a node.
func cachedCodes(ctx context.Context, c *lock.ZWaveJSUIClient, nodeID int, show bool) error {
	slots, err := c.CachedUserCodes(ctx, nodeID)
	if err != nil {
		return err
	}
	names := map[int]string{0: "available", 1: "enabled", 2: "disabled", 3: "messaging", 4: "passage"}
	known := 0
	for i := 1; i <= 250; i++ {
		sl, ok := slots[i]
		if !ok {
			continue
		}
		st := "unknown"
		if sl.Status != nil {
			st = names[*sl.Status]
			known++
		}
		code := sl.Code
		if !show && code != "" {
			code = strings.Repeat("*", len(code))
		}
		fmt.Printf("slot %3d  %-9s  %s\n", i, st, code)
	}
	fmt.Printf("%d slots with cached values\n", known)
	return nil
}
