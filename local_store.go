package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const localStoreSchemaVersion = 1
const maxLocalStoreBytes = 4 << 20

var uuidPattern = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[1-8][a-fA-F0-9]{3}-[89aAbB][a-fA-F0-9]{3}-[a-fA-F0-9]{12}$`)

// LocalNodeConfig is the persisted, panel-independent node definition.
// Secrets are kept write-only by the HTTP API added in the next stage.
type LocalNodeConfig struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Enabled         bool           `json:"enabled"`
	Protocol        string         `json:"protocol"`
	Listen          string         `json:"listen"`
	ListenPort      int            `json:"listen_port"`
	Transport       string         `json:"transport"`
	TransportSettings map[string]any `json:"transport_settings,omitempty"`
	Options           map[string]any `json:"options,omitempty"`
	TLSMode         string         `json:"tls_mode"`
	TLSSettings     map[string]any `json:"tls_settings,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// LocalUser is independent from the Xboard User model. Credentials are never
// included in collection responses; handlers may reveal a credential only once
// immediately after create or explicit rotation.
type LocalUser struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	UUID        string    `json:"uuid"`
	Enabled     bool      `json:"enabled"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	QuotaBytes  int64     `json:"quota_bytes"`
	UploadBytes int64     `json:"upload_bytes"`
	DownloadBytes int64   `json:"download_bytes"`
	SpeedLimit  int64     `json:"speed_limit_mbps"`
	DeviceLimit int       `json:"device_limit"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type LocalStoreData struct {
	SchemaVersion int               `json:"schema_version"`
	NextUserID    int64             `json:"next_user_id"`
	Node          *LocalNodeConfig  `json:"node,omitempty"`
	Users         []LocalUser       `json:"users"`
	StatsLast     map[string]Counters `json:"stats_last,omitempty"`
	UsageUpdatedAt time.Time `json:"usage_updated_at,omitempty"`
	PolicyApplyPending bool `json:"policy_apply_pending,omitempty"`
	PolicySyncUpdatedAt time.Time `json:"policy_sync_updated_at,omitempty"`
	PolicySyncError string `json:"policy_sync_error,omitempty"`
}

type LocalStore struct {
	mu   sync.RWMutex
	path string
	data LocalStoreData
}

func openLocalStore(path string) (*LocalStore, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("LOCAL_DATA_PATH must not be empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create local data directory: %w", err)
	}
	s := &LocalStore{path: path, data: LocalStoreData{
		SchemaVersion: localStoreSchemaVersion,
		NextUserID: 1,
		Users: []LocalUser{},
	}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read local data: %w", err)
		}
		if err := s.persistLocked(); err != nil {
			return nil, err
		}
		return s, nil
	}
	if len(raw) > maxLocalStoreBytes {
		return nil, fmt.Errorf("local data exceeds %d bytes", maxLocalStoreBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s.data); err != nil {
		return nil, fmt.Errorf("decode local data: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("local data contains trailing JSON content")
	}
	if s.data.SchemaVersion != localStoreSchemaVersion {
		return nil, fmt.Errorf("unsupported local data schema version %d", s.data.SchemaVersion)
	}
	if s.data.NextUserID < 1 {
		return nil, errors.New("local data next_user_id must be positive")
	}
	if s.data.Users == nil {
		s.data.Users = []LocalUser{}
	}
	if err := validateLocalStoreData(s.data); err != nil {
		return nil, fmt.Errorf("invalid local data: %w", err)
	}
	return s, nil
}

func (s *LocalStore) Snapshot() LocalStoreData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.data
	out.Users = append([]LocalUser(nil), s.data.Users...)
	if s.data.Node != nil {
		node := *s.data.Node
		out.Node = &node
	}
	return out
}

// Update applies a mutation while holding the store lock, preventing concurrent
// API requests from losing updates or allocating duplicate local user IDs.
func (s *LocalStore) Update(mutator func(*LocalStoreData) error) error {
	if s == nil { return errors.New("local store is not initialized") }
	if mutator == nil { return errors.New("local store update function is required") }
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := json.Marshal(s.data)
	if err != nil { return fmt.Errorf("clone local data: %w", err) }
	var next LocalStoreData
	if err := json.Unmarshal(raw, &next); err != nil { return fmt.Errorf("clone local data: %w", err) }
	if err := mutator(&next); err != nil { return err }
	if next.SchemaVersion == 0 { next.SchemaVersion = localStoreSchemaVersion }
	if next.NextUserID == 0 { next.NextUserID = 1 }
	if next.Users == nil { next.Users = []LocalUser{} }
	if err := validateLocalStoreData(next); err != nil { return err }

	previous := s.data
	s.data = next
	if err := s.persistLocked(); err != nil {
		s.data = previous
		return err
	}
	return nil
}

