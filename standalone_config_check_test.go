package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestStandaloneGeneratedConfigsPassPinnedSingBoxCheck(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" {
		t.Skip("SINGBOX_BIN is not set; CI runs this test after building the pinned Core")
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("pinned sing-box binary is unavailable: %v", err)
	}

	protocols := []string{"vless", "vmess", "trojan"}
	transports := []string{"tcp", "ws", "grpc", "httpupgrade"}
	for _, protocol := range protocols {
		for _, transport := range transports {
			t.Run(protocol+"/"+transport, func(t *testing.T) {
				data := sampleStandaloneData()
				data.Node.Protocol = protocol
				data.Node.Listen = "127.0.0.1"
				data.Node.TLSMode = "none"
				data.Node.TLSSettings = nil
				data.Node.Transport = transport
				switch transport {
				case "tcp":
					data.Node.TransportSettings = nil
				case "ws":
					data.Node.TransportSettings = map[string]any{"path": "/check"}
				case "grpc":
					data.Node.TransportSettings = map[string]any{"service_name": "check"}
				case "httpupgrade":
					data.Node.TransportSettings = map[string]any{"path": "/check"}
				}
				raw, err := GenerateStandaloneConfig(data, "127.0.0.1:10085")
				if err != nil {
					t.Fatalf("generate config: %v", err)
				}
				if err := CheckStandaloneConfig(context.Background(), binary, raw); err != nil {
					t.Fatalf("pinned sing-box rejected generated config: %v", err)
				}
			})
		}
	}

	t.Run("socks/tcp", func(t *testing.T) {
		data := sampleStandaloneData()
		data.Node.Protocol = "socks"
		data.Node.Listen = "127.0.0.1"
		data.Node.Transport = "tcp"
		data.Node.TransportSettings = nil
		data.Node.TLSMode = "none"
		data.Node.TLSSettings = nil
		raw, err := GenerateStandaloneConfig(data, "127.0.0.1:10085")
		if err != nil {
			t.Fatalf("generate config: %v", err)
		}
		if err := CheckStandaloneConfig(context.Background(), binary, raw); err != nil {
			t.Fatalf("pinned sing-box rejected generated config: %v", err)
		}
	})

	t.Run("TLS certificate paths", func(t *testing.T) {
		data := sampleStandaloneData()
		data.Node.Listen = "127.0.0.1"
		data.Node.Transport = "tcp"
		data.Node.TransportSettings = nil
		data.Node.TLSMode = "tls"
		certDir := t.TempDir()
		certPath := filepath.Join(certDir, "cert.pem")
		keyPath := filepath.Join(certDir, "key.pem")
		if err := os.WriteFile(certPath, []byte("test certificate"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, []byte("test key"), 0600); err != nil {
			t.Fatal(err)
		}
		data.Node.TLSSettings = map[string]any{
			"server_name": "edge.example.test",
			"certificate_path": certPath,
			"key_path": keyPath,
		}
		raw, err := GenerateStandaloneConfig(data, "127.0.0.1:10085")
		if err != nil {
			t.Fatalf("generate config: %v", err)
		}
		if err := CheckStandaloneConfig(context.Background(), binary, raw); err != nil {
			t.Fatalf("pinned sing-box rejected TLS config: %v", err)
		}
	})
}
