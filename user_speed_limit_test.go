package main

import "testing"

func TestBuildUserSpeedLimitRequest(t *testing.T) {
	users := []User{
		{ID: 31, UUID: "uuid-a", SpeedLimit: 25},
		{ID: 32, UUID: "uuid-b", SpeedLimit: 0},
		{ID: 0, UUID: "", SpeedLimit: 100},
	}
	got := buildUserSpeedLimitRequest(users)
	want := []struct {
		name  string
		value int64
	}{
		{name: "speed>>>uuid-a", value: 25},
		{name: "speed>>>uuid-b", value: 0},
	}
	if len(got.Stat) != len(want) {
		t.Fatalf("got %d stats, want %d: %#v", len(got.Stat), len(want), got.Stat)
	}
	for i, expected := range want {
		if got.Stat[i].Name != expected.name || got.Stat[i].Value != expected.value {
			t.Fatalf("stat[%d] = %#v, want name=%q value=%d", i, got.Stat[i], expected.name, expected.value)
		}
	}
}


func TestBuildUserSpeedLimitRequestEmptySnapshot(t *testing.T) {
	got := buildUserSpeedLimitRequest(nil)
	if got == nil {
		t.Fatal("empty user snapshot must produce an explicit empty policy request")
	}
	if len(got.Stat) != 0 {
		t.Fatalf("empty user snapshot produced %d stale speed policies", len(got.Stat))
	}
}
