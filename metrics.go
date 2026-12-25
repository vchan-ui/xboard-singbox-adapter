package main

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

type ByteUsage struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

type SystemMetrics struct {
	CPU  float64   `json:"cpu"`
	Mem  ByteUsage `json:"mem"`
	Swap ByteUsage `json:"swap"`
	Disk ByteUsage `json:"disk"`
	At   time.Time `json:"at"`
}

func collectSystemMetrics() (SystemMetrics, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cpuValues, err := cpu.PercentWithContext(ctx, 250*time.Millisecond, false)
	if err != nil || len(cpuValues) == 0 {
		return SystemMetrics{}, errors.New("collect CPU usage: unavailable")
	}
	vm, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return SystemMetrics{}, errors.New("collect memory usage: " + err.Error())
	}
	swap, err := mem.SwapMemoryWithContext(ctx)
	if err != nil {
		return SystemMetrics{}, errors.New("collect swap usage: " + err.Error())
	}
	partitions, err := disk.PartitionsWithContext(ctx, false)
	if err != nil || len(partitions) == 0 {
		return SystemMetrics{}, errors.New("collect disk partitions: unavailable")
	}
	mount := partitions[0].Mountpoint
	for _, p := range partitions {
		if (runtime.GOOS == "windows" && strings.EqualFold(p.Mountpoint, `C:\`)) || (runtime.GOOS != "windows" && p.Mountpoint == "/") {
			mount = p.Mountpoint
			break
		}
	}
	du, err := disk.UsageWithContext(ctx, mount)
	if err != nil {
		return SystemMetrics{}, errors.New("collect disk usage: " + err.Error())
	}
	return SystemMetrics{
		CPU: cpuValues[0],
		Mem: ByteUsage{Total: vm.Total, Used: vm.Used},
		Swap: ByteUsage{Total: swap.Total, Used: swap.Used},
		Disk: ByteUsage{Total: du.Total, Used: du.Used},
		At: time.Now().UTC(),
	}, nil
}
