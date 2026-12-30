package main

import (
	"reflect"
	"testing"
)

func TestNormalizeDeviceSnapshotDeduplicatesAndSorts(t *testing.T) {
	got := normalizeDeviceSnapshot(map[string][]string{
		"12": {"203.0.113.2:443", "203.0.113.2", "[2001:db8::1]:8443", "2001:db8::1"},
	})
	want := map[string][]string{"12": {"2001:db8::1", "203.0.113.2"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeDeviceSnapshot() = %#v, want %#v", got, want)
	}
}

func TestNormalizeDeviceSnapshotPreservesEmptyUsers(t *testing.T) {
	got := normalizeDeviceSnapshot(map[string][]string{"7": {}})
	if ips, ok := got["7"]; !ok || len(ips) != 0 {
		t.Fatalf("empty user entry was not preserved: %#v", got)
	}
}

func TestXboardWSEndpointAddsNodeCredentials(t *testing.T) {
	client := XboardWSClient{URL: "wss://panel.example.test:8443/ws?tenant=main", Token: "secret", NodeID: 42}
	got, err := client.endpoint()
	if err != nil { t.Fatal(err) }
	if got != "wss://panel.example.test:8443/ws?node_id=42&tenant=main&token=secret" {
		t.Fatalf("unexpected endpoint: %s", got)
	}
}
