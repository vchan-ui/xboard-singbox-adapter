package main

import (
	"reflect"
	"testing"
)

func TestValidateUserLimits(t *testing.T) {
	if err := validateUserLimits([]User{{UUID: "normal", SpeedLimit: 100, DeviceLimit: 3}, {UUID: "unlimited"}}); err != nil {
		t.Fatalf("valid limits rejected: %v", err)
	}
	if err := validateUserLimits([]User{{UUID: "negative-speed", SpeedLimit: -1}}); err == nil {
		t.Fatal("negative speed_limit must be rejected")
	}
	if err := validateUserLimits([]User{{UUID: "too-large", SpeedLimit: maxXboardSpeedLimitMbps + 1}}); err == nil {
		t.Fatal("speed_limit above Xboard unsigned 32-bit range must be rejected")
	}
	if err := validateUserLimits([]User{{UUID: "negative-device", DeviceLimit: -1}}); err == nil {
		t.Fatal("negative device_limit must be rejected")
	}
}

func TestBuildDeviceLimitsRequestIncludesZeroAndEmptySnapshot(t *testing.T) {
	request := buildDeviceLimitsRequest([]User{
		{UUID: "user-a", DeviceLimit: 3},
		{UUID: "user-b", DeviceLimit: 0},
		{UUID: ""},
	})
	got := map[string]int64{}
	for _, stat := range request.Stat {
		got[stat.Name] = stat.Value
	}
	want := map[string]int64{"limit>>>user-a": 3, "limit>>>user-b": 0}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("device limit request = %#v, want %#v", got, want)
	}
	if empty := buildDeviceLimitsRequest(nil); len(empty.Stat) != 0 {
		t.Fatalf("empty user snapshot must clear device policies, got %#v", empty.Stat)
	}
}
