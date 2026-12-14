// Package models contains the domain models for the application.
package models

import (
	"time"
)

// ManagedLock represents a lock device under addon management.
type ManagedLock struct {
	ID                string     `json:"id"`
	EntityID          string     `json:"entity_id"`
	Name              string     `json:"name"`
	Protocol          string     `json:"protocol"`
	TotalSlots        int        `json:"total_slots"`
	GuestSlots        int        `json:"guest_slots"`
	StaticSlots       int        `json:"static_slots"`
	Online            bool       `json:"online"`
	State             string     `json:"state"`
	BatteryLevel      *int       `json:"battery_level,omitempty"`
	LastSeenAt        *time.Time `json:"last_seen_at,omitempty"`
	DirectIntegration *string    `json:"direct_integration,omitempty"`
	// PinLength is the code length the lock accepts (nil = unknown).
	// PinLengthSource: "config" = the lock's own setting, enforced exactly;
	// "codes" = inferred from the codes already on the lock.
	PinLength       *int      `json:"pin_length,omitempty"`
	PinLengthSource string    `json:"pin_length_source,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AvailableSlots returns the number of slots not reserved for guest or static PINs.
func (l *ManagedLock) AvailableSlots() int {
	return l.TotalSlots - l.GuestSlots - l.StaticSlots
}

// LockSummary is a minimal lock representation for list views.
type LockSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// LockProtocol represents the communication protocol for a lock.
type LockProtocol string

const (
	ProtocolZWave   LockProtocol = "zwave"
	ProtocolZigbee  LockProtocol = "zigbee"
	ProtocolWiFi    LockProtocol = "wifi"
	ProtocolUnknown LockProtocol = "unknown"
)

// DirectIntegrationType represents the type of direct protocol integration.
type DirectIntegrationType string

const (
	DirectZWaveJSUI   DirectIntegrationType = "zwave_js_ui"
	DirectZigbee2MQTT DirectIntegrationType = "zigbee2mqtt"
)

// RequiresPinLength returns the exact code length the lock enforces, or 0.
func (l *ManagedLock) RequiresPinLength() int {
	if l.PinLength != nil && l.PinLengthSource == "config" {
		return *l.PinLength
	}
	return 0
}
