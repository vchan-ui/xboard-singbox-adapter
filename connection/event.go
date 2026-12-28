package connection

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

type Action string

const (
	ActionOpened Action = "opened"
	ActionClosed Action = "closed"
)

type Event struct {
	Version    int       `json:"version"`
	Action     Action    `json:"action"`
	SessionID  string    `json:"session_id"`
	UserUUID   string    `json:"user_uuid"`
	InboundTag string    `json:"inbound_tag"`
	Protocol   string    `json:"protocol"`
	SourceIP   netip.Addr `json:"source_ip"`
	Transport  string    `json:"transport"`
	OccurredAt time.Time `json:"occurred_at"`
}

var (
	ErrInvalidEvent = errors.New("invalid connection event")
	ErrSessionConflict = errors.New("session ID already belongs to a different connection")
)

func (e Event) Validate() error {
	if e.Version != 1 || (e.Action != ActionOpened && e.Action != ActionClosed) {
		return fmt.Errorf("%w: unsupported version or action", ErrInvalidEvent)
	}
	if strings.TrimSpace(e.SessionID) == "" || strings.TrimSpace(e.UserUUID) == "" {
		return fmt.Errorf("%w: session_id and user_uuid are required", ErrInvalidEvent)
	}
	if strings.TrimSpace(e.InboundTag) == "" || strings.TrimSpace(e.Protocol) == "" {
		return fmt.Errorf("%w: inbound_tag and protocol are required", ErrInvalidEvent)
	}
	if !e.SourceIP.IsValid() || e.SourceIP.IsUnspecified() || e.SourceIP.Is4In6() {
		return fmt.Errorf("%w: source_ip must be a normalized, specified IPv4 or IPv6 address", ErrInvalidEvent)
	}
	if e.Transport != "tcp" && e.Transport != "udp" {
		return fmt.Errorf("%w: transport must be tcp or udp", ErrInvalidEvent)
	}
	if e.OccurredAt.IsZero() {
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidEvent)
	}
	return nil
}
