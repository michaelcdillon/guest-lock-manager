// Package lock provides Home Assistant lock integration and management.
package lock

import (
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Config holds the configuration for Home Assistant API access.
type Config struct {
	// BaseURL is the Home Assistant API base URL
	BaseURL string

	// Token is the long-lived access token for API authentication
	Token string

	// SupervisorToken is the Supervisor API token (for addon mode)
	SupervisorToken string

	// Timeout for API requests
	Timeout time.Duration
}

// DefaultConfig returns the default configuration, reading from environment variables.
func DefaultConfig() Config {
	return Config{
		BaseURL:         getEnv("HA_URL", "http://supervisor/core"),
		Token:           getEnv("HA_TOKEN", ""),
		SupervisorToken: getEnv("SUPERVISOR_TOKEN", ""),
		Timeout:         30 * time.Second,
	}
}

// getEnv returns an environment variable value or a default if not set.
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// Z-Wave JS server URL. An explicit URL (add-on option, Settings, or the
// ZWAVE_JS_UI_WS_URL environment variable) is used as-is; with none, the URL is
// discovered by probing the usual addresses (see zwave_discovery.go).
var (
	explicitZWaveURL   atomic.Value // string; "" = discover
	discoveredZWaveURL atomic.Value // string; last address that answered
	zwaveURLGen        atomic.Uint64
)

func init() {
	explicitZWaveURL.Store(strings.TrimSpace(os.Getenv("ZWAVE_JS_UI_WS_URL")))
	discoveredZWaveURL.Store("")
}

var zwaveURLFromOption atomic.Bool

// SetZWaveJSUIURL sets an explicit Z-Wave JS server URL (ws:// or wss://).
// An empty value switches to automatic discovery. The shared connection
// reconnects to the new address. It returns false, changing nothing, when
// the URL comes from the add-on configuration (see PinZWaveJSUIURL).
func SetZWaveJSUIURL(url string) bool {
	if zwaveURLFromOption.Load() {
		return false
	}
	explicitZWaveURL.Store(strings.TrimSpace(url))
	zwaveURLGen.Add(1)
	return true
}

// PinZWaveJSUIURL sets the URL from the add-on configuration; the Settings
// page can't change it until the option is cleared and the add-on restarted.
func PinZWaveJSUIURL(url string) {
	explicitZWaveURL.Store(strings.TrimSpace(url))
	zwaveURLFromOption.Store(true)
	zwaveURLGen.Add(1)
}

// ZWaveJSUIURLFromOption reports whether the add-on configuration sets the URL.
func ZWaveJSUIURLFromOption() bool { return zwaveURLFromOption.Load() }

// ZWaveJSUIURLIsAuto reports whether the URL is discovered rather than set.
func ZWaveJSUIURLIsAuto() bool { return explicitZWaveURL.Load().(string) == "" }

// GetZWaveJSUIURL returns the Z-Wave JS server URL in use: the explicit one,
// else the last discovered one, else the first address discovery tries.
func GetZWaveJSUIURL() string {
	if u := explicitZWaveURL.Load().(string); u != "" {
		return u
	}
	if u := discoveredZWaveURL.Load().(string); u != "" {
		return u
	}
	return zwaveCandidates()[0]
}

func setDiscoveredZWaveURL(u string) {
	if discoveredZWaveURL.Swap(u) != u {
		zwaveURLGen.Add(1)
	}
}

// IsAddonMode returns true if running as a Home Assistant addon.
func (c Config) IsAddonMode() bool {
	return c.SupervisorToken != ""
}

// AuthToken returns the appropriate authentication token.
func (c Config) AuthToken() string {
	if c.IsAddonMode() {
		return c.SupervisorToken
	}
	return c.Token
}
