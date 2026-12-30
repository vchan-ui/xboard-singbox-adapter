package main

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"github.com/sagernet/sing-box/experimental/v2rayapi"
	"google.golang.org/grpc"
)

func TestBuildDeviceStateRequestMapsPanelIDsToUUIDs(t *testing.T) {
	users := []User{
		{ID: 31, UUID: "uuid-a", DeviceLimit: 2},
		{ID: 32, UUID: "uuid-b", DeviceLimit: 1},
	}
	got := buildDeviceStateRequest(users, map[string][]string{
		"31": {"203.0.113.1", "2001:db8::1"},
	})
	want := []*v2rayapi.Stat{
		{Name: "limit>>>uuid-a", Value: 2},
		{Name: "device>>>uuid-a>>>203.0.113.1", Value: 1},
		{Name: "device>>>uuid-a>>>2001:db8::1", Value: 1},
		{Name: "limit>>>uuid-b", Value: 1},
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


func TestWebSocketDisconnectInvalidatesCoreDeviceSnapshotOnce(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	var invalidations atomic.Int32
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: "v2ray.core.app.stats.command.StatsService",
		HandlerType: (*interface{})(nil),
		Methods: []grpc.MethodDesc{{
			MethodName: "InvalidateDeviceState",
			Handler: func(_ interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
				request := new(v2rayapi.QueryStatsResponse)
				if err := dec(request); err != nil {
					return nil, err
				}
				invalidations.Add(1)
				return &v2rayapi.QueryStatsResponse{}, nil
			},
		}},
	}, new(struct{}))
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()

	adapter := &Adapter{cfg: Settings{StatsAddr: listener.Addr().String()}}
	adapter.setWebSocketConnected(true)
	adapter.setWebSocketConnected(false)
	adapter.setWebSocketConnected(false)

	if adapter.isWebSocketConnected() {
		t.Fatal("WebSocket should be marked disconnected")
	}
	if got := invalidations.Load(); got != 1 {
		t.Fatalf("Core invalidation count = %d, want 1", got)
	}
}
