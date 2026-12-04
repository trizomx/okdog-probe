package main

import (
	"math"
	"runtime"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
)

type collector struct {
	mounts     []string
	interfaces map[string]bool

	lastBootTime    uint64
	previousCPU     *cpu.TimesStat
	previousNetwork *networkSample
	gpuAt           time.Time
	gpus            []gpuInfo
}

func collectHost() hostInfo {
	info := hostInfo{Arch: runtime.GOARCH, AgentVersion: agentVersion, LogicalCores: runtime.NumCPU()}
	info.OSName, _, info.OSVersion, _ = host.PlatformInformation()
	if cores, err := cpu.Counts(true); err == nil && cores > 0 {
		info.LogicalCores = cores
	}
	if cpus, err := cpu.Info(); err == nil && len(cpus) > 0 {
		info.CPUModel = cpus[0].ModelName
	}
	if system, role, err := host.Virtualization(); err == nil && role == "guest" {
		info.Virtualization = system
	}
	return info
}

func (c *collector) sample(config configuration) report {
	r := report{
		ExtendedMetrics:             true,
		SampleID:                    newUUID(),
		SampledAt:                   time.Now().UTC(),
		AppliedConfigurationVersion: config.Version,
	}
	bootTime, _ := host.BootTime()
	if bootTime == 0 || bootTime != c.lastBootTime {
		c.previousCPU = nil
		c.previousNetwork = nil
	}
	c.lastBootTime = bootTime
	if bootTime != 0 {
		r.BootTime = pointer(time.Unix(int64(bootTime), 0).UTC())
	}
	if config.enabled("uptime") {
		if uptime, err := host.Uptime(); err == nil {
			r.UptimeSeconds = &uptime
		}
	}
	if config.enabled("cpu") {
		r.CPUUsagePct = c.cpuUsage()
	} else {
		c.previousCPU = nil
	}
	if config.enabled("load") {
		if average, err := load.Avg(); err == nil {
			r.Load1 = nonNegative(average.Load1)
			r.Load5 = nonNegative(average.Load5)
			r.Load15 = nonNegative(average.Load15)
		}
	}
	if config.enabled("memory") {
		if memory, err := mem.VirtualMemory(); err == nil && memory.Total > 0 && memory.Available <= memory.Total {
			r.MemoryTotalBytes = &memory.Total
			r.MemoryUsedBytes = pointer(memory.Total - memory.Available)
		}
	}
	if config.enabled("swap") {
		if swap, err := mem.SwapMemory(); err == nil && swap.Used <= swap.Total {
			r.SwapTotalBytes = &swap.Total
			r.SwapUsedBytes = &swap.Used
		}
	}
	if config.enabled("disk") {
		r.Disks = collectDisks(c.mounts)
	}
	if config.enabled("network") {
		if current := collectNetwork(c.interfaces); current != nil {
			r.NetworkRXBytesTotal, r.NetworkTXBytesTotal = networkTotals(current)
			if c.previousNetwork != nil {
				r.NetworkRXBytesPerSecond, r.NetworkTXBytesPerSecond = networkRates(c.previousNetwork, current)
			}
			c.previousNetwork = current
		}
	} else {
		c.previousNetwork = nil
	}
	if config.enabled("gpu") {
		if time.Since(c.gpuAt) >= 15*time.Second {
			c.gpus = gpuMetrics()
			c.gpuAt = time.Now()
		}
		r.GPUs = c.gpus
	} else {
		c.gpuAt = time.Time{}
		c.gpus = nil
	}
	if config.enabled("temperature") {
		r.TemperatureC = temperature()
	}
	if config.enabled("process") {
		r.ProcessCount = countProcesses()
	}
	if config.enabled("connections") {
		r.TCPConnections, r.UDPConnections = socketCounts()
	}
	return r
}

func (c *collector) cpuUsage() *float64 {
	samples, err := cpu.Times(false)
	if err != nil || len(samples) != 1 {
		return nil
	}
	current := samples[0]
	previous := c.previousCPU
	c.previousCPU = &current
	if previous == nil {
		return nil
	}
	deltaTotal := cpuTotal(current) - cpuTotal(*previous)
	deltaIdle := (current.Idle - previous.Idle) + (current.Iowait - previous.Iowait)
	if deltaTotal <= 0 || deltaIdle < 0 || deltaIdle > deltaTotal {
		return nil
	}
	return nonNegative(100 * (deltaTotal - deltaIdle) / deltaTotal)
}

func cpuTotal(s cpu.TimesStat) float64 {
	// Guest time is already included in User and Nice on Linux.
	return s.User + s.Nice + s.System + s.Idle + s.Iowait + s.Irq + s.Softirq + s.Steal
}

func collectDisks(mounts []string) []diskInfo {
	results := make([]diskInfo, 0, len(mounts))
	seen := make(map[uint64]bool)
	for _, mount := range mounts {
		entry := diskInfo{MountPoint: mount}
		var stat syscall.Stat_t
		if err := syscall.Stat(mount, &stat); err == nil {
			device := uint64(stat.Dev)
			if seen[device] {
				continue
			}
			if usage, err := disk.Usage(mount); err == nil {
				seen[device] = true
				entry.TotalBytes = &usage.Total
				entry.UsedBytes = &usage.Used
			}
		}
		results = append(results, entry)
	}
	return results
}

func pointer[T any](value T) *T {
	return &value
}

func nonNegative(value float64) *float64 {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}
