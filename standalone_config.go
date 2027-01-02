package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"strconv"
	"time"
)

// GenerateStandaloneConfig builds a sing-box config from the standalone store.
// It deliberately supports only combinations covered by generator tests.
func GenerateStandaloneConfig(data LocalStoreData, statsAddr string) ([]byte, error) {
	if data.Node == nil {
		return nil, errors.New("standalone node configuration is not saved")
	}
	node := data.Node
	switch node.Protocol {
	case "vless", "vmess", "trojan", "socks":
	default:
		return nil, fmt.Errorf("protocol %q is modeled but not yet implemented by the standalone config generator", node.Protocol)
	}
	if !node.Enabled {
		return nil, errors.New("standalone node is disabled")
	}
	if err := validateLocalStoreData(data); err != nil {
		return nil, err
	}
	if net.ParseIP(strings.TrimSpace(node.Listen)) == nil {
		return nil, errors.New("listen must be an IP address")
	}
	if statsAddr == "" {
		statsAddr = "127.0.0.1:10085"
	}
	host, portText, err := net.SplitHostPort(statsAddr)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || port < 1 || port > 65535 || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("stats address must be a loopback host and port")
	}

	users := make([]any, 0, len(data.Users))
	statsUsers := make([]string, 0, len(data.Users))
	now := time.Now()
	for _, user := range data.Users {
		if !user.Enabled || (user.ExpiresAt != nil && !user.ExpiresAt.After(now)) {
			continue
		}
		switch node.Protocol {
		case "vless", "vmess":
			entry := map[string]any{"name": user.UUID, "uuid": user.UUID}
			if flow := optionString(node.Options, "flow"); flow != "" {
				if node.Protocol != "vless" {
					return nil, errors.New("flow is supported only for VLESS")
				}
				entry["flow"] = flow
			}
			users = append(users, entry)
		case "trojan":
			users = append(users, map[string]any{"name": user.UUID, "password": user.UUID})
		case "socks":
			users = append(users, map[string]any{"username": user.UUID, "password": user.UUID})
		default:
			return nil, fmt.Errorf("protocol %q is not implemented by the standalone config generator", node.Protocol)
		}
		statsUsers = append(statsUsers, user.UUID)
	}

	inbound := map[string]any{
		"type": node.Protocol, "tag": "standalone-in", "listen": node.Listen,
		"listen_port": node.ListenPort, "users": users,
	}
	if err := rejectUnknownKeys(node.Options, "flow"); err != nil { return nil, fmt.Errorf("node options: %w", err) }
	if node.Protocol == "socks" && node.Transport != "tcp" { return nil, errors.New("SOCKS transport must be TCP") }
	if node.TLSMode == "reality" && node.Transport != "tcp" { return nil, errors.New("Reality is supported only with VLESS over TCP in this generator") }
	if err := applyStandaloneTransport(inbound, node); err != nil {
		return nil, err
	}
	if err := applyStandaloneTLS(inbound, node); err != nil {
		return nil, err
	}
	if node.Protocol == "socks" && node.TLSMode != "none" {
		return nil, errors.New("SOCKS inbound TLS is not supported")
	}

	root := map[string]any{
		"log": map[string]any{"level": "info", "timestamp": true},
		"inbounds": []any{inbound},
		"outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}},
		"route": map[string]any{"final": "direct"},
		"experimental": map[string]any{"v2ray_api": map[string]any{
			"listen": statsAddr, "stats": map[string]any{"enabled": true, "users": statsUsers},
		}},
	}
	raw, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode standalone sing-box config: %w", err)
	}
	return raw, nil
}

