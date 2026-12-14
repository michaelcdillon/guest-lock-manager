// Command zwtest exercises the Z-Wave JS server user-code path directly,
// without Home Assistant or the add-on, for fast protocol iteration.
//
//	zwtest [-url ws://host:3000] info
//	zwtest nodes                      # list nodes; marks ones with User Code CC (99)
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
	"time"

	"github.com/guest-lock-manager/backend/internal/lock"
)

func main() {
	url := flag.String("url", os.Getenv("ZWAVE_JS_UI_WS_URL"), "zwave-js-server websocket URL")
	timeout := flag.Duration("timeout", 30*time.Second, "per-operation timeout")
	flag.Parse()
	if *url != "" {
		lock.SetZWaveJSUIURL(*url)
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
	case "info":
		var srv, drv string
		var lo, hi int
		srv, drv, lo, hi, err = c.ServerInfo(ctx)
		if err == nil {
			fmt.Printf("url=%s server=%s driver=%s schema=%d..%d\n", lock.GetZWaveJSUIURL(), srv, drv, lo, hi)
		}
	case "nodes":
		err = listNodes(ctx, c)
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