func (s *LocalStore) Replace(data LocalStoreData) error {
	if s == nil {
		return errors.New("local store is not initialized")
	}
	if data.SchemaVersion == 0 {
		data.SchemaVersion = localStoreSchemaVersion
	}
	if data.NextUserID == 0 {
		data.NextUserID = 1
	}
	if data.Users == nil {
		data.Users = []LocalUser{}
	}
	if err := validateLocalStoreData(data); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.data
	s.data = data
	if err := s.persistLocked(); err != nil {
		s.data = old
		return err
	}
	return nil
}

func (s *LocalStore) persistLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("encode local data: %w", err)
	}
	if len(raw) > maxLocalStoreBytes {
		return fmt.Errorf("local data exceeds %d bytes", maxLocalStoreBytes)
	}
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".local-data-*.tmp")
	if err != nil {
		return fmt.Errorf("create local data temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return fmt.Errorf("secure local data temp file: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return fmt.Errorf("write local data: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync local data: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close local data: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace local data: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func validateLocalStoreData(data LocalStoreData) error {
	if data.SchemaVersion != localStoreSchemaVersion {
		return fmt.Errorf("schema_version must be %d", localStoreSchemaVersion)
	}
	if data.NextUserID < 1 {
		return errors.New("next_user_id must be positive")
	}
	seen := make(map[int64]struct{}, len(data.Users))
	for _, user := range data.Users {
		if user.ID < 1 {
			return errors.New("local user ID must be positive")
		}
		if _, ok := seen[user.ID]; ok {
			return fmt.Errorf("duplicate local user ID %d", user.ID)
		}
		seen[user.ID] = struct{}{}
		if strings.TrimSpace(user.Name) == "" || len(user.Name) > 128 {
			return fmt.Errorf("local user %d name must contain 1-128 characters", user.ID)
		}
		if !uuidPattern.MatchString(user.UUID) {
			return fmt.Errorf("local user %d has an invalid UUID", user.ID)
		}
		if user.QuotaBytes < 0 || user.UploadBytes < 0 || user.DownloadBytes < 0 || user.SpeedLimit < 0 || user.DeviceLimit < 0 {
			return fmt.Errorf("local user %d has a negative limit or counter", user.ID)
		}
	}
	if data.Node != nil {
		if strings.TrimSpace(data.Node.ID) == "" || strings.TrimSpace(data.Node.Name) == "" {
			return errors.New("local node ID and name are required")
		}
		if !supportedLocalProtocol(data.Node.Protocol) {
			return fmt.Errorf("unsupported standalone protocol %q", data.Node.Protocol)
		}
		if netPortInvalid(data.Node.ListenPort) {
			return errors.New("node listen_port must be between 1 and 65535")
		}
		if data.Node.Listen == "" {
			return errors.New("node listen address is required")
		}
		if !supportedLocalTransport(data.Node.Transport) {
			return fmt.Errorf("unsupported standalone transport %q", data.Node.Transport)
		}
		if data.Node.TLSMode != "none" && data.Node.TLSMode != "tls" && data.Node.TLSMode != "reality" {
			return fmt.Errorf("unsupported standalone TLS mode %q", data.Node.TLSMode)
		}
	}
	return nil
}

func netPortInvalid(port int) bool { return port < 1 || port > 65535 }

func supportedLocalProtocol(protocol string) bool {
	switch strings.ToLower(protocol) {
	case "vless", "trojan", "hysteria2", "shadowsocks", "vmess", "tuic", "anytls", "socks":
		return true
	default:
		return false
	}
}

func supportedLocalTransport(transport string) bool {
	switch strings.ToLower(transport) {
	case "tcp", "ws", "grpc", "httpupgrade":
		return true
	default:
		return false
	}
}