func applyStandaloneTransport(inbound map[string]any, node *LocalNodeConfig) error {
	if node.Transport == "tcp" {
		if len(node.TransportSettings) > 0 {
			return errors.New("TCP transport does not accept transport_settings")
		}
		return nil
	}
	settings := node.TransportSettings
	if settings == nil {
		return fmt.Errorf("%s transport requires transport_settings", node.Transport)
	}
	switch node.Transport {
	case "ws":
		if err := rejectUnknownKeys(settings, "path", "headers"); err != nil { return fmt.Errorf("WebSocket settings: %w", err) }
		transport := map[string]any{"type": "ws"}
		if path := optionString(settings, "path"); path != "" {
			transport["path"] = path
		}
		if rawHeaders, exists := settings["headers"]; exists {
			headers, ok := rawHeaders.(map[string]any)
			if !ok { return errors.New("WebSocket headers must be a JSON object") }
			for key, value := range headers { if _, ok := value.(string); !ok { return fmt.Errorf("WebSocket header %q must be a string", key) } }
			if len(headers) > 0 { transport["headers"] = headers }
		}
		inbound["transport"] = transport
	case "grpc":
		if err := rejectUnknownKeys(settings, "service_name"); err != nil { return fmt.Errorf("gRPC settings: %w", err) }
		transport := map[string]any{"type": "grpc"}
		if name := optionString(settings, "service_name"); name != "" {
			transport["service_name"] = name
		}
		inbound["transport"] = transport
	case "httpupgrade":
		if err := rejectUnknownKeys(settings, "path"); err != nil { return fmt.Errorf("HTTPUpgrade settings: %w", err) }
		transport := map[string]any{"type": "httpupgrade"}
		if path := optionString(settings, "path"); path != "" {
			transport["path"] = path
		}
		inbound["transport"] = transport
	default:
		return fmt.Errorf("transport %q is not implemented", node.Transport)
	}
	return nil
}

func applyStandaloneTLS(inbound map[string]any, node *LocalNodeConfig) error {
	switch node.TLSMode {
	case "none":
		if len(node.TLSSettings) > 0 { return errors.New("TLS settings must be empty when tls_mode is none") }
		return nil
	case "tls":
		if node.Protocol == "socks" || node.Protocol == "shadowsocks" {
			return fmt.Errorf("%s does not support this TLS configuration", node.Protocol)
		}
		if err := rejectUnknownKeys(node.TLSSettings, "server_name", "certificate_path", "key_path"); err != nil { return fmt.Errorf("TLS settings: %w", err) }
		serverName := optionString(node.TLSSettings, "server_name")
		cert := optionString(node.TLSSettings, "certificate_path")
		key := optionString(node.TLSSettings, "key_path")
		if serverName == "" || !filepath.IsAbs(cert) || !filepath.IsAbs(key) {
			return errors.New("TLS requires server_name and absolute certificate_path/key_path values")
		}
		inbound["tls"] = map[string]any{
			"enabled": true, "server_name": serverName,
			"certificate_path": cert, "key_path": key,
		}
		return nil
	case "reality":
		if node.Protocol != "vless" {
			return errors.New("Reality is supported only for VLESS")
		}
		settings := node.TLSSettings
		if err := rejectUnknownKeys(settings, "private_key", "server_name", "handshake_server", "handshake_port", "short_id"); err != nil { return fmt.Errorf("Reality settings: %w", err) }
		privateKey := optionString(settings, "private_key")
		serverName := optionString(settings, "server_name")
		handshakeServer := optionString(settings, "handshake_server")
		handshakePort := optionInt(settings, "handshake_port")
		if privateKey == "" || serverName == "" || handshakeServer == "" || handshakePort < 1 || handshakePort > 65535 {
			return errors.New("Reality requires private_key, server_name, handshake_server and valid handshake_port")
		}
		reality := map[string]any{
			"enabled": true,
			"handshake": map[string]any{"server": handshakeServer, "server_port": handshakePort},
			"private_key": privateKey,
		}
		if shortID := optionString(settings, "short_id"); shortID != "" {
			reality["short_id"] = []string{shortID}
		}
		inbound["tls"] = map[string]any{"enabled": true, "server_name": serverName, "reality": reality}
		return nil
	default:
		return fmt.Errorf("TLS mode %q is not implemented", node.TLSMode)
	}
}

func optionString(values map[string]any, key string) string {
	if values == nil { return "" }
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}

func optionInt(values map[string]any, key string) int {
	if values == nil { return 0 }
	switch value := values[key].(type) {
	case int: return value
	case int64: return int(value)
	case float64: return int(value)
	case json.Number:
		n, _ := value.Int64()
		return int(n)
	default: return 0
	}
}

func rejectUnknownKeys(values map[string]any, allowed ...string) error {
	allow := make(map[string]struct{}, len(allowed))
	for _, key := range allowed { allow[key] = struct{}{} }
	for key := range values {
		if _, ok := allow[key]; !ok { return fmt.Errorf("unsupported field %q", key) }
	}
	return nil
}
