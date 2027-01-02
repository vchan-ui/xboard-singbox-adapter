package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"net/http"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	xboardWSReadTimeout = 35 * time.Second
	xboardWSReportEvery = 60 * time.Second
)

type wsEnvelope struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

type XboardWSClient struct {
	URL       string
	Token     string
	NodeID    int64
	Report    func(context.Context) (map[string][]string, error)
	OnDevices func(map[string][]string)
	OnState   func(bool)
}

func (c *XboardWSClient) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := c.runSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("Xboard WebSocket disconnected: %v", err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (c *XboardWSClient) endpoint() (string, error) {
	u, err := url.Parse(c.URL)
	if err != nil {
		return "", err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return "", fmt.Errorf("XBOARD_WS_URL must use ws:// or wss://")
	}
	if u.Host == "" {
		return "", errors.New("XBOARD_WS_URL must include a host and port")
	}
	q := u.Query()
	q.Set("token", c.Token)
	q.Set("node_id", strconv.FormatInt(c.NodeID, 10))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type wsReadResult struct {
	message []byte
	err error
}

func (c *XboardWSClient) runSession(ctx context.Context) error {
	endpoint, err := c.endpoint()
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment}
	conn, response, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		if response != nil {
			return fmt.Errorf("websocket handshake HTTP %d: %w", response.StatusCode, err)
		}
		return err
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))

	readResults := make(chan wsReadResult, 1)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			_, message, readErr := conn.ReadMessage()
			select {
			case readResults <- wsReadResult{message: message, err: readErr}:
			case <-done:
				return
			}
			if readErr != nil {
				return
			}
		}
	}()

	reportTicker := time.NewTicker(xboardWSReportEvery)
	defer reportTicker.Stop()
	authenticated := false
	defer func() {
		if authenticated && c.OnState != nil {
			c.OnState(false)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-reportTicker.C:
			if authenticated {
				if err := c.sendDeviceReport(ctx, conn); err != nil {
					return err
				}
				if err := c.requestDeviceSnapshot(conn); err != nil {
					return err
				}
			}
		case result := <-readResults:
			if result.err != nil {
				return result.err
			}
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			var envelope wsEnvelope
			if err := json.Unmarshal(result.message, &envelope); err != nil {
				return fmt.Errorf("decode Xboard WebSocket message: %w", err)
			}
			switch envelope.Event {
			case "auth.success":
				var data struct {
					NodeID int64 `json:"node_id"`
				}
				if err := json.Unmarshal(envelope.Data, &data); err != nil {
					return fmt.Errorf("decode auth.success: %w", err)
				}
				if data.NodeID != c.NodeID {
					return fmt.Errorf("Xboard authenticated unexpected node ID %d (configured %d)", data.NodeID, c.NodeID)
				}
				authenticated = true
				if c.OnState != nil {
					c.OnState(true)
				}
				if err := c.sendDeviceReport(ctx, conn); err != nil {
					return err
				}
				if err := c.requestDeviceSnapshot(conn); err != nil {
					return err
				}
			case "error":
				var data struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal(envelope.Data, &data)
				return fmt.Errorf("Xboard WebSocket authentication/server error: %s", data.Message)
			case "ping":
				if !authenticated {
					return errors.New("Xboard sent ping before authentication")
				}
				if err := conn.WriteJSON(map[string]any{"event": "pong", "data": map[string]any{}}); err != nil {
					return fmt.Errorf("send WebSocket pong: %w", err)
				}
			case "sync.devices":
				if !authenticated {
					return errors.New("received sync.devices before auth.success")
				}
				var data struct {
					Users json.RawMessage `json:"users"`
				}
				if err := json.Unmarshal(envelope.Data, &data); err != nil {
					return fmt.Errorf("decode sync.devices: %w", err)
				}
				users, err := decodeDeviceSnapshot(data.Users)
				if err != nil {
					return fmt.Errorf("decode sync.devices users: %w", err)
				}
				if c.OnDevices != nil {
					c.OnDevices(normalizeDeviceSnapshot(users))
				}
			}
		}
	}
}

func (c *XboardWSClient) requestDeviceSnapshot(conn *websocket.Conn) error {
	if err := conn.WriteJSON(map[string]any{"event": "request.devices", "data": map[string]any{}}); err != nil {
		return fmt.Errorf("request global device snapshot: %w", err)
	}
	return nil
}

func (c *XboardWSClient) sendDeviceReport(ctx context.Context, conn *websocket.Conn) error {
	if c.Report == nil {
		return nil
	}
	reportCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	devices, err := c.Report(reportCtx)
	if err != nil {
		return fmt.Errorf("collect local online devices for WebSocket report: %w", err)
	}
	if devices == nil {
		devices = map[string][]string{}
	}
	if err := conn.WriteJSON(map[string]any{
		"event": "report.devices",
		"data":  devices,
	}); err != nil {
		return fmt.Errorf("report local devices to Xboard: %w", err)
	}
	return nil
}

func decodeDeviceSnapshot(raw json.RawMessage) (map[string][]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, errors.New("missing users snapshot")
	}
	if trimmed == "[]" || trimmed == "{}" {
		return map[string][]string{}, nil
	}
	var users map[string][]string
	if err := json.Unmarshal(raw, &users); err != nil {
		return nil, err
	}
	if users == nil {
		return nil, errors.New("users snapshot must be an object or an empty array")
	}
	return users, nil
}

func normalizeDeviceSnapshot(input map[string][]string) map[string][]string {
	out := make(map[string][]string, len(input))
	for userID, ips := range input {
		out[userID] = []string{}
		seen := make(map[string]struct{}, len(ips))
		for _, raw := range ips {
			ip := normalizeDeviceIP(raw)
			if ip == "" {
				continue
			}
			if _, ok := seen[ip]; ok {
				continue
			}
			seen[ip] = struct{}{}
			out[userID] = append(out[userID], ip)
		}
		sort.Strings(out[userID])
	}
	return out
}

func normalizeDeviceIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(raw, "[]")
}
