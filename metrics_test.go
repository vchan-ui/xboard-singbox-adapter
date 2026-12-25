package main

import (
	"encoding/json"
	"testing"
)

func TestSystemMetricsPayloadMatchesUniProxyStatusContract(t *testing.T) {
	got := SystemMetrics{
		CPU: 12.5,
		Mem: ByteUsage{Total: 1024, Used: 512},
		Swap: ByteUsage{Total: 2048, Used: 256},
		Disk: ByteUsage{Total: 4096, Used: 1024},
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"cpu", "mem", "swap", "disk"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("missing required UniProxy status field %q in %s", key, raw)
		}
	}
	for _, key := range []string{"mem", "swap", "disk"} {
		item, ok := payload[key].(map[string]any)
		if !ok {
			t.Fatalf("%s must be an object", key)
		}
		if _, ok := item["total"]; !ok {
			t.Fatalf("%s.total missing", key)
		}
		if _, ok := item["used"]; !ok {
			t.Fatalf("%s.used missing", key)
		}
	}
	if payload["cpu"] != 12.5 {
		t.Fatalf("cpu = %v, want 12.5", payload["cpu"])
	}
}
