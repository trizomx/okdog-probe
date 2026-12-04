package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type gpuInfo struct {
	Name        string   `json:"name"`
	UsagePct    *float64 `json:"usage_pct,omitempty"`
	MemoryUsed  *uint64  `json:"memory_used_bytes,omitempty"`
	MemoryTotal *uint64  `json:"memory_total_bytes,omitempty"`
}

func countProcesses() *uint64 {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var count uint64
	for _, entry := range entries {
		if _, err := strconv.ParseUint(entry.Name(), 10, 32); err == nil && entry.IsDir() {
			count++
		}
	}
	return &count
}

func socketCounts() (tcp, udp *uint64) {
	for _, path := range []string{"/proc/net/sockstat", "/proc/net/sockstat6"} {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		readSocketCounts(file, &tcp, &udp)
		file.Close()
	}
	return tcp, udp
}

func readSocketCounts(source io.Reader, tcp, udp **uint64) {
	scanner := bufio.NewScanner(source)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || fields[1] != "inuse" {
			continue
		}
		value, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "TCP:", "TCP6:":
			addSocketCount(tcp, value)
		case "UDP:", "UDP6:":
			addSocketCount(udp, value)
		}
	}
}

func addSocketCount(total **uint64, value uint64) {
	if *total == nil {
		*total = new(uint64)
	}
	**total += value
}

func temperature() *float64 {
	var hottest *float64
	for _, pattern := range []string{"/sys/class/hwmon/hwmon*/temp*_input", "/sys/class/thermal/thermal_zone*/temp"} {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			if value := readNumber(path); value != nil {
				celsius := *value / 1000
				if celsius >= -50 && celsius <= 200 && (hottest == nil || celsius > *hottest) {
					hottest = &celsius
				}
			}
		}
	}
	return hottest
}

func readNumber(path string) *float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseNumber(string(data))
}

func parseNumber(data string) *float64 {
	number, err := strconv.ParseFloat(strings.TrimSpace(data), 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return &number
}

func scaledBytes(number *float64, scale float64) *uint64 {
	if number == nil || *number < 0 || *number*scale >= 1<<64 {
		return nil
	}
	return pointer(uint64(*number * scale))
}

func gpuMetrics() []gpuInfo {
	devices, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device/gpu_busy_percent")
	results := make([]gpuInfo, 0, 16)
	for _, path := range devices {
		if len(results) >= 16 {
			break
		}
		usage := readNumber(path)
		if usage == nil || *usage < 0 || *usage > 100 {
			continue
		}
		dir := filepath.Dir(path)
		name := "DRM " + filepath.Base(filepath.Dir(dir))
		results = append(results, gpuInfo{
			Name: name, UsagePct: usage,
			MemoryUsed:  scaledBytes(readNumber(filepath.Join(dir, "mem_info_vram_used")), 1),
			MemoryTotal: scaledBytes(readNumber(filepath.Join(dir, "mem_info_vram_total")), 1),
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits")
	output, err := command.Output()
	if err != nil {
		return results
	}
	reader := csv.NewReader(bytes.NewReader(output))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = 4
	for len(results) < 16 {
		fields, err := reader.Read()
		if err != nil {
			break
		}
		usage := parseNumber(fields[1])
		if usage != nil && (*usage < 0 || *usage > 100) {
			usage = nil
		}
		results = append(results, gpuInfo{
			Name: strings.TrimSpace(fields[0]), UsagePct: usage,
			MemoryUsed:  scaledBytes(parseNumber(fields[2]), 1024*1024),
			MemoryTotal: scaledBytes(parseNumber(fields[3]), 1024*1024),
		})
	}
	return results
}
