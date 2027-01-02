package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStandaloneValidationEndpointUsesPinnedCoreWithoutApplying(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" { t.Skip("SINGBOX_BIN is not set; CI runs this test after building the pinned Core") }
	data := sampleStandaloneData()
	data.Node.Listen = "127.0.0.1"
	data.Node.Transport = "tcp"
	data.Node.TransportSettings = nil
	data.Node.TLSMode = "none"
	data.Node.TLSSettings = nil
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Replace(data); err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled: false, SingBoxBin: binary, StatsAddr: "127.0.0.1:10085"}, localStore: store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	server := httptest.NewServer(mux)
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/local/config/validate")
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("validation status=%d, want 200", resp.StatusCode) }
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { t.Fatal(err) }
	if result["valid"] != true || result["checked"] != true || result["applied"] != false {
		t.Fatalf("unexpected validation response: %#v", result)
	}
}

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

	t.Run("VLESS Reality over TCP", func(t *testing.T) {
		data := sampleStandaloneData()
		data.Node.Listen = "127.0.0.1"
		data.Node.Transport = "tcp"
		data.Node.TransportSettings = nil
		data.Node.TLSMode = "reality"
		privateKey, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil { t.Fatal(err) }
		data.Node.TLSSettings = map[string]any{
			"private_key": base64.RawURLEncoding.EncodeToString(privateKey.Bytes()),
			"server_name": "www.example.com",
			"handshake_server": "www.example.com",
			"handshake_port": 443,
		}
		data.Node.Options = map[string]any{"flow": "xtls-rprx-vision"}
		raw, err := GenerateStandaloneConfig(data, "127.0.0.1:10085")
		if err != nil { t.Fatalf("generate config: %v", err) }
		if err := CheckStandaloneConfig(context.Background(), binary, raw); err != nil {
			t.Fatalf("pinned sing-box rejected Reality config: %v", err)
		}
	})

	t.Run("reject malformed JSON", func(t *testing.T) {
		if err := CheckStandaloneConfig(context.Background(), binary, []byte("{not-json")); err == nil {
			t.Fatal("expected pinned sing-box to reject malformed JSON")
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
		privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil { t.Fatal(err) }
		template := x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject: pkix.Name{CommonName: "edge.example.test"},
			DNSNames: []string{"edge.example.test"},
			NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
		if err != nil { t.Fatal(err) }
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
		if err != nil { t.Fatal(err) }
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
		if err := os.WriteFile(certPath, certPEM, 0600); err != nil { t.Fatal(err) }
		if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil { t.Fatal(err) }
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
