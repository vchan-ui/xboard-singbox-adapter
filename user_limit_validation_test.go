package main

import "testing"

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
