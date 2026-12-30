package main

import (
	"testing"

	"github.com/sagernet/sing-box/experimental/v2rayapi"
)

func TestBuildDeviceStateRequestMapsPanelIDsToUUIDs(t *testing.T) {
	users := []User{
		{ID: 31, UUID: "uuid-a", DeviceLimit: 2, SpeedLimit: 25},
		{ID: 32, UUID: "uuid-b", DeviceLimit: 1, SpeedLimit: 0},
	}
	got := buildDeviceStateRequest(users, map[string][]string{
		"31": {"203.0.113.1", "2001:db8::1"},
	})
	want := []*v2rayapi.Stat{
		{Name: "limit>>>uuid-a", Value: 2},
		{Name: "speed>>>uuid-a", Value: 25},
		{Name: "device>>>uuid-a>>>203.0.113.1", Value: 1},
		{Name: "device>>>uuid-a>>>2001:db8::1", Value: 1},
		{Name: "limit>>>uuid-b", Value: 1},
		{Name: "speed>>>uuid-b", Value: 0},
		{Name: "device>>>uuid-b>>>", Value: 1},
	}
	if len(got.Stat) != len(want) {
		t.Fatalf("got %d stats, want %d: %#v", len(got.Stat), len(want), got.Stat)
	}
	for i := range want {
		if got.Stat[i].Name != want[i].Name || got.Stat[i].Value != want[i].Value {
			t.Fatalf("stat[%d] = %#v, want %#v", i, got.Stat[i], want[i])
		}
	}
}
